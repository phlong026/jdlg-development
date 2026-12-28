package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"service/model"
)

// Model administration must not weaken the newly merged room-quality workflow.
type homePolicyBatchRepo struct {
	*runServiceRepositoryFixture
	goal []byte
}

func (f *homePolicyBatchRepo) Create(ctx context.Context, spec model.AgentRunCreateSpec, seal func(model.AgentRunSeed) (string, error)) (*model.AgentRunRecord, error) {
	return f.runServiceRepositoryFixture.Create(ctx, spec, func(seed model.AgentRunSeed) (string, error) {
		if spec.PrepareDesignBatch == nil {
			return "", errors.New("batch did not reach transactional preparation")
		}
		if _, _, err := spec.PrepareDesignBatch(71, seed.Record.Run.ID, f.goal); err != nil {
			return "", err
		}
		return seal(seed)
	})
}

func homePolicyDesignDefinitions() []ToolDefinition {
	var defs []ToolDefinition
	for _, name := range []string{"read_document", "analyze_plan", "generate_image", "build_document", "save_section", "create_style", "review_space"} {
		defs = append(defs, registryTestDefinition(name, registryTestPlanSchema))
	}
	return defs
}

func TestAgentHomePolicyRoomBatchRetainsRequiredVision(t *testing.T) {
	_, _, goal, _ := designQueryFixture(t)
	goal.RoomChecks = true
	goal.Items[2].ExecutionID = ""
	goal.refreshQuote(8, "style", 71)
	raw, err := json.Marshal(goal)
	if err != nil || goal.batchToken() == "" {
		t.Fatal("invalid batch fixture", err)
	}
	for _, supportsVision := range []bool{false, true} {
		s, repo, _, data, cipher := newRunServiceFixture(t)
		if !supportsVision {
			data.entries[0].CapabilityJSON = `["text","function_call"]`
		}
		s.tools = &processorTestTool{testToolSteps: testToolSteps{defs: homePolicyDesignDefinitions()}}
		s.repo = &homePolicyBatchRepo{repo, raw}
		in := runServiceInputFixture()
		in.ConversationID = "conv_" + strings.Repeat("1", 32)
		in.Prompt = mobileBatchPrefix + goal.batchToken() + " D1P1R2"
		receipt, err := s.Create(context.Background(), 41, in)
		if !supportsVision {
			if !errors.Is(err, ErrModelCapability) || repo.record != nil || receipt.TaskNo != "" {
				t.Fatalf("incompatible administrator model accepted a room-quality batch: %+v %v", receipt, err)
			}
			continue
		}
		if err != nil || repo.record == nil {
			t.Fatal("compatible default did not admit the confirmed batch", err)
		}
		state, err := cipher.Open(*repo.record)
		if err != nil || !state.RoomChecks || state.Selection.Catalog.ModelID != "actual-model-id" {
			t.Fatalf("compatible batch lost room checks or frozen model: %+v %v", receipt, err)
		}
	}
}

func TestAgentHomePolicyRoomResumeIncompatibleModelStops(t *testing.T) {
	_, _, goal, _ := designQueryFixture(t)
	goal.RoomChecks = true
	raw, _ := json.Marshal(goal)
	f := newProcessorTestFixture(t, nil)
	f.editState(t, func(record *model.AgentRunRecord, state *RunExecutionContext) {
		record.Run.ID, record.Run.UserPrompt = 72, "继续建筑出图"
		state.Prompt = record.Run.UserPrompt
		state.Version, state.DesignPolicy, state.DesignVersion, state.RequestPurpose = 2, true, goal.Version, runPurposePlanning
		state.Selection.Catalog.CapabilityJSON = `["text","function_call"]`
		state.Selection.Capabilities = []string{"text", "function_call"}
		state.Tools = freezeToolDefinitions(homePolicyDesignDefinitions())
	})
	tasks := &taskStateFake{state: &model.AgentTaskState{Goal: raw}}
	f.p.Tasks = tasks
	claim, err := f.repo.Claim(context.Background(), 0)
	if err != nil || claim == nil {
		t.Fatal("claim fixture", err)
	}
	lease := newRunProcessorLease(context.Background(), f.p, *claim)
	defer lease.close()
	x := &runProcessorExecution{p: f.p, lease: lease, state: f.state(t)}
	if done, err := x.acceptResolvedIntent(goal.Intent); !done || err != nil {
		t.Fatalf("room resume should stop, not accept or park: done=%v err=%v", done, err)
	}
	record, _, _ := f.repo.snapshot()
	if record.Run.Status != model.AgentRunStatusFailed || record.Run.ErrorCode != "model_capability" ||
		f.responder.calls.Load() != 0 || string(tasks.state.Goal) != string(raw) {
		t.Fatal("resume silently weakened quality or changed historical goal", record.Run.Status, record.Run.ErrorCode)
	}
}

