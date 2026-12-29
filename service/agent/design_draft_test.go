package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"service/model"
)

type draftCapture struct {
	next  ProposalRenderer
	snap  proposalSnapshot
	calls int
}

func (r *draftCapture) Render(ctx context.Context, data []byte, mode string) ([]byte, error) {
	r.calls++
	if err := json.Unmarshal(data, &r.snap); err != nil {
		return nil, err
	}
	return r.next.Render(ctx, data, mode)
}

func TestDesignDraftFromPendingQuoteUsesExistingImagesAndSections(t *testing.T) {
	const imageID = "art_11111111111111111111111111111111"
	registry, assets := NewToolRegistry(), newInternalAssetsFake()
	st := proposalTestState()
	prior := intentTestPlan()
	prior.Workflow, prior.ExpectedOutput, prior.Scope, prior.ExpectedCount, prior.Style = "design_document", "pdf", "all", nil, ""
	prior.PreserveStructure = true
	g := designGoal{Version: 3, LastRun: 7, Intent: prior, Items: []DesignTarget{
		{ID: "D1P1", Kind: "color_plan", Label: "一层彩平", ArtifactID: imageID},
		{ID: "D1P1R1", Kind: "room_render", Label: "一层·主人房"},
		{ID: "D1P1R2", Kind: "room_render", Label: "一层·客厅"},
		{ID: "D1P1R3", Kind: "room_render", Label: "一层·书房"},
	}}
	_, seed, _ := runCipherFixture(t)
	ref := analyseTestRef(t, assets, seed.Run.UserID, seed.Run.ConversationID)
	g.PageAssets = map[string]model.AgentInternalObject{"D1P1": ref}
	for i := 1; i < len(g.Items); i++ {
		g.Items[i].Room = i
		g.Items[i].RoomBox = &analyzePlanBox{X: 5, Y: 10, Width: 25, Height: 30}
	}
	g.DrawScene = "ai_draw_single"
	hash := sha256.Sum256(st.Style)
	g.StyleHash = fmt.Sprintf("%x", hash[:8])
	g.refreshQuote(5, g.StyleHash, 7)
	if err := g.store(st); err != nil {
		t.Fatal(err)
	}
	tasks := &taskStateFake{state: st}
	draw := &imageToolDrawFake{status: "success"}
	designTestRegister(t, registry, NewImageToolRuntime(draw, &imageToolArtifactFake{}), ImageToolSpec())
	designTestRegister(t, registry, NewReadDocumentTool(nil), ReadDocumentToolSpec())
	designTestRegister(t, registry, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
	designTestRegister(t, registry, NewSaveSectionTool(), SaveSectionToolSpec())
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	script, err := filepath.Abs("../designproposalpdf/render.py")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	renderer, err := NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: python, ScriptPath: script, AssetRoot: root, Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	capture := &draftCapture{next: renderer}
	book := NewBuildDocumentTool(capture)
	book.AssetRoot, book.Images = root, &proposalImageReaderFake{data: map[string][]byte{imageID: thumbnailTestImage(t, 27, 23, "png")}}
	var issued *model.AgentDocument
	prints := 0
	disconnected := false
	book.FindPublished = func(context.Context, int64, int64, int64) (*model.AgentDocument, error) {
		if issued == nil {
			return nil, model.ErrAgentDocumentNotFound
		}
		if disconnected {
			disconnected = false
			return nil, errors.New("publication connection unavailable")
		}
		return issued, nil
	}
	book.Publish = func(_ context.Context, _ ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error) {
		prints++
		if !strings.Contains(title, "草稿") || !bytes.Contains(pdf, []byte("/Subtype /Image")) {
			t.Fatalf("bad draft title or embedded image: %q %d", title, len(pdf))
		}
		if extractor, err := exec.LookPath("pdftotext"); err == nil {
			cmd := exec.Command(extractor, "-", "-")
			cmd.Stdin = bytes.NewReader(pdf)
			raw, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			// CID font extractors may omit the decorative middle dot in room labels.
			text := strings.ReplaceAll(strings.Join(strings.Fields(string(raw)), ""), "·", "")
			for _, want := range []string{"草稿", "待补图片", "待补章节", "D1P1R1一层主人房", "设计说明"} {
				if !strings.Contains(text, want) {
					t.Errorf("rendered PDF missing %q in %q", want, text)
				}
			}
		}
		issued = &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("1", 32), Title: title, VersionNo: 1}
		disconnected = true
		return nil, errors.New("lost publication reply")
	}
	designTestRegister(t, registry, book, BuildDocumentToolSpec())
	registry.Enable("generate_image", "read_document", "analyze_plan", "save_section", "build_document")
	f := designTestTurn(t, registry, tasks, assets, 8, "先别出图，先给我一份方案册草稿。")
	f.p.DesignPrice = func(context.Context, string) (int64, error) { t.Fatal("draft requested drawing quote"); return 0, nil }
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if req.IntentFormat {
			return processorTestResult(n, intentTestJSON(t, intentTestPlan())), nil
		}
		names := registryToolNames(req.Tools)
		if slices.Contains(names, "generate_image") || slices.Contains(names, "save_section") {
			t.Fatalf("draft allowed a drawing or writing tool: %v", names)
		}
		if !slices.Contains(names, "build_document") {
			return processorTestResult(n, "已交付"), nil
		}
		return processorTestCallResult(n, "build_document", `{"title":"住宅设计","subtitle":null,"date":null}`), nil
	}
	designTestRun(t, f)
	lost, _, _ := f.repo.snapshot()
	if lost.Run.Status != model.AgentRunStatusRetryWaiting || prints != 1 || capture.calls != 1 {
		t.Fatalf("lost commit reply: status=%s prints=%d renders=%d", lost.Run.Status, prints, capture.calls)
	}
	old := f.p
	f.p = NewRunProcessor(old.repo, old.catalog, old.files, old.cipher, old.usage, old.tools)
	f.p.Tasks, f.p.Assets, f.p.ResponderFactory, f.p.DesignPrice = tasks, assets, old.ResponderFactory, old.DesignPrice
	designTestRun(t, f)
	r, text, _ := f.repo.snapshot()
	after, err := loadDesignGoal(tasks.state)
	if err != nil || r.Run.Status != model.AgentRunStatusCompleted || prints != 1 || capture.calls != 1 || draw.createCalls != 0 || after.Document != "" || after.Quote != g.Quote || after.LastRun != g.LastRun || !strings.Contains(text, "草稿") {
		t.Fatalf("status=%s/%s renders=%d published=%d draws=%d official=%s quote=%+v text=%q", r.Run.Status, r.Run.ErrorCode, capture.calls, prints, draw.createCalls, after.Document, after.Quote, text)
	}
	contents, _ := json.Marshal(capture.snap)
	for _, fact := range []string{"草稿", "待补图片", "一层·主人房", "待补章节", "一层·客厅说明", "新宋式以留白为主"} {
		if !bytes.Contains(contents, []byte(fact)) {
			t.Errorf("missing %q from PDF snapshot", fact)
		}
	}
	if len(capture.snap.Pages) != 1 || capture.snap.Pages[0].TargetID != "D1P1" || capture.snap.Pages[0].Purpose != "color_plan" {
		t.Fatalf("draft image lost target contract: %+v", capture.snap.Pages)
	}
	t.Run("恢复重放复用已发布的草稿", func(t *testing.T) {
		in := buildDocInv(t, json.RawMessage(`{"title":"另一个标题","subtitle":null,"date":null}`), tasks)
		in.Claim.Run = r.Run
		in.DraftGoalVersion = g.Version
		book.Images = &proposalImageReaderFake{}
		out, err := book.Advance(context.Background(), in)
		if err != nil || out.Status != "completed" || !bytes.Contains(out.Output, []byte(issued.DocumentNo)) || prints != 1 || capture.calls != 1 {
			t.Fatalf("replay: %+v published=%d rendered=%d err=%v", out, prints, capture.calls, err)
		}
	})
	t.Run("用户确认原报价后才恢复正式出图", func(t *testing.T) {
		t.Setenv("AGENT_RUN_MAX_TOOL_CALLS", "1")
		next := designTestTurn(t, registry, tasks, assets, 9, "确认报价 "+g.Quote.Code)
		next.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
			if req.IntentFormat {
				return processorTestResult(n, intentTestJSON(t, intentTestPlan())), nil
			}
			if n == 2 {
				if !slices.Contains(registryToolNames(req.Tools), "generate_image") {
					t.Fatal("original quote cannot resume")
				}
				var args map[string]any
				if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
					t.Fatal(err)
				}
				args["purpose"], args["step_name"], args["generation_mode"], args["internal_references"] = "room_render", "D1P1R1", "image_to_image", []model.AgentInternalObject{ref}
				raw, _ := json.Marshal(args)
				return processorTestCallResult(n, "generate_image", string(raw)), nil
			}
			return processorTestResult(n, "本轮完成"), nil
		}
		designTestRun(t, next)
		updated, err := loadDesignGoal(tasks.state)
		if err != nil || updated.Quote.Code != g.Quote.Code || updated.Quote.ApprovedRun != 9 || updated.Items[1].ArtifactID == "" || draw.newTasks != 1 || updated.Document != "" {
			run, text, _ := next.repo.snapshot()
			t.Fatalf("formal resumption: %s/%s %q quote=%+v attempts=%d child=%d err=%v", run.Run.Status, run.Run.ErrorCode, text, updated.Quote, updated.Attempts, draw.newTasks, err)
		}
	})
}

