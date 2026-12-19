package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"service/model"
)

// taskStateFake is an in-memory TaskStore.
type taskStateFake struct {
	mu          sync.Mutex
	state       *model.AgentTaskState
	failLoad    bool
	failUpdates int
	loads       int
	claims      []model.AgentTaskUpdate
}

func (f *taskStateFake) Load(context.Context, int64, int64) (*model.AgentTaskState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loads++
	if f.failLoad {
		return nil, errors.New("fixture storage unavailable")
	}
	if f.state == nil {
		return nil, nil
	}
	saved := *f.state
	return &saved, nil
}

func (f *taskStateFake) Update(_ context.Context, claim model.AgentTaskUpdate, mutate func(*model.AgentTaskState) error) (*model.AgentTaskState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims = append(f.claims, claim)
	if f.failUpdates > 0 {
		f.failUpdates--
		return nil, errors.New("fixture update unavailable")
	}
	if f.state == nil {
		f.state = &model.AgentTaskState{}
	}
	if err := mutate(f.state); err != nil {
		return nil, err
	}
	f.state.Version++
	saved := *f.state
	return &saved, nil
}

// taskStateTool saves a document section through the store its invocation carries.
type taskStateTool struct {
	processorTestTool
	missing bool
}

func (l *taskStateTool) Advance(_ context.Context, in ToolInvocation) (ToolOutcome, error) {
	if in.Tasks == nil {
		l.missing = true
		return ToolOutcome{Status: "failed", ErrorCode: "drawing_unavailable"}, nil
	}
	state, err := in.Tasks.Update(context.Background(), in.TaskClaim, func(s *model.AgentTaskState) error {
		s.Document = json.RawMessage(`{"sections":["设计说明"]}`)
		return nil
	})
	if err != nil {
		return ToolOutcome{}, err
	}
	return ToolOutcome{Status: "completed", Output: json.RawMessage(`{"version":` + string(rune('0'+state.Version)) + `}`)}, nil
}

func newTaskStateTool() *taskStateTool {
	return &taskStateTool{processorTestTool: processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{feedbackPlanDefinition}}}}
}

// runRecordingInputs drives one tool call then a final answer, keeping every request's input.
func runRecordingInputs(f *processorTestFixture) *[]string {
	inputs := []string{}
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		raw, _ := json.Marshal(req.InputItems)
		inputs = append(inputs, string(raw))
		if n == 1 {
			return alwaysCallPlan(1), nil
		}
		return processorTestResult(n, "已保存设计说明"), nil
	}
	return &inputs
}

func TestAgentRunProcessorCarriesTaskProgressAcrossRounds(t *testing.T) {
	t.Run("saved_progress_is_given_to_the_model_and_tools_may_extend_it", func(t *testing.T) {
		plan := newTaskStateTool()
		tasks := &taskStateFake{state: &model.AgentTaskState{Version: 3, Plan: json.RawMessage(`{"pages":["一层","二层"]}`), Counters: json.RawMessage(`{"rounds":2}`)}}
		f := newProcessorTestFixture(t, llmJSONTestRegistry(t, plan))
		f.p.Tasks = tasks
		inputs := runRecordingInputs(f)
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != model.AgentRunStatusCompleted || plan.missing || len(tasks.claims) != 1 {
			t.Fatalf("tool could not reach the task state: status=%s code=%s missing=%v claims=%d", record.Run.Status, record.Run.ErrorCode, plan.missing, len(tasks.claims))
		}
		// The tool writes as its run: same user, conversation and live lease.
		claim := tasks.claims[0]
		if claim.RunID != record.Run.ID || claim.UserID != record.Run.UserID || claim.ConversationID != record.Run.ConversationID || claim.LeaseOwner != "owner_1" {
			t.Fatalf("tool wrote without its run's identity: %+v", claim)
		}
		// The very first request of the round already carries the earlier rounds' progress.
		for _, want := range []string{"任务进展", `\"plan\":{\"pages\":[\"一层\",\"二层\"]}`, `\"counters\":{\"rounds\":2}`} {
			if !strings.Contains((*inputs)[0], want) {
				t.Fatalf("earlier rounds' progress not given to the model, missing %s", want)
			}
		}
		// The fake store started at version 3; this write made it 4, and that is what the tool returned.
		if string(tasks.state.Document) != `{"sections":["设计说明"]}` || !strings.Contains((*inputs)[1], `\"version\":4`) {
			t.Fatalf("the tool's save did not happen or return: document=%s", tasks.state.Document)
		}
	})
	t.Run("legacy_runs_are_unchanged", func(t *testing.T) {
		tasks := &taskStateFake{state: &model.AgentTaskState{Plan: json.RawMessage(`{"pages":["一层"]}`)}}
		registry := NewToolRegistry()
		var reached []string
		if err := registry.Register(registryTestLeaf(responsesTestTool(), &reached), ImageToolSpec()); err != nil {
			t.Fatal(err)
		}
		registry.Enable("generate_image")
		f := newProcessorTestFixture(t, registry)
		f.p.Tasks = tasks
		inputs := runRecordingInputs(f)
		f.run(t)
		if tasks.loads != 0 || strings.Contains(strings.Join(*inputs, ""), "任务进展") {
			t.Fatal("the single-image run started reading task progress")
		}
	})
	t.Run("unreadable_progress_waits_instead_of_failing", func(t *testing.T) {
		plan := newTaskStateTool()
		tasks := &taskStateFake{failLoad: true}
		f := newProcessorTestFixture(t, llmJSONTestRegistry(t, plan))
		f.p.Tasks = tasks
		runRecordingInputs(f)
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != model.AgentRunStatusRetryWaiting || record.Run.ErrorCode != "task_state_unavailable" {
			t.Fatalf("a storage hiccup must wait, not fail the run: status=%s code=%s", record.Run.Status, record.Run.ErrorCode)
		}
		tasks.failLoad = false
		f.run(t)
		if record, _, _ = f.repo.snapshot(); record.Run.Status != model.AgentRunStatusCompleted {
			t.Fatalf("run did not resume once progress was readable: status=%s code=%s", record.Run.Status, record.Run.ErrorCode)
		}
	})
	t.Run("oversized_progress_is_trimmed", func(t *testing.T) {
		plan := newTaskStateTool()
		huge := json.RawMessage(`{"pages":["` + strings.Repeat("甲", 7000) + `"]}`)
		tasks := &taskStateFake{state: &model.AgentTaskState{Style: json.RawMessage(`{"name":"新宋式"}`), Plan: huge}}
		f := newProcessorTestFixture(t, llmJSONTestRegistry(t, plan))
		f.p.Tasks = tasks
		inputs := runRecordingInputs(f)
		f.run(t)
		first := (*inputs)[0]
		if !strings.Contains(first, "任务进展") || !strings.Contains(first, `\"style\":{\"name\":\"新宋式\"}`) || !strings.Contains(first, `\"_omitted\":[\"plan\"]`) || strings.Contains(first, "甲甲甲") {
			t.Fatalf("oversized section was not trimmed: %s", first)
		}
	})
}

func TestAgentRunAdmissionReservesRoomForTaskProgress(t *testing.T) {
	_, _, state := runCipherFixture(t)
	legacy := initialInputBudget(state).raw
	state.Tools = extendedFrozenTools()
	extended := initialInputBudget(state).raw
	if extended != legacy+agentTaskProgressMaxBytes+len(runModelInstructionsTools) {
		t.Fatalf("extended runs must reserve exactly the progress block: legacy=%d extended=%d", legacy, extended)
	}
}
