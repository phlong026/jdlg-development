package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"service/model"
)

func floorPDFRequest(t *testing.T) (model.AgentIntentPlan, *RunExecutionContext) {
	t.Helper()
	_, _, s := runCipherFixture(t)
	s.Version, s.SourceArtifactID, s.DesignPolicy = 2, "", true
	s.Prompt = "参考上传的图片，对 PDF 中的平面图做户型图的渲染，再跟原来的平面图对比，生成最终的 PDF，每层有平面图和效果图做对比"
	for _, name := range []string{"read_document", "analyze_plan", "create_style", "build_document"} {
		s.Tools = append(s.Tools, RunToolDefinition{Name: name})
	}
	s.Attachments = append(s.Attachments, RunAttachmentRef{Kind: "image", ID: "att_" + strings.Repeat("a", 32)})
	p := intentTestPlan()
	p.Domain, p.Workflow, p.ExpectedOutput, p.Scope = "architecture", "design_document", "pdf", "all"
	p.AttachmentIDs = []string{s.Attachments[0].ID, s.Attachments[1].ID}
	return p, s
}

func TestFloorPDFIntentAndCapabilities(t *testing.T) {
	p, s := floorPDFRequest(t)
	r, err := resolveRunIntent(p, s)
	if err != nil || r.Decision != "execute" || r.Plan.Workflow != "floorplan_color" || r.Plan.ExpectedOutput != "pdf" || !r.Plan.PreserveStructure || r.Plan.Style == "" {
		t.Fatalf("plan and color only, with style from the selected reference: %+v / %v", r, err)
	}
	p.Workflow = "floorplan_color"
	r, err = resolveRunIntent(p, s)
	if err != nil || r.Decision != "execute" {
		t.Fatalf("comparison without save_section: %+v / %v", r, err)
	}
	s.Tools = s.Tools[:len(s.Tools)-1]
	r, err = resolveRunIntent(p, s)
	if err != nil || r.Decision != "unsupported" {
		t.Fatalf("missing PDF tool: %+v / %v", r, err)
	}
	p.ExpectedOutput = "image"
	s.Prompt = "只要一张彩平"
	r, err = resolveRunIntent(p, s)
	if err != nil || r.Decision != "execute" || r.Plan.ExpectedOutput != "image" || r.Plan.Style != "" {
		t.Fatalf("plain color drawing: %+v / %v", r, err)
	}
}

func TestFloorPDFPreservesFullBookletAndScope(t *testing.T) {
	p, s := floorPDFRequest(t)
	s.Tools = append(s.Tools, RunToolDefinition{Name: "save_section"})
	s.Prompt += "，每个房间出效果图，写设计说明和材料表，做成完整方案册"
	r, err := resolveRunIntent(p, s)
	if err != nil || r.Decision != "execute" || r.Plan.Workflow != "design_document" {
		t.Fatalf("full design: %+v / %v", r, err)
	}
	s.Prompt = "只把一层和三层的彩平和原平面图做对比，生成一份 PDF"
	p.Scope, p.Target = "selected", "一层和三层"
	r, err = resolveRunIntent(p, s)
	if err != nil || r.Decision != "execute" || r.Plan.Workflow != "floorplan_color" {
		t.Fatalf("selected: %+v / %v", r, err)
	}
	g := designGoal{Intent: r.Plan}
	items, note := g.selectTargets([]designPage{{Page: 1, FloorName: "一层"}, {Page: 2, FloorName: "二层"}, {Page: 3, FloorName: "三层"}})
	if note != "" || len(items) != 2 || items[0].ID != "D1P1" || items[1].ID != "D1P3" {
		t.Fatalf("one PDF does not mean one floor: %+v %q", items, note)
	}
	if g.capacityNote(make([]DesignTarget, 61)) == "" {
		t.Fatal("61 pairs exceed the 120-asset PDF limit")
	}
}

