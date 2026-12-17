package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"service/model"
)

// The real repository/state machine is covered in run_processor_mysql_test.go.
// This controllable journal injects crashes at exact persisted phase boundaries.
type processorTestRepo struct {
	mu          sync.Mutex
	cipher      *RunContextCipher
	record      model.AgentRunRecord
	leased      bool
	ownerCount  int
	text        string
	steps       map[string]model.AgentRunStep
	events      []model.AgentEventInput
	deltas      []string
	checkpoints []model.AgentRunCheckpoint
	before      func(model.AgentRunCheckpoint, *RunExecutionContext) error
}

func (r *processorTestRepo) ImagePriceCeiling(_ context.Context, multi bool) (int64, error) {
	if multi {
		return 11, nil
	}
	return 7, nil
}
func (r *processorTestRepo) ConfirmImages(context.Context, int64, string, model.AgentImageQuote) (*model.AgentRunRecord, error) {
	panic("unexpected confirmation")
}
func (r *processorTestRepo) ByIdempotency(context.Context, int64, string) (*model.AgentRunRecord, error) {
	return nil, model.ErrAgentRunNotFound
}
func (r *processorTestRepo) Find(context.Context, int64, string) (*model.AgentRunRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	copy := r.record
	return &copy, nil
}
func (r *processorTestRepo) Create(context.Context, model.AgentRunCreateSpec, func(model.AgentRunSeed) (string, error)) (*model.AgentRunRecord, error) {
	return nil, errors.New("fixture does not implement creation")
}
func (r *processorTestRepo) Cancel(context.Context, int64, string) (*model.AgentRunRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record.Run.CancelRequested = true
	r.record.Run.Status = model.AgentRunStatusCancelRequested
	copy := r.record
	return &copy, nil
}
func (r *processorTestRepo) Claim(context.Context, time.Duration) (*model.AgentRunClaim, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.leased || model.AgentRunTerminal(r.record.Run.Status) {
		return nil, nil
	}
	r.leased = true
	r.ownerCount++
	r.record.Run.LeaseOwner = fmt.Sprintf("owner_%d", r.ownerCount)
	r.record.Run.AttemptCount++
	return &model.AgentRunClaim{AgentRunRecord: r.record}, nil
}
func (r *processorTestRepo) Renew(ctx context.Context, id int64, owner string, _ time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.leased || r.record.Run.ID != id || r.record.Run.LeaseOwner != owner || model.AgentRunTerminal(r.record.Run.Status) {
		return false, model.ErrAgentRunLeaseLost
	}
	return r.record.Run.CancelRequested, nil
}
func (r *processorTestRepo) Checkpoint(ctx context.Context, id int64, owner string, cp model.AgentRunCheckpoint) (*model.AgentRunRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.leased || r.record.Run.ID != id || r.record.Run.LeaseOwner != owner || model.AgentRunTerminal(r.record.Run.Status) {
		return nil, model.ErrAgentRunLeaseLost
	}
	candidate := r.record
	if cp.ContextCiphertext != "" {
		candidate.Run.ContextCiphertext = cp.ContextCiphertext
	}
	if cp.Intent != nil {
		raw, err := json.Marshal(cp.Intent)
		if err != nil || model.ValidateAgentIntentRecord(*cp.Intent) != nil {
			return nil, model.ErrAgentRunInvalid
		}
		candidate.Run.DesignBriefJSON = string(raw)
	}
	state, _ := r.cipher.Open(candidate)
	if r.before != nil {
		if err := r.before(cp, state); err != nil {
			return nil, err
		}
	}
	if cp.VisibleText != nil && cp.MessageDelta != "" && *cp.VisibleText != r.text+cp.MessageDelta {
		return nil, model.ErrAgentRunInvalid
	}
	if cp.VisibleText != nil {
		r.text = *cp.VisibleText
	} else {
		r.text += cp.MessageDelta
	}
	if cp.Step != nil {
		old := r.steps[cp.Step.StepCode]
		if old.Status == "running" && cp.Step.Status == "pending" ||
			(old.Status == "completed" || old.Status == "skipped") && cp.Step.Status != old.Status {
			return nil, model.ErrAgentRunConflict
		}
		r.steps[cp.Step.StepCode] = *cp.Step
	}
	if cp.MessageDelta != "" {
		r.deltas = append(r.deltas, cp.MessageDelta)
	}
	r.events = append(r.events, cp.Events...)
	r.checkpoints = append(r.checkpoints, cp)
	candidate.Run.Status, candidate.Run.CurrentStage = cp.Status, cp.Stage
	candidate.Run.ErrorCode, candidate.Run.ErrorMessage = cp.ErrorCode, cp.ErrorMessage
	if candidate.Run.CancelRequested && !model.AgentRunTerminal(cp.Status) {
		candidate.Run.Status = model.AgentRunStatusCancelRequested
	}
	if cp.Release || model.AgentRunTerminal(cp.Status) {
		r.leased = false
		candidate.Run.LeaseOwner = ""
	}
	if model.AgentRunTerminal(cp.Status) {
		candidate.Run.ContextCiphertext = ""
	}
	r.record = candidate
	copy := r.record
	return &copy, nil
}
func (r *processorTestRepo) expire() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.leased, r.record.Run.LeaseOwner = false, ""
}
func (r *processorTestRepo) snapshot() (model.AgentRunRecord, string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.record, r.text, append([]string(nil), r.deltas...)
}