func TestDraftRequiresAnExplicitPublicationRequest(t *testing.T) {
	for _, prompt := range []string{"先出一份方案册草稿", "请帮我生成一份初稿 PDF", "先出草稿", "先给我一版初稿看看", "先别出图，给我一份方案草稿", "先看方案册初稿，可以吗"} {
		if !requestsDesignDraft(prompt) {
			t.Errorf("expected explicit request: %q", prompt)
		}
	}
	for _, prompt := range []string{"给我生成一张草稿风格效果图", "方案册草稿和正式版的区别是什么", "先别出方案册草稿", "我不要方案册草稿", "项目笔记提到给我一份方案册草稿", "先出方案册草稿，算了", "继续", "生成正式方案册"} {
		if requestsDesignDraft(prompt) {
			t.Errorf("unexpected draft authorization: %q", prompt)
		}
	}
}

func TestDraftFailsIfAnAlreadyProducedImageCannotBeRead(t *testing.T) {
	state := proposalTestState()
	g := designGoal{Version: 4, Intent: model.AgentIntentPlan{Workflow: "design_document"}, Document: "doc_" + strings.Repeat("e", 32),
		Items: []DesignTarget{{ID: "D1P1", Kind: "color_plan", Label: "一层彩平", ArtifactID: "art_" + strings.Repeat("7", 32)}, {ID: "D1P1R1", Kind: "room_render", Label: "一层·客厅"}}}
	if err := g.store(state); err != nil {
		t.Fatal(err)
	}
	renderer := &proposalRenderFake{pdf: []byte("%PDF")}
	tool := NewBuildDocumentTool(renderer)
	tool.AssetRoot, tool.Images = t.TempDir(), &proposalImageReaderFake{}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		t.Fatal("incomplete artifact published")
		return nil, nil
	}
	in := buildDocInv(t, json.RawMessage(`{"title":"住宅","subtitle":null,"date":null}`), &taskStateFake{state: state})
	in.DraftGoalVersion = g.Version
	out, err := tool.Advance(context.Background(), in)
	if err != nil || out.ErrorCode != "document_unavailable" || renderer.calls != 0 {
		t.Fatalf("missing owned image: %+v, %v", out, err)
	}
	still, err := loadDesignGoal(state)
	if err != nil || still.Document != g.Document {
		t.Fatal("old formal document was altered", err)
	}
}