func TestFloorPDFBuildRequiresEveryOriginal(t *testing.T) {
	ctx := context.Background()
	p, _ := floorPDFRequest(t)
	p.Workflow = "floorplan_color"
	g := designGoal{Version: 9, LastRun: 9, Intent: p, Sources: p.AttachmentIDs[:1], PageAssets: map[string]model.AgentInternalObject{}}
	assets := newInternalAssetsFake()
	images := &proposalImageReaderFake{data: map[string][]byte{}}
	for i, label := range []string{"一层", "二层", "三层", "四层"} {
		page := i + 1
		id, art := fmt.Sprintf("D1P%d", page), fmt.Sprintf("art_%032x", page)
		ref, err := assets.Put(ctx, 41, 50, "image/png", thumbnailTestImage(t, 200+page, 100, "png"))
		if err != nil {
			t.Fatal(err)
		}
		g.PageAssets[id] = ref
		images.data[art] = thumbnailTestImage(t, 270+page, 180, "png")
		g.Items = append(g.Items, DesignTarget{ID: id, Label: label + "彩平", Source: g.Sources[0], Page: page, Kind: "color_plan", ArtifactID: art})
	}
	state := &model.AgentTaskState{Document: json.RawMessage(`{"sections":[{"kind":"concept","content":"不得混入旧册"}]}`)}
	renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4")}
	tool := NewBuildDocumentTool(renderer)
	tool.AssetRoot, tool.InternalAssets, tool.Images = t.TempDir(), assets, images
	published := 0
	tool.Publish = func(_ context.Context, _ ToolInvocation, _ []byte, title string) (*model.AgentDocument, error) {
		published++
		return &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("a", 32), Title: title, VersionNo: 1}, nil
	}
	build := func(want string) {
		t.Helper()
		if err := g.store(state); err != nil {
			t.Fatal(err)
		}
		out, err := tool.Advance(ctx, buildDocInv(t, json.RawMessage(`{"title":"四层平面图对照","subtitle":null,"date":null}`), &taskStateFake{state: state}))
		if err != nil || out.Status != want {
			t.Fatalf("build %s: %+v / %v", want, out, err)
		}
	}
	build("completed")
	var snapshot struct {
		Comparison bool `json:"comparison"`
		Pages      []proposalPage
		Sections   []proposalSection
		Assets     map[string]map[string]string
	}
	if err := json.Unmarshal(renderer.snapshot, &snapshot); err != nil || !snapshot.Comparison || len(snapshot.Pages) != 4 || len(snapshot.Assets) != 8 || snapshot.Sections == nil || len(snapshot.Sections) != 0 {
		t.Fatalf("want 4 pairs and no prose: %s / %v", renderer.snapshot, err)
	}
	for i, page := range snapshot.Pages {
		if page.PlanImage != "floor-"+g.Items[i].ID || page.Image != "artifact-"+g.Items[i].ArtifactID || snapshot.Assets[page.PlanImage] == nil || snapshot.Assets[page.Image] == nil {
			t.Fatalf("wrong source/result pair: %+v", page)
		}
	}
	g.Items[2].Page = 1
	build("failed")
	g.Items[2].Page = 3
	g.Items[2].Kind = "room_render"
	build("failed")
	g.Items[2].Kind = "color_plan"
	delete(g.PageAssets, "D1P3")
	build("failed")
	if published != 1 || renderer.calls != 1 {
		t.Fatalf("incomplete document reached publication: %d / %d", published, renderer.calls)
	}
}