type processorTestUsage struct {
	mu       sync.Mutex
	calls    int
	failures int
	facts    map[uint32]model.AgentModelUsage
}

func (u *processorTestUsage) Record(_ context.Context, value *model.AgentModelUsage) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls++
	if u.failures > 0 {
		u.failures--
		return errors.New("fixture unavailable storage with private diagnostic")
	}
	if old, exists := u.facts[value.RequestSeq]; exists && !reflect.DeepEqual(old, *value) {
		return errors.New("immutable usage conflict")
	}
	u.facts[value.RequestSeq] = *value
	return nil
}
func (u *processorTestUsage) snapshot() (int, map[uint32]model.AgentModelUsage) {
	u.mu.Lock()
	defer u.mu.Unlock()
	facts := make(map[uint32]model.AgentModelUsage, len(u.facts))
	for seq, value := range u.facts {
		facts[seq] = value
	}
	return u.calls, facts
}

type processorTestCatalog struct{ selection ModelSelection }

func (c processorTestCatalog) Resolve(context.Context, string, []string) (ModelSelection, error) {
	return c.selection, nil
}
func (c processorTestCatalog) Connection(ctx context.Context, selection ModelSelection) (ResponsesConnection, error) {
	if ctx.Err() != nil || selection.Catalog.ModelID != c.selection.Catalog.ModelID {
		return ResponsesConnection{}, errors.New("fixture model unavailable")
	}
	return ResponsesConnection{BaseURL: "https://fixture.invalid/v1/", APIKey: "test-only-explicit-not-real"}, nil
}

type processorTestResponder struct {
	calls atomic.Int32
	fn    func(context.Context, ResponsesRequest, func(string) error, int) (*ResponsesResult, error)
}

func (r *processorTestResponder) Respond(ctx context.Context, req ResponsesRequest, delta func(string) error) (*ResponsesResult, error) {
	n := int(r.calls.Add(1))
	if r.fn != nil {
		return r.fn(ctx, req, delta, n)
	}
	return processorTestResult(n, "已整理设计建议"), nil
}

type processorTestTool struct {
	testToolSteps
	advance func(context.Context, ToolInvocation) (ToolOutcome, error)
}

func (r *processorTestTool) Definitions() []ToolDefinition {
	if r.defs != nil {
		return r.defs
	}
	return []ToolDefinition{responsesTestTool()}
}
func (r *processorTestTool) Advance(ctx context.Context, value ToolInvocation) (ToolOutcome, error) {
	return r.advance(ctx, value)
}

// testToolSteps lends the registry's matching and step naming to the
// single-tool stand-ins so they can be used as a ToolRuntime directly.
type testToolSteps struct{ defs []ToolDefinition }

func (s testToolSteps) toolDefs() []ToolDefinition {
	if len(s.defs) == 0 {
		return []ToolDefinition{responsesTestTool()}
	}
	return s.defs
}
func (s testToolSteps) Serves(frozen []RunToolDefinition) bool {
	return toolDefinitionsServed(s.toolDefs(), frozen)
}
func (testToolSteps) Timeout(string) time.Duration { return toolDefaultTimeout }
func (s testToolSteps) StepName(code string) string {
	name, _, ok := parseRunToolStep(code)
	if !ok {
		return ""
	}
	for _, def := range s.toolDefs() {
		if def.Name == name {
			return "生成效果图"
		}
	}
	return ""
}

type processorTestFiles func(context.Context, int64, string) (AttachmentInput, error)

func (f processorTestFiles) Read(ctx context.Context, userID int64, id string) (AttachmentInput, error) {
	return f(ctx, userID, id)
}

type processorTestFixture struct {
	p         *RunProcessor
	repo      *processorTestRepo
	usage     *processorTestUsage
	responder *processorTestResponder
	cipher    *RunContextCipher
}

