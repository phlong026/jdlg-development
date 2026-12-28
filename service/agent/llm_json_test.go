package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"service/model"
)

const llmJSONTestSchema = `{"type":"object","properties":{"rooms":{"type":"array","items":{"type":"string"}}},"required":["rooms"],"additionalProperties":false}`

func TestAgentResponsesRequestStrictJSONOutput(t *testing.T) {
	req := responsesTestRequest(t)
	req.OutputSchema, req.SchemaName = json.RawMessage(llmJSONTestSchema), "floor_plan"
	params, _, err := buildResponsesParams(req)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(params.Text)
	for _, want := range []string{`"type":"json_schema"`, `"name":"floor_plan"`, `"strict":true`, `"additionalProperties":false`} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("output format not sent as requested: %s", encoded)
		}
	}
	for name, edit := range map[string]func(*ResponsesRequest){
		"loose_schema": func(r *ResponsesRequest) { r.OutputSchema = json.RawMessage(`{"type":"object"}`) },
		"with_tools":   func(r *ResponsesRequest) { r.Tools = []ToolDefinition{responsesTestTool()} },
		"schema_name":  func(r *ResponsesRequest) { r.SchemaName = "floor plan" },
	} {
		t.Run(name, func(t *testing.T) {
			req := responsesTestRequest(t)
			req.OutputSchema, req.SchemaName = json.RawMessage(llmJSONTestSchema), "floor_plan"
			edit(&req)
			_, _, err := buildResponsesParams(req)
			responsesAssertError(t, err, "invalid_input")
		})
	}
}

