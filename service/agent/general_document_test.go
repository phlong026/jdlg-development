package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"service/model"
)

func generalReportPlan() model.AgentIntentPlan {
	p := intentTestPlan()
	p.Domain, p.Workflow, p.ExpectedOutput, p.ExpectedCount = "general", "general_document", "pdf", nil
	p.Target = "把上面的回访记录做成 PDF 周报"
	return p
}

func TestGeneralReportRoutingAndFrozenTools(t *testing.T) {
	_, _, s := runCipherFixture(t)
	s.Version, s.DesignPolicy, s.RequestPurpose, s.SourceArtifactID = 2, true, runPurposeExecution, ""
	s.Tools = freezeToolDefinitions(NewBuildReportTool(nil).Definitions())
	if !slices.Contains(EnabledToolNames(map[string]bool{"build_report": true}), "build_report") || slices.Contains(EnabledToolNames(nil), "build_report") {
		t.Error("report enablement ignored")
	}
	schema, _ := json.Marshal(runIntentSchema())
	if !strings.Contains(string(schema), "general_document") || !strings.Contains(runIntentInstructions, "general_document") {
		t.Error("planner missing report goal")
	}
	for _, tc := range []struct {
		name, want string
		edit       func(*model.AgentIntentPlan, *RunExecutionContext)
	}{
		{"ready", "execute", func(*model.AgentIntentPlan, *RunExecutionContext) {}},
		{"revise text", "execute", func(p *model.AgentIntentPlan, _ *RunExecutionContext) { p.Action = "revise" }},
		{"revise without original", "clarify", func(p *model.AgentIntentPlan, s *RunExecutionContext) {
			p.Action, s.Prompt, s.Attachments = "revise", "只改上一份 PDF 第三节，其余数字不变", nil
			s.History = []RunHistoryMessage{{Role: "assistant", Text: "已生成《门店周报》，点击下方 PDF 卡片打开。"}}
		}},
		{"revise visible text", "execute", func(p *model.AgentIntentPlan, s *RunExecutionContext) {
			p.Action, s.Prompt, s.Attachments = "revise", "把刚才的周报改成正式版并导出 PDF", nil
			s.History = []RunHistoryMessage{{Role: "assistant", Text: "本周到店 10 组，签约 3 组。下周回访其余 7 组。"}}
		}},
		{"missing data", "clarify", func(p *model.AgentIntentPlan, _ *RunExecutionContext) { p.MissingInputs = []string{"报告主题"} }},
		{"wrong output", "clarify", func(p *model.AgentIntentPlan, _ *RunExecutionContext) { p.ExpectedOutput = "image" }},
		{"conflicting domain", "clarify", func(p *model.AgentIntentPlan, _ *RunExecutionContext) { p.Domain = "architecture" }},
		{"disabled", "unsupported", func(_ *model.AgentIntentPlan, s *RunExecutionContext) { s.Tools = extendedFrozenTools() }},
		{"model without tools", "unsupported", func(_ *model.AgentIntentPlan, s *RunExecutionContext) { s.Selection.Capabilities = []string{"text"} }},
		{"two files", "clarify", func(p *model.AgentIntentPlan, _ *RunExecutionContext) { n := int64(2); p.ExpectedCount = &n }},
		{"selected image", "clarify", func(_ *model.AgentIntentPlan, s *RunExecutionContext) {
			s.SourceArtifactID = "art_" + strings.Repeat("a", 32)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, p := *s, generalReportPlan()
			tc.edit(&p, &state)
			r, err := resolveRunIntent(p, &state)
			if err != nil || r.Decision != tc.want {
				t.Fatalf("decision: %+v, err=%v", r, err)
			}
			if tc.want != "execute" {
				return
			}
			state.Intent = r
			if err := validateRunIntentContext(&state); err != nil {
				t.Fatal(err)
			}
			x := runProcessorExecution{state: &state}
			for _, name := range []string{"generate_image", "build_document", "save_section", "search_project_notes", "read_document", "build_report"} {
				if x.canOffer(name) != (name == "build_report") {
					t.Fatalf("unexpected permission for %s", name)
				}
			}
			state.Tools = extendedFrozenTools()
			if validateRunIntentContext(&state) == nil {
				t.Fatal("checkpoint executed with missing tool")
			}
		})
	}
}