// Exercise the encrypted processor and actual tools. Only the external model,
// image worker, object storage and document publisher use in-memory fixtures.
func TestFloorPDFProcessorWithStyleAndOriginal(t *testing.T) {
	tasks, assets, registry := &taskStateFake{}, newInternalAssetsFake(), NewToolRegistry()
	child := &imageToolDrawFake{status: "success"}
	imageTool := &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{ImageToolDefinition()}}, advance: func(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
		if in.DesignTarget == nil || in.DesignTarget.Kind != "color_plan" || !strings.Contains(string(in.DesignTarget.Style), "浅木") {
			t.Fatal("drawing must use the floor plan and the approved style")
		}
		return NewImageToolRuntime(child, designTestArtifacts{}).Advance(ctx, in)
	}}
	designTestRegister(t, registry, imageTool, ImageToolSpec())
	designTestRegister(t, registry, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
	style := NewCreateStyleTool()
	designTestRegister(t, registry, style, CreateStyleToolSpec())
	renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4")}
	tool := NewBuildDocumentTool(renderer)
	tool.AssetRoot, tool.InternalAssets = t.TempDir(), assets
	tool.ImageSource = func(context.Context, int64, int64, string) ([]byte, error) {
		return thumbnailTestImage(t, 270, 180, "png"), nil
	}
	docNo := "doc_" + strings.Repeat("d", 32)
	tool.Publish = func(_ context.Context, _ ToolInvocation, _ []byte, title string) (*model.AgentDocument, error) {
		return &model.AgentDocument{DocumentNo: docNo, Title: title, VersionNo: 1}, nil
	}
	designTestRegister(t, registry, tool, BuildDocumentToolSpec())
	p, state := floorPDFRequest(t)
	f := designTestTurn(t, registry, tasks, assets, 102, state.Prompt)
	pdfID := designTestPDF(t, f, registry)
	imageID := "att_" + strings.Repeat("b", 32)
	data := thumbnailTestImage(t, 80, 40, "png")
	p.AttachmentIDs = []string{pdfID, imageID}
	f.editState(t, func(r *model.AgentRunRecord, s *RunExecutionContext) {
		r.Request.AttachmentIDs = p.AttachmentIDs
		s.Attachments = append(s.Attachments, RunAttachmentRef{ID: imageID, Name: "参考图.png", Kind: "image", MIMEType: "image/png", Size: uint64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
	})
	files := f.p.files
	f.p.files = processorTestFiles(func(ctx context.Context, user int64, id string) (AttachmentInput, error) {
		if id == pdfID {
			return files.Read(ctx, user, id)
		}
		if id != imageID {
			return AttachmentInput{}, ErrUnavailable
		}
		return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: imageID, FileName: "参考图.png", FileKind: "image", MIMEType: "image/png", Status: "ready", FileSize: int64(len(data))}, Data: data}, nil
	})
	style.StyleRef = f.p.files.Read
	registry.Enable("read_document", "analyze_plan", "create_style", "generate_image", "build_document")
	var page readDocumentPage
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		switch n {
		case 1:
			return processorTestResult(n, intentTestJSON(t, p)), nil
		case 2:
			return processorTestCallResult(n, "read_document", string(readDocumentArgs(t, pdfID, "[1]"))), nil
		case 3:
			page = designTestPage(t, req, "call_2")
			raw, _ := json.Marshal(map[string]any{"page": 1, "reference": page.Reference, "text_layer": []any{}})
			return processorTestCallResult(n, "analyze_plan", string(raw)), nil
		case 4:
			result := analyzePlanResult{IsFloorPlan: true, FloorName: "一层", TitleText: "一层平面图", PlanArea: analyzePlanBox{Width: 98, Height: 98}, Spaces: []analyzePlanRoom{{Name: "客厅", Category: "living_or_reception", HasLabel: true, BBox: analyzePlanBox{X: 5, Y: 5, Width: 40, Height: 30}}}}
			raw, _ := json.Marshal(result)
			return processorTestResult(n, string(raw)), nil
		case 5:
			if slices.Contains(registryToolNames(req.Tools), "generate_image") {
				t.Fatal("drawing before requested reference was processed")
			}
			return processorTestCallResult(n, "create_style", `{"style_name":"参考图配色","reference_attachment_ids":[],"notes":null}`), nil
		case 6:
			if req.SchemaName != createStyleSchemaName || len(imageWidths(t, req.InputItems)) != 1 {
				t.Fatal("style extraction dropped the selected JPG/PNG")
			}
			return processorTestResult(n, `{"name":"原图风格","palette":[{"name":"浅木","hex":"#aa9988"}],"materials":["橡木"],"lighting":"自然光","furniture_language":"简约","description":"浅木" }`), nil
		case 7:
			var args map[string]any
			if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
				t.Fatal(err)
			}
			args["step_name"], args["purpose"] = "D1P1", "color_plan"
			args["generation_mode"], args["internal_references"] = "image_to_image", []model.AgentInternalObject{page.Reference}
			raw, _ := json.Marshal(args)
			return processorTestCallResult(n, "generate_image", string(raw)), nil
		case 8:
			if !slices.Contains(registryToolNames(req.Tools), "build_document") {
				t.Fatal("all pairs ready but cannot assemble PDF")
			}
			return processorTestCallResult(n, "build_document", `{"title":"逐层平面对照","subtitle":null,"date":null}`), nil
		default:
			return processorTestResult(n, "已交付"), nil
		}
	}
	designTestRun(t, f)
	r, body, _ := f.repo.snapshot()
	g, err := loadDesignGoal(tasks.state)
	if err != nil || r.Run.Status != model.AgentRunStatusCompleted || len(g.Items) != 1 || child.newTasks != 1 || g.Document != docNo || renderer.calls != 1 || !strings.Contains(body, "逐层对比 PDF 已生成") {
		t.Fatalf("status=%s code=%s body=%s drawn=%d renders=%d doc=%q err=%v", r.Run.Status, r.Run.ErrorCode, body, child.newTasks, renderer.calls, g.Document, err)
	}
}