func TestAgentHomePolicyRoomJSONUsesFrozenEffortAndReusesAnswer(t *testing.T) {
	f := newProcessorTestFixture(t, nil)
	f.editState(t, func(record *model.AgentRunRecord, state *RunExecutionContext) {
		record.Run.Status, record.Run.CurrentStage = model.AgentRunStatusExecutingTool, "generate_image"
		state.Tools, state.Phase, state.RoomChecks = extendedFrozenTools(), RunPhaseToolPending, true
		state.ToolCount, state.RequestSeq, state.Selection.ReasoningEffort = 1, 1, "high"
		x := &runProcessorExecution{state: state, lease: &runProcessorLease{claim: model.AgentRunClaim{AgentRunRecord: *record}}}
		fact := x.usageRecordFor(&RunResponseCheckpoint{Status: "completed", Usage: ResponsesUsage{State: "valid", InputTokens: 4, OutputTokens: 2}})
		state.Pending = &RunResponseCheckpoint{Status: "completed", ToolCalls: []RunToolCall{{CallID: "call_1", Name: "generate_image", RoomPhase: "planned", Started: true}}, UsageRecord: fact}
	})
	httpCalls := 0
	f.p.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return responsesTestAdapter(t, responsesTestTransport(func(r *http.Request) (*http.Response, error) {
			var body struct {
				Model     string `json:"model"`
				Reasoning struct {
					Effort string `json:"effort"`
				} `json:"reasoning"`
				Text struct {
					Format struct {
						Name string `json:"name"`
					} `json:"format"`
				} `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			want := []string{"room_brief", "spatial_check"}
			if httpCalls >= len(want) || body.Text.Format.Name != want[httpCalls] || body.Model != "fixture-model" || body.Reasoning.Effort != "high" {
				t.Fatalf("frozen room model policy lost: %+v call=%d", body, httpCalls)
			}
			answer := []string{roomBriefAnswer, spatialTestAnswer}[httpCalls]
			httpCalls++
			quoted, _ := json.Marshal(answer)
			message := strings.Replace(responsesTestMessage, `"完整答复"`, string(quoted), 1)
			return responsesTestReply(io.NopCloser(strings.NewReader(responsesTestTerminal("completed", message, responsesTestUsage))), 200), nil
		})), nil
	}
	claim, err := f.repo.Claim(context.Background(), 0)
	if err != nil || claim == nil {
		t.Fatal("claim fixture", err)
	}
	lease := newRunProcessorLease(context.Background(), f.p, *claim)
	defer lease.close()
	x := &runProcessorExecution{p: f.p, lease: lease, state: f.state(t), budget: runBudgetFor(extendedFrozenTools())}
	for _, entry := range []struct{ purpose, schemaName, schema, answer string }{
		{"analyze_plan", "room_brief", roomBriefSchema, roomBriefAnswer},
		{"review_spatial", "spatial_check", spatialVisionSchema, spatialTestAnswer},
	} {
		call := ModelJSONCall{Purpose: entry.purpose, SchemaName: entry.schemaName, Schema: json.RawMessage(entry.schema), Instructions: "核对图纸",
			UserContent: []json.RawMessage{json.RawMessage(`{"type":"input_text","text":"房间 fixture"}`)}}
		raw, err := (&runModelCaller{x: x}).JSON(context.Background(), call)
		if err != nil || string(raw) != entry.answer {
			t.Fatalf("metered room %s failed: %v", entry.schemaName, err)
		}
		x.state = f.state(t) // reopen encrypted checkpoint before simulating replay
		before := x.state.RequestSeq
		reused, err := (&runModelCaller{x: x}).JSON(context.Background(), call)
		if err != nil || string(reused) != string(raw) || x.state.RequestSeq != before || x.state.ToolModelCall != nil {
			t.Fatalf("room answer replay recharged or lost: %v", err)
		}
		x.state.roomTool().roomReady()
	}
	writes, facts := f.usage.snapshot()
	if httpCalls != 2 || writes != 2 || len(facts) != 2 {
		t.Fatalf("expected two model requests and two ledger facts, got requests=%d writes=%d facts=%d", httpCalls, writes, len(facts))
	}
}