func TestAgentResponsesAdapterReturnsStrictJSONText(t *testing.T) {
	message := `{"id":"msg_test","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{\"rooms\":[\"主卧\"]}","annotations":[]}]}`
	adapter := responsesTestAdapter(t, responsesTestTransport(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"name":"floor_plan"`) {
			t.Error("output schema not sent")
		}
		return responsesTestReply(io.NopCloser(strings.NewReader(responsesTestTerminal("completed", message, responsesTestUsage))), 200), nil
	}))
	req := responsesTestRequest(t)
	req.OutputSchema, req.SchemaName = json.RawMessage(llmJSONTestSchema), "floor_plan"
	result, err := adapter.Respond(context.Background(), req, nil)
	if err != nil || result.Text != `{"rooms":["主卧"]}` || result.Usage.State != "valid" || result.Usage.InputTokens != 10 || len(result.ToolCalls) != 0 {
		t.Fatalf("structured response not returned as text: %+v err=%v", result, err)
	}
}

// llmJSONTestLeaf is an analysis tool that makes a fixed number of metered
// model calls and records what each of them returned.
type llmJSONTestLeaf struct {
	processorTestTool
	input     []json.RawMessage
	times     int
	calls     int
	errs      []error
	deadlines []time.Duration
}

func newLLMJSONTestLeaf(times int) *llmJSONTestLeaf {
	return &llmJSONTestLeaf{times: times, processorTestTool: processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{feedbackPlanDefinition}}}}
}

func (l *llmJSONTestLeaf) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if deadline, ok := ctx.Deadline(); ok {
		l.deadlines = append(l.deadlines, time.Until(deadline))
	}
	var last json.RawMessage
	for l.calls < l.times {
		l.calls++
		input := l.input
		if input == nil {
			input = []json.RawMessage{json.RawMessage(`{"type":"input_text","text":"识别这一页"}`)}
		}
		raw, err := in.Model.JSON(ctx, ModelJSONCall{Purpose: "analyze_plan", SchemaName: "floor_plan", Schema: json.RawMessage(llmJSONTestSchema),
			Instructions: "识别房间", UserContent: input})
		l.errs = append(l.errs, err)
		if err != nil {
			// An infrastructure failure is the processor's to retry, not the
			// model's; the resumed Advance makes the call again.
			l.calls--
			return ToolOutcome{}, err
		}
		last = raw
	}
	return ToolOutcome{Status: "completed", Output: last}, nil
}

// llmJSONTestRegistry offers the image tool, which must never run, and the
// analysis tool with a long timeout, as a model-calling tool needs.
func llmJSONTestRegistry(t *testing.T, plan Tool) *ToolRegistry {
	t.Helper()
	registry := NewToolRegistry()
	image := &processorTestTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
		return ToolOutcome{}, errors.New("the image tool must not run in this test")
	}}
	for _, entry := range []struct {
		tool Tool
		spec ToolSpec
	}{{image, ImageToolSpec()}, {plan, ToolSpec{Label: "识别平面图", Timeout: 2 * time.Minute}}} {
		if err := registry.Register(entry.tool, entry.spec); err != nil {
			t.Fatal(err)
		}
	}
	registry.Enable("generate_image", "analyze_plan")
	return registry
}

type llmJSONTestTrace struct {
	internal []ResponsesRequest // the tool's metered requests
	main     string             // what the main loop last received
}

// llmJSONTestResponder plays both the main loop and the tool's metered calls.
func llmJSONTestResponder(f *processorTestFixture) *llmJSONTestTrace {
	trace := &llmJSONTestTrace{}
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if len(req.OutputSchema) > 0 {
			trace.internal = append(trace.internal, req)
			return processorTestResult(n, `{"rooms":["主卧","次卧"]}`), nil
		}
		raw, _ := json.Marshal(req.InputItems)
		trace.main = string(raw)
		if n == 1 {
			return alwaysCallPlan(1), nil
		}
		return processorTestResult(n, "已识别两个房间"), nil
	}
	return trace
}

func TestAgentRunProcessorMetersToolModelCalls(t *testing.T) {
	plan := newLLMJSONTestLeaf(1)
	f := newProcessorTestFixture(t, llmJSONTestRegistry(t, plan))
	f.editState(t, func(_ *model.AgentRunRecord, state *RunExecutionContext) { state.Selection.ReasoningEffort = "high" })
	trace := llmJSONTestResponder(f)
	f.run(t)
	record, _, _ := f.repo.snapshot()
	if record.Run.Status != model.AgentRunStatusCompleted || plan.calls != 1 || len(plan.errs) != 1 || plan.errs[0] != nil {
		t.Fatalf("metered call did not reach the tool: status=%s code=%s calls=%d errs=%v", record.Run.Status, record.Run.ErrorCode, plan.calls, plan.errs)
	}
	internal := trace.internal
	if len(internal) != 1 || internal[0].ReasoningEffort != "high" || len(internal[0].Tools) != 0 || string(internal[0].OutputSchema) != llmJSONTestSchema || internal[0].Instructions != "识别房间" || internal[0].MaxOutputTokens != 8192 {
		t.Fatalf("metered call was not built as requested: %+v", internal)
	}
	if !strings.Contains(trace.main, `\"rooms\":[\"主卧\",\"次卧\"]`) {
		t.Fatalf("the tool's result did not reach the main loop: %s", trace.main)
	}
	// A model-calling tool gets its registered timeout, not the image tool's 30 seconds.
	if slack := plan.deadlines[0]; slack <= 2*time.Minute-time.Second || slack > 2*time.Minute {
		t.Fatalf("tool ran with the wrong operation deadline: %s", slack)
	}
	_, facts := f.usage.snapshot()
	if len(facts) != 3 || facts[1].RequestStatus != "success" || facts[2].RequestStatus != "success" || facts[3].RequestStatus != "success" {
		t.Fatalf("every request must be journaled once under its own sequence: %v", facts)
	}
	if state := f.lastSealedState(t); state.RequestSeq != 3 || state.ToolModelCall != nil {
		t.Fatalf("journal not closed after the call: seq=%d call=%+v", state.RequestSeq, state.ToolModelCall)
	}
}

func TestAgentRunProcessorSendsAnalyzePlanModelInputAsOneUserMessage(t *testing.T) {
	in, _ := analyseTestInvocation(t, 1, newInternalAssetsFake(), 41, 50)
	capture := &planToolFakeModel{err: ErrModelCallInvalid}
	in.Model = capture
	if _, err := NewAnalyzePlanTool().Advance(context.Background(), in); !errors.Is(err, ErrModelCallInvalid) || len(capture.calls) != 1 {
		t.Fatalf("did not capture the actual analysis request: %v", err)
	}
	plan := newLLMJSONTestLeaf(1)
	plan.input = capture.calls[0].UserContent
	f := newProcessorTestFixture(t, llmJSONTestRegistry(t, plan))
	trace := llmJSONTestResponder(f)
	f.run(t)
	record, _, _ := f.repo.snapshot()
	if record.Run.Status != model.AgentRunStatusCompleted || len(trace.internal) != 1 {
		t.Fatalf("analysis request did not reach the responder: status=%s, code=%s, calls=%d", record.Run.Status, record.Run.ErrorCode, len(trace.internal))
	}
	items := trace.internal[0].InputItems
	var message struct {
		Type    string            `json:"type"`
		Role    string            `json:"role"`
		Content []json.RawMessage `json:"content"`
	}
	if len(items) != 1 || json.Unmarshal(items[0], &message) != nil || message.Type != "message" || message.Role != "user" ||
		len(message.Content) != 2 || !strings.Contains(string(message.Content[0]), "input_text") || !strings.Contains(string(message.Content[1]), "input_image") {
		t.Fatal("expected one user message carrying the text layer and page image")
	}
}

func TestAgentRunProcessorStopsOnInvalidToolModelInput(t *testing.T) {
	plan := newLLMJSONTestLeaf(1)
	plan.input = []json.RawMessage{json.RawMessage(`{"type":"unsupported_content"}`)}
	f := newProcessorTestFixture(t, llmJSONTestRegistry(t, plan))
	trace := llmJSONTestResponder(f)
	f.run(t)
	record, _, _ := f.repo.snapshot()
	if record.Run.Status != model.AgentRunStatusFailed || record.Run.ErrorCode != "invalid_input" || len(trace.internal) != 0 {
		t.Fatalf("invalid input should finish without reaching the responder: status=%s code=%s calls=%d", record.Run.Status, record.Run.ErrorCode, len(trace.internal))
	}
	_, facts := f.usage.snapshot()
	if len(facts) != 1 {
		t.Fatalf("invalid tool input should not be metered: %d requests", len(facts))
	}
}

func TestAgentRunProcessorDoesNotRetryAnUnconfirmedToolModelRequest(t *testing.T) {
	plan := newLLMJSONTestLeaf(1)
	f := newProcessorTestFixture(t, llmJSONTestRegistry(t, plan))
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, _ int) (*ResponsesResult, error) {
		if len(req.OutputSchema) == 0 {
			return alwaysCallPlan(1), nil
		}
		return nil, &ResponsesError{Code: "provider_error", HTTPStatus: 502, RequestStarted: true, OutcomeUnknown: true}
	}
	f.run(t)
	record, _, _ := f.repo.snapshot()
	if record.Run.Status != model.AgentRunStatusFailed || record.Run.ErrorCode != "provider_outcome_unknown" || f.responder.calls.Load() != 2 {
		t.Fatalf("unconfirmed request must stop the run: status=%s code=%s calls=%d", record.Run.Status, record.Run.ErrorCode, f.responder.calls.Load())
	}
	_, facts := f.usage.snapshot()
	if len(facts) != 2 || facts[2].RequestStatus != "usage_unknown" {
		t.Fatalf("unconfirmed request must remain in the usage ledger: %v", facts)
	}
}

