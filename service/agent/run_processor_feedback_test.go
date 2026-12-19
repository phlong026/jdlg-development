package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"service/model"
)

var feedbackPlanDefinition = registryTestDefinition("analyze_plan", registryTestPlanSchema)

// feedbackLeaf answers each call with the next outcome of its script, then
// repeats the last one.
func feedbackLeaf(def ToolDefinition, script []ToolOutcome, reached *[]string) *processorTestTool {
	return &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{def}}, advance: func(_ context.Context, _ ToolInvocation) (ToolOutcome, error) {
		*reached = append(*reached, def.Name)
		return script[min(len(*reached)-1, len(script)-1)], nil
	}}
}

// feedbackRegistry offers the image tool, which must never run, and the
// analysis tool under test.
func feedbackRegistry(t *testing.T, plan Tool, reached *[]string) *ToolRegistry {
	t.Helper()
	registry := NewToolRegistry()
	image := &processorTestTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
		return ToolOutcome{}, errors.New("the image tool must not run in this test")
	}}
	for _, entry := range []struct {
		tool Tool
		spec ToolSpec
	}{{image, ImageToolSpec()}, {plan, ToolSpec{Label: "识别平面图"}}} {
		if err := registry.Register(entry.tool, entry.spec); err != nil {
			t.Fatal(err)
		}
	}
	registry.Enable("generate_image", "analyze_plan")
	return registry
}

// feedbackResponder records what the model was given on each request.
func feedbackResponder(f *processorTestFixture, respond func(n int, input string) *ResponsesResult) *[]string {
	inputs := []string{}
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		raw, _ := json.Marshal(req.InputItems)
		inputs = append(inputs, string(raw))
		return respond(n, string(raw)), nil
	}
	return &inputs
}

func alwaysCallPlan(n int) *ResponsesResult {
	return processorTestCallResult(n, "analyze_plan", `{"page":1}`)
}

func TestAgentRunProcessorFeedsToolFailureBackToTheModel(t *testing.T) {
	var reached []string
	plan := feedbackLeaf(feedbackPlanDefinition, []ToolOutcome{
		{Status: "failed", ErrorCode: "image_arguments_invalid", ErrorMessage: "SECRET upstream diagnostic"},
		{Status: "completed", Output: json.RawMessage(`{"rooms":12}`)},
	}, &reached)
	f := newProcessorTestFixture(t, feedbackRegistry(t, plan, &reached))
	inputs := feedbackResponder(f, func(n int, input string) *ResponsesResult {
		if n > 2 {
			return processorTestResult(n, "已识别")
		}
		if n == 2 && !strings.Contains(input, `\"error_code\":\"image_arguments_invalid\"`) {
			t.Error("the retry was not told why the previous call failed")
		}
		return alwaysCallPlan(n)
	})
	f.run(t)
	record, _, _ := f.repo.snapshot()
	if record.Run.Status != model.AgentRunStatusCompleted || !reflect.DeepEqual(reached, []string{"analyze_plan", "analyze_plan"}) || f.responder.calls.Load() != 3 {
		t.Fatalf("a failed tool did not return to the model once: status=%s code=%s reached=%v model=%d", record.Run.Status, record.Run.ErrorCode, reached, f.responder.calls.Load())
	}
	failed, done := f.repo.steps["analyze_plan_1"], f.repo.steps["analyze_plan_2"]
	if failed.Status != "failed" || failed.ErrorCode != "image_arguments_invalid" || failed.ErrorMessage != runProcessorMessage("image_arguments_invalid") || done.Status != "completed" {
		t.Fatalf("progress lost the failed attempt: failed=%+v done=%+v", failed, done)
	}
	for _, input := range *inputs {
		if strings.Contains(input, "SECRET") {
			t.Fatal("an upstream message reached the model context")
		}
	}
	if _, facts := f.usage.snapshot(); len(facts) != 3 {
		t.Fatalf("model requests not journaled: %v", facts)
	}
}