func newProcessorTestFixture(t *testing.T, tools ToolRuntime) *processorTestFixture {
	t.Helper()
	cipher, record, state := runCipherFixture(t)
	record.Run.Status, record.Run.CurrentStage = model.AgentRunStatusQueued, "read_files"
	record.Request.AttachmentIDs, record.Request.SourceArtifactID = nil, ""
	state.Attachments, state.SourceArtifactID, state.History, state.Replay, state.Tools = nil, "", nil, nil, nil
	state.Phase = RunPhaseReady
	sealed, err := cipher.Seal(record, state)
	if err != nil {
		t.Fatal(err)
	}
	record.Run.ContextCiphertext = sealed
	repo := &processorTestRepo{cipher: cipher, record: record, steps: map[string]model.AgentRunStep{
		"read_files": *runStandardStep("read_files", "pending"), "understand_requirements": *runStandardStep("understand_requirements", "pending"), "finalize_result": *runStandardStep("finalize_result", "pending"),
	}}
	usage := &processorTestUsage{facts: make(map[uint32]model.AgentModelUsage)}
	responder := &processorTestResponder{}
	p := NewRunProcessor(repo, processorTestCatalog{selection: state.Selection}, nil, cipher, usage, tools)
	p.ResponderFactory = func(ResponsesConnection) (RunResponder, error) { return responder, nil }
	return &processorTestFixture{p: p, repo: repo, usage: usage, responder: responder, cipher: cipher}
}
func (f *processorTestFixture) run(t *testing.T) {
	t.Helper()
	if claimed, err := f.p.RunOnce(context.Background()); !claimed || err != nil {
		t.Fatalf("RunOnce claimed=%v err=%v", claimed, err)
	}
}
func (f *processorTestFixture) state(t *testing.T) *RunExecutionContext {
	t.Helper()
	r, _, _ := f.repo.snapshot()
	s, err := f.cipher.Open(r)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func (f *processorTestFixture) editState(t *testing.T, edit func(*model.AgentRunRecord, *RunExecutionContext)) {
	t.Helper()
	r, _, _ := f.repo.snapshot()
	s, err := f.cipher.Open(r)
	if err != nil {
		t.Fatal(err)
	}
	edit(&r, s)
	r.Run.ContextCiphertext, err = f.cipher.Seal(r, s)
	if err != nil {
		t.Fatal(err)
	}
	f.repo.mu.Lock()
	f.repo.record = r
	f.repo.mu.Unlock()
}

// lastSealedState reopens the last encrypted checkpoint, for runs whose final
// checkpoint no longer carries a context.
func (f *processorTestFixture) lastSealedState(t *testing.T) *RunExecutionContext {
	t.Helper()
	record, _, _ := f.repo.snapshot()
	for i := len(f.repo.checkpoints) - 1; i >= 0; i-- {
		if sealed := f.repo.checkpoints[i].ContextCiphertext; sealed != "" {
			record.Run.ContextCiphertext = sealed
			state, err := f.cipher.Open(record)
			if err != nil {
				t.Fatal(err)
			}
			return state
		}
	}
	t.Fatal("no sealed checkpoint")
	return nil
}
func processorTestResult(n int, text string) *ResponsesResult {
	output, _ := json.Marshal(map[string]any{"type": "message", "id": fmt.Sprintf("msg_%d", n), "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}})
	return &ResponsesResult{ResponseID: fmt.Sprintf("resp_%d", n), Text: text, OutputItems: []json.RawMessage{output}, Status: "completed",
		Usage: ResponsesUsage{State: "valid", InputTokens: 100, CachedInputTokens: 5, OutputTokens: 20, TotalTokens: 120}}
}
func processorTestToolResult(n int) *ResponsesResult {
	return processorTestCallResult(n, "generate_image", `{"prompt":"现代中式别墅"}`)
}
func processorTestCallResult(n int, name, args string) *ResponsesResult {
	result := processorTestResult(n, "")
	callID, itemID := fmt.Sprintf("call_%d", n), fmt.Sprintf("fc_%d", n)
	raw, _ := json.Marshal(map[string]any{"type": "function_call", "id": itemID, "call_id": callID, "name": name, "arguments": args, "status": "completed"})
	result.OutputItems = []json.RawMessage{json.RawMessage(fmt.Sprintf(`{"type":"reasoning","id":"rs_%d","encrypted_content":"opaque_reasoning_for_replay","summary":[]}`, n)), raw}
	result.ToolCalls = []ToolCall{{CallID: callID, OutputItemID: itemID, Name: name, Arguments: json.RawMessage(args)}}
	return result
}

func TestAgentRunProcessorCrashJournalBoundaries(t *testing.T) {
	for _, stage := range []string{"before_paid_marker", "after_provider_before_checkpoint", "after_checkpoint_before_usage", "after_usage_before_advance"} {
		t.Run(stage, func(t *testing.T) {
			f := newProcessorTestFixture(t, nil)
			injected := false
			if stage == "after_checkpoint_before_usage" {
				f.usage.failures = 1
			} else {
				f.repo.before = func(cp model.AgentRunCheckpoint, state *RunExecutionContext) error {
					if injected || state == nil || cp.ContextCiphertext == "" {
						return nil
					}
					match := stage == "before_paid_marker" && state.Phase == RunPhaseModelInflight ||
						stage == "after_provider_before_checkpoint" && state.Phase == RunPhaseUsagePending ||
						stage == "after_usage_before_advance" && state.Phase == RunPhaseFinalizing
					if match {
						injected = true
						return errors.New("simulated process crash at durable boundary")
					}
					return nil
				}
			}
			claimed, err := f.p.RunOnce(context.Background())
			if !claimed || stage != "after_checkpoint_before_usage" && err == nil || stage == "after_checkpoint_before_usage" && err != nil {
				t.Fatalf("fault not reached: claimed=%v err=%v", claimed, err)
			}
			before := f.state(t)
			expected := map[string]string{"before_paid_marker": RunPhaseModelReady, "after_provider_before_checkpoint": RunPhaseModelInflight, "after_checkpoint_before_usage": RunPhaseUsagePending, "after_usage_before_advance": RunPhaseUsagePending}[stage]
			if before.Phase != expected {
				t.Fatalf("durable phase=%s, want %s", before.Phase, expected)
			}
			f.repo.expire()
			f.run(t)
			r, _, _ := f.repo.snapshot()
			_, facts := f.usage.snapshot()
			if f.responder.calls.Load() != 1 || len(facts) != 1 {
				t.Fatalf("request or cost repeated: model=%d facts=%+v", f.responder.calls.Load(), facts)
			}
			if stage == "after_provider_before_checkpoint" {
				if r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != "provider_outcome_unknown" || facts[1].RequestStatus != "usage_unknown" {
					t.Fatalf("uncertain request falsely recovered: %+v %+v", r.Run, facts)
				}
			} else if r.Run.Status != model.AgentRunStatusCompleted || facts[1].RequestStatus != "success" {
				t.Fatalf("safe recovery failed: %+v %+v", r.Run, facts)
			}
		})
	}
}

func TestAgentRunProcessorLeaseLossDropsLateResponse(t *testing.T) {
	f := newProcessorTestFixture(t, nil)
	f.p.LeaseDuration, f.p.RenewInterval = time.Second, 5*time.Millisecond
	started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	f.responder.fn = func(ctx context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-release // A provider can still finish after the local request was cancelled.
		return processorTestToolResult(n), nil
	}
	finished := make(chan error, 1)
	go func() { _, err := f.p.RunOnce(context.Background()); finished <- err }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("model did not start")
	}
	f.repo.expire()
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("lost lease did not cancel provider context")
	}
	close(release)
	if err := <-finished; !errors.Is(err, model.ErrAgentRunLeaseLost) {
		t.Fatal("late owner retained authority", err)
	}
	_, facts := f.usage.snapshot()
	if len(facts) != 0 || f.state(t).Phase != RunPhaseModelInflight {
		t.Fatal("late result advanced state or unjournaled usage")
	}
	f.run(t)
	r, _, _ := f.repo.snapshot()
	if r.Run.ErrorCode != "provider_outcome_unknown" || f.responder.calls.Load() != 1 {
		t.Fatal("successor resent lost request")
	}
}

func TestAgentRunProcessorCancellationStopsModelAndPreservesUnknownUsage(t *testing.T) {
	for _, duringModel := range []bool{false, true} {
		t.Run(fmt.Sprintf("inflight_%v", duringModel), func(t *testing.T) {
			f := newProcessorTestFixture(t, nil)
			if !duringModel {
				_, _ = f.repo.Cancel(context.Background(), 42, "")
				f.run(t)
			} else {
				f.p.LeaseDuration, f.p.RenewInterval = time.Second, 5*time.Millisecond
				started := make(chan struct{})
				f.responder.fn = func(ctx context.Context, _ ResponsesRequest, delta func(string) error, _ int) (*ResponsesResult, error) {
					if err := delta("已读取资料"); err != nil {
						return nil, err
					}
					close(started)
					<-ctx.Done()
					return nil, &ResponsesError{Code: "cancelled", RequestStarted: true, OutcomeUnknown: true}
				}
				finished := make(chan error, 1)
				go func() { _, err := f.p.RunOnce(context.Background()); finished <- err }()
				select {
				case <-started:
				case <-time.After(2 * time.Second):
					t.Fatal("model did not start")
				}
				_, _ = f.repo.Cancel(context.Background(), 42, "")
				select {
				case err := <-finished:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("cancel was not observed")
				}
			}
			r, text, deltas := f.repo.snapshot()
			_, facts := f.usage.snapshot()
			if r.Run.Status != model.AgentRunStatusCancelled || r.Run.ContextCiphertext != "" {
				t.Fatal("cancel did not reach terminal", r.Run.Status)
			}
			if duringModel {
				if f.responder.calls.Load() != 1 || len(facts) != 1 || facts[1].RequestStatus != "usage_unknown" || text != strings.Join(deltas, "") {
					t.Fatal("cancel lost billing uncertainty or visible text", facts, text, deltas)
				}
			} else if f.responder.calls.Load() != 0 || len(facts) != 0 {
				t.Fatal("queued cancellation called the provider")
			}
		})
	}
}

func TestAgentRunProcessorToolsRecoverAcceptedStartAndCancelActualChild(t *testing.T) {
	var invocations []ToolInvocation
	runtime := &processorTestTool{advance: func(_ context.Context, call ToolInvocation) (ToolOutcome, error) {
		invocations = append(invocations, call)
		switch len(invocations) {
		case 1:
			return ToolOutcome{}, errors.New("start accepted; connection lost before task number")
		case 2:
			return ToolOutcome{Status: "pending", ChildTaskNo: "child_fixture"}, nil
		default:
			return ToolOutcome{Status: "completed", ChildTaskNo: "child_fixture", Output: json.RawMessage(`{"artifact_id":"art_fixture"}`)}, nil
		}
	}}
	f := newProcessorTestFixture(t, runtime)
	f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		return processorTestToolResult(n), nil
	}
	f.run(t)
	s := f.state(t)
	if s.Phase != RunPhaseToolPending || !s.Pending.ToolCalls[0].Started || s.Pending.ToolCalls[0].ChildTaskNo != "" {
		t.Fatal("unknown accepted start lost its durable reconciliation identity")
	}
	_, _ = f.repo.Cancel(context.Background(), 42, "")
	f.run(t)
	r, _, _ := f.repo.snapshot()
	if model.AgentRunTerminal(r.Run.Status) || f.state(t).Pending.ToolCalls[0].ChildTaskNo != "child_fixture" {
		t.Fatal("pending child was falsely cancelled")
	}
	f.run(t)
	r, _, _ = f.repo.snapshot()
	if r.Run.Status != model.AgentRunStatusCancelled || len(invocations) != 3 || f.responder.calls.Load() != 1 {
		t.Fatal("cancel reconciliation did not finish", r.Run.Status, len(invocations))
	}
	for i, call := range invocations {
		if call.ExecutionID != invocations[0].ExecutionID || call.ExecutionID == call.Call.CallID || len(call.ExecutionID) > 128 || (i > 0 && !call.CancelRequested) {
			t.Fatal("unstable identity or lost cancel flag", call)
		}
	}
	started, completed := 0, 0
	for _, event := range f.repo.events {
		if event.Type == "tool.started" {
			started++
		}
		if event.Type == "tool.completed" {
			completed++
		}
		if bytes.Contains(event.Payload, []byte(`call_1`)) || bytes.Contains(event.Payload, []byte("现代中式别墅")) {
			t.Fatal("provider arguments escaped to public tool events")
		}
	}
	if started != 1 || completed != 1 || f.repo.steps["generate_image_1"].Status != "completed" {
		t.Fatalf("actual child outcome not journaled once: started=%d completed=%d", started, completed)
	}
}

