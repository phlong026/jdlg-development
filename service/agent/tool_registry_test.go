package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"service/model"
)

const registryTestPlanSchema = `{"type":"object","properties":{"page":{"type":"integer"}},"required":["page"],"additionalProperties":false}`

func registryTestDefinition(name, schema string) ToolDefinition {
	return ToolDefinition{Name: name, Description: "工具" + name, Parameters: json.RawMessage(schema)}
}

type registryTestNoTool struct{}

func (registryTestNoTool) Definitions() []ToolDefinition { return nil }
func (registryTestNoTool) Advance(context.Context, ToolInvocation) (ToolOutcome, error) {
	return ToolOutcome{}, errors.New("not executed")
}

// registryTestLeaf builds a single-tool stand-in that records its calls and
// completes without a child task.
func registryTestLeaf(def ToolDefinition, reached *[]string) *processorTestTool {
	return &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{def}}, advance: func(_ context.Context, in ToolInvocation) (ToolOutcome, error) {
		*reached = append(*reached, in.Call.Name)
		return ToolOutcome{Status: "completed", Output: json.RawMessage(`{"tool":"` + in.Call.Name + `"}`)}, nil
	}}
}

func registryTestNamedLeaf(name string, reached *[]string) *processorTestTool {
	def := registryTestDefinition(name, registryTestPlanSchema)
	if name == "generate_image" {
		def = responsesTestTool()
	}
	return registryTestLeaf(def, reached)
}

func freezeToolDefinitions(defs []ToolDefinition) []RunToolDefinition {
	frozen := make([]RunToolDefinition, 0, len(defs))
	for _, def := range defs {
		frozen = append(frozen, RunToolDefinition{Name: def.Name, Description: def.Description, Parameters: append(json.RawMessage(nil), def.Parameters...)})
	}
	return frozen
}

func registryToolNames(defs []ToolDefinition) []string {
	names := make([]string, 0, len(defs))
	for _, def := range defs {
		names = append(names, def.Name)
	}
	return names
}

func TestAgentToolRegistryRejectsInvalidRegistrations(t *testing.T) {
	valid := func(name string) *processorTestTool {
		return &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{registryTestDefinition(name, registryTestPlanSchema)}}}
	}
	for _, tc := range []struct {
		name    string
		runtime Tool
		label   string
	}{
		{"nil_runtime", nil, "识别平面图"},
		{"no_definition", registryTestNoTool{}, "识别平面图"},
		{"upper_case_name", valid("analyzePlan"), "识别平面图"},
		{"leading_digit", valid("1analyze"), "识别平面图"},
		{"dashed_name", valid("analyze-plan"), "识别平面图"},
		{"short_name", valid("ab"), "识别平面图"},
		{"overlong_name", valid(strings.Repeat("a", 33)), "识别平面图"},
		{"loose_schema", &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{registryTestDefinition("analyze_plan", `{"type":"object"}`)}}}, "识别平面图"},
		{"empty_label", valid("analyze_plan"), ""},
		{"padded_label", valid("analyze_plan"), " 识别平面图"},
		{"overlong_label", valid("analyze_plan"), strings.Repeat("字", 17)},
		{"two_definitions", &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{registryTestDefinition("analyze_plan", registryTestPlanSchema), registryTestDefinition("read_document", registryTestPlanSchema)}}}, "识别平面图"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := NewToolRegistry().Register(tc.runtime, ToolSpec{Label: tc.label}); !errors.Is(err, ErrToolDefinition) {
				t.Fatalf("invalid registration accepted: %v", err)
			}
		})
	}
	t.Run("duplicate_name", func(t *testing.T) {
		registry := NewToolRegistry()
		if err := registry.Register(valid("analyze_plan"), ToolSpec{Label: "识别平面图"}); err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(valid("analyze_plan"), ToolSpec{Label: "识别平面图"}); !errors.Is(err, ErrToolDefinition) {
			t.Fatalf("duplicate tool accepted: %v", err)
		}
	})
}