func TestAgentRunProcessorStopsAfterConsecutiveToolFailures(t *testing.T) {
	alwaysFail := func(reached *[]string) Tool {
		return feedbackLeaf(feedbackPlanDefinition, []ToolOutcome{{Status: "failed", ErrorCode: "image_generation_failed"}}, reached)
	}
	t.Run("model_explains_and_finishes", func(t *testing.T) {
		var reached []string
		f := newProcessorTestFixture(t, feedbackRegistry(t, alwaysFail(&reached), &reached))
		var noted []bool
		f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			raw, _ := json.Marshal(req.InputItems)
			noted = append(noted, strings.Contains(string(raw), runToolsClosedNote))
			if n <= runMaxToolFailures {
				return alwaysCallPlan(n), nil
			}
			return processorTestResult(n, "识别连续失败，已停止"), nil
		}
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != model.AgentRunStatusCompleted || len(reached) != runMaxToolFailures || f.responder.calls.Load() != int32(runMaxToolFailures+1) {
			t.Fatalf("failures were not capped with a closing answer: status=%s code=%s reached=%v model=%d", record.Run.Status, record.Run.ErrorCode, reached, f.responder.calls.Load())
		}
		for i := 1; i <= runMaxToolFailures; i++ {
			step := f.repo.steps[fmt.Sprintf("analyze_plan_%d", i)]
			if step.Status != "failed" || step.ErrorCode != "image_generation_failed" {
				t.Fatalf("failed attempt %d missing from progress: %+v", i, step)
			}
		}
		// The note is sent once, on the request after the last allowed failure.
		if !reflect.DeepEqual(noted, []bool{false, false, false, false, true}) {
			t.Fatalf("tools were closed at the wrong time: %v", noted)
		}
	})
	t.Run("model_keeps_calling", func(t *testing.T) {
		var reached []string
		f := newProcessorTestFixture(t, feedbackRegistry(t, alwaysFail(&reached), &reached))
		feedbackResponder(f, func(n int, _ string) *ResponsesResult { return alwaysCallPlan(n) })
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != model.AgentRunStatusFailed || record.Run.ErrorCode != "tool_failed" || len(reached) != runMaxToolFailures {
			t.Fatalf("a runaway model was not stopped: status=%s code=%s reached=%v", record.Run.Status, record.Run.ErrorCode, reached)
		}
	})
}

func TestAgentRunProcessorLegacyRunFailsOnToolErrorWithoutFeedback(t *testing.T) {
	var reached []string
	registry := NewToolRegistry()
	if err := registry.Register(feedbackLeaf(responsesTestTool(), []ToolOutcome{{Status: "failed", ErrorCode: "image_generation_failed"}}, &reached), ImageToolSpec()); err != nil {
		t.Fatal(err)
	}
	registry.Enable("generate_image")
	f := newProcessorTestFixture(t, registry)
	feedbackResponder(f, func(n int, _ string) *ResponsesResult { return processorTestToolResult(n) })
	f.run(t)
	record, _, _ := f.repo.snapshot()
	if record.Run.Status != model.AgentRunStatusFailed || record.Run.ErrorCode != "image_generation_failed" || len(reached) != 1 || f.responder.calls.Load() != 1 {
		t.Fatalf("the single-image run changed its failure behaviour: status=%s code=%s reached=%v model=%d", record.Run.Status, record.Run.ErrorCode, reached, f.responder.calls.Load())
	}
}

// alwaysFinish is an analysis tool that succeeds on every call.
func alwaysFinish(reached *[]string) Tool {
	return feedbackLeaf(feedbackPlanDefinition, []ToolOutcome{{Status: "completed", Output: json.RawMessage(`{"rooms":12}`)}}, reached)
}

