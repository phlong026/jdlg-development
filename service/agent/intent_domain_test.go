package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"service/model"
)

func TestDomainSchemaAndArchivedPlans(t *testing.T) {
	schema := runIntentSchema()
	if !slices.Contains(schema["required"].([]string), "domain") {
		t.Fatal("new planner responses must distinguish architecture from general tasks")
	}
	plan := intentTestPlan()
	old := intentTestJSON(t, plan)
	if _, err := parseRunIntent(old); err != nil {
		t.Fatalf("old frozen proposal: %v", err)
	}
	plan.Domain = "architecture"
	full := intentTestJSON(t, plan)
	if _, err := parseRunIntent(full); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(full, `"architecture"`, `"external"`, 1),
		strings.Replace(full, `"architecture"`, `""`, 1),
		strings.Replace(full, `"architecture"`, `null`, 1),
		strings.Replace(full, `"domain"`, `"scene"`, 1),
	} {
		if _, err := parseRunIntent(bad); err == nil {
			t.Errorf("accepted invalid plan: %s", bad)
		}
	}
}

func TestDomainIntentDoesNotGrantDesignToolsForText(t *testing.T) {
	for _, tc := range []struct{ domain, action string }{
		{"general", "generate"}, {"general", "revise"}, {"architecture", "analyze"}, {"architecture", "generate"},
	} {
		t.Run(tc.domain+"_"+tc.action, func(t *testing.T) {
			s := &RunExecutionContext{Version: 2, RequestPurpose: runPurposeExecution, DesignPolicy: true, Tools: extendedFrozenTools(), Attachments: []RunAttachmentRef{{ID: "att_" + strings.Repeat("1", 32), Kind: "pdf"}}}
			p := model.AgentIntentPlan{Domain: tc.domain, Action: tc.action, Workflow: "general", Scope: "unspecified", ExpectedOutput: "text"}
			r, err := resolveRunIntent(p, s)
			if err != nil || r.Decision != "answer" {
				t.Fatalf("text intent: %+v %v", r, err)
			}
			s.Intent = r
			if err := validateRunIntentContext(s); err != nil {
				t.Fatal(err)
			}
			x := &runProcessorExecution{state: s}
			for _, name := range []string{"generate_image", "save_section", "build_document", "create_style"} {
				if x.canOffer(name) {
					t.Errorf("%s offered on text turn", name)
				}
			}
			if !x.canOffer("read_document") || x.canOffer("analyze_plan") != (tc.domain == "architecture") {
				t.Fatal("wrong PDF tool selection")
			}
			instructions := runExecutionInstructions(s)
			if !strings.Contains(instructions, "甲第AI助手") {
				t.Fatal("assistant identity differs from the chat header")
			}
			if strings.Contains(instructions, "同一个任务的房间效果图") || strings.Contains(instructions, "轮最多生成") || strings.Contains(instructions, "动线") != (tc.domain == "architecture") {
				t.Fatalf("wrong instructions: %s", instructions)
			}
			raw, _ := json.Marshal(r)
			if _, err := model.ParseAgentIntentRecord(string(raw)); err != nil {
				t.Fatal(err)
			}
			r.Decision = "execute"
			if model.ValidateAgentIntentRecord(*r) == nil {
				t.Error("non-image text granted execution")
			}
		})
	}
}

func TestDomainEverydayPromptsDoNotReopenBooklet(t *testing.T) {
	st := &model.AgentTaskState{}
	image := "art_" + strings.Repeat("7", 32)
	g := designGoal{Version: 4, LastRun: 5, Intent: model.AgentIntentPlan{Workflow: "design_document", Domain: "architecture", Action: "generate", ExpectedOutput: "pdf", Scope: "all"}, Items: []DesignTarget{{ID: "D1P1R1", ArtifactID: image}}}
	if err := g.store(st); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ prompt, source string }{
		{"给我一份活动方案草稿", ""}, {"选择 第二版标题", ""}, {"再把文案改短一点", image}, {"帮我写一份营销方案初稿", ""},
		{"选择 DeepSeek API", ""}, {"确认报价 简短文案", ""}, {"采用 D1P1 和整合标题", ""},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			s := &RunExecutionContext{DesignPolicy: true, PreviousRunID: 5, Prompt: tc.prompt, SourceArtifactID: tc.source}
			x := &runProcessorExecution{p: &RunProcessor{Tasks: &taskStateFake{state: st}}, lease: &runProcessorLease{}, state: s}
			x.lease.claim.Run.ID = 6
			plan := model.AgentIntentPlan{Domain: "general", Action: "revise", ExpectedOutput: "text", Workflow: "general", Scope: "unspecified"}
			got, err := x.designIntent(context.Background(), plan)
			if err != nil || got.Workflow != "general" || s.DesignDraft || s.DesignVersion != 0 || s.RevisionTarget != "" {
				t.Fatalf("text hijacked by design: %+v %v", got, err)
			}
			record, err := resolveRunIntent(got, s)
			if err != nil || record.Decision != "answer" {
				t.Fatalf("wanted a text reply: %+v %v", record, err)
			}
		})
	}
}