func TestAgentToolRegistryOffersOnlyEnabledToolsInRegistrationOrder(t *testing.T) {
	var reached []string
	registry := NewToolRegistry()
	for _, tool := range []string{"generate_image", "analyze_plan"} {
		if err := registry.Register(registryTestNamedLeaf(tool, &reached), ToolSpec{Label: "工具" + tool}); err != nil {
			t.Fatal(err)
		}
	}
	if len(registry.Definitions()) != 0 {
		t.Fatal("a tool was offered before it was enabled")
	}
	if unknown := registry.Enable("analyze_plan", "missing_tool", "generate_image"); !reflect.DeepEqual(unknown, []string{"missing_tool"}) {
		t.Fatalf("unknown enabled names not reported: %v", unknown)
	}
	if names := registryToolNames(registry.Definitions()); !reflect.DeepEqual(names, []string{"generate_image", "analyze_plan"}) {
		t.Fatalf("offered tools must follow registration order: %v", names)
	}
	registry.Enable("generate_image")
	if names := registryToolNames(registry.Definitions()); !reflect.DeepEqual(names, []string{"generate_image"}) {
		t.Fatalf("enable must replace the offered set: %v", names)
	}
}

func TestAgentToolRegistryServesFrozenToolsAfterDisable(t *testing.T) {
	var reached []string
	registry := NewToolRegistry()
	for _, tool := range []string{"generate_image", "analyze_plan"} {
		if err := registry.Register(registryTestNamedLeaf(tool, &reached), ToolSpec{Label: "工具" + tool}); err != nil {
			t.Fatal(err)
		}
	}
	registry.Enable("generate_image", "analyze_plan")
	frozen := freezeToolDefinitions(registry.Definitions())
	// The switch is turned off for new runs while a run still holds both tools.
	registry.Enable("generate_image")
	if !registry.Serves(frozen) {
		t.Fatal("in-flight run lost a tool it froze at start")
	}
	if !registry.Serves(nil) {
		t.Fatal("a run without tools must stay executable")
	}
	changed := append([]RunToolDefinition(nil), frozen...)
	changed[1].Parameters = json.RawMessage(`{"type":"object","properties":{"page":{"type":"string"}},"required":["page"],"additionalProperties":false}`)
	if registry.Serves(changed) {
		t.Fatal("a changed schema must not silently serve an in-flight run")
	}
	if registry.Serves([]RunToolDefinition{{Name: "removed_tool", Parameters: frozen[0].Parameters}}) {
		t.Fatal("an unregistered tool was served")
	}
}

func TestAgentToolRegistryDispatchesByName(t *testing.T) {
	var reached []string
	registry := NewToolRegistry()
	for _, tool := range []string{"generate_image", "analyze_plan"} {
		if err := registry.Register(registryTestNamedLeaf(tool, &reached), ToolSpec{Label: "工具" + tool}); err != nil {
			t.Fatal(err)
		}
	}
	registry.Enable("generate_image")
	out, err := registry.Advance(context.Background(), ToolInvocation{Call: ToolCall{Name: "analyze_plan", CallID: "call_1", Arguments: json.RawMessage(`{"page":1}`)}})
	if err != nil || string(out.Output) != `{"tool":"analyze_plan"}` || !reflect.DeepEqual(reached, []string{"analyze_plan"}) {
		t.Fatalf("call did not reach the tool that owns it: out=%s err=%v reached=%v", out.Output, err, reached)
	}
	if _, err := registry.Advance(context.Background(), ToolInvocation{Call: ToolCall{Name: "run_shell"}}); err == nil || len(reached) != 1 {
		t.Fatalf("unregistered tool was executed: err=%v reached=%v", err, reached)
	}
}

func TestAgentToolRegistryStepName(t *testing.T) {
	var reached []string
	registry := NewToolRegistry()
	for _, tool := range []struct{ name, label string }{{"generate_image", "生成效果图"}, {"analyze_plan", "识别平面图"}, {"plan_2d", "二维平面"}} {
		if err := registry.Register(registryTestNamedLeaf(tool.name, &reached), ToolSpec{Label: tool.label}); err != nil {
			t.Fatal(err)
		}
	}
	registry.Enable("generate_image")
	for code, want := range map[string]string{
		"generate_image_1": "生成效果图", "analyze_plan_12": "识别平面图", "plan_2d_3": "二维平面",
		// Sequence starts at 1 and stays within 13; fixed steps and unregistered
		// tools are not the registry's.
		"generate_image_0": "", "generate_image_14": "", "generate_image_01": "", "generate_image_x": "",
		"unknown_tool_1": "", "read_files": "", "understand_requirements": "", "generate_image": "",
	} {
		if got := registry.StepName(code); got != want {
			t.Errorf("StepName(%q)=%q, want %q", code, got, want)
		}
	}
}

