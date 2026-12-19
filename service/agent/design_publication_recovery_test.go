package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"service/model"
)

const publishedDesignNo = "doc_22222222222222222222222222222222"

// Exercise the real frozen tool registry, image ownership, task updates, usage journal and
// encrypted checkpoints. Only PDF rendering, persistence and the model are fixture doubles.
func publicationTurn(t *testing.T, workflow, prompt string, omitBuild bool) (*processorTestFixture, *taskStateFake, *proposalRenderFake) {
	t.Helper()
	tools, assets := NewToolRegistry(), newInternalAssetsFake()
	_, seed, _ := runCipherFixture(t)
	ref := analyseTestRef(t, assets, seed.Run.UserID, seed.Run.ConversationID)
	prior := intentTestPlan()
	prior.Domain, prior.Workflow, prior.ExpectedOutput, prior.Scope, prior.ExpectedCount, prior.Style = "architecture", workflow, "pdf", "all", nil, ""
	prior.PreserveStructure = true
	src, art := "att_"+strings.Repeat("a", 32), "art_"+strings.Repeat("1", 32)
	g := designGoal{Version: 3, LastRun: 7, Intent: prior, Sources: []string{src}, PageAssets: map[string]model.AgentInternalObject{"D1P1": ref},
		Items: []DesignTarget{{ID: "D1P1", Kind: "color_plan", Label: "一层彩平", Source: src, Page: 1, ArtifactID: art}}}
	tasks := &taskStateFake{state: proposalTestState()}
	if err := g.store(tasks.state); err != nil {
		t.Fatal(err)
	}
	render := &proposalRenderFake{pdf: []byte("%PDF-1.4 fixture")}
	book := NewBuildDocumentTool(render)
	book.AssetRoot, book.InternalAssets, book.Images = t.TempDir(), assets, &proposalImageReaderFake{data: map[string][]byte{art: thumbnailTestImage(t, 28, 24, "png")}}
	book.Publish = func(_ context.Context, in ToolInvocation, _ []byte, title string) (*model.AgentDocument, error) {
		if in.Claim.Run.ID != 8 || render.calls != 1 {
			t.Fatalf("unexpected publication for run %d after %d renders", in.Claim.Run.ID, render.calls)
		}
		return &model.AgentDocument{DocumentNo: publishedDesignNo, Title: title, VersionNo: 2}, nil
	}
	designTestRegister(t, tools, NewImageToolRuntime(&imageToolDrawFake{}, &imageToolArtifactFake{}), ImageToolSpec())
	designTestRegister(t, tools, NewReadDocumentTool(nil), ReadDocumentToolSpec())
	designTestRegister(t, tools, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
	designTestRegister(t, tools, NewSaveSectionTool(), SaveSectionToolSpec())
	designTestRegister(t, tools, book, BuildDocumentToolSpec())
	tools.Enable("generate_image", "read_document", "analyze_plan", "save_section", "build_document")
	f := designTestTurn(t, tools, tasks, assets, 8, prompt)
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if req.IntentFormat {
			return processorTestResult(n, intentTestJSON(t, intentTestPlan())), nil
		}
		if n > 2 {
			return nil, errors.New("provider unavailable after last turn")
		}
		if omitBuild {
			return processorTestResult(n, "没有实际文件的模型答复"), nil
		}
		return processorTestCallResult(n, "build_document", `{"title":"住宅设计","subtitle":null,"date":null}`), nil
	}
	return f, tasks, render
}