func TestAgentRunProcessorBudgetExhaustionLetsTheModelWrapUp(t *testing.T) {
	for _, tc := range []struct {
		name, env, value, code string
		keepCalling            bool
		calls                  int32
	}{
		// Two calls run; the third request is the closing one.
		{"tool_cap", "AGENT_RUN_MAX_TOOL_CALLS", "2", "", false, 3},
		{"request_cap", "AGENT_RUN_MAX_MODEL_REQUESTS", "3", "", false, 3},
		{"model_ignores_tool_cap", "AGENT_RUN_MAX_TOOL_CALLS", "2", "tool_limit", true, 3},
		{"model_ignores_request_cap", "AGENT_RUN_MAX_MODEL_REQUESTS", "3", "model_call_limit", true, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, tc.value)
			var reached []string
			f := newProcessorTestFixture(t, feedbackRegistry(t, alwaysFinish(&reached), &reached))
			inputs := feedbackResponder(f, func(n int, _ string) *ResponsesResult {
				if tc.keepCalling || n <= 2 {
					return alwaysCallPlan(n)
				}
				return processorTestResult(n, "工具次数用完，先汇报进展")
			})
			f.run(t)
			record, _, _ := f.repo.snapshot()
			want := model.AgentRunStatusCompleted
			if tc.code != "" {
				want = model.AgentRunStatusFailed
			}
			if record.Run.Status != want || record.Run.ErrorCode != tc.code || len(reached) != 2 || f.responder.calls.Load() != tc.calls {
				t.Fatalf("exhausted budget did not close the run cleanly: status=%s code=%s reached=%v model=%d", record.Run.Status, record.Run.ErrorCode, reached, f.responder.calls.Load())
			}
			// The closing request carries the note; no earlier request does.
			for i, input := range *inputs {
				if noted := strings.Contains(input, runToolsClosedNote); noted != (i == int(tc.calls)-1) {
					t.Fatalf("tools-closed note on request %d of %d: %v", i+1, tc.calls, noted)
				}
			}
		})
	}
}

func TestAgentRunProcessorBatchBeyondRemainingBudgetIsNotStarted(t *testing.T) {
	t.Setenv("AGENT_RUN_MAX_TOOL_CALLS", "2")
	var reached []string
	f := newProcessorTestFixture(t, feedbackRegistry(t, alwaysFinish(&reached), &reached))
	inputs := feedbackResponder(f, func(n int, _ string) *ResponsesResult {
		switch n {
		case 1:
			return alwaysCallPlan(n)
		case 2:
			// Two calls exceed the one remaining; neither is started.
			return processorTestBatchResult(n, [][2]string{{"analyze_plan", `{"page":2}`}, {"analyze_plan", `{"page":3}`}})
		default:
			return processorTestResult(n, "只完成了一页，先汇报")
		}
	})
	f.run(t)
	record, _, _ := f.repo.snapshot()
	if record.Run.Status != model.AgentRunStatusCompleted || len(reached) != 1 || f.responder.calls.Load() != 3 || !strings.Contains((*inputs)[2], runToolsClosedNote) {
		t.Fatalf("a batch beyond the budget was started: status=%s code=%s reached=%v model=%d", record.Run.Status, record.Run.ErrorCode, reached, f.responder.calls.Load())
	}
}

// processorTestBatchResult returns one model response carrying several calls.
func processorTestBatchResult(n int, calls [][2]string) *ResponsesResult {
	result := processorTestResult(n, "")
	for i, call := range calls {
		item := processorTestCallResult(n*10+i, call[0], call[1])
		result.OutputItems = append(result.OutputItems, item.OutputItems[len(item.OutputItems)-1])
		result.ToolCalls = append(result.ToolCalls, item.ToolCalls...)
	}
	return result
}

func TestAgentRunContextRejectsFeedbackStateInLegacyRuns(t *testing.T) {
	for name, change := range map[string]func(*RunExecutionContext){
		"tools_closed": func(s *RunExecutionContext) { s.ToolsClosed = true },
		"tool_failure": func(s *RunExecutionContext) { s.ToolFailures = 1 },
	} {
		t.Run("legacy_"+name, func(t *testing.T) {
			c, record, state := runCipherFixture(t)
			change(state)
			if _, err := c.Seal(record, state); !errors.Is(err, ErrRunContextInvalid) {
				t.Fatalf("a single-image run carried feedback state: %v", err)
			}
		})
	}
	c, record, state := runCipherFixture(t)
	state.Tools, state.ToolsClosed, state.ToolFailures = extendedFrozenTools(), true, runMaxToolFailures
	if _, err := c.Seal(record, state); err != nil {
		t.Fatalf("extended run rejected with its feedback state: %v", err)
	}
	state.ToolFailures = runMaxToolFailures + 1
	if _, err := c.Seal(record, state); !errors.Is(err, ErrRunContextInvalid) {
		t.Fatalf("failure count beyond the cap accepted: %v", err)
	}
}