func TestAgentRunProcessorToolPollingReplaysEncryptedOutputWithoutNewRequests(t *testing.T) {
	var calls []ToolInvocation
	runtime := &processorTestTool{advance: func(_ context.Context, call ToolInvocation) (ToolOutcome, error) {
		calls = append(calls, call)
		if len(calls) < 3 {
			return ToolOutcome{Status: "pending", ChildTaskNo: "child_fixture"}, nil
		}
		return ToolOutcome{Status: "completed", ChildTaskNo: "child_fixture", Output: json.RawMessage(`{"artifact_id":"art_fixture"}`)}, nil
	}}
	f := newProcessorTestFixture(t, runtime)
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if n == 1 {
			return processorTestToolResult(n), nil
		}
		if len(req.Tools) != 1 {
			t.Error("schema lost from function-call replay")
		}
		rawInput, _ := json.Marshal(req.InputItems)
		joined := string(rawInput)
		for _, want := range []string{"opaque_reasoning_for_replay", `"call_id":"call_1"`, `"type":"function_call_output"`, "art_fixture"} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing replay fact %s", want)
			}
		}
		return processorTestResult(n, "效果图已生成"), nil
	}
	for i := 0; i < 2; i++ {
		f.run(t)
		if f.responder.calls.Load() != 1 || f.state(t).RequestSeq != 1 {
			t.Fatal("poll consumed another model request")
		}
	}
	f.run(t)
	r, _, _ := f.repo.snapshot()
	_, facts := f.usage.snapshot()
	if r.Run.Status != model.AgentRunStatusCompleted || f.responder.calls.Load() != 2 || len(facts) != 2 {
		t.Fatal("tool handoff did not resume model once", r.Run.Status, facts)
	}
	for _, call := range calls {
		if call.ExecutionID != calls[0].ExecutionID {
			t.Fatal("poll changed execution key")
		}
	}
}

