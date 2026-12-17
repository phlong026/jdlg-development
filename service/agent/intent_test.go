package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"service/model"
)

func intentTestPlan() model.AgentIntentPlan {
	count := int64(1)
	return model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single", Target: "现代中式别墅效果图",
		AttachmentIDs: []string{}, Constraints: []string{}, MissingInputs: []string{}, ExpectedOutput: "image", ExpectedCount: &count}
}

func intentTestJSON(t *testing.T, plan model.AgentIntentPlan) string {
	t.Helper()
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func intentTestV2(t *testing.T, f *processorTestFixture) {
	t.Helper()
	f.editState(t, func(_ *model.AgentRunRecord, state *RunExecutionContext) {
		state.Version, state.RequestPurpose = 2, runPurposePlanning
	})
}

func TestAgentIntentPolicyKeepsScopeAndAuthorization(t *testing.T) {
	cases := []struct {
		name     string
		change   func(*model.AgentIntentPlan, *RunExecutionContext)
		decision string
		invalid  bool
	}{
		{"ordinary image", func(*model.AgentIntentPlan, *RunExecutionContext) {}, "execute", false},
		{"analysis only", func(p *model.AgentIntentPlan, _ *RunExecutionContext) {
			p.Action = "analyze"
			p.ExpectedOutput = "text"
			p.AnalysisOnly = true
		}, "answer", false},
		{"all PDF plans", func(p *model.AgentIntentPlan, _ *RunExecutionContext) {
			p.Workflow = "floorplan_color"
			p.Scope = "all"
			p.ExpectedCount = nil
			p.ReuseStyle = true
		}, "unsupported", false},
		{"all rooms", func(p *model.AgentIntentPlan, _ *RunExecutionContext) {
			p.Workflow = "room_render"
			p.Scope = "all"
			p.ExpectedCount = nil
		}, "unsupported", false},
		{"complete design PDF", func(p *model.AgentIntentPlan, _ *RunExecutionContext) {
			p.Workflow = "design_document"
			p.ExpectedOutput = "pdf"
			p.Scope = "all"
			p.Style = "新宋式"
		}, "unsupported", false},
		{"no implicit latest source", func(p *model.AgentIntentPlan, _ *RunExecutionContext) { p.Action = "revise" }, "clarify", false},
		{"selected original", func(p *model.AgentIntentPlan, s *RunExecutionContext) {
			p.Action = "revise"
			s.SourceArtifactID = "art_" + strings.Repeat("a", 32)
			p.PreserveStructure = true
		}, "execute", false},
		{"new image with selected original", func(_ *model.AgentIntentPlan, s *RunExecutionContext) {
			s.SourceArtifactID = "art_" + strings.Repeat("a", 32)
		}, "clarify", false},
		{"all never becomes three", func(p *model.AgentIntentPlan, _ *RunExecutionContext) { p.Scope = "all"; p.ExpectedCount = nil }, "unsupported", false},
		{"selected range needs count", func(p *model.AgentIntentPlan, _ *RunExecutionContext) { p.Scope = "selected"; p.ExpectedCount = nil }, "clarify", false},
		{"no function calling", func(_ *model.AgentIntentPlan, s *RunExecutionContext) { s.Selection.Capabilities = []string{"text"} }, "unsupported", false},
		{"tool absent", func(_ *model.AgentIntentPlan, s *RunExecutionContext) { s.Tools = nil }, "unsupported", false},
		{"unbound source", func(p *model.AgentIntentPlan, _ *RunExecutionContext) {
			p.SourceArtifactID = "art_" + strings.Repeat("b", 32)
		}, "", true},
		{"unbound attachment", func(p *model.AgentIntentPlan, _ *RunExecutionContext) {
			p.AttachmentIDs = []string{"att_" + strings.Repeat("b", 32)}
		}, "", true},
		{"contradictory generate and analysis", func(p *model.AgentIntentPlan, _ *RunExecutionContext) { p.AnalysisOnly = true }, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, state := runCipherFixture(t)
			state.SourceArtifactID = ""
			plan := intentTestPlan()
			tc.change(&plan, state)
			record, err := resolveRunIntent(plan, state)
			if tc.invalid {
				if !errors.Is(err, model.ErrAgentIntentInvalid) {
					t.Fatal("invalid intent accepted", err)
				}
				return
			}
			if err != nil || record.Decision != tc.decision {
				t.Fatal("wrong decision", record, err)
			}
			if record.Plan.Scope != plan.Scope || record.Plan.Style != plan.Style || record.Plan.ReuseStyle != plan.ReuseStyle || record.Plan.PreserveStructure != plan.PreserveStructure {
				t.Fatal("goal silently changed")
			}
			if plan.Scope == "all" && record.Plan.ExpectedCount != plan.ExpectedCount {
				t.Fatal("unknown all-scope count invented")
			}
		})
	}
}

