package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"service/component"
	"service/model"
)

// Each turn gets a fresh processor and encrypted Run. Only conversation
// progress, page storage and the simulated children survive between turns.
func designTestTurn(t *testing.T, tools *ToolRegistry, tasks *taskStateFake, assets *internalAssetsFake, id int64, prompt string) *processorTestFixture {
	t.Helper()
	f := newProcessorTestFixture(t, tools)
	f.editState(t, func(record *model.AgentRunRecord, state *RunExecutionContext) {
		record.Run.ID, record.Run.TaskNo, record.Run.UserPrompt = id, fmt.Sprintf("run_%032x", id), prompt
		state.Version, state.RequestPurpose, state.DesignPolicy, state.Prompt = 2, runPurposePlanning, true, prompt
		state.PreviousRunID = id - 1
	})
	f.p.Tasks, f.p.Assets = tasks, assets
	f.p.DesignPrice = func(context.Context, string) (int64, error) { return 5, nil }
	return f
}

// Capture run and checkpoint details with the failure to make protocol regressions diagnosable.
func designTestRun(t *testing.T, f *processorTestFixture) {
	t.Helper()
	if claimed, err := f.p.RunOnce(context.Background()); !claimed || err != nil {
		rec, msg, _ := f.repo.snapshot()
		s, decode := f.cipher.Open(rec)
		if decode != nil {
			t.Fatalf("run %d failed: %#v checkpoint=%s/%s decode=%v", rec.Run.ID, err, rec.Run.Status, rec.Run.CurrentStage, decode)
		}
		t.Fatalf("run %d failed: %#v checkpoint=%s/%s phase=%s request=%d tool=%d logs=%s", rec.Run.ID, err, rec.Run.Status, rec.Run.CurrentStage, s.Phase, s.RequestSeq, s.ToolCount, msg)
	}
}

func designTestRegister(t *testing.T, registry *ToolRegistry, tool Tool, spec ToolSpec) {
	t.Helper()
	if err := registry.Register(tool, spec); err != nil {
		t.Fatalf("register %s: %v", tool.Definitions()[0].Name, err)
	}
}

func designTestPDF(t *testing.T, f *processorTestFixture, registry *ToolRegistry) string {
	t.Helper()
	withAttachment(t, f, attachmentTestPDF, "户型.pdf", "application/pdf", "pdf")
	reader := NewReadDocumentTool(&readDocumentFake{pages: []component.PDFPageSize{{Width: 800, Height: 600}},
		render: map[int][]byte{1: thumbnailTestImage(t, 32, 24, "png")}})
	reader.PDF = f.p.files.Read
	designTestRegister(t, registry, reader, ReadDocumentToolSpec())
	return f.state(t).Attachments[0].ID
}