func checkPublication(t *testing.T, f *processorTestFixture, render *proposalRenderFake, workflow string) {
	t.Helper()
	r, text, _ := f.repo.snapshot()
	_, usage := f.usage.snapshot()
	last := f.repo.checkpoints[len(f.repo.checkpoints)-1]
	var g designGoal
	if r.Run.Status != model.AgentRunStatusCompleted || json.Unmarshal(last.DesignReceipt, &g) != nil || g.Document != publishedDesignNo || g.Version != 3 || g.LastRun != 8 || g.Intent.Workflow != workflow || !strings.Contains(text, "已生成") || strings.Contains(text, "没有实际文件") {
		t.Fatalf("missing current PDF receipt: status=%s error=%s message=%s document=%s renders=%d requests=%d", r.Run.Status, r.Run.ErrorCode, text, g.Document, render.calls, f.responder.calls.Load())
	}
	if render.calls != 1 || f.responder.calls.Load() != 2 || len(usage) != 2 || f.repo.steps["build_document_1"].Status != "completed" {
		t.Fatalf("renders=%d requests=%d usage=%d steps=%+v", render.calls, f.responder.calls.Load(), len(usage), f.repo.steps)
	}
}

func TestDesignPublicationNoPostBuildModel(t *testing.T) {
	for _, workflow := range []string{"design_document", "floorplan_color"} {
		t.Run(workflow, func(t *testing.T) {
			f, _, render := publicationTurn(t, workflow, "更新方案册", false)
			designTestRun(t, f)
			checkPublication(t, f, render, workflow)
		})
	}
}

func TestDesignPublicationResumeOnlyMatchingReceipt(t *testing.T) {
	for _, mode := range []string{"matching", "local_dispatch", "wrong_execution", "changed_version", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			f, tasks, render := publicationTurn(t, "design_document", "更新方案册", mode == "local_dispatch")
			injected := false
			f.repo.before = func(cp model.AgentRunCheckpoint, s *RunExecutionContext) error {
				if cp.Status == model.AgentRunStatusFinalizing && s.Phase == RunPhaseModelReady {
					injected = true
					return errors.New("stopped before receipt")
				}
				return nil
			}
			if _, err := f.p.RunOnce(context.Background()); err == nil || !injected || render.calls != 1 {
				t.Fatalf("missing interruption after publication: %v, renders=%d", err, render.calls)
			}
			f.repo.expire()
			f.repo.before = nil
			f.p.catalog, f.p.usage, f.p.tools = nil, nil, nil
			g, err := loadDesignGoal(tasks.state)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "wrong_execution":
				g.DocumentCall = runToolExecutionID(7, "call_2")
			case "changed_version":
				g.Version++
			case "cancelled":
				f.repo.record.Run.CancelRequested = true
			}
			if err := g.store(tasks.state); err != nil {
				t.Fatal(err)
			}
			designTestRun(t, f)
			if mode == "matching" || mode == "local_dispatch" {
				checkPublication(t, f, render, "design_document")
				return
			}
			r, msg, _ := f.repo.snapshot()
			want := model.AgentRunStatusFailed
			if mode == "cancelled" {
				want = model.AgentRunStatusCancelled
			}
			if r.Run.Status != want || strings.Contains(msg, "已生成") || render.calls != 1 || f.responder.calls.Load() != 2 {
				t.Fatalf("invalid recovery: %s %s", r.Run.Status, msg)
			}
		})
	}
}

func TestDesignPublicationCompletesOmittedBuild(t *testing.T) {
	for _, workflow := range []string{"design_document", "floorplan_color"} {
		t.Run(workflow, func(t *testing.T) {
			f, _, render := publicationTurn(t, workflow, "更新方案册", true)
			designTestRun(t, f)
			checkPublication(t, f, render, workflow)
		})
	}
}