func TestAgentIntentStrictPlanSchema(t *testing.T) {
	raw := intentTestJSON(t, intentTestPlan())
	if _, err := parseRunIntent(raw); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"duplicate":        strings.Replace(raw, `"action":"generate"`, `"action":"analyze","action":"generate"`, 1),
		"missing bool":     strings.Replace(raw, `"analysis_only":false,`, "", 1),
		"null bool":        strings.Replace(raw, `"analysis_only":false`, `"analysis_only":null`, 1),
		"null list":        strings.Replace(raw, `"constraints":[]`, `"constraints":null`, 1),
		"unknown field":    strings.TrimSuffix(raw, "}") + `,"decision":"execute"}`,
		"trailing object":  raw + `{}`,
		"fractional count": strings.Replace(raw, `"expected_count":1`, `"expected_count":1.5`, 1),
		"fenced json":      "```json\n" + raw + "\n```",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseRunIntent(bad); err == nil {
				t.Fatal("invalid plan accepted")
			}
		})
	}
}

func TestAgentIntentPlanningHasNoToolsOrVisibleJSON(t *testing.T) {
	f := newProcessorTestFixture(t, &processorTestTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
		t.Fatal("analysis invoked drawing")
		return ToolOutcome{}, nil
	}})
	intentTestV2(t, f)
	plan := intentTestPlan()
	plan.Action = "analyze"
	plan.AnalysisOnly = true
	plan.ExpectedOutput = "text"
	planning := intentTestJSON(t, plan)
	f.responder.fn = func(_ context.Context, req ResponsesRequest, delta func(string) error, n int) (*ResponsesResult, error) {
		if len(req.Tools) != 0 {
			t.Fatal("planning or analysis exposed tools")
		}
		if n == 1 {
			if !req.IntentFormat {
				t.Fatal("planner not structured")
			}
			params, _, err := buildResponsesParams(req)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(params)
			if !strings.Contains(string(raw), `"name":"agent_intent_v1"`) || !strings.Contains(string(raw), `"strict":true`) {
				t.Fatal("missing strict JSON schema")
			}
			if err := delta(planning); err != nil {
				t.Fatal(err)
			}
			return processorTestResult(n, planning), nil
		}
		if n != 2 || req.IntentFormat {
			t.Fatal("unexpected execution request")
		}
		if strings.Contains(string(req.InputItems[len(req.InputItems)-1]), `"role":"assistant"`) {
			t.Fatal("planner response replayed")
		}
		if err := delta("先分析现有平面图。"); err != nil {
			t.Fatal(err)
		}
		return processorTestResult(n, "先分析现有平面图。"), nil
	}
	f.run(t)
	r, text, deltas := f.repo.snapshot()
	if r.Run.Status != model.AgentRunStatusCompleted || text != "先分析现有平面图。" || strings.Join(deltas, "") != text {
		t.Fatal("planning text leaked", r.Run.Status, text)
	}
	intent, err := model.ParseAgentIntentRecord(r.Run.DesignBriefJSON)
	if err != nil || intent.Decision != "answer" {
		t.Fatal("validated goal not retained", err)
	}
	_, usage := f.usage.snapshot()
	if len(usage) != 2 {
		t.Fatal("planning request not accounted")
	}
}