func TestDraftKeepsRoomRenderAndNotesMissingFloorPlan(t *testing.T) {
	roomID := "art_" + strings.Repeat("9", 32)
	state := proposalTestState()
	goal := designGoal{Version: 7, Intent: model.AgentIntentPlan{Workflow: "design_document"}, Items: []DesignTarget{
		{ID: "D1P1R1", Kind: "room_render", Label: "一层·卧室", ArtifactID: roomID, RoomBox: &analyzePlanBox{X: 5, Y: 5, Width: 20, Height: 20}},
	}, PageAssets: map[string]model.AgentInternalObject{"D1P1": {ObjectKey: "missing"}}}
	if err := goal.store(state); err != nil {
		t.Fatal(err)
	}
	renderer := &draftCapture{next: &proposalRenderFake{pdf: []byte("%PDF fixture")}}
	tool := NewBuildDocumentTool(renderer)
	tool.AssetRoot, tool.InternalAssets = t.TempDir(), newInternalAssetsFake()
	tool.Images = &proposalImageReaderFake{data: map[string][]byte{roomID: thumbnailTestImage(t, 64, 48, "png")}}
	tool.Publish = func(_ context.Context, _ ToolInvocation, _ []byte, title string) (*model.AgentDocument, error) {
		if !strings.HasSuffix(title, "（草稿）") {
			t.Fatal("draft marker lost before publishing")
		}
		return &model.AgentDocument{Title: title, DocumentNo: "doc_" + strings.Repeat("9", 32), VersionNo: 1}, nil
	}
	in := buildDocInv(t, json.RawMessage(`{"title":"草稿","subtitle":null,"date":null}`), &taskStateFake{state: state})
	in.DraftGoalVersion = goal.Version
	out, err := tool.Advance(context.Background(), in)
	raw, _ := json.Marshal(renderer.snap)
	if err != nil || out.Status != "completed" || !renderer.snap.Draft || len(renderer.snap.Pages) != 1 || renderer.snap.Pages[0].Image == "" || renderer.snap.Pages[0].PlanImage != "" || renderer.snap.Pages[0].RoomBox != nil || !bytes.Contains(raw, []byte("待补对应平面")) {
		t.Fatalf("draft missing plan handling: out=%+v err=%v snap=%s", out, err, raw)
	}
}