func TestDesignPublicationOmittedBuildGuards(t *testing.T) {
	for _, mode := range []string{"missing_sections", "draft", "model_budget", "refusal", "previous_booklet", "failed_render"} {
		t.Run(mode, func(t *testing.T) {
			prompt := "更新方案册"
			if mode == "draft" {
				prompt = "先给我一份方案册草稿"
			}
			f, tasks, render := publicationTurn(t, "design_document", prompt, true)
			switch mode {
			case "missing_sections":
				tasks.state.Document = nil
			case "model_budget":
				t.Setenv("AGENT_RUN_MAX_MODEL_REQUESTS", "2")
			case "refusal":
				reply := f.responder.fn
				f.responder.fn = func(ctx context.Context, req ResponsesRequest, delta func(string) error, n int) (*ResponsesResult, error) {
					r, err := reply(ctx, req, delta, n)
					if n == 2 {
						r.Refused = true
					}
					return r, err
				}
			case "previous_booklet":
				g, err := loadDesignGoal(tasks.state)
				if err != nil {
					t.Fatal(err)
				}
				g.Document, g.DocumentCall = "doc_"+strings.Repeat("a", 32), runToolExecutionID(7, "call_2")
				if err := g.store(tasks.state); err != nil {
					t.Fatal(err)
				}
			case "failed_render":
				render.err = errors.New("rendering failed")
			}
			designTestRun(t, f)
			r, msg, _ := f.repo.snapshot()
			if mode == "failed_render" {
				if render.calls != 1 || r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != "document_unavailable" || strings.Contains(msg, "已生成") || f.responder.calls.Load() != 2 {
					t.Fatalf("failed publication: renders=%d requests=%d status=%s code=%s message=%s", render.calls, f.responder.calls.Load(), r.Run.Status, r.Run.ErrorCode, msg)
				}
			} else if render.calls != 0 || f.responder.calls.Load() > 2 {
				t.Fatalf("unexpected automatic publication: renders=%d requests=%d", render.calls, f.responder.calls.Load())
			}
		})
	}
}

func TestDesignPublicationRespectsToolBudgetAndPriorFailure(t *testing.T) {
	for _, mode := range []string{"after_section", "tool_budget", "failed_build"} {
		t.Run(mode, func(t *testing.T) {
			f, tasks, render := publicationTurn(t, "design_document", "更新方案册", true)
			if mode == "tool_budget" {
				t.Setenv("AGENT_RUN_MAX_TOOL_CALLS", "1")
			}
			reply := f.responder.fn
			f.responder.fn = func(ctx context.Context, req ResponsesRequest, delta func(string) error, n int) (*ResponsesResult, error) {
				switch n {
				case 1:
					return reply(ctx, req, delta, n)
				case 2:
					if mode == "failed_build" {
						render.err = errors.New("render rejected")
						return processorTestCallResult(n, "build_document", `{"title":"住宅设计","subtitle":null,"date":null}`), nil
					}
					return processorTestCallResult(n, "save_section", `{"kind":"concept","title":"设计理念","content":"统一空间留白。"}`), nil
				case 3:
					render.err = nil
					return processorTestResult(n, "没有实际文件的模型答复"), nil
				}
				return nil, errors.New("unexpected extra provider request")
			}
			designTestRun(t, f)
			g, err := loadDesignGoal(tasks.state)
			if err != nil {
				t.Fatal(err)
			}
			r, msg, _ := f.repo.snapshot()
			if f.responder.calls.Load() != 3 || strings.Contains(msg, "没有实际文件") {
				t.Fatalf("calls=%d message=%s", f.responder.calls.Load(), msg)
			}
			switch mode {
			case "after_section":
				if render.calls != 1 || g.Document != publishedDesignNo || r.Run.Status != model.AgentRunStatusCompleted || f.repo.steps["build_document_2"].Status != "completed" {
					t.Fatalf("missing booklet: %d %+v", render.calls, r.Run.Status)
				}
			case "tool_budget":
				if render.calls != 0 || g.Document != "" || f.repo.steps["save_section_1"].Status != "completed" {
					t.Fatalf("exceeded tool budget: %d %+v", render.calls, f.repo.steps)
				}
			case "failed_build":
				if render.calls != 1 || g.Document != "" || r.Run.Status != model.AgentRunStatusFailed {
					t.Fatalf("retried failed build: %d %+v", render.calls, r.Run.Status)
				}
			}
		})
	}
}
