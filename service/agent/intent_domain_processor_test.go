package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"service/model"
)

func TestIntentDomainProcessorKeepsWritingAndConsultationSeparateFromDrawing(t *testing.T) {
	registry, assets := NewToolRegistry(), newInternalAssetsFake()
	var draws []string
	designTestRegister(t, registry, registryTestLeaf(ImageToolDefinition(), &draws), ImageToolSpec())
	designTestRegister(t, registry, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
	registry.Enable("generate_image", "analyze_plan")
	tasks := &taskStateFake{state: &model.AgentTaskState{}}
	goal := designGoal{Version: 99, LastRun: 100, Intent: model.AgentIntentPlan{Action: "generate", Workflow: "room_render", Scope: "all"},
		Quote: designQuote{Code: "quoted", Unit: 5, IssuedRun: 99, ApprovedRun: 100}}
	goal.Items, _ = goal.selectTargets([]designPage{designFixturePage(1, "一层", 4)})
	goal.Items[0].ArtifactID = "art_" + strings.Repeat("1", 32)
	if err := goal.store(tasks.state); err != nil {
		t.Fatal(err)
	}
	before := string(tasks.state.Goal)
	history := []RunHistoryMessage{{Role: "user", Text: "给别墅每个房间出图"}, {Role: "assistant", Text: "已完成一张，回复继续可接着出图。"}}
	const draft = "院子里有风，客厅里有光。"
	for i, tc := range []struct{ prompt, domain, action, reply string }{
		{"帮我给这栋别墅写一条朋友圈文案", "general", "generate", draft},
		{"再改短一点", "general", "revise", "有风，有光。"},
		{"只分析户型，先别画", "architecture", "generate", "先看入户与客厅的动线。"},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			f := designTestTurn(t, registry, tasks, assets, int64(101+i), tc.prompt)
			f.editState(t, func(_ *model.AgentRunRecord, s *RunExecutionContext) { s.History = history })
			plan := intentTestPlan()
			plan.Target, plan.Action, plan.Domain = tc.prompt, tc.action, tc.domain
			if tc.domain == "general" {
				plan.Workflow, plan.ExpectedOutput, plan.ExpectedCount = "general", "text", nil
			} else {
				// The planner mistakes a read-only floor plan consultation for a paid drawing request.
				plan.Workflow = "room_render"
			}
			f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
				if slices.Contains(registryToolNames(req.Tools), "generate_image") {
					t.Fatal("drawing offered for a text-only turn")
				}
				if n == 1 {
					return processorTestResult(n, intentTestJSON(t, plan)), nil
				}
				contains := func(text string) bool {
					return slices.ContainsFunc(req.InputItems, func(item json.RawMessage) bool {
						return strings.Contains(string(item), text)
					})
				}
				if tc.domain == "general" && contains(strings.TrimSpace(taskProgressPrefix)) {
					t.Fatal("general writing received the old design task checklist")
				}
				if tc.action == "revise" && !contains(draft) {
					t.Fatal("copy revision lost the previous written answer")
				}
				return processorTestResult(n, tc.reply), nil
			}
			designTestRun(t, f)
			r, text, _ := f.repo.snapshot()
			if r.Run.Status != model.AgentRunStatusCompleted || text != tc.reply {
				t.Fatalf("status=%s code=%s reply=%q", r.Run.Status, r.Run.ErrorCode, text)
			}
			record, err := model.ParseAgentIntentRecord(r.Run.DesignBriefJSON)
			if err != nil || record.Decision != "answer" || record.Plan.ExpectedOutput != "text" || record.Plan.Domain != tc.domain {
				t.Fatalf("wrong reply domain or decision: %s, err=%v", r.Run.DesignBriefJSON, err)
			}
			if len(draws) != 0 || string(tasks.state.Goal) != before {
				t.Fatalf("text turn changed the previously approved design or invoked drawing: %v", draws)
			}
		})
		history = append(history, RunHistoryMessage{Role: "user", Text: tc.prompt}, RunHistoryMessage{Role: "assistant", Text: tc.reply})
	}
}