func TestGeneralReportOutputPreference(t *testing.T) {
	for _, prompt := range []string{"报告只要文字，不配图，请生成 PDF", "不要导出 Excel，请导出 PDF", "不生成图片，整理成 PDF", "只要文字版 PDF", "不要 PDF 封面，导出 PDF"} {
		if reportTextOnly(prompt) {
			t.Errorf("lost PDF request %q", prompt)
		}
	}
	for _, prompt := range []string{"先给我大纲，先不要生成 PDF", "请只列提纲", "这份报告先别导出", "周报不要导出 PDF", "只要文字，不需要 PDF 文件"} {
		if !reportTextOnly(prompt) {
			t.Errorf("lost text-only preference %q", prompt)
		}
	}
}

func TestGeneralReportExecutionNeedsPublishedFile(t *testing.T) {
	for _, tc := range []string{"success", "text_only", "failed", "invalid_then_fixed", "recover_publication", "two_calls", "read_only", "no_pictures"} {
		t.Run(tc, func(t *testing.T) {
			registry := NewToolRegistry()
			renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4 fixture")}
			tool := NewBuildReportTool(renderer)
			var doc *model.AgentDocument
			published := 0
			tool.FindPublished = func(_ context.Context, uid, cid, rid int64) (*model.AgentDocument, error) {
				if doc == nil {
					return nil, model.ErrAgentDocumentNotFound
				}
				return doc, nil
			}
			tool.Publish = func(_ context.Context, in ToolInvocation, _ []byte, title string) (*model.AgentDocument, error) {
				if in.Tasks != nil {
					t.Fatal("general report updated the design task")
				}
				published++
				if tc == "failed" {
					return nil, errors.New("offline")
				}
				r := in.Claim.Run
				doc = &model.AgentDocument{DocumentNo: "doc_" + repeatHex('a'), UserID: r.UserID, ConversationID: r.ConversationID, RunID: r.ID, Title: title, VersionNo: 2}
				return doc, nil
			}
			designTestRegister(t, registry, tool, BuildReportToolSpec())
			designTestRegister(t, registry, NewBuildDocumentTool(nil), BuildDocumentToolSpec())
			old := proposalTestState()
			saved := string(old.Document)
			f := designTestTurn(t, registry, &taskStateFake{state: old}, newInternalAssetsFake(), 111, "把刚才的记录整理成一份可下载的工作周报 PDF")
			designTestPDF(t, f, registry)
			registry.Enable("build_report", "build_document", "read_document")
			f.editState(t, func(r *model.AgentRunRecord, s *RunExecutionContext) {
				s.History = []RunHistoryMessage{{Role: "user", Text: "本周完成 3 项回访。"}}
				if tc == "read_only" {
					s.Prompt = "只给我大纲，先不要生成PDF"
					r.Run.UserPrompt = s.Prompt
				}
				if tc == "no_pictures" {
					s.Prompt = "不生成图片，整理成 PDF"
					r.Run.UserPrompt = s.Prompt
				}
			})
			f.p.ProjectContext = func(context.Context, int64, int64) (json.RawMessage, error) {
				return json.RawMessage(`{"note":"不相关的旧工程"}`), nil
			}
			f.responder.fn = func(_ context.Context, req ResponsesRequest, delta func(string) error, n int) (*ResponsesResult, error) {
				if n == 1 {
					return processorTestResult(n, intentTestJSON(t, generalReportPlan())), nil
				}
				names := registryToolNames(req.Tools)
				if tc == "read_only" {
					if slices.Contains(names, "build_report") {
						t.Fatal("explicit no-PDF instruction ignored")
					}
					return processorTestResult(n, "周报大纲"), nil
				}
				if n > 2 && tc != "invalid_then_fixed" {
					t.Fatalf("unneeded model request %d after publication or failure", n)
				}
				if !slices.Equal(names, []string{"build_report"}) || !strings.Contains(req.Instructions, "build_report") {
					t.Fatalf("wrong execution tools or instructions: %v", names)
				}
				raw, _ := json.Marshal(req.InputItems)
				if strings.Contains(string(raw), "不相关的旧工程") || strings.Contains(string(raw), "新宋式") || !strings.Contains(string(raw), "本周完成 3 项回访") || !strings.Contains(string(raw), "data:application/pdf;base64,") {
					t.Fatal("execution lost its files/history or leaked a design project")
				}
				if tc == "text_only" {
					_ = delta("假装已生成")
					return processorTestResult(n, "假装已生成"), nil
				}
				args := reportToolArgs
				if tc == "invalid_then_fixed" && n == 2 {
					args = strings.Replace(args, "summary", "body", 1)
				}
				out := processorTestCallResult(n, "build_report", args)
				if tc == "two_calls" {
					out.ToolCalls = append(out.ToolCalls, processorTestCallResult(n+1, "build_report", args).ToolCalls...)
				}
				return out, nil
			}
			if tc == "recover_publication" {
				injected := false
				f.repo.before = func(cp model.AgentRunCheckpoint, _ *RunExecutionContext) error {
					if !injected && cp.Status == model.AgentRunStatusFinalizing && doc != nil {
						injected = true
						return errors.New("lost checkpoint")
					}
					return nil
				}
				if _, err := f.p.RunOnce(context.Background()); err == nil || !injected {
					t.Fatalf("no publication to recover: %v", err)
				}
				f.repo.expire()
			}
			designTestRun(t, f)
			rec, text, _ := f.repo.snapshot()
			if string(old.Document) != saved {
				t.Fatal("changed design draft")
			}
			if tc == "read_only" {
				if rec.Run.Status != model.AgentRunStatusCompleted || published != 0 || text != "周报大纲" {
					t.Fatalf("outline: %s %q", rec.Run.Status, text)
				}
				return
			}
			if tc == "text_only" || tc == "failed" || tc == "two_calls" {
				if rec.Run.Status != model.AgentRunStatusFailed || doc != nil || strings.Contains(text, "已生成") {
					t.Fatalf("fabricated success: %s %q", rec.Run.Status, text)
				}
				return
			}
			if rec.Run.Status != model.AgentRunStatusCompleted || published != 1 || renderer.calls != 1 || !strings.Contains(text, "门店周报") || !strings.Contains(text, "PDF") {
				t.Fatalf("status=%s code=%s text=%q published=%d renders=%d", rec.Run.Status, rec.Run.ErrorCode, text, published, renderer.calls)
			}
		})
	}
}