func TestAgentToolRegistryRequiresChildTaskOnlyForChildTools(t *testing.T) {
	var reached []string
	registry := NewToolRegistry()
	if err := registry.Register(registryTestLeaf(responsesTestTool(), &reached), ToolSpec{Label: "生成效果图", ChildTasks: true}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(registryTestLeaf(registryTestDefinition("analyze_plan", registryTestPlanSchema), &reached), ToolSpec{Label: "识别平面图"}); err != nil {
		t.Fatal(err)
	}
	registry.Enable("generate_image", "analyze_plan")
	in := ToolInvocation{Call: ToolCall{Name: "generate_image", CallID: "call_1"}}
	if _, err := registry.Advance(context.Background(), in); !errors.Is(err, ErrToolResultInvalid) {
		t.Fatalf("child tool completed without a task number: %v", err)
	}
	in.Call.Name = "analyze_plan"
	if out, err := registry.Advance(context.Background(), in); err != nil || string(out.Output) != `{"tool":"analyze_plan"}` {
		t.Fatalf("synchronous tool needs no child task: out=%s err=%v", out.Output, err)
	}
}

// registryTestPair offers the image tool and a synchronous analysis tool.
func registryTestPair(t *testing.T, reached *[]string) *ToolRegistry {
	t.Helper()
	registry := NewToolRegistry()
	image := &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{responsesTestTool()}}, advance: func(_ context.Context, in ToolInvocation) (ToolOutcome, error) {
		*reached = append(*reached, in.Call.Name)
		return ToolOutcome{Status: "completed", ChildTaskNo: "child_fixture", Output: json.RawMessage(`{"artifact_id":"art_fixture"}`)}, nil
	}}
	for _, entry := range []struct {
		tool  Tool
		label string
	}{{image, "生成效果图"}, {registryTestLeaf(registryTestDefinition("analyze_plan", registryTestPlanSchema), reached), "识别平面图"}} {
		if err := registry.Register(entry.tool, ToolSpec{Label: entry.label, ChildTasks: entry.label == "生成效果图"}); err != nil {
			t.Fatal(err)
		}
	}
	registry.Enable("generate_image", "analyze_plan")
	return registry
}

func TestAgentRunProcessorExecutesEveryFrozenTool(t *testing.T) {
	responder := func(toolsPerRequest *[]int) func(context.Context, ResponsesRequest, func(string) error, int) (*ResponsesResult, error) {
		return func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			*toolsPerRequest = append(*toolsPerRequest, len(req.Tools))
			switch n {
			case 1:
				return processorTestCallResult(n, "analyze_plan", `{"page":1}`), nil
			case 2:
				return processorTestToolResult(n), nil
			default:
				return processorTestResult(n, "效果图已生成"), nil
			}
		}
	}
	assertTwoToolRun := func(t *testing.T, f *processorTestFixture, reached *[]string, toolsPerRequest *[]int) {
		t.Helper()
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != model.AgentRunStatusCompleted || !reflect.DeepEqual(*reached, []string{"analyze_plan", "generate_image"}) {
			t.Fatalf("calls did not reach their tools: status=%s reached=%v", record.Run.Status, *reached)
		}
		if !reflect.DeepEqual(*toolsPerRequest, []int{2, 2, 2}) {
			t.Fatalf("frozen tool set changed between requests: %v", *toolsPerRequest)
		}
		plan, image := f.repo.steps["analyze_plan_1"], f.repo.steps["generate_image_2"]
		if plan.StepName != "识别平面图" || plan.ToolName != "analyze_plan" || plan.StepOrder != 100 || plan.Status != "completed" ||
			image.StepName != "生成效果图" || image.ToolName != "generate_image" || image.StepOrder != 101 || image.Status != "completed" || image.ChildTaskNo != "child_fixture" {
			t.Fatalf("steps lost their tool identity: plan=%+v image=%+v", plan, image)
		}
		if _, facts := f.usage.snapshot(); len(facts) != 3 {
			t.Fatalf("model requests not journaled: %v", facts)
		}
	}
	t.Run("offered_tools", func(t *testing.T) {
		var reached []string
		f := newProcessorTestFixture(t, registryTestPair(t, &reached))
		var toolsPerRequest []int
		f.responder.fn = responder(&toolsPerRequest)
		assertTwoToolRun(t, f, &reached, &toolsPerRequest)
	})
	t.Run("frozen_tools_outlive_the_switch", func(t *testing.T) {
		var reached []string
		registry := registryTestPair(t, &reached)
		f := newProcessorTestFixture(t, registry)
		f.editState(t, func(_ *model.AgentRunRecord, state *RunExecutionContext) {
			state.Tools = freezeToolDefinitions(registry.Definitions())
		})
		// The switch is turned off before the run executes.
		registry.Enable("generate_image")
		var toolsPerRequest []int
		f.responder.fn = responder(&toolsPerRequest)
		assertTwoToolRun(t, f, &reached, &toolsPerRequest)
	})
	t.Run("unregistered_tool_is_never_dispatched", func(t *testing.T) {
		var reached []string
		f := newProcessorTestFixture(t, registryTestPair(t, &reached))
		f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			return processorTestCallResult(n, "run_shell", `{}`), nil
		}
		f.run(t)
		record, _, _ := f.repo.snapshot()
		if record.Run.Status != model.AgentRunStatusFailed || record.Run.ErrorCode != "protocol_error" || len(reached) != 0 {
			t.Fatalf("unregistered tool was dispatched: status=%s code=%s reached=%v", record.Run.Status, record.Run.ErrorCode, reached)
		}
	})
}