func TestFloorPDFRejectsReceiptMissingAnEntireFloor(t *testing.T) {
	pdf := []byte("%PDF-1.4")
	snap := []byte(`{"comparison":true,"sections":[],"pages":[{"image":"a","plan_image":"p1"},{"image":"b","plan_image":"p2"}]}`)
	r := rendererWithReceipt(t, func(r *proposalPDFReceipt) {
		r.Images, r.Sections = 2, 0
		r.Pages, r.CheckedPages = 2, 2 // Two floors plus a cover must be three pages.
	}, pdf)
	if _, err := r.Render(context.Background(), snap, proposalRenderMode); err == nil {
		t.Fatal("accepted a receipt with too few comparison pages")
	}
}

func TestFloorPDFQueryOnlyShowsCurrentDocument(t *testing.T) {
	service, repo, _, _ := queryFixture()
	run := &repo.snapshot.Run
	p, _ := floorPDFRequest(t)
	p.Workflow = "floorplan_color"
	raw, err := json.Marshal(model.AgentIntentRecord{Decision: "execute", Version: 1, Plan: p})
	if err != nil {
		t.Fatal(err)
	}
	run.DesignBriefJSON = string(raw)
	doc := model.AgentDocument{DocumentNo: "doc_" + repeatHex('a'), ConversationID: run.ConversationID, UserID: run.UserID, RunID: run.ID, Title: "平面对比", VersionNo: 1, ObjectKey: "documents/plan.pdf", CoverObjectKey: "documents/plan.png"}
	store := &queryDocumentsFixture{runDoc: &doc, docs: []model.AgentDocument{doc}}
	service.SetDocuments(store)
	view, err := service.RunSnapshot(context.Background(), run.UserID, run.TaskNo)
	if err != nil || len(view.Documents) != 1 || !view.Documents[0].CurrentRun || view.Documents[0].DocumentNo != doc.DocumentNo {
		t.Fatalf("missing current document: %+v %v", view.Documents, err)
	}
	doc.RunID--
	view, err = service.RunSnapshot(context.Background(), run.UserID, run.TaskNo)
	if err != nil || len(view.Documents) != 0 || store.userID != 0 {
		t.Fatalf("another task's PDF leaked: %+v %v", view.Documents, err)
	}
}