func TestAgentRunProcessorToolRecoveryBacksOffAndResets(t *testing.T) {
	var calls []ToolInvocation
	runtime := &processorTestTool{advance: func(_ context.Context, call ToolInvocation) (ToolOutcome, error) {
		calls = append(calls, call)
		switch {
		case len(calls) <= 8:
			return ToolOutcome{}, errors.New("fixture runtime temporarily unavailable")
		case len(calls) == 9:
			return ToolOutcome{Status: "pending", ChildTaskNo: "child_fixture"}, nil
		default:
			return ToolOutcome{Status: "completed", ChildTaskNo: "child_fixture", Output: json.RawMessage(`{"artifact_id":"art_fixture"}`)}, nil
		}
	}}
	f := newProcessorTestFixture(t, runtime)
	f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if n == 1 {
			return processorTestToolResult(n), nil
		}
		return processorTestResult(n, "效果图已生成"), nil
	}
	for attempt, wantDelay := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute, time.Minute} {
		f.run(t)
		state := f.state(t)
		last := f.repo.checkpoints[len(f.repo.checkpoints)-1]
		wantCount := uint32(attempt + 1)
		if wantCount > runMaxToolRetryBackoff {
			wantCount = runMaxToolRetryBackoff
		}
		if state.ToolRetryCount != wantCount || last.RetryAfter != wantDelay {
			t.Fatalf("tool recovery attempt %d: retries=%d delay=%s", attempt+1, state.ToolRetryCount, last.RetryAfter)
		}
	}
	f.run(t)
	if state := f.state(t); state.ToolRetryCount != 0 {
		t.Fatalf("successful child reconciliation did not reset retry state: %d", state.ToolRetryCount)
	}
	if last := f.repo.checkpoints[len(f.repo.checkpoints)-1]; last.RetryAfter != 2*time.Second {
		t.Fatalf("normal child polling changed: %s", last.RetryAfter)
	}
	f.run(t)
	record, _, _ := f.repo.snapshot()
	if record.Run.Status != model.AgentRunStatusCompleted || f.responder.calls.Load() != 2 {
		t.Fatalf("recovered task did not complete once: status=%s model_calls=%d", record.Run.Status, f.responder.calls.Load())
	}
	for _, call := range calls {
		if call.ExecutionID != calls[0].ExecutionID {
			t.Fatal("tool recovery changed the idempotent execution identity")
		}
	}
}