func TestAgentRunProcessorRecoversToolUsageAfterCrashWithoutReissuingTheCall(t *testing.T) {
	plan := newLLMJSONTestLeaf(1)
	f := newProcessorTestFixture(t, llmJSONTestRegistry(t, plan))
	trace := llmJSONTestResponder(f)
	injected := false
	// Crash exactly after the provider answered but before its result was journaled.
	f.repo.before = func(cp model.AgentRunCheckpoint, state *RunExecutionContext) error {
		if injected || state == nil || state.ToolModelCall == nil || !state.ToolModelCall.Done {
			return nil
		}
		injected = true
		return errors.New("simulated process crash before the tool's model result was journaled")
	}
	f.run(t)
	record, _, _ := f.repo.snapshot()
	if !injected || record.Run.Status != model.AgentRunStatusRetryWaiting {
		t.Fatalf("crash was not injected into the tool's model call: injected=%v status=%s", injected, record.Run.Status)
	}
	f.run(t)
	record, _, _ = f.repo.snapshot()
	_, facts := f.usage.snapshot()
	if record.Run.Status != model.AgentRunStatusFailed || record.Run.ErrorCode != "provider_outcome_unknown" ||
		len(trace.internal) != 1 || f.responder.calls.Load() != 2 {
		t.Fatalf("run must stop after recovering the interrupted request: status=%s code=%s internal=%d model=%d", record.Run.Status, record.Run.ErrorCode, len(trace.internal), f.responder.calls.Load())
	}
	lost := facts[2]
	if len(facts) != 2 || lost.RequestStatus != "usage_unknown" || lost.ErrorCode != "usage_missing" ||
		lost.EstimatedCostMicroUSD != 0 || lost.InputTokens != 0 || facts[1].RequestStatus != "success" {
		t.Fatalf("the interrupted request must be backfilled exactly once as unknown: %v", facts)
	}
}

func TestAgentRunProcessorToolModelCallsShareTheRequestBudget(t *testing.T) {
	t.Setenv("AGENT_RUN_MAX_MODEL_REQUESTS", "3")
	plan := newLLMJSONTestLeaf(3)
	f := newProcessorTestFixture(t, llmJSONTestRegistry(t, plan))
	trace := llmJSONTestResponder(f)
	f.run(t)
	if len(plan.errs) != 3 || plan.errs[0] != nil || plan.errs[1] != nil || !errors.Is(plan.errs[2], ErrModelCallLimit) || len(trace.internal) != 2 {
		t.Fatalf("the third metered call must be refused before it is sent: errs=%v internal=%d", plan.errs, len(trace.internal))
	}
	_, facts := f.usage.snapshot()
	if len(facts) != 3 {
		t.Fatalf("a refused call must not consume a request sequence: %v", facts)
	}
}