// queryTestTools mirrors a registry whose analysis tool is registered but
// switched off for new runs.
func queryTestTools() *ToolRegistry {
	registry := NewToolRegistry()
	var reached []string
	for _, entry := range []struct{ name, label string }{{"generate_image", "生成效果图"}, {"analyze_plan", "识别平面图"}} {
		if err := registry.Register(registryTestNamedLeaf(entry.name, &reached), ToolSpec{Label: entry.label}); err != nil {
			panic(err)
		}
	}
	registry.Enable("generate_image")
	return registry
}

func TestAgentQueryValidatesToolStepsAgainstTheRegistry(t *testing.T) {
	no := "run_" + strings.Repeat("1", 32)
	failedStep := model.AgentQueryStep{StepCode: "analyze_plan_2", StepName: "INTERNAL_LABEL", StepOrder: 100, Status: "failed", ToolName: "analyze_plan", ErrorCode: "tool_failed"}
	t.Run("disabled_tool_stays_readable", func(t *testing.T) {
		service, repo, _, _ := queryFixture()
		repo.snapshot.Run.CurrentStage = "analyze_plan_2"
		repo.snapshot.Steps = append(repo.snapshot.Steps, failedStep)
		view, err := service.RunSnapshot(context.Background(), 41, no)
		if err != nil {
			t.Fatal(err)
		}
		var step QueryStepView
		for _, candidate := range view.Steps {
			if candidate.StepCode == "analyze_plan_2" {
				step = candidate
			}
		}
		if view.CurrentStage != "analyze_plan_2" || step.StepName != "识别平面图" || step.ToolName != "analyze_plan" || step.ErrorCode != "tool_failed" {
			t.Fatalf("tool step lost its registry identity: stage=%s step=%+v", view.CurrentStage, step)
		}
	})
	t.Run("known_steps_after_restart", func(t *testing.T) {
		_, repo, _, _ := queryFixture()
		registry := NewToolRegistry()
		service := NewQueryService(repo, nil, nil, registry)
		repo.snapshot.Run.CurrentStage = "build_document_13"
		repo.snapshot.Steps = []model.AgentQueryStep{
			{StepCode: "analyze_plan_2", StepName: "INTERNAL_LABEL", Status: "completed", ToolName: "analyze_plan"},
			{StepCode: "build_document_13", StepName: "INTERNAL_LABEL", Status: "completed", ToolName: "build_document"},
		}
		view, err := service.RunSnapshot(context.Background(), 41, no)
		if err != nil || len(view.Steps) != 2 || view.Steps[0].StepName != "识别平面图" || view.Steps[1].StepName != "汇编文档" {
			t.Fatalf("published steps unavailable without active tool configuration: %+v %v", view.Steps, err)
		}
		queryEventFixture(repo, "step.updated", map[string]any{"step": "build_report_3", "status": "completed", "label": "INTERNAL_LABEL"})
		page, err := service.RunEvents(context.Background(), 41, no, 10, 0)
		if err != nil || len(page.Events) != 1 || !strings.Contains(string(page.Events[0].Payload), BuildReportToolSpec().Label) {
			t.Fatalf("published report event unavailable after restart: %v", err)
		}
		if registry.StepName("build_document_13") != "" || registry.Serves([]RunToolDefinition{{Name: "build_document"}}) || len(registry.Definitions()) != 0 {
			t.Fatal("reading history must not register or enable a tool")
		}
	})
	t.Run("unknown_tool_is_rejected", func(t *testing.T) {
		_, repo, _, _ := queryFixture()
		registry := NewToolRegistry()
		for _, tc := range []struct{ tool, code string }{
			{"run_shell", "run_shell_1"}, {"analyze_plan", "analyze_plan_0"},
			{"build_document", "build_document_01"}, {"build_report", "build_report_14"},
			{"build_document", "build_document_+1"},
		} {
			repo.snapshot.Steps = []model.AgentQueryStep{{StepCode: tc.code, ToolName: tc.tool, Status: "completed"}}
			if _, err := NewQueryService(repo, nil, nil, registry).RunSnapshot(context.Background(), 41, no); !errors.Is(err, ErrQueryUnavailable) {
				t.Errorf("unknown tool or invalid step %q was displayed: %v", tc.code, err)
			}
		}
	})
	t.Run("events", func(t *testing.T) {
		for _, tc := range []struct {
			step, tool string
			ok         bool
		}{
			{"analyze_plan_1", "analyze_plan", true}, {"generate_image_3", "generate_image", true},
			{"analyze_plan_1", "generate_image", false}, {"run_shell_1", "run_shell", false}, {"analyze_plan_14", "analyze_plan", false},
		} {
			service, repo, _, _ := queryFixture()
			queryEventFixture(repo, "tool.started", map[string]any{"step": tc.step, "tool": tc.tool, "status": "running"})
			page, err := service.RunEvents(context.Background(), 41, no, 10, 0)
			if !tc.ok {
				if !errors.Is(err, model.ErrAgentQueryResetRequired) {
					t.Fatalf("event %s/%s was forwarded: %+v err=%v", tc.step, tc.tool, page, err)
				}
				continue
			}
			payload := string(page.Events[0].Payload)
			if err != nil || !strings.Contains(payload, `"step":"`+tc.step+`"`) || !strings.Contains(payload, `"tool":"`+tc.tool+`"`) {
				t.Fatalf("event %s/%s was not forwarded intact: %+v err=%v", tc.step, tc.tool, page, err)
			}
		}
	})
}