func TestAgentRunProcessorDoesNotRetryPermanentToolConflicts(t *testing.T) {
	for _, failure := range []error{model.ErrAIDrawConflict, model.ErrAgentIntentInvalid, ErrImageToolInvalid} {
		runtime := &processorTestTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
			return ToolOutcome{}, failure
		}}
		f := newProcessorTestFixture(t, runtime)
		f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			return processorTestToolResult(n), nil
		}
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != model.AgentRunStatusFailed || record.Run.ErrorCode != "tool_result_invalid" || f.responder.calls.Load() != 1 {
			t.Fatalf("permanent conflict was retried: err=%v status=%s code=%s model=%d", failure, record.Run.Status, record.Run.ErrorCode, f.responder.calls.Load())
		}
	}
}

func TestAgentRunProcessorRetryOnlyKnownRateLimitAndBoundAttempts(t *testing.T) {
	for _, name := range []string{"known_429", "unknown_429", "server_500", "network_timeout"} {
		t.Run(name, func(t *testing.T) {
			f := newProcessorTestFixture(t, nil)
			f.responder.fn = func(context.Context, ResponsesRequest, func(string) error, int) (*ResponsesResult, error) {
				err := &ResponsesError{Code: "rate_limited", HTTPStatus: 429, RequestStarted: true, Retryable: true}
				switch name {
				case "unknown_429":
					err.OutcomeUnknown = true
				case "server_500":
					err.HTTPStatus, err.Code = 500, "provider_error"
				case "network_timeout":
					err.Code, err.HTTPStatus, err.OutcomeUnknown = "timeout", 0, true
				}
				return nil, err
			}
			attempts := 1
			if name == "known_429" {
				attempts = 3
			}
			for i := 0; i < attempts; i++ {
				f.run(t)
				r, _, _ := f.repo.snapshot()
				if i < attempts-1 {
					state := f.state(t)
					last := f.repo.checkpoints[len(f.repo.checkpoints)-1]
					if r.Run.Status != model.AgentRunStatusRetryWaiting || state.RequestSeq != uint32(i+1) || state.SafeRetryCount != uint32(i+1) || last.RetryAfter != time.Second<<uint(i+1) {
						t.Fatal("known rejection did not preserve bounded retry budget", state, last.RetryAfter)
					}
				} else if r.Run.Status != model.AgentRunStatusFailed {
					t.Fatal("retry was not bounded", r.Run.Status)
				}
			}
			_, facts := f.usage.snapshot()
			if f.responder.calls.Load() != int32(attempts) || len(facts) != attempts {
				t.Fatal("model attempts not independently journaled", facts)
			}
			for _, fact := range facts {
				if fact.RequestStatus != "usage_unknown" || fact.EstimatedCostMicroUSD != 0 {
					t.Fatal("missing usage invented a charge", fact)
				}
			}
		})
	}
}

func TestAgentRunProcessorGlobalToolAndModelBudgets(t *testing.T) {
	t.Run("at_most_three_children", func(t *testing.T) {
		var started []string
		runtime := &processorTestTool{advance: func(_ context.Context, call ToolInvocation) (ToolOutcome, error) {
			started = append(started, call.ExecutionID)
			return ToolOutcome{Status: "completed", ChildTaskNo: fmt.Sprintf("child_%d", len(started)), Output: json.RawMessage(`{"artifact_id":"art_fixture"}`)}, nil
		}}
		f := newProcessorTestFixture(t, runtime)
		f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			return processorTestToolResult(n), nil
		}
		f.run(t)
		r, _, _ := f.repo.snapshot()
		if r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != "tool_limit" || len(started) != 3 || f.responder.calls.Load() != 4 {
			t.Fatalf("global tool cap violated: status=%s code=%s child=%d model=%d", r.Run.Status, r.Run.ErrorCode, len(started), f.responder.calls.Load())
		}
		for i, id := range started {
			step := f.repo.steps[fmt.Sprintf("generate_image_%d", i+1)]
			if step.ToolCallID == nil || *step.ToolCallID != id || step.StepOrder != uint32(100+i) || step.Status != "completed" {
				t.Fatal("real child not represented by its own business step", step)
			}
		}
	})
	t.Run("at_most_six_model_requests", func(t *testing.T) {
		f := newProcessorTestFixture(t, nil)
		f.editState(t, func(record *model.AgentRunRecord, state *RunExecutionContext) {
			record.Run.Status = model.AgentRunStatusUnderstanding
			state.Phase, state.RequestSeq = RunPhaseModelReady, 6
		})
		f.run(t)
		r, _, _ := f.repo.snapshot()
		if r.Run.ErrorCode != "model_call_limit" || f.responder.calls.Load() != 0 {
			t.Fatal("exhausted model budget allowed a paid request")
		}
	})
	t.Run("repeated_provider_call_id_never_restarts_child", func(t *testing.T) {
		started := 0
		runtime := &processorTestTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
			started++
			return ToolOutcome{Status: "completed", ChildTaskNo: "child_fixture", Output: json.RawMessage(`{}`)}, nil
		}}
		f := newProcessorTestFixture(t, runtime)
		f.responder.fn = func(context.Context, ResponsesRequest, func(string) error, int) (*ResponsesResult, error) {
			return processorTestToolResult(1), nil
		}
		f.run(t)
		r, _, _ := f.repo.snapshot()
		if r.Run.ErrorCode != "protocol_error" || started != 1 || f.responder.calls.Load() != 2 {
			t.Fatal("reused provider call ID executed again")
		}
	})
}