func TestGeneralReportOnlyReturnsOwnRun(t *testing.T) {
	service, repo, _, _ := queryFixture()
	record := model.AgentIntentRecord{Version: 1, Decision: "execute", Plan: generalReportPlan()}
	raw, _ := json.Marshal(record)
	run := &repo.snapshot.Run
	run.DesignBriefJSON = string(raw)
	report := model.AgentDocument{DocumentNo: "doc_" + repeatHex('e'), UserID: run.UserID, ConversationID: run.ConversationID, RunID: run.ID, VersionNo: 1, Title: "周报", ObjectKey: "private.pdf", CoverObjectKey: "cover.png"}
	other := report
	other.RunID++
	other.DocumentNo = "doc_" + repeatHex('f')
	store := &queryDocumentsFixture{docs: []model.AgentDocument{other}, runDoc: &report}
	service.SetDocuments(store)
	view, err := service.RunSnapshot(context.Background(), run.UserID, run.TaskNo)
	if err != nil || len(view.Documents) != 1 || view.Documents[0].DocumentNo != report.DocumentNo || store.userID != 0 || store.findRun != run.ID {
		t.Fatalf("wrong report %+v: %v", view.Documents, err)
	}
	store.runDoc = &other
	view, err = service.RunSnapshot(context.Background(), run.UserID, run.TaskNo)
	if err != nil || len(view.Documents) != 0 {
		t.Fatalf("stale report: %v", view.Documents)
	}
}
