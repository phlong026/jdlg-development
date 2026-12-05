package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"service/model"
)

var legacyRunBudget = runBudget{modelRequests: 6, toolCalls: 3, safeRetries: 2, outputTokens: 4096}

func extendedFrozenTools() []RunToolDefinition {
	return freezeToolDefinitions([]ToolDefinition{responsesTestTool(), registryTestDefinition("analyze_plan", registryTestPlanSchema)})
}

func TestAgentRunBudgetLegacyLimitsAreFixed(t *testing.T) {
	t.Setenv("AGENT_RUN_MAX_TOOL_CALLS", "50")
	t.Setenv("AGENT_RUN_MAX_MODEL_REQUESTS", "60")
	t.Setenv("AGENT_RUN_MAX_OUTPUT_TOKENS", "30000")
	for _, frozen := range [][]RunToolDefinition{nil, freezeToolDefinitions([]ToolDefinition{responsesTestTool()})} {
		if got := runBudgetFor(frozen); got != legacyRunBudget {
			t.Fatalf("a run with only the image tool must keep today's limits: %+v", got)
		}
	}
}

func TestAgentRunBudgetExtendedReadsEnvironment(t *testing.T) {
	defaults := runBudget{modelRequests: 16, toolCalls: 12, safeRetries: 2, outputTokens: 8192}
	if got := runBudgetFor(extendedFrozenTools()); got != defaults {
		t.Fatalf("extended defaults changed: %+v", got)
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want runBudget
	}{
		{"overrides", map[string]string{"AGENT_RUN_MAX_TOOL_CALLS": "5", "AGENT_RUN_MAX_MODEL_REQUESTS": "9", "AGENT_RUN_MAX_OUTPUT_TOKENS": "2000"}, runBudget{modelRequests: 9, toolCalls: 5, safeRetries: 2, outputTokens: 2000}},
		{"invalid_values_fall_back", map[string]string{"AGENT_RUN_MAX_TOOL_CALLS": "abc", "AGENT_RUN_MAX_MODEL_REQUESTS": "0", "AGENT_RUN_MAX_OUTPUT_TOKENS": "-5"}, defaults},
		{"clamped_to_safe_range", map[string]string{"AGENT_RUN_MAX_TOOL_CALLS": "99", "AGENT_RUN_MAX_MODEL_REQUESTS": "999", "AGENT_RUN_MAX_OUTPUT_TOKENS": "999999"}, runBudget{modelRequests: 64, toolCalls: runMaxToolSteps, safeRetries: 2, outputTokens: responsesMaxTokens}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			if got := runBudgetFor(extendedFrozenTools()); got != tc.want {
				t.Fatalf("budget %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAgentRunContextExtendedCeilingsFollowTheFrozenToolSet(t *testing.T) {
	c, record, state := runCipherFixture(t)
	state.Tools, state.ToolCount, state.RequestSeq = extendedFrozenTools(), 5, 7
	if _, err := c.Seal(record, state); err != nil {
		t.Fatalf("extended run rejected within the detail page's step budget: %v", err)
	}
	for name, change := range map[string]func(*RunExecutionContext){
		"beyond_step_budget": func(s *RunExecutionContext) { s.ToolCount = runMaxToolSteps + 1 },
		"request_ceiling":    func(s *RunExecutionContext) { s.RequestSeq = runMaxModelRequests + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			c, record, state := runCipherFixture(t)
			state.Tools, state.ToolCount, state.RequestSeq = extendedFrozenTools(), 5, 7
			change(state)
			if _, err := c.Seal(record, state); !errors.Is(err, ErrRunContextInvalid) {
				t.Fatalf("oversized extended checkpoint accepted: %v", err)
			}
		})
	}
}

func TestAgentRunProcessorBudgetFollowsTheFrozenToolSet(t *testing.T) {
	// One analysis call per model response.
	responder := func(maxOutput *int64) func(context.Context, ResponsesRequest, func(string) error, int) (*ResponsesResult, error) {
		return func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			*maxOutput = req.MaxOutputTokens
			if n <= 5 {
				return processorTestCallResult(n, "analyze_plan", `{"page":1}`), nil
			}
			return processorTestResult(n, "识别完成"), nil
		}
	}
	assertRun := func(t *testing.T, f *processorTestFixture, reached *[]string, status, code string, calls, tools int) {
		t.Helper()
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != status || record.Run.ErrorCode != code || int(f.responder.calls.Load()) != calls || len(*reached) != tools {
			t.Fatalf("budget not enforced as configured: status=%s code=%s model=%d tools=%d", record.Run.Status, record.Run.ErrorCode, f.responder.calls.Load(), len(*reached))
		}
	}
	t.Run("extended_budget", func(t *testing.T) {
		var reached []string
		f := newProcessorTestFixture(t, registryTestPair(t, &reached))
		maxOutput := int64(0)
		f.responder.fn = responder(&maxOutput)
		assertRun(t, f, &reached, model.AgentRunStatusCompleted, "", 6, 5)
		if maxOutput != 8192 || f.repo.steps["analyze_plan_5"].Status != "completed" {
			t.Fatalf("extended run did not use the extended limits: tokens=%d step=%+v", maxOutput, f.repo.steps["analyze_plan_5"])
		}
	})
	t.Run("configured_tool_cap", func(t *testing.T) {
		t.Setenv("AGENT_RUN_MAX_TOOL_CALLS", "4")
		var reached []string
		f := newProcessorTestFixture(t, registryTestPair(t, &reached))
		maxOutput := int64(0)
		f.responder.fn = responder(&maxOutput)
		assertRun(t, f, &reached, model.AgentRunStatusFailed, "tool_limit", 5, 4)
	})
	t.Run("configured_request_cap", func(t *testing.T) {
		t.Setenv("AGENT_RUN_MAX_MODEL_REQUESTS", "3")
		var reached []string
		f := newProcessorTestFixture(t, registryTestPair(t, &reached))
		maxOutput := int64(0)
		f.responder.fn = responder(&maxOutput)
		// The last allowed request cannot use a tool result, so its call is not started.
		assertRun(t, f, &reached, model.AgentRunStatusFailed, "model_call_limit", 3, 2)
	})
	t.Run("legacy_run_ignores_extended_limits", func(t *testing.T) {
		t.Setenv("AGENT_RUN_MAX_TOOL_CALLS", "12")
		var reached []string
		registry := NewToolRegistry()
		// The billed image tool must bring back its child task number.
		image := &processorTestTool{advance: func(_ context.Context, _ ToolInvocation) (ToolOutcome, error) {
			reached = append(reached, "generate_image")
			return ToolOutcome{Status: "completed", ChildTaskNo: "child_fixture", Output: json.RawMessage(`{"artifact_id":"art_fixture"}`)}, nil
		}}
		if err := registry.Register(image, ImageToolSpec()); err != nil {
			t.Fatal(err)
		}
		registry.Enable("generate_image")
		f := newProcessorTestFixture(t, registry)
		maxOutput := int64(0)
		f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			maxOutput = req.MaxOutputTokens
			return processorTestToolResult(n), nil
		}
		assertRun(t, f, &reached, model.AgentRunStatusFailed, "tool_limit", 4, 3)
		if maxOutput != 4096 {
			t.Fatalf("legacy run's output cap changed: %d", maxOutput)
		}
	})
}

func TestAgentRunAdmissionLimitsReadEnvironment(t *testing.T) {
	limits := func() [2]int {
		active, daily := runAdmissionLimits()
		return [2]int{active, daily}
	}
	if got := limits(); got != [2]int{2, 20} {
		t.Fatalf("admission defaults changed: %v", got)
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want [2]int
	}{
		{"overrides", map[string]string{"AGENT_RUNS_PER_USER_ACTIVE": "3", "AGENT_RUNS_PER_USER_DAY": "50"}, [2]int{3, 50}},
		{"invalid_values_fall_back", map[string]string{"AGENT_RUNS_PER_USER_ACTIVE": "abc", "AGENT_RUNS_PER_USER_DAY": "0"}, [2]int{2, 20}},
		{"clamped_to_safe_range", map[string]string{"AGENT_RUNS_PER_USER_ACTIVE": "999", "AGENT_RUNS_PER_USER_DAY": "999999"}, [2]int{100, 100000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			if got := limits(); got != tc.want {
				t.Fatalf("limits %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("applies_to_created_runs", func(t *testing.T) {
		t.Setenv("AGENT_RUNS_PER_USER_ACTIVE", "3")
		t.Setenv("AGENT_RUNS_PER_USER_DAY", "50")
		service, repo, _, _, _ := newRunServiceFixture(t)
		if _, err := service.Create(context.Background(), 41, runServiceInputFixture()); err != nil {
			t.Fatal(err)
		}
		if repo.spec.MaxActivePerUser != 3 || repo.spec.MaxRunsPerUserDay != 50 {
			t.Fatalf("configured limits not applied: %+v", repo.spec)
		}
	})
}

func TestAgentRunProcessorWorkerCountReadsEnvironment(t *testing.T) {
	workers := func() int { return NewRunProcessor(nil, nil, nil, nil, nil, nil).Workers }
	if got := workers(); got != 2 {
		t.Fatalf("worker default changed: %d", got)
	}
	for _, tc := range []struct {
		env  string
		want int
	}{{"4", 4}, {"abc", 2}, {"99", 8}} {
		t.Setenv("AGENT_WORKER_COUNT", tc.env)
		if got := workers(); got != tc.want {
			t.Fatalf("workers for %q = %d, want %d", tc.env, got, tc.want)
		}
	}
}