func TestAgentRunProcessorUnreadableContextPreservesUnknownChild(t *testing.T) {
	for _, kind := range []string{"missing_key", "tampered_cipher", "missing_runtime"} {
		t.Run(kind, func(t *testing.T) {
			started := 0
			runtime := &processorTestTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
				started++
				return ToolOutcome{Status: "pending", ChildTaskNo: "child_fixture"}, nil
			}}
			f := newProcessorTestFixture(t, runtime)
			f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
				return processorTestToolResult(n), nil
			}
			f.run(t)
			if kind == "missing_runtime" {
				f.p.tools = nil
			} else if kind == "missing_key" {
				key, err := NewRunContextCipher("new_key", map[string][]byte{"new_key": bytes.Repeat([]byte{7}, 32)})
				if err != nil {
					t.Fatal(err)
				}
				f.p.cipher = key
			} else {
				f.repo.mu.Lock()
				f.repo.record.Run.ContextCiphertext = `{"version":1,"key_id":"key_1","data":"AAAA"}`
				f.repo.mu.Unlock()
			}
			_, _ = f.repo.Cancel(context.Background(), 42, "")
			before, _, _ := f.repo.snapshot()
			f.run(t)
			after, _, _ := f.repo.snapshot()
			last := f.repo.checkpoints[len(f.repo.checkpoints)-1]
			if model.AgentRunTerminal(after.Run.Status) || before.Run.ContextCiphertext != after.Run.ContextCiphertext || last.RetryAfter < time.Minute || !last.Release || started != 1 || f.responder.calls.Load() != 1 {
				t.Fatal("unrecoverable child context was lost or falsely cancelled")
			}
		})
	}
}

func TestAgentRunProcessorVisibleTextBatchesAndTerminalAuthority(t *testing.T) {
	for _, mode := range []string{"batched", "terminal_only", "refusal", "rewritten_prefix", "empty_terminal_after_delta"} {
		t.Run(mode, func(t *testing.T) {
			f := newProcessorTestFixture(t, nil)
			f.responder.fn = func(_ context.Context, _ ResponsesRequest, delta func(string) error, n int) (*ResponsesResult, error) {
				switch mode {
				case "batched":
					for i := 0; i < 100; i++ {
						if err := delta("字"); err != nil {
							return nil, err
						}
					}
					return processorTestResult(n, strings.Repeat("字", 100)), nil
				case "terminal_only":
					return processorTestResult(n, "只在完成事件中返回的完整正文"), nil
				case "refusal":
					result := processorTestResult(n, "无法根据这些资料完成该请求")
					result.Refused = true
					return result, nil
				case "rewritten_prefix":
					if err := delta(strings.Repeat("a", 600)); err != nil {
						return nil, err
					}
					return processorTestResult(n, "a different completed text"), nil
				default:
					if err := delta("短文本"); err != nil {
						return nil, err
					}
					return processorTestResult(n, ""), nil
				}
			}
			f.run(t)
			r, text, deltas := f.repo.snapshot()
			if text != strings.Join(deltas, "") {
				t.Fatal("event replay diverged from message snapshot", text, deltas)
			}
			if mode == "rewritten_prefix" || mode == "empty_terminal_after_delta" {
				if r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != "protocol_error" {
					t.Fatal("inconsistent terminal text was silently accepted", r.Run.Status, r.Run.ErrorCode)
				}
			} else if r.Run.Status != model.AgentRunStatusCompleted || len(deltas) != 1 || text == "" {
				t.Fatal("visible result missing or token-by-token writes", r.Run.Status, len(deltas))
			}
		})
	}
}

func TestAgentRunProcessorInputIntegrityAndNoBinaryInRecovery(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("changed_%v", changed), func(t *testing.T) {
			runtime := &processorTestTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
				return ToolOutcome{Status: "pending", ChildTaskNo: "child_fixture"}, nil
			}}
			f := newProcessorTestFixture(t, runtime)
			data := []byte("test_image_payload_only_in_provider_input")
			digest := sha256.Sum256(data)
			id := "att_fixture"
			f.editState(t, func(record *model.AgentRunRecord, state *RunExecutionContext) {
				record.Request.AttachmentIDs = []string{id}
				state.Attachments = []RunAttachmentRef{{ID: id, Name: "reference.png", MIMEType: "image/png", Kind: "image", Size: uint64(len(data)), SHA256: hex.EncodeToString(digest[:])}}
			})
			f.p.files = processorTestFiles(func(_ context.Context, userID int64, requestID string) (AttachmentInput, error) {
				if userID != 42 || requestID != id {
					t.Fatal("wrong attachment ownership")
				}
				payload := append([]byte(nil), data...)
				if changed {
					payload[0] = 'X'
				}
				return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: id, FileName: "reference.png", MIMEType: "image/png", FileKind: "image", FileSize: int64(len(payload)), Status: "ready"}, Data: payload}, nil
			})
			f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
				raw, _ := json.Marshal(req.InputItems)
				if !bytes.Contains(raw, []byte("data:image/png;base64,")) {
					t.Error("owned image was not sent as input")
				}
				return processorTestToolResult(n), nil
			}
			f.run(t)
			r, _, _ := f.repo.snapshot()
			if changed {
				if r.Run.ErrorCode != "attachment_changed" || f.responder.calls.Load() != 0 {
					t.Fatal("changed file was used by model")
				}
			} else {
				state := f.state(t)
				raw, _ := json.Marshal(state)
				if bytes.Contains(raw, []byte("data:image")) || bytes.Contains(raw, data) {
					t.Fatal("binary attachment copied into recovery state")
				}
			}
		})
	}
}