func TestAgentIntentStopsBeforeExecution(t *testing.T) {
	for _, kind := range []string{"unsupported", "clarify", "invalid", "refusal", "planner_tool"} {
		t.Run(kind, func(t *testing.T) {
			f := newProcessorTestFixture(t, &processorTestTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
				t.Fatal("blocked goal invoked drawing")
				return ToolOutcome{}, nil
			}})
			intentTestV2(t, f)
			plan := intentTestPlan()
			if kind == "unsupported" {
				plan.Workflow = "floorplan_color"
				plan.Scope = "all"
				plan.ExpectedCount = nil
			}
			if kind == "clarify" {
				plan.Action = "revise"
			}
			f.responder.fn = func(_ context.Context, req ResponsesRequest, delta func(string) error, n int) (*ResponsesResult, error) {
				if n != 1 || !req.IntentFormat {
					t.Fatal("blocked intent made execution request")
				}
				raw := intentTestJSON(t, plan)
				if kind == "invalid" {
					raw = `{"action":"generate"}`
				}
				_ = delta(raw)
				result := processorTestResult(n, raw)
				if kind == "refusal" {
					result.Refused = true
				}
				if kind == "planner_tool" {
					result = processorTestToolResult(n)
				}
				return result, nil
			}
			f.run(t)
			r, text, _ := f.repo.snapshot()
			if kind == "clarify" {
				if r.Run.Status != model.AgentRunStatusCompleted || !strings.Contains(text, "选择") {
					t.Fatal("clarification not visible", r.Run.Status, text)
				}
			} else if r.Run.Status != model.AgentRunStatusFailed {
				t.Fatal("blocked request marked success", r.Run.Status)
			}
			if strings.Contains(text, `"action"`) {
				t.Fatal("planner JSON leaked")
			}
			_, usage := f.usage.snapshot()
			if len(usage) != 1 {
				t.Fatal("planning usage lost")
			}
		})
	}
}

func TestAgentIntentAnalysisBlocksUnexpectedToolResponse(t *testing.T) {
	f := newProcessorTestFixture(t, &processorTestTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
		t.Fatal("analysis reached tool")
		return ToolOutcome{}, nil
	}})
	intentTestV2(t, f)
	plan := intentTestPlan()
	plan.Action = "analyze"
	plan.AnalysisOnly = true
	plan.ExpectedOutput = "text"
	f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if n == 1 {
			return processorTestResult(n, intentTestJSON(t, plan)), nil
		}
		return processorTestToolResult(n), nil
	}
	f.run(t)
	r, _, _ := f.repo.snapshot()
	if r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != "intent_tool_forbidden" {
		t.Fatal("unexpected tool not blocked", r.Run.Status, r.Run.ErrorCode)
	}
}

func TestAgentIntentPlanningCrashNeverResendsUnknownRequest(t *testing.T) {
	f := newProcessorTestFixture(t, nil)
	intentTestV2(t, f)
	f.repo.before = func(_ model.AgentRunCheckpoint, s *RunExecutionContext) error {
		if s != nil && s.Phase == RunPhaseUsagePending {
			return errors.New("injected crash before saving response")
		}
		return nil
	}
	f.responder.fn = func(_ context.Context, _ ResponsesRequest, delta func(string) error, n int) (*ResponsesResult, error) {
		plan := intentTestPlan()
		plan.Action = "analyze"
		plan.ExpectedOutput = "text"
		raw := intentTestJSON(t, plan)
		_ = delta(raw)
		return processorTestResult(n, raw), nil
	}
	if _, err := f.p.RunOnce(context.Background()); err == nil {
		t.Fatal("fault did not fire")
	}
	f.repo.before = nil
	f.repo.expire()
	f.run(t)
	r, text, _ := f.repo.snapshot()
	if f.responder.calls.Load() != 1 || r.Run.ErrorCode != "provider_outcome_unknown" || text != "" {
		t.Fatal("unknown planning call replayed or exposed", r.Run.ErrorCode, text)
	}
}