// Decode the actual paired tool output seen by the provider. Reading the
// service's in-memory task store here would conceal a lost replay result.
func designTestPage(t *testing.T, req ResponsesRequest, callID string) readDocumentPage {
	t.Helper()
	for _, raw := range req.InputItems {
		var item struct {
			Type, Output string
			CallID       string `json:"call_id"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Fatal(err)
		}
		if item.Type != "function_call_output" || item.CallID != callID {
			continue
		}
		var doc readDocumentOutput
		if err := json.Unmarshal([]byte(item.Output), &doc); err != nil || len(doc.Pages) != 1 || doc.Pages[0].Reference.SHA256 == "" {
			t.Fatalf("page %s: %s", callID, item.Output)
		}
		return doc.Pages[0]
	}
	t.Fatalf("missing paired page output %s", callID)
	return readDocumentPage{}
}

func TestDesignProcessorAnalysisOnlyDoesNotReachDrawingTool(t *testing.T) {
	for _, action := range []string{"analyze", "generate"} {
		t.Run(action, func(t *testing.T) {
			registry := NewToolRegistry()
			var reached []string
			designTestRegister(t, registry, registryTestLeaf(ImageToolDefinition(), &reached), ImageToolSpec())
			designTestRegister(t, registry, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
			tasks := &taskStateFake{}
			f := designTestTurn(t, registry, tasks, newInternalAssetsFake(), 101, "只看户型，先别画")
			id := designTestPDF(t, f, registry)
			registry.Enable("read_document", "analyze_plan", "generate_image")
			f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
				switch n {
				case 1:
					plan := intentTestPlan()
					plan.Action, plan.Workflow, plan.ExpectedOutput, plan.AnalysisOnly = "analyze", "general", "text", true
					if action == "generate" {
						plan.Action, plan.Workflow, plan.ExpectedOutput, plan.AnalysisOnly = "generate", "image", "image", false
						one := int64(1)
						plan.ExpectedCount = &one
					}
					plan.AttachmentIDs = []string{id}
					return processorTestResult(n, intentTestJSON(t, plan)), nil
				case 2:
					names := registryToolNames(req.Tools)
					if !slices.Contains(names, "read_document") || slices.Contains(names, "generate_image") {
						t.Fatalf("analysis tools: %v", names)
					}
					return processorTestCallResult(n, "read_document", string(readDocumentArgs(t, id, "[1]"))), nil
				default:
					designTestPage(t, req, "call_2")
					return processorTestResult(n, "已经读取一页户型图。"), nil
				}
			}
			designTestRun(t, f)
			r, text, _ := f.repo.snapshot()
			if r.Run.Status != model.AgentRunStatusCompleted || !strings.Contains(text, "读取一页") || len(reached) != 0 || tasks.state == nil || len(tasks.state.Plan) == 0 {
				t.Fatalf("analysis status=%s code=%s text=%q drawn=%v", r.Run.Status, r.Run.ErrorCode, text, reached)
			}
		})
	}
}

type designTestArtifacts struct{}

// Simulate only the user's explicit acceptance in this in-memory fixture.
// The transactional endpoint, idempotence and balance checks run in MySQL.
func acceptDesignTestImage(t *testing.T, f *processorTestFixture, unit int64) {
	t.Helper()
	f.editState(t, func(r *model.AgentRunRecord, s *RunExecutionContext) {
		if r.Run.Status != model.AgentRunStatusRetryWaiting || r.Run.ErrorCode != model.AgentImageConfirmationRequired ||
			s.Intent == nil || s.Intent.ImageQuote == nil || s.Intent.ImageQuote.Count != 1 || s.Intent.ImageQuote.UnitStones != unit ||
			!s.Intent.ImageQuote.Matches(r.Run.UserID, r.Run.TaskNo, s.Intent) || r.Request.ImageApproval != nil {
			t.Fatalf("missing original task confirmation: %s/%s", r.Run.Status, r.Run.ErrorCode)
		}
		r.Request.ImageApproval = s.Intent.ImageQuote
		r.Run.Status, r.Run.ErrorCode, r.Run.ErrorMessage = model.AgentRunStatusUnderstanding, "", ""
	})
}

func TestDesignProcessorSingleImageBudgetWithSearchEnabled(t *testing.T) {
	registry := NewToolRegistry()
	draw := &imageToolDrawFake{status: "success"}
	designTestRegister(t, registry, NewImageToolRuntime(draw, &imageToolArtifactFake{}), ImageToolSpec())
	designTestRegister(t, registry, NewSearchTemplatesTool(nil), SearchTemplatesToolSpec())
	registry.Enable("generate_image", "search_templates")
	f := designTestTurn(t, registry, &taskStateFake{}, newInternalAssetsFake(), 108, "只画一张别墅效果图")
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if n == 1 {
			plan := intentTestPlan()
			plan.PreserveStructure = true
			return processorTestResult(n, intentTestJSON(t, plan)), nil
		}
		if n == 2 && !slices.Contains(registryToolNames(req.Tools), "search_templates") {
			t.Fatal("expected search-enabled image workflow")
		}
		return processorTestCallResult(n, "generate_image", imageToolTestArgs), nil
	}
	designTestRun(t, f)
	if draw.createCalls != 0 {
		t.Fatal("search-enabled draw started before confirmation")
	}
	acceptDesignTestImage(t, f, 7)
	designTestRun(t, f)
	r, _, _ := f.repo.snapshot()
	if r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != "protocol_error" || draw.createCalls != 1 || draw.newTasks != 1 {
		t.Fatalf("second draw status=%s code=%s creates=%d tasks=%d", r.Run.Status, r.Run.ErrorCode, draw.createCalls, draw.newTasks)
	}
}

func (designTestArtifacts) EnsureFromChild(ctx context.Context, in model.AgentArtifactEnsureInput) ([]model.AgentArtifactRecord, error) {
	records, err := (&imageToolArtifactFake{}).EnsureFromChild(ctx, in)
	records[0].Artifact.ArtifactNo = "art_" + in.Guard.ExecutionID[len("tool_"):len("tool_")+32]
	return records, err
}

func TestDesignProcessorQuoteDrawThreeAndResume(t *testing.T) {
	tasks, assets, registry := &taskStateFake{}, newInternalAssetsFake(), NewToolRegistry()
	children := map[string]*imageToolDrawFake{}
	imageTool := &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{ImageToolDefinition()}}, advance: func(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
		target := in.DesignTarget
		if target == nil || target.UnitStones != 5 || target.Reference.SHA256 == "" {
			t.Fatalf("draw has no quoted target: %+v", target)
		}
		key := target.ID
		if in.SourceArtifactID != "" {
			key += "/edit"
		}
		child := children[key]
		if child == nil {
			child = &imageToolDrawFake{status: "success", loseReply: len(children) == 0}
			children[key] = child
		}
		return NewImageToolRuntime(child, designTestArtifacts{}).Advance(ctx, in)
	}}
	designTestRegister(t, registry, imageTool, ImageToolSpec())
	designTestRegister(t, registry, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
	designTestRegister(t, registry, NewSaveSectionTool(), SaveSectionToolSpec())
	booklet := NewBuildDocumentTool(nil)
	designTestRegister(t, registry, booklet, BuildDocumentToolSpec())
	start := designTestTurn(t, registry, tasks, assets, 102, "每层做彩平，每个房间做效果图，最后给我方案册。")
	id := designTestPDF(t, start, registry)
	registry.Enable("read_document", "analyze_plan", "save_section", "build_document", "generate_image")
	plan := intentTestPlan()
	plan.Workflow, plan.Target, plan.Scope, plan.ExpectedOutput, plan.ExpectedCount, plan.PreserveStructure = "design_document", "逐层彩平和逐房间效果图方案册", "all", "pdf", nil, true
	plan.AttachmentIDs = []string{id}
	var page readDocumentPage
	start.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		switch n {
		case 1:
			return processorTestResult(n, intentTestJSON(t, plan)), nil
		case 2:
			if slices.Contains(registryToolNames(req.Tools), "generate_image") {
				t.Fatal("drawing before identification")
			}
			return processorTestCallResult(n, "read_document", string(readDocumentArgs(t, id, "[1]"))), nil
		case 3:
			page = designTestPage(t, req, "call_2")
			args, _ := json.Marshal(map[string]any{"page": 1, "reference": page.Reference, "text_layer": []any{}})
			return processorTestCallResult(n, "analyze_plan", string(args)), nil
		case 4:
			if req.SchemaName != analyzePlanSchemaName {
				t.Fatalf("expected recognition, got %s", req.SchemaName)
			}
			result := analyzePlanResult{IsFloorPlan: true, FloorName: "一层", TitleText: "一层平面图", PlanArea: analyzePlanBox{Width: 98, Height: 98}}
			for i, name := range []string{"客厅", "主人房", "书房"} {
				result.Spaces = append(result.Spaces, analyzePlanRoom{Name: name, Category: []string{"living_or_reception", "bedroom", "study"}[i], HasLabel: true, BBox: analyzePlanBox{X: float64(i * 30), Y: 10, Width: 20, Height: 30}})
			}
			raw, _ := json.Marshal(result)
			return processorTestResult(n, string(raw)), nil
		default:
			return processorTestResult(n, "全部成果已交付。"), nil
		}
	}
	designTestRun(t, start)
	r, quote, _ := start.repo.snapshot()
	g, err := loadDesignGoal(tasks.state)
	if err != nil || r.Run.Status != model.AgentRunStatusCompleted || g.Quote.Code == "" || !strings.Contains(quote, g.Quote.Code) || !strings.Contains(quote, "20 灵石") || len(g.Items) != 4 || g.Quote.ApprovedRun != 0 || len(children) != 0 {
		t.Fatalf("unapproved quote: status=%s code=%s progress=%q goals=%d children=%d", r.Run.Status, r.Run.ErrorCode, quote, len(g.Items), len(children))
	}
	targets := []string{"D1P1", "D1P1R1", "D1P1R2", "D1P1R3"}
	t.Run("手机端只按确认顺序执行两项，价格变更停止出图", func(t *testing.T) {
		prior := children
		defer func() { children = prior }()
		receipt := g
		receipt.PageAssets = nil
		cmd := "按计划出图 " + receipt.batchToken() + " D1P1R3 D1P1"
		for _, reprice := range []bool{true, false} {
			children = map[string]*imageToolDrawFake{}
			st := *tasks.state
			var batch designGoal
			goal, record, err := batch.prepareMobileBatch(cmd, 102, 103, st.Goal)
			if err != nil {
				t.Fatal(err)
			}
			st.Goal = goal
			f := designTestTurn(t, registry, &taskStateFake{state: &st}, assets, 103, cmd)
			f.editState(t, func(_ *model.AgentRunRecord, state *RunExecutionContext) {
				for _, def := range registry.Definitions() {
					state.Tools = append(state.Tools, RunToolDefinition{def.Name, def.Description, def.Parameters})
				}
				state.DesignVersion, state.RequestPurpose, state.Intent = batch.Version, runPurposeExecution, record
			})
			if reprice {
				f.p.DesignPrice = func(context.Context, string) (int64, error) { return 7, nil }
			}
			f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
				if req.IntentFormat || reprice || n > 2 || !slices.Contains(registryToolNames(req.Tools), "generate_image") {
					t.Fatalf("unexpected model request %d repriced=%t", n, reprice)
				}
				var args map[string]any
				if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
					t.Fatal(err)
				}
				args["step_name"], args["purpose"] = "D1P1R3", "room_render"
				if n == 2 {
					args["step_name"], args["purpose"] = "D1P1", "color_plan"
				}
				args["generation_mode"], args["internal_references"] = "image_to_image", []model.AgentInternalObject{page.Reference}
				raw, _ := json.Marshal(args)
				return processorTestCallResult(n, "generate_image", string(raw)), nil
			}
			designTestRun(t, f)
			rec, body, _ := f.repo.snapshot()
			if !reprice {
				if rec.Run.Status != model.AgentRunStatusRetryWaiting || len(children) != 1 || children["D1P1R3"] == nil || children["D1P1R3"].newTasks != 1 {
					t.Fatalf("first child response loss not recovered: %s %v", rec.Run.Status, children)
				}
				designTestRun(t, f)
				rec, body, _ = f.repo.snapshot()
				if children["D1P1R3"].newTasks != 1 {
					t.Fatal("duplicated first charge")
				}
			}
			updated, err := loadDesignGoal(&st)
			if err != nil || rec.Run.Status != model.AgentRunStatusCompleted || len(updated.Items) != 4 {
				t.Fatalf("status=%s code=%s %v %s", rec.Run.Status, rec.Run.ErrorCode, err, body)
			}
			if reprice {
				if len(children) != 0 || updated.Quote.ApprovedRun != 0 || updated.Quote.Unit != 7 {
					t.Fatal("old payment consent used")
				}
			} else if len(children) != 2 || updated.Items[3].ArtifactID == "" || updated.Items[0].ArtifactID == "" || updated.Items[1].ArtifactID != "" || updated.Items[2].ArtifactID != "" || !strings.Contains(body, "2/4") {
				t.Fatalf("scope lost: %d %s", len(children), body)
			}
		}
	})
	t.Run("尝试耗尽仍缺图时不能宣告交付", func(t *testing.T) {
		st := *tasks.state
		exhausted := g
		exhausted.Quote.ApprovedRun = 103
		exhausted.startBatch(103)
		exhausted.Attempts = 3
		if err := exhausted.store(&st); err != nil {
			t.Fatal(err)
		}
		f := designTestTurn(t, registry, &taskStateFake{state: &st}, assets, 103, "继续")
		f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			if req.IntentFormat {
				return processorTestResult(n, intentTestJSON(t, intentTestPlan())), nil
			}
			if slices.Contains(registryToolNames(req.Tools), "generate_image") {
				t.Fatal("attempt limit reopened the drawing tool")
			}
			return processorTestResult(n, "已经全部交付。"), nil
		}
		designTestRun(t, f)
		rec, text, _ := f.repo.snapshot()
		if rec.Run.Status != model.AgentRunStatusFailed || rec.Run.ErrorCode != "design_incomplete" || !strings.Contains(text, "0/4") || len(children) != 0 {
			t.Fatalf("exhausted batch status=%s code=%s progress=%s", rec.Run.Status, rec.Run.ErrorCode, text)
		}
	})
	t.Run("同一报价确认请求回放原收据", func(t *testing.T) {
		svc, repo, _, _, _ := newRunServiceFixture(t)
		req := runServiceInputFixture()
		req.ClientRequestID, req.ConversationID, req.Prompt = "confirm_quote_103", r.ConversationNo, "确认报价 "+g.Quote.Code
		first, err := svc.Create(context.Background(), r.Run.UserID, req)
		if err != nil {
			t.Fatal(err)
		}
		replay, err := svc.Create(context.Background(), r.Run.UserID, req)
		if err != nil || !replay.Reused || replay.TaskNo != first.TaskNo || repo.createCalls != 1 {
			t.Fatalf("quote replay %+v (first %+v, creates %d): %v", replay, first, repo.createCalls, err)
		}
	})
	fakeCompleted := "所有图片与PDF都已交付。"
	drawTurn := func(run int64, input, selected string, wanted []string) *processorTestFixture {
		f := designTestTurn(t, registry, tasks, assets, run, input)
		planner := intentTestPlan()
		if selected != "" {
			planner.Action, planner.Workflow, planner.SourceArtifactID = "revise", "room_render", selected
			f.editState(t, func(r *model.AgentRunRecord, s *RunExecutionContext) {
				r.Request.SourceArtifactID, s.SourceArtifactID = selected, selected
			})
		}
		f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			if n == 1 {
				return processorTestResult(n, intentTestJSON(t, planner)), nil
			}
			names := registryToolNames(req.Tools)
			if n-2 >= len(wanted) {
				if slices.Contains(names, "generate_image") {
					t.Fatalf("exhausted turn %d still offers drawing: %v", run, names)
				}
				if len(children) < 4 && slices.Contains(names, "build_document") {
					t.Fatal("incomplete images allowed publication")
				}
				return processorTestResult(n, fakeCompleted), nil
			}
			if !slices.Contains(names, "generate_image") {
				t.Fatalf("turn %d lacks draw tool: %v", run, names)
			}
			target := wanted[n-2]
			kind := "color_plan"
			if strings.Contains(target, "R") {
				kind = "room_render"
			}
			var args map[string]any
			if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
				t.Fatal(err)
			}
			args["step_name"], args["purpose"], args["generation_mode"], args["internal_references"] = target, kind, "image_to_image", []model.AgentInternalObject{page.Reference}
			if selected != "" {
				args["source_artifact_id"] = selected
			}
			raw, _ := json.Marshal(args)
			return processorTestCallResult(n, "generate_image", string(raw)), nil
		}
		return f
	}
	confirmed := drawTurn(103, "确认报价 "+g.Quote.Code, "", targets[:3])
	designTestRun(t, confirmed)
	r, _, _ = confirmed.repo.snapshot()
	if r.Run.Status != model.AgentRunStatusRetryWaiting || len(children) != 1 || children[targets[0]].newTasks != 1 {
		t.Fatalf("lost Create reply: status=%s code=%s children=%v", r.Run.Status, r.Run.ErrorCode, children)
	}
	old := confirmed.p
	confirmed.p = NewRunProcessor(old.repo, old.catalog, old.files, old.cipher, old.usage, old.tools)
	confirmed.p.Tasks, confirmed.p.Assets, confirmed.p.ResponderFactory, confirmed.p.DesignPrice = tasks, assets, old.ResponderFactory, old.DesignPrice
	designTestRun(t, confirmed)
	r, progress, _ := confirmed.repo.snapshot()
	if r.Run.Status != model.AgentRunStatusCompleted || !strings.Contains(progress, "3/4") || !strings.Contains(progress, "书房") || strings.Contains(progress, fakeCompleted) || len(children) != 3 {
		t.Fatalf("confirmed batch: status=%s code=%s progress=%s children=%d", r.Run.Status, r.Run.ErrorCode, progress, len(children))
	}
	resumed := drawTurn(104, "继续", "", targets[3:])
	designTestRun(t, resumed)
	r, progress, _ = resumed.repo.snapshot()
	g, err = loadDesignGoal(tasks.state)
	if err != nil || r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != "design_incomplete" || len(children) != 4 || g.Document != "" || !strings.Contains(progress, "方案册") || strings.Contains(progress, fakeCompleted) {
		t.Fatalf("resume status=%s code=%s progress=%s children=%d document=%q", r.Run.Status, r.Run.ErrorCode, progress, len(children), g.Document)
	}
	seen := map[string]bool{}
	for _, item := range g.Items {
		child := children[item.ID]
		if child == nil || child.newTasks != 1 || !runArtifactID.MatchString(item.ArtifactID) || seen[item.ArtifactID] {
			t.Fatalf("missing or duplicate child/artifact: %+v", item)
		}
		seen[item.ArtifactID] = true
	}
	t.Run("把已选的四张图和六个章节实际汇编", func(t *testing.T) {
		python, err := exec.LookPath("python3")
		if err != nil {
			t.Skip("python3 unavailable")
		}
		script, err := filepath.Abs("../designproposalpdf/render.py")
		if err != nil {
			t.Fatal(err)
		}
		booklet.AssetRoot = t.TempDir()
		booklet.renderer, err = NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: python, ScriptPath: script, AssetRoot: booklet.AssetRoot, Timeout: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		files := &proposalImageReaderFake{data: map[string][]byte{}}
		for i, item := range g.Items {
			files.data[item.ArtifactID] = thumbnailTestImage(t, 32+i, 24, "png")
		}
		booklet.Images = files
		var published int
		var issued []string
		var editions [][]byte
		booklet.Publish = func(_ context.Context, _ ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error) {
			if count := bytes.Count(pdf, []byte("/Subtype /Image")); count != 4 {
				t.Fatalf("PDF has %d images, want 4", count)
			}
			published++
			docNo := fmt.Sprintf("doc_%032x", published)
			issued = append(issued, docNo)
			editions = append(editions, append([]byte(nil), pdf...))
			return &model.AgentDocument{DocumentNo: docNo, VersionNo: uint32(published), Title: title}, nil
		}
		assembleEdition := func(id int64, sections [][2]string) {
			assemble := designTestTurn(t, registry, tasks, assets, id, "更新方案册")
			assemble.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
				if req.IntentFormat {
					return processorTestResult(n, intentTestJSON(t, intentTestPlan())), nil
				}
				names := registryToolNames(req.Tools)
				if slices.Contains(names, "generate_image") {
					t.Fatal("booklet update offered fresh drawing")
				}
				switch i := n - 2; {
				case i < len(sections):
					s := sections[i]
					raw, _ := json.Marshal(map[string]string{"kind": s[0], "title": s[1], "content": s[1] + "的内容"})
					return processorTestCallResult(n, "save_section", string(raw)), nil
				case i == len(sections):
					return processorTestCallResult(n, "build_document", `{"title":"方案册","subtitle":null,"date":null}`), nil
				default:
					return processorTestResult(n, "方案册已生成。"), nil
				}
			}
			designTestRun(t, assemble)
			r, text, _ := assemble.repo.snapshot()
			g, err := loadDesignGoal(tasks.state)
			if err != nil || r.Run.Status != model.AgentRunStatusCompleted || len(issued) == 0 || g.Document != issued[len(issued)-1] || !strings.Contains(text, "方案册已生成") {
				t.Fatalf("booklet status=%s code=%s text=%s document=%q publications=%d", r.Run.Status, r.Run.ErrorCode, text, g.Document, published)
			}
		}
		sections := [][2]string{{"design_note", "设计说明"}, {"concept", "设计理念"}, {"material_table", "材料表"}, {"room_note", "D1P1R1 一层·客厅"}, {"room_note", "D1P1R2 一层·主人房"}, {"room_note", "D1P1R3 一层·书房"}}
		assembleEdition(105, sections)
		if published != 1 || len(children) != 4 {
			t.Fatalf("first edition: published=%d children=%d", published, len(children))
		}
		master := g.Items[2]
		edit := drawTurn(106, "把选定的主人房木色改浅", master.ArtifactID, []string{master.ID})
		designTestRun(t, edit)
		if len(children) != 4 {
			t.Fatal("revision started without fresh confirmation")
		}
		acceptDesignTestImage(t, edit, 11)
		designTestRun(t, edit)
		r, text, _ := edit.repo.snapshot()
		updated, err := loadDesignGoal(tasks.state)
		if err != nil || r.Run.Status != model.AgentRunStatusCompleted || len(children) != 5 || published != 1 || updated.Document != "" || !strings.Contains(text, "新版本") {
			t.Fatalf("edit status=%s code=%s text=%q children=%d document=%q", r.Run.Status, r.Run.ErrorCode, text, len(children), updated.Document)
		}
		for i, item := range updated.Items {
			old := g.Items[i]
			if item.ID == master.ID {
				if item.Previous != old.ArtifactID || item.ArtifactID == old.ArtifactID || item.Revision != old.Revision+1 {
					t.Fatalf("invalid revision: %+v", item)
				}
				files.data[item.ArtifactID] = thumbnailTestImage(t, 41, 24, "png")
				delete(files.data, old.ArtifactID) // a new booklet must not try to read the superseded version
			} else if item.ArtifactID != old.ArtifactID || item.Revision != old.Revision {
				t.Fatalf("unselected target changed: %+v", item)
			}
		}
		assembleEdition(107, [][2]string{sections[2], sections[4]})
		if published != 2 || len(children) != 5 || issued[0] == issued[1] || bytes.Equal(editions[0], editions[1]) {
			t.Fatalf("revision delivery editions=%d children=%d", published, len(children))
		}
	})
}