func TestAgentRunProcessorContextAndUsageOverflowFailWithoutNewChild(t *testing.T) {
	for _, kind := range []string{"context", "usage_overflow"} {
		t.Run(kind, func(t *testing.T) {
			started := 0
			runtime := &processorTestTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
				started++
				return ToolOutcome{Status: "pending", ChildTaskNo: "child_fixture"}, nil
			}}
			f := newProcessorTestFixture(t, runtime)
			if kind == "context" {
				f.editState(t, func(_ *model.AgentRunRecord, state *RunExecutionContext) {
					state.Replay = []json.RawMessage{json.RawMessage(`{"type":"reasoning","id":"rs_old","encrypted_content":"` + strings.Repeat("x", (4<<20)-128) + `"}`)}
				})
			}
			f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
				result := processorTestToolResult(n)
				if kind == "context" {
					result.OutputItems[0] = json.RawMessage(`{"type":"reasoning","id":"rs_new","encrypted_content":"` + strings.Repeat("y", (4<<20)-256) + `"}`)
				} else {
					result.Usage = ResponsesUsage{State: "valid", InputTokens: math.MaxUint64 - 100, OutputTokens: 100, TotalTokens: math.MaxUint64}
				}
				return result, nil
			}
			f.run(t)
			r, _, _ := f.repo.snapshot()
			_, facts := f.usage.snapshot()
			want := "context_limit"
			if kind == "usage_overflow" {
				want = "usage_invalid"
			}
			if r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != want || started != 0 || f.responder.calls.Load() != 1 || len(facts) != 1 {
				t.Fatal("overflow lost known usage or began child", r.Run.Status, r.Run.ErrorCode, started, facts)
			}
			if kind == "context" && facts[1].InputTokens != 100 {
				t.Fatal("known completed usage discarded on context overflow")
			}
			if kind == "usage_overflow" && (facts[1].RequestStatus != "usage_unknown" || facts[1].EstimatedCostMicroUSD != 0) {
				t.Fatal("overflow fabricated a charge")
			}
		})
	}
}

func TestAgentRunProcessorWorkerShutdownCancelsBlockingRequest(t *testing.T) {
	f := newProcessorTestFixture(t, nil)
	started := make(chan struct{})
	f.responder.fn = func(ctx context.Context, _ ResponsesRequest, _ func(string) error, _ int) (*ResponsesResult, error) {
		close(started)
		<-ctx.Done()
		return nil, &ResponsesError{Code: "cancelled", RequestStarted: true, OutcomeUnknown: true}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	go func() { f.p.Run(ctx); close(finished) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("worker shutdown did not interrupt provider request")
	}
	if f.responder.calls.Load() != 1 {
		t.Fatal("second worker duplicated active call")
	}
	r, _, _ := f.repo.snapshot()
	if r.Run.ContextCiphertext == "" {
		t.Fatal("shutdown discarded uncertain request")
	}
	f.repo.expire()
	f.run(t)
	r, _, _ = f.repo.snapshot()
	if r.Run.ErrorCode != "provider_outcome_unknown" || f.responder.calls.Load() != 1 {
		t.Fatal("restart resent shutdown request")
	}
}

type unavailableTestCatalog struct {
	RunModelCatalog
	err error
}

func (c unavailableTestCatalog) Connection(context.Context, ModelSelection) (ResponsesConnection, error) {
	return ResponsesConnection{}, c.err
}

func TestAgentRunProcessorPermanentAndTransientPreflight(t *testing.T) {
	for _, tc := range []struct {
		cause    error
		attempts int
	}{{ErrModelInvalid, 1}, {ErrModelUnavailable, 3}} {
		f := newProcessorTestFixture(t, nil)
		f.p.catalog = unavailableTestCatalog{f.p.catalog, tc.cause}
		for i := 1; i <= tc.attempts; i++ {
			f.run(t)
			row, _, _ := f.repo.snapshot()
			want := model.AgentRunStatusRetryWaiting
			if i == tc.attempts {
				want = model.AgentRunStatusFailed
			}
			if row.Run.Status != want || f.responder.calls.Load() != 0 {
				t.Fatalf("preflight %v attempt %d: status=%s", tc.cause, i, row.Run.Status)
			}
		}
		if claimed, err := f.p.RunOnce(context.Background()); claimed || err != nil {
			t.Fatal("terminal run restarted", err)
		}
	}
}