func TestDomainPosterCannotResumePaidBuildingBatch(t *testing.T) {
	st := &model.AgentTaskState{}
	old := model.AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "room_render", Scope: "all", ExpectedOutput: "image"}
	g := designGoal{Version: 1, LastRun: 2, Intent: old, Quote: designQuote{Code: "3a79ce2ab0", ApprovedRun: 2}, Items: []DesignTarget{{ID: "D1P1R1"}}}
	if err := g.store(st); err != nil {
		t.Fatal(err)
	}
	s := &RunExecutionContext{DesignPolicy: true, PreviousRunID: 3, Prompt: "继续出图"}
	x := &runProcessorExecution{p: &RunProcessor{Tasks: &taskStateFake{state: st}}, lease: &runProcessorLease{}, state: s}
	x.lease.claim.Run.ID = 4
	poster := intentTestPlan()
	poster.Domain, poster.Target = "general", "读书会海报"
	got, err := x.designIntent(context.Background(), poster)
	if err != nil || got.Action != "clarify" || s.DesignVersion != 0 {
		t.Fatalf("ambiguous cross-topic drawing: %+v %v", got, err)
	}
	s.Prompt = "继续建筑出图"
	got, err = x.designIntent(context.Background(), poster)
	if err != nil || got.Workflow != old.Workflow || s.DesignVersion != 1 || !g.authorize(s.Prompt, 4, nil) || !g.allowsDrawing(4) {
		t.Fatalf("explicit architectural resume: %+v %v", got, err)
	}
}
func TestDomainMissingStyleOnlyResumesAdjacentDesign(t *testing.T) {
	st := &model.AgentTaskState{}
	old := model.AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "room_render", Scope: "all", ExpectedOutput: "image", ReuseStyle: true}
	g := designGoal{Version: 2, LastRun: 2, Intent: old}
	if err := g.store(st); err != nil {
		t.Fatal(err)
	}
	s := &RunExecutionContext{DesignPolicy: true, PreviousRunID: 2, Prompt: "风格 新宋式"}
	x := &runProcessorExecution{p: &RunProcessor{Tasks: &taskStateFake{state: st}}, lease: &runProcessorLease{}, state: s}
	x.lease.claim.Run.ID = 3
	reply := model.AgentIntentPlan{Domain: "general", Action: "analyze", Workflow: "general", Scope: "unspecified", ExpectedOutput: "text"}
	got, err := x.designIntent(context.Background(), reply)
	if err != nil || got.Style != "新宋式" || s.DesignVersion != 2 {
		t.Fatalf("adjacent reply lost requested style: %+v %v", got, err)
	}
	s.DesignVersion, s.PreviousRunID = 0, 3
	x.lease.claim.Run.ID = 4
	got, err = x.designIntent(context.Background(), reply)
	if err != nil || got.Domain != "general" || s.DesignVersion != 0 {
		t.Fatal("unrelated style resumed design")
	}
}

func TestDomainAmbiguousRequestsNeverStartPaidTools(t *testing.T) {
	_, _, s := runCipherFixture(t)
	s.SourceArtifactID = ""
	for _, p := range []model.AgentIntentPlan{
		{Domain: "general", Workflow: "general", Action: "generate", Scope: "unspecified", ExpectedOutput: "text", MissingInputs: []string{"原文"}},
		{Domain: "general", Workflow: "room_render", Action: "generate", Scope: "all", ExpectedOutput: "image"},
		{Domain: "general", Workflow: "unknown", Action: "clarify", Scope: "unspecified", ExpectedOutput: "unknown"},
		{Domain: "architecture", Workflow: "floorplan_color", Action: "generate", Scope: "all", ExpectedOutput: "text"},
	} {
		s.Tools = extendedFrozenTools()
		r, err := resolveRunIntent(p, s)
		if err != nil || r.Decision != "clarify" {
			t.Fatalf("ambiguous intent should clarify: %+v %v", r, err)
		}
		if p.Workflow == "unknown" && strings.Contains(r.Message, "效果图") {
			t.Error("assumed drawing in a general clarification")
		}
	}
}