func TestAgentIntentOversizedResolvedRecordStopsAfterAccounting(t *testing.T) {
	f := newProcessorTestFixture(t, nil)
	intentTestV2(t, f)
	plan := intentTestPlan()
	plan.Workflow, plan.Scope, plan.ExpectedCount = "floorplan_color", "all", nil
	plan.Target, plan.Style, plan.Question = strings.Repeat("x", 512), strings.Repeat("s", 256), strings.Repeat("q", 768)
	for i := 0; i < 12; i++ {
		plan.Constraints = append(plan.Constraints, strings.Repeat("c", 512))
	}
	raw := intentTestJSON(t, plan)
	if len(raw) > model.AgentIntentMaxBytes {
		t.Fatal("fixture must fit the planning result bound")
	}
	state := f.state(t)
	resolved, err := resolveRunIntent(plan, state)
	encoded, _ := json.Marshal(resolved)
	if err != nil || len(encoded) <= model.AgentIntentMaxBytes {
		t.Fatal("fixture must overflow only after application wrapping", len(raw), len(encoded), err)
	}
	f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		return processorTestResult(n, raw), nil
	}
	f.run(t)
	r, text, _ := f.repo.snapshot()
	_, usage := f.usage.snapshot()
	if r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != "intent_invalid" || text != "" || len(usage) != 1 || f.responder.calls.Load() != 1 {
		t.Fatal("oversized validated record did not terminate after accounting", r.Run.Status, r.Run.ErrorCode)
	}
	if claimed, err := f.p.RunOnce(context.Background()); claimed || err != nil {
		t.Fatal("oversized result kept retrying")
	}
}

func TestAgentIntentContextCannotRestoreUnauthorizedExecution(t *testing.T) {
	for name, edit := range map[string]func(*RunExecutionContext){
		"missing purpose":                func(s *RunExecutionContext) { s.RequestPurpose = "" },
		"planning with a visible result": func(s *RunExecutionContext) { s.VisibleText = "private planning JSON" },
		"planning with a tool count":     func(s *RunExecutionContext) { s.ToolCount = 1 },
		"execution without a goal":       func(s *RunExecutionContext) { s.RequestPurpose = runPurposeExecution },
		"legacy carrying a new goal":     func(s *RunExecutionContext) { s.Version = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newProcessorTestFixture(t, nil)
			intentTestV2(t, f)
			s := f.state(t)
			record, _, _ := f.repo.snapshot()
			edit(s)
			if _, err := f.cipher.Seal(record, s); !errors.Is(err, ErrRunContextInvalid) {
				t.Fatal("unauthorized context accepted", err)
			}
		})
	}
}

func intentTestExtendTools(state *RunExecutionContext) {
	state.Tools = append(state.Tools,
		RunToolDefinition{Name: "split_document", Description: "拆分平面图文档", Parameters: json.RawMessage(`{"type":"object"}`)},
		RunToolDefinition{Name: "compose_color_plan", Description: "合成彩色平面图", Parameters: json.RawMessage(`{"type":"object"}`)},
		RunToolDefinition{Name: "save_document_section", Description: "保存方案章节", Parameters: json.RawMessage(`{"type":"object"}`)},
		RunToolDefinition{Name: "assemble_document", Description: "汇编方案册", Parameters: json.RawMessage(`{"type":"object"}`)},
	)
}

func TestAgentIntentExtendedWorkflowsExecuteWithFrozenTools(t *testing.T) {
	cases := []struct {
		name     string
		change   func(*model.AgentIntentPlan, *RunExecutionContext)
		decision string
	}{
		{"color plan with tools", func(p *model.AgentIntentPlan, s *RunExecutionContext) {
			p.Workflow, p.Scope, p.ExpectedOutput, p.ExpectedCount = "floorplan_color", "all", "image", nil
			intentTestExtendTools(s)
		}, "execute"},
		{"room renders with tools", func(p *model.AgentIntentPlan, s *RunExecutionContext) {
			p.Workflow, p.Scope, p.ExpectedOutput, p.ExpectedCount = "room_render", "all", "image", nil
			intentTestExtendTools(s)
		}, "execute"},
		{"design document with tools", func(p *model.AgentIntentPlan, s *RunExecutionContext) {
			p.Workflow, p.Scope, p.ExpectedOutput, p.ExpectedCount, p.Style = "design_document", "all", "pdf", nil, "新宋式"
			intentTestExtendTools(s)
		}, "execute"},
		{"design document revise stays clarify", func(p *model.AgentIntentPlan, s *RunExecutionContext) {
			p.Workflow, p.Scope, p.ExpectedOutput, p.ExpectedCount, p.Action = "design_document", "all", "pdf", nil, "revise"
			intentTestExtendTools(s)
		}, "clarify"},
		{"plain image still executes on extended set", func(_ *model.AgentIntentPlan, s *RunExecutionContext) {
			intentTestExtendTools(s)
		}, "execute"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, state := runCipherFixture(t)
			state.SourceArtifactID = ""
			plan := intentTestPlan()
			tc.change(&plan, state)
			record, err := resolveRunIntent(plan, state)
			if err != nil || record.Decision != tc.decision {
				t.Fatal("wrong decision", record, err)
			}
		})
	}
}