func TestDesignDraftBeforeRoomSelectionWithOnlyDocumentTool(t *testing.T) {
	registry := NewToolRegistry()
	renderer := &proposalRenderFake{pdf: []byte("%PDF fixture")}
	book := NewBuildDocumentTool(renderer)
	book.Publish = func(_ context.Context, _ ToolInvocation, _ []byte, title string) (*model.AgentDocument, error) {
		return &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("2", 32), Title: title, VersionNo: 1}, nil
	}
	designTestRegister(t, registry, book, BuildDocumentToolSpec())
	registry.Enable("build_document")
	st := &model.AgentTaskState{}
	prior := intentTestPlan()
	prior.Workflow, prior.ExpectedOutput, prior.Scope, prior.ExpectedCount = "design_document", "pdf", "all", nil
	g := designGoal{Version: 5, Intent: prior, LastRun: 5, Note: "尚待选择图纸版本"}
	if err := g.store(st); err != nil {
		t.Fatal(err)
	}
	f := designTestTurn(t, registry, &taskStateFake{state: st}, newInternalAssetsFake(), 6, "先出一份方案册草稿")
	f.p.DesignPrice = func(context.Context, string) (int64, error) {
		t.Fatal("scope not known, consulting drawing price")
		return 0, nil
	}
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if req.IntentFormat {
			return processorTestResult(n, intentTestJSON(t, prior)), nil
		}
		if !slices.Equal(registryToolNames(req.Tools), []string{"build_document"}) {
			t.Fatalf("draft tools %v", registryToolNames(req.Tools))
		}
		return processorTestCallResult(n, "build_document", `{"title":"方案","subtitle":null,"date":null}`), nil
	}
	designTestRun(t, f)
	rec, msg, _ := f.repo.snapshot()
	if rec.Run.Status != model.AgentRunStatusCompleted || !strings.Contains(msg, "草稿") || !bytes.Contains(renderer.snapshot, []byte("最终图片数量尚未确定")) || !bytes.Contains(renderer.snapshot, []byte("待补章节（3 项）")) || !bytes.Contains(renderer.snapshot, []byte("材料表")) {
		t.Fatalf("scope not identified: %s/%s text=%s snapshot=%s", rec.Run.Status, rec.Run.ErrorCode, msg, renderer.snapshot)
	}
}