func TestAgentRunContextBindsToolModelCallToItsRequest(t *testing.T) {
	fixture := func() (*RunContextCipher, model.AgentRunRecord, *RunExecutionContext) {
		c, record, state := runCipherFixture(t)
		catalog := state.Selection.Catalog
		state.Tools, state.Phase = extendedFrozenTools(), RunPhaseToolPending
		// The main request that issued the call is sequence 1; the tool's own is sequence 2.
		state.Pending = &RunResponseCheckpoint{Status: "completed", ToolCalls: []RunToolCall{{CallID: "call_1", Name: "analyze_plan"}},
			UsageRecord: model.AgentModelUsage{RunID: record.Run.ID, UserID: record.Run.UserID, ProviderCode: catalog.ProviderCode, ModelID: catalog.ModelID,
				InputPricePerMillion: catalog.InputPricePerMillion, CachedInputPricePerMillion: catalog.CachedInputPricePerMillion,
				OutputPricePerMillion: catalog.OutputPricePerMillion, Currency: catalog.Currency, RequestStatus: "success"}}
		state.Pending.UsageRecord.RequestSeq = 1
		state.ToolCount, state.RequestSeq = 1, 2
		state.ToolModelCall = &RunToolModelCall{Purpose: "analyze_plan", Fact: model.AgentModelUsage{RunID: record.Run.ID, UserID: record.Run.UserID, RequestSeq: 2,
			ProviderCode: catalog.ProviderCode, ModelID: catalog.ModelID, InputPricePerMillion: catalog.InputPricePerMillion,
			CachedInputPricePerMillion: catalog.CachedInputPricePerMillion, OutputPricePerMillion: catalog.OutputPricePerMillion,
			Currency: catalog.Currency, RequestStatus: "usage_unknown", ErrorCode: "usage_missing"}}
		return c, record, state
	}
	// Binding to the run is checked when a checkpoint is reopened, not when it is sealed.
	reopens := func(edit func(*model.AgentRunRecord, *RunExecutionContext)) error {
		c, record, state := fixture()
		edit(&record, state)
		sealed, err := c.Seal(record, state)
		if err != nil {
			return err
		}
		record.Run.ContextCiphertext = sealed
		_, err = c.Open(record)
		return err
	}
	if err := reopens(func(*model.AgentRunRecord, *RunExecutionContext) {}); err != nil {
		t.Fatalf("an in-flight tool model call must be a valid checkpoint: %v", err)
	}
	for name, change := range map[string]func(*model.AgentRunRecord, *RunExecutionContext){
		"other_sequence":     func(_ *model.AgentRunRecord, s *RunExecutionContext) { s.ToolModelCall.Fact.RequestSeq = 3 },
		"other_run":          func(r *model.AgentRunRecord, s *RunExecutionContext) { s.ToolModelCall.Fact.RunID = r.Run.ID + 1 },
		"charged_unknown":    func(_ *model.AgentRunRecord, s *RunExecutionContext) { s.ToolModelCall.Fact.InputTokens = 10 },
		"outside_tool_phase": func(_ *model.AgentRunRecord, s *RunExecutionContext) { s.Phase = RunPhaseModelReady },
		"legacy_run": func(_ *model.AgentRunRecord, s *RunExecutionContext) {
			s.Tools = freezeToolDefinitions([]ToolDefinition{responsesTestTool()})
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := reopens(change); !errors.Is(err, ErrRunContextInvalid) {
				t.Fatalf("unbound tool model call accepted: %v", err)
			}
		})
	}
}

func TestAgentToolRegistryBoundsToolTimeouts(t *testing.T) {
	var reached []string
	registry := NewToolRegistry()
	for _, timeout := range []time.Duration{500 * time.Millisecond, 20 * time.Minute} {
		if err := registry.Register(registryTestLeaf(feedbackPlanDefinition, &reached), ToolSpec{Label: "识别平面图", Timeout: timeout}); !errors.Is(err, ErrToolDefinition) {
			t.Fatalf("timeout %s accepted", timeout)
		}
	}
	if err := registry.Register(registryTestLeaf(feedbackPlanDefinition, &reached), ToolSpec{Label: "识别平面图"}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(registryTestLeaf(responsesTestTool(), &reached), ToolSpec{Label: "生成效果图", ChildTasks: true, Timeout: 2 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	if registry.Timeout("analyze_plan") != 30*time.Second || registry.Timeout("generate_image") != 2*time.Minute || registry.Timeout("run_shell") != 0 {
		t.Fatalf("timeouts not served per tool: %s %s", registry.Timeout("analyze_plan"), registry.Timeout("generate_image"))
	}
}