func TestAgentIntentContextValidatesExtendedExecution(t *testing.T) {
	build := func(t *testing.T) *RunExecutionContext {
		t.Helper()
		_, _, state := runCipherFixture(t)
		state.SourceArtifactID = ""
		state.Version, state.RequestPurpose, state.Phase = 2, runPurposeExecution, RunPhaseModelReady
		state.Intent = &model.AgentIntentRecord{Version: 1, Decision: "execute", Plan: intentTestPlan()}
		intentTestExtendTools(state)
		return state
	}
	if err := validateRunIntentContext(build(t)); err != nil {
		t.Fatal("extended execution rejected", err)
	}
	missing := build(t)
	missing.Tools = missing.Tools[1:]
	if err := validateRunIntentContext(missing); err == nil {
		t.Fatal("extended execution without the image tool accepted")
	}
	legacy := build(t)
	legacy.Tools = legacy.Tools[:1]
	if err := validateRunIntentContext(legacy); err != nil {
		t.Fatal("single-image execution rejected", err)
	}
}

// Regression: an image-workflow plan with a null count arrives with the
// extended toolset frozen (tools beyond generate_image enabled). The record
// validator requires a count for image executions, so the resolver must fill
// the default before validating regardless of the extended set.
func TestAgentIntentImageWorkflowFillsCountWithExtendedTools(t *testing.T) {
	_, _, state := runCipherFixture(t)
	state.SourceArtifactID = ""
	intentTestExtendTools(state)
	plan := intentTestPlan()
	plan.ExpectedCount = nil
	record, err := resolveRunIntent(plan, state)
	if err != nil || record.Decision != "execute" {
		t.Fatalf("decision=%s err=%v", record.Decision, err)
	}
	if record.Plan.ExpectedCount == nil || *record.Plan.ExpectedCount != 1 {
		t.Fatalf("image execution count=%v", record.Plan.ExpectedCount)
	}
}

func TestAgentIntentUnconfirmedRecoveryDoesNotExecute(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		f := newProcessorTestFixture(t, &frozenProcessorTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
			t.Fatal("drawing started without consent")
			return ToolOutcome{}, nil
		}})
		intentTestV2(t, f)
		planned := intentTestJSON(t, intentTestPlan())
		f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			if n != 1 || !req.IntentFormat || len(req.Tools) > 0 {
				t.Fatal("unapproved execution model invoked")
			}
			return processorTestResult(n, planned), nil
		}
		f.run(t)
		row, _, _ := f.repo.snapshot()
		if row.Run.ErrorCode != model.AgentImageConfirmationRequired || row.Run.Status != model.AgentRunStatusRetryWaiting || row.Request.ImageApproval != nil {
			t.Fatal("plan bypassed consent", row.Run.ErrorCode)
		}
		want := model.AgentRunStatusFailed
		if cancel {
			if _, err := f.repo.Cancel(context.Background(), row.Run.UserID, row.Run.TaskNo); err != nil {
				t.Fatal(err)
			}
			want = model.AgentRunStatusCancelled
		}
		// The in-memory lease fixture advances directly to the next due claim.
		f.run(t)
		row, _, _ = f.repo.snapshot()
		if row.Run.Status != want || f.responder.calls.Load() != 1 || !cancel && row.Run.ErrorCode != "image_confirmation_expired" {
			t.Fatal("unsafe recovery", row.Run.Status, row.Run.ErrorCode)
		}
	}
}