func TestAgentToolRegistryRequiresLiveImageDependencies(t *testing.T) {
	r := NewToolRegistry()
	if err := r.Register(NewImageToolRuntime(nil, nil), ToolSpec{Label: "绘图"}); err != nil {
		t.Fatal(err)
	}
	r.Enable("generate_image")
	if r.Serves(freezeToolDefinitions(r.Definitions())) {
		t.Fatal("missing image dependencies reported as ready")
	}
}

// A queued run can still contain the original seven-field image tool.
func TestAgentRegistryResumesOriginalImageSchema(t *testing.T) {
	const original = `{
  "type":"object",
  "properties":{
    "design_brief":{
      "type":"object",
      "properties":{
        "building_type":{"type":"string","enum":["villa","residential","commercial","interior","urban","other"]},
        "floors":{"type":["integer","null"],"minimum":1,"maximum":99},
        "style":{"type":"string","maxLength":128},
        "exterior_material":{"type":"string","maxLength":256},
        "roof":{"type":"string","maxLength":256},
        "preserve_structure":{"type":"boolean"}
      },
      "required":["building_type","floors","style","exterior_material","roof","preserve_structure"],
      "additionalProperties":false
    },
    "reference_attachment_ids":{"type":"array","items":{"type":"string"},"maxItems":5},
    "source_artifact_id":{"type":["string","null"]},
    "generation_mode":{"type":"string","enum":["text_to_image","image_to_image"]},
    "aspect_ratio":{"type":"string","enum":["1:1","16:9","9:16","4:3","3:4","21:9","3:2","2:3","5:4","4:5"]},
    "generate_count":{"type":"integer","minimum":1,"maximum":3},
    "user_instructions":{"type":"string","minLength":1,"maxLength":4096}
  },
  "required":["design_brief","reference_attachment_ids","source_artifact_id","generation_mode","aspect_ratio","generate_count","user_instructions"],
  "additionalProperties":false
}`
	registry := NewToolRegistry()
	if err := registry.Register(NewImageToolRuntime(&imageToolDrawFake{}, &imageToolArtifactFake{}), ImageToolSpec()); err != nil {
		t.Fatal(err)
	}
	frozen := []RunToolDefinition{{Name: "generate_image", Description: "生成图片", Parameters: json.RawMessage(original)}}
	if !registry.Serves(frozen) {
		t.Fatal("an existing image task would remain parked after upgrading the tool")
	}
	// Compatibility must not permit an altered pre-upgrade quantity ceiling.
	frozen[0].Parameters = json.RawMessage(strings.Replace(original, `"maximum":3`, `"maximum":4`, 1))
	if registry.Serves(frozen) {
		t.Fatal("tampered image schema was served")
	}
}
