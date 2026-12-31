package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"service/component"
	"service/model"
)

// Opt-in because the original PDF, images and approved text must stay outside
// source control. The private fixture has manifest.json, input.pdf and a PNG
// named after each quoted target ID. Keys in Sections are the quoted titles.
type fullBatchReplay struct {
	Prompt   string
	Pages    map[int]analyzePlanResult
	Targets  []struct{ ID, Label, SHA256 string }
	Sections map[string]string
}

// The revision manifest is an independent expected result. Always repair
// from the original provider pixels in the workflow and compare the result
// before an artifact can be registered, including after a failed batch.
func replayLockedPlan(t *testing.T, source, provider, want []byte) []byte {
	t.Helper()
	locked, r, e := component.LockPlanGeometry(provider, source)
	if e != nil || r.ChangedPixels == 0 || !bytes.Equal(locked, want) {
		t.Fatal("provider plan was not reconstructed as expected", e)
	}
	if _, e = component.CheckPlanGeometry(locked, source); e != nil {
		t.Fatal(e)
	}
	return locked
}

// Use local Poppler on the uploaded PDF, not a stored plan snapshot. The
// recognition responses do not depend on a PDF text layer or a live model.
type replayPlanPages struct {
	readDocumentFake
	dir         string
	surveyEdge  int
	workerPages map[int][]byte
}

func (p *replayPlanPages) PageSizes(ctx context.Context, pdf []byte) ([]component.PDFPageSize, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	prefix := filepath.Join(p.dir, "page")
	edge := "1024"
	if os.Getenv("JDLG_GEOMETRY_REPLAY") == "1" {
		edge = fmt.Sprint(readDocumentPageEdge)
	}
	if p.surveyEdge > 0 {
		edge = strconv.Itoa(p.surveyEdge)
	}
	cmd := exec.CommandContext(ctx, "pdftoppm", "-l", "6", "-scale-to", edge, "-png", "-", prefix)
	cmd.Stdin = bytes.NewReader(pdf)
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	files, err := filepath.Glob(prefix + "-*.png")
	if err != nil || len(files) != 5 {
		return nil, fmt.Errorf("expected 5 pages, rendered %d", len(files))
	}
	p.render = map[int][]byte{}
	p.pages = nil
	for i, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if frozen, ok := p.workerPages[i+1]; ok {
			data = frozen
		}
		size, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		p.pages = append(p.pages, component.PDFPageSize{Width: float64(size.Width), Height: float64(size.Height)})
		p.render[i+1] = data
	}
	if os.Getenv("JDLG_GEOMETRY_REPLAY") == "1" {
		layers, err := replayPlanDimensions(ctx, pdf)
		if err != nil || len(layers) != len(p.pages) {
			return nil, fmt.Errorf("source dimensions: %v", err)
		}
		p.text = map[int][]component.PDFTextSpan{}
		for i, layer := range layers {
			if chains, conflict := checkPlanDimensions(layer); chains != 4 || conflict {
				return nil, fmt.Errorf("source page %d incomplete dimensions", i+1)
			}
			for _, span := range layer {
				x, y := span.CX*p.pages[i].Width/100, span.CY*p.pages[i].Height/100
				p.text[i+1] = append(p.text[i+1], component.PDFTextSpan{Text: span.Text, X0: x, X1: x, Y0: y, Y1: y})
			}
		}
	}
	return p.readDocumentFake.PageSizes(ctx, pdf)
}

func (p *replayPlanPages) RenderPage(_ context.Context, _ []byte, page int, size component.PDFPageSize, _ int) ([]byte, int, int, error) {
	p.renderN++
	return p.render[page], int(size.Width), int(size.Height), nil
}

func TestFullBatchMySQLFourFloorReplay(t *testing.T) {
	for _, scenario := range []string{"continuous", "resume"} {
		t.Run(scenario, func(t *testing.T) { replayFourFloors(t, scenario, false, nil) })
	}
}

// Unlike the standalone comparison renderer, this path starts with a new
// conversation and verifies approval, billing, recovery and the published ZIP.
func TestFullBatchMySQLFloorComparisonReplay(t *testing.T) {
	if os.Getenv("JDLG_COMPARISON_ZIP") == "" || os.Getenv("JDLG_GEOMETRY_ORIGINAL_ZIP") == "" {
		t.Skip("requires the original and corrected private comparison archives")
	}
	t.Setenv("JDLG_GEOMETRY_REPLAY", "1")
	for _, scenario := range []string{"continuous", "resume"} {
		t.Run(scenario, func(t *testing.T) { replayFourFloors(t, scenario, true, nil) })
	}
}

func replayFourFloors(t *testing.T, scenario string, comparison bool, gate *roomGateReplay) {
	root, out := os.Getenv("JDLG_REPLAY_FIXTURE"), os.Getenv("JDLG_REPLAY_OUTPUT")
	if root == "" {
		t.Skip("requires a private four-floor fixture")
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(out) || root == out {
		t.Fatal("use separate absolute paths for the fixture and output")
	}
	if comparison {
		out = filepath.Join(out, "workflow-one")
	}
	if gate != nil {
		if err := os.MkdirAll(out, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(out, scenario), 0700); err != nil {
			t.Fatal("use a new directory for the page replay", err)
		}
	}
	out = filepath.Join(out, scenario)
	if err := os.MkdirAll(out, 0700); err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var fixture fullBatchReplay
	if err := json.Unmarshal(read("manifest.json"), &fixture); err != nil || len(fixture.Targets) != 27 || len(fixture.Sections) != 26 || len(fixture.Pages) != 4 {
		t.Fatal("incomplete manifest", err)
	}
	t.Setenv("AGENT_RUN_MAX_TOOL_CALLS", "12")
	t.Setenv("AGENT_RUN_MAX_MODEL_REQUESTS", "16")
	t.Setenv("AGENT_RUNS_PER_USER_DAY", "20")
	ctx := context.Background()
	db := runProcessorMySQLDB(t)
	if _, err := db.Exec("ALTER TABLE users ADD status VARCHAR(20) DEFAULT 'active', ADD merge_status VARCHAR(20) DEFAULT 'normal', ADD user_type VARCHAR(20) DEFAULT 'miniprogram', ADD stones BIGINT UNSIGNED NOT NULL DEFAULT 1000"); err != nil {
		t.Fatal(err)
	}
	for _, setup := range []func() error{model.NewAITaskModel(db).InitTable, model.NewOSSFileModel(db).InitTable, model.NewUserOrderModel(db).InitTable, model.NewStoneRecordModel(db).InitTable, model.NewAIPricingModel(db, nil).InitTable} {
		if err := setup(); err != nil {
			t.Fatal(err)
		}
	}
	applyAgentMigrationFile(t, ctx, db, "agent_draw_v1_up.sql")
	applyAgentMigrationFile(t, ctx, db, "agent_tools_v1_up.sql")
	if _, err := db.Exec("UPDATE ai_pricing SET stones=20 WHERE scene='ai_draw_single'"); err != nil {
		t.Fatal(err)
	}
	files := NewAttachmentService(model.NewAgentAttachmentModel(db), &attachmentMemoryStorage{objects: map[string][]byte{}})
	pdf := read("input.pdf")
	base := os.Getenv("JDLG_GEOMETRY_ORIGINAL")
	var previous fullBatchReplay
	geometry := os.Getenv("JDLG_GEOMETRY_REPLAY") == "1"
	// Inject a failure on drawing 14 of 27 or on the last of four floors.
	failAfter, turns, materials := 13, 11, 14
	fonts, goal := os.Getenv("JDLG_REPLAY_FONTS"), "逐层彩平和逐房间效果图方案册"
	documentArgs := `{"title":"四层私宅｜新宋式室内设计方案册","subtitle":"四层住宅空间设计｜彩色平面图、空间效果图与材料说明","date":null}`
	var approved, original func(string, string) []byte
	if comparison {
		failAfter, turns, materials = 3, 2, 0
		fonts, goal = os.Getenv("JDLG_COMPARISON_FONTS"), "逐层彩平和原图对照册"
		documentArgs = `{"title":"四层平面图对照","subtitle":null,"date":null}`
		fixture.Prompt = "把这份户型图按楼层做成彩平，原图也放进去，方便我和家里人对照。二层选用第2页，不要第3页。每层一张，合并为对照册 PDF，请先列出清单和费用。"
		fixture.Targets = fixture.Targets[:4]
		approved = comparisonArchive(t, os.Getenv("JDLG_COMPARISON_ZIP"))
		original = comparisonArchive(t, os.Getenv("JDLG_GEOMETRY_ORIGINAL_ZIP"))
	} else if geometry {
		source, e := os.ReadFile(filepath.Join(base, "input.pdf"))
		manifest, me := os.ReadFile(filepath.Join(base, "manifest.json"))
		if !filepath.IsAbs(base) || base == root || e != nil || me != nil || !bytes.Equal(source, pdf) || json.Unmarshal(manifest, &previous) != nil || len(previous.Targets) != len(fixture.Targets) {
			t.Fatal("missing immutable replay inputs")
		}
	}
	uid := int64(1)
	if gate != nil {
		uid = gate.owner
		if uid > 2 {
			if _, err := db.ExecContext(ctx, "INSERT INTO users(id) VALUES(?)", uid); err != nil {
				t.Fatal(err)
			}
		}
	}
	uploaded, err := files.Upload(ctx, uid, "", "私宅平面图.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	split := &replayPlanPages{dir: t.TempDir()}
	if gate != nil {
		split.surveyEdge = gate.edge
		if gate.execute && (len(gate.documents) != 1 || gate.documents["D1"] != hashOf(pdf)) {
			t.Fatal("worker packet not bound to uploaded PDF")
		}
		split.workerPages = gate.workerPages
	}
	doc := NewReadDocumentTool(split)
	doc.PDF = files.Read
	registry, assets := NewToolRegistry(), newInternalAssetsFake()
	reader := &proposalImageReaderFake{data: map[string][]byte{}}
	total, failureTurn := len(fixture.Targets), failAfter/3+1
	var rooms *roomReplay
	if !comparison {
		rooms = newRoomReplay(t, read, registry, reader)
	}
	store := model.NewAIDrawStore(db)
	var draws, digests []string
	failures := 0
	images := &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{ImageToolDefinition()}}, advance: func(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
		target := in.DesignTarget
		if target == nil || target.UnitStones != 20 || slices.Contains(draws, target.ID) || len(draws) >= total {
			t.Fatal("unpriced, repeated or excess drawing")
		}
		want := &fixture.Targets[len(draws)]
		if comparison && target.Kind != "color_plan" {
			t.Fatalf("unexpected comparison target: %s", target.Kind)
		}
		if rooms != nil && target.Kind == "room_render" && (target.roomGuidance == "" || rooms.extracted[target.ID] != 1 || len(rooms.checked) != len(draws)-4) {
			t.Fatalf("drawing started before binding or previous inspection %s", target.ID)
		}
		if target.ID != want.ID || target.Label != want.Label || target.Page == 3 || target.Reference.SHA256 != hashOf(split.render[target.Page]) {
			t.Fatalf("wrong target or source page: %s", target.ID)
		}
		if scenario == "resume" && len(draws) == failAfter && failures == 0 {
			failures++
			return fullBatchTestImage(t, ctx, store, in, reader, "failed", nil)
		}
		var data []byte
		if comparison {
			corrected := approved(target.ID, target.Label)
			want.SHA256 = hashOf(corrected)
			data = replayLockedPlan(t, split.render[target.Page], original(target.ID, target.Label), corrected)
		} else {
			data = read(target.ID + ".png")
		}
		if !comparison && geometry && target.Kind == "color_plan" {
			old := previous.Targets[len(draws)]
			provider, e := os.ReadFile(filepath.Join(base, target.ID+".png"))
			if e != nil || old.ID != target.ID || hashOf(provider) != old.SHA256 {
				t.Fatal("original color plan mismatch")
			}
			data = replayLockedPlan(t, split.render[target.Page], provider, data)
		}
		digest := hashOf(data)
		if digest != want.SHA256 || slices.Contains(digests, digest) {
			t.Fatalf("substituted or repeated original: %s", target.ID)
		}
		draws = append(draws, target.ID)
		digests = append(digests, digest)
		return fullBatchTestImage(t, ctx, store, in, reader, "success", data)
	}}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../designproposalpdf/render.py")
	if err != nil {
		t.Fatal(err)
	}
	assetRoot := t.TempDir()
	renderer, err := NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: python, ScriptPath: script, AssetRoot: assetRoot, FontDir: fonts})
	if err != nil {
		t.Fatal(err)
	}
	var receipt proposalPDFReceipt
	renderer.runner = func(ctx context.Context, dir, python string, args ...string) ([]byte, error) {
		data, err := runProposalCommand(ctx, dir, python, args...)
		if err == nil {
			err = json.Unmarshal(data, &receipt)
		}
		return data, err
	}
	capture := &draftCapture{next: renderer}
	book := NewBuildDocumentTool(capture)
	book.VerifyPlanGeometry = geometry
	book.AssetRoot, book.InternalAssets, book.Images = assetRoot, assets, reader
	docs, objects := model.NewAgentDocumentModel(db), &proposalWriterFake{}
	pub := &ProposalPublisher{Objects: objects, Documents: docs}
	pub.PDFToPPM, err = exec.LookPath("pdftoppm")
	if err != nil {
		t.Fatal(err)
	}
	book.FindPublished, book.FindParent, book.Publish = docs.FindAnyByRun, docs.GetOwned, pub.Publish
	designTestRegister(t, registry, doc, ReadDocumentToolSpec())
	designTestRegister(t, registry, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
	designTestRegister(t, registry, images, ImageToolSpec())
	designTestRegister(t, registry, NewSaveSectionTool(), SaveSectionToolSpec())
	designTestRegister(t, registry, book, BuildDocumentToolSpec())
	registry.Enable("read_document", "analyze_plan", "generate_image", "save_section", "build_document")
	repo := model.NewAgentRunModel(db)
	catalog, _ := agentCatalogTestService()
	cipher, _, _ := runCipherFixture(t)
	worker := NewRunProcessor(repo, catalog, files, cipher, model.NewAgentUsageModel(db), registry)
	if rooms != nil {
		registry.Enable("read_document", "analyze_plan", "generate_image", "save_section", "build_document", "review_space")
	}
	// Ordinary full-book cases replay legacy approvals. New conversations
	// exercise the gate first, then simulate only explicitly selected views.
	worker.RequireRoomWorkflow = comparison || gate != nil
	if gate != nil {
		worker.RoomDeliveryDir = gate.dir
	}
	worker.Tasks, worker.Assets = model.NewAgentTaskModel(db), assets
	worker.DesignPrice = func(ctx context.Context, scene string) (int64, error) {
		var price int64
		err := db.QueryRowContext(ctx, "SELECT stones FROM ai_pricing WHERE scene=?", scene).Scan(&price)
		return price, err
	}
	svc := NewRunService(repo, catalog, cipher, registry)
	in := CreateRunInput{ClientRequestID: "replay_start", ModelCode: "design_pro", Prompt: fixture.Prompt, AttachmentIDs: []string{uploaded.AttachmentID}}
	initial, err := svc.Create(ctx, uid, in)
	if err != nil {
		t.Fatal(err)
	}
	start, err := repo.Find(ctx, uid, initial.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	cid := start.Run.ConversationID
	load := func() *model.AgentTaskState {
		t.Helper()
		state, err := worker.Tasks.Load(ctx, uid, cid)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	selected := []int{1, 2, 4, 5}
	n := 0
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(_ context.Context, req ResponsesRequest, _ func(string) error) (*ResponsesResult, error) {
			n++
			switch n {
			case 1:
				plan := intentTestPlan()
				plan.Workflow, plan.Target, plan.Scope, plan.ExpectedOutput, plan.ExpectedCount, plan.PreserveStructure = "design_document", goal, "all", "pdf", nil, true
				plan.AttachmentIDs = in.AttachmentIDs
				return processorTestResult(n, intentTestJSON(t, plan)), nil
			case 2:
				return processorTestCallResult(n, "read_document", string(readDocumentArgs(t, uploaded.AttachmentID, "[1,2,3,4,5]"))), nil
			case 3, 5, 7, 9:
				var state struct{ Sources []readDocumentSource }
				if json.Unmarshal(load().Plan, &state) != nil || len(state.Sources) != 1 || len(state.Sources[0].Pages) != 5 {
					t.Fatal("missing five page split")
				}
				page := selected[(n-3)/2]
				if book.VerifyPlanGeometry {
					entry := state.Sources[0].Pages[page-1]
					if entry.DimensionChains != 4 || entry.DimensionConflict {
						t.Fatalf("unverified dimension chain on page %d", page)
					}
				}
				args := mustJSON(t, map[string]any{"page": page, "reference": state.Sources[0].Pages[page-1].Reference, "text_layer": []any{}})
				return processorTestCallResult(n, "analyze_plan", string(args)), nil
			case 4, 6, 8, 10:
				if req.SchemaName != analyzePlanSchemaName {
					t.Fatalf("expected plan recognition, got %q", req.SchemaName)
				}
				return processorTestResult(n, string(mustJSON(t, fixture.Pages[selected[(n-4)/2]]))), nil
			default:
				return processorTestResult(n, "请确认绘图清单和费用。"), nil
			}
		}), nil
	}
	once := func(task, status string) *model.AgentRunRecord {
		t.Helper()
		claimed, runErr := worker.RunOnce(ctx)
		r, err := repo.Find(ctx, uid, task)
		if err != nil {
			t.Fatal(err)
		}
		if !claimed || runErr != nil || r.Run.Status != status {
			t.Fatalf("run %d status=%s code=%s requests=%d draws=%d err=%v", r.Run.ID, r.Run.Status, r.Run.ErrorCode, n, len(draws), runErr)
		}
		return r
	}
	once(initial.TaskNo, "completed")
	g, err := loadDesignGoal(load())
	if gate != nil {
		var balance int
		if err != nil || len(draws) != 0 || split.renderN != 5 || !bytes.Equal(split.pdf, pdf) || !slices.Equal(g.ExcludedPages, []int{3}) ||
			db.QueryRowContext(ctx, "SELECT stones FROM users WHERE id=?", start.Run.UserID).Scan(&balance) != nil || balance != 1000 {
			t.Fatal("unexpected strict replay input, dispatch or charge")
		}
		// Preserve the exact worker bytes for offline intake. Never infer
		// their hash from a new rasterization or from the survey packet.
		for key, sha := range g.roomPages() {
			data, err := assets.GetOwned(ctx, uid, cid, g.PageAssets[key])
			if err != nil || g.PageAssets[key].MIMEType != "image/png" || hashOf(data) != sha || filepath.Base(key) != key {
				t.Fatal("invalid frozen worker page")
			}
			if err := os.WriteFile(filepath.Join(out, key+".png"), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		gate.verify(t, g, split)
		if gate.execute {
			d := replayRoomDispatch{store: store, worker: worker, service: svc, images: images,
				reader: reader, rooms: rooms, read: read, load: load, once: once}
			d.run(t, uid, initial.ConversationID, out, fixture, g)
		}
		return
	}
	if err != nil || floorComparison(g.Intent) != comparison || len(g.Items) != total || len(draws) != 0 || split.renderN != 5 || !bytes.Equal(split.pdf, pdf) || !slices.Equal(g.ExcludedPages, []int{3}) {
		t.Fatalf("wrong quote: %v, items=%d, excluded=%v, pages=%d, requests=%d", err, len(g.Items), g.ExcludedPages, split.renderN, n)
	}
	token, ids, cap := g.fullBatchOffer()
	if token == "" || len(ids) != total || cap != int64(20*total) {
		t.Fatalf("full-batch offer: %d items, %d stones", len(ids), cap)
	}
	t.Logf("verified new conversation and fresh %d-item quote for %d stones", total, cap)
	// The second path also exercises the phone review endpoints. A saved
	// review must invalidate the old scope without dispatching any job.
	if !comparison && scenario == "resume" {
		plans := PlanReviewService{Repo: model.NewAgentQueryModel(db), Assets: assets}
		f, err := plans.Read(ctx, 1, initial.TaskNo)
		if err != nil || len(f.Floors) != 4 || f.Floors[1].Page != 2 || len(f.Floors[1].Rooms) != 7 {
			t.Fatal("review page mismatch", err)
		}
		data, mime, err := plans.Preview(ctx, 1, initial.TaskNo, f.Floors[1].ID)
		// The phone endpoint has a 1280px cap. Check both the full original
		// used by the drawing job and every byte returned to the phone.
		frozen, rawErr := assets.GetOwned(ctx, 1, cid, g.PageAssets["D1P2"])
		expected, _, previewErr := thumbnailAtEdge(split.render[2], "image/png", 1280)
		if rawErr != nil || previewErr != nil || !bytes.Equal(frozen, split.render[2]) || err != nil || mime != "image/png" || !bytes.Equal(data, expected) {
			t.Fatal("reviewed page was not p2", err)
		}
		if _, _, err = plans.Preview(ctx, 1, initial.TaskNo, "D1P3"); err == nil {
			t.Fatal("unused alternative disclosed")
		}
		f.Style.Name = "新宋式"
		f.Style.Description = "保留平面结构和风格统一"
		if err = plans.Save(ctx, 1, initial.TaskNo, f); err != nil {
			t.Fatal("save reviewed quote", err)
		}
		old := CreateRunInput{ClientRequestID: "replay_stale_quote", ConversationID: initial.ConversationID, ModelCode: "design_pro", Prompt: fmt.Sprintf("整套出图 %s %d %d", token, len(ids), cap)}
		if _, err := svc.Create(ctx, 1, old); err == nil {
			t.Fatal("stale quote accepted")
		}
		before := token
		g, err = loadDesignGoal(load())
		if err != nil {
			t.Fatal(err)
		}
		token, ids, cap = g.fullBatchOffer()
		view, err := NewQueryService(plans.Repo, &querySignerFixture{}, &querySignerFixture{}, registry).RunSnapshot(ctx, 1, initial.TaskNo)
		if err != nil || view.DesignProgress == nil || view.DesignProgress.Estimate == nil || view.DesignProgress.Estimate.Balance != 1000 || !view.DesignProgress.PlanConfirmed || token == "" || before == token || view.DesignProgress.FullBatchToken != token || len(ids) != 27 || cap != 540 || len(draws) != 0 {
			t.Fatal("review did not refresh unspent quote", err)
		}
		t.Log("reviewed floor 2 and style, original quote invalid, 27 images and balance unchanged")
	}
	in = CreateRunInput{ClientRequestID: "replay_quote", ConversationID: initial.ConversationID, ModelCode: "design_pro", Prompt: fmt.Sprintf("整套出图 %s %d %d", token, len(ids), cap)}
	first, err := svc.Create(ctx, 1, in)
	if err != nil {
		t.Fatal(err)
	}
	if dupe, err := svc.Create(ctx, 1, in); err != nil || !dupe.Reused || dupe.TaskNo != first.TaskNo {
		t.Fatal("duplicate approval", err)
	}
	n = 0
	var sections [][2]string
	if !comparison {
		sections = [][2]string{{"design_note", "设计说明"}, {"concept", "设计理念"}, {"material_table", "材料表"}}
		for _, target := range g.Items[4:] {
			sections = append(sections, [2]string{"room_note", target.ID + " " + target.Label})
		}
	}
	buildAt := total + len(sections) + 1
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(_ context.Context, req ResponsesRequest, _ func(string) error) (*ResponsesResult, error) {
			if rooms != nil && (req.SchemaName == "room_brief" || req.SchemaName == "spatial_check") {
				return rooms.respond(t, req, g.Items[n-1]), nil
			}
			n++
			if req.IntentFormat || n > buildAt {
				t.Fatal("unexpected replanning or excess request")
			}
			if n <= total {
				target := g.Items[n-1]
				var args map[string]any
				if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
					t.Fatal(err)
				}
				args["step_name"], args["purpose"] = target.ID, target.Kind
				args["generation_mode"], args["internal_references"] = "image_to_image", []model.AgentInternalObject{g.PageAssets[target.pageKey()]}
				return processorTestCallResult(n, "generate_image", string(mustJSON(t, args))), nil
			}
			if slices.Contains(registryToolNames(req.Tools), "generate_image") {
				t.Fatal("drawing still offered after the last result")
			}
			if n == buildAt {
				if !slices.Contains(registryToolNames(req.Tools), "build_document") {
					t.Fatal("missing document tool after all drawings and sections")
				}
				return processorTestCallResult(n, "build_document", documentArgs), nil
			}
			section := sections[n-total-1]
			args := map[string]string{"kind": section[0], "title": section[1], "content": fixture.Sections[section[1]]}
			return processorTestCallResult(n, "save_section", string(mustJSON(t, args))), nil
		}), nil
	}
	query := NewQueryService(model.NewAgentQueryModel(db), &querySignerFixture{}, &querySignerFixture{}, registry)
	query.SetDocuments(docs)
	var chain []map[string]any
	var last *model.AgentRunRecord
	var lastProgress *QueryDesignProgress
	task := first.TaskNo
	if scenario == "resume" {
		turns++
	}
	for turn := 1; turn <= turns; turn++ {
		status := "completed"
		if scenario == "resume" && turn == failureTurn {
			status = "failed"
		}
		r := once(task, status)
		if last != nil && (r.Run.ParentRunID == nil || *r.Run.ParentRunID != last.Run.ID) {
			t.Fatal("broken parent link", turn)
		}
		last = r
		progress, err := query.RunSnapshot(ctx, 1, task)
		if err != nil || progress.DesignProgress == nil {
			t.Fatal("missing public receipt", err)
		}
		p := progress.DesignProgress
		lastProgress = p
		var balance, jobs, documents int
		if err := db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM ai_tasks WHERE user_id=1),(SELECT COUNT(*) FROM agent_documents WHERE user_id=1) FROM users WHERE id=1").Scan(&balance, &jobs, &documents); err != nil {
			t.Fatal(err)
		}
		want := min(turn*3, total)
		if failures != 0 {
			want = min(failAfter+3*(turn-failureTurn), total)
		}
		if len(draws) != want || jobs != want+failures || balance != 1000-20*want || p.Completed != want || p.Total != total || p.FullBatchPaused {
			t.Fatalf("turn %d: draws=%d jobs=%d balance=%d completed=%d total=%d paused=%t", turn, len(draws), jobs, balance, p.Completed, p.Total, p.FullBatchPaused)
		}
		requests := n
		if failures > 0 && status != "failed" {
			requests++
		}
		t.Logf("batch=%d images=%d jobs=%d balance=%d PDF=%s requests=%d", turn, want, jobs, balance, p.PDFState, requests)
		chain = append(chain, map[string]any{"batch": turn, "status": r.Run.Status, "error": r.Run.ErrorCode, "run": r.Run.ID, "images": p.Completed, "jobs": jobs, "balance": balance, "pdf": p.PDFState, "documents": documents, "requests": requests})
		if status == "failed" {
			if r.Run.ErrorCode != "image_generation_failed" {
				t.Fatal("wrong failure category", r.Run.ErrorCode)
			}
			renewed, err := loadDesignGoal(load())
			if err != nil {
				t.Fatal(err)
			}
			code, left, stones := renewed.fullBatchOffer()
			remaining := ids[failAfter:]
			if code == "" || !slices.Equal(left, remaining) || stones != int64(20*len(remaining)) || p.FullBatchToken != code || p.FullBatchCount != len(remaining) || p.FullBatchMaxStones != stones || progress.NextBatchTaskNo != "" || documents != 0 || capture.calls != 0 {
				t.Fatalf("incorrect recovery quote: code=%s remaining=%d/%d stones=%d/%d", r.Run.ErrorCode, len(left), p.FullBatchCount, stones, p.FullBatchMaxStones)
			}
			if claimed, err := worker.RunOnce(ctx); claimed || err != nil {
				t.Fatal("continued after failure without user approval", err)
			}
			chain[len(chain)-1]["retry_targets"] = left
			chain[len(chain)-1]["retry_budget"] = stones
			in.ClientRequestID = "replay_resume"
			in.Prompt = fmt.Sprintf("整套出图 %s %d %d", p.FullBatchToken, p.FullBatchCount, p.FullBatchMaxStones)
			first, err = svc.Create(ctx, 1, in)
			if err != nil {
				t.Fatal(err)
			}
			last, task = nil, first.TaskNo
			n = len(draws)
			continue
		}
		if turn < turns {
			original, err := query.RunSnapshot(ctx, 1, first.TaskNo)
			if err != nil || original.NextBatchTaskNo == "" || original.NextBatchTaskNo == task || documents != 0 || capture.calls != 0 {
				t.Fatal("missing continuation or premature publication", turn, err)
			}
			task = original.NextBatchTaskNo
		} else if p.PDFState != "generated" || documents != 1 || progress.NextBatchTaskNo != "" {
			t.Fatal("missing final document or extra continuation")
		}
	}
	if claimed, err := worker.RunOnce(ctx); claimed || err != nil {
		t.Fatal("unexpected extra worker turn", err)
	}
	if !slices.Equal(draws, ids) || capture.calls != 1 || len(capture.snap.Pages) != total || len(capture.snap.Sections) != len(sections) || receipt.CheckedPages != receipt.Pages || receipt.Materials != materials || receipt.Images != total || (comparison && receipt.Pages != 5) {
		t.Fatalf("incomplete document, images=%d sections=%d receipt=%+v", len(capture.snap.Pages), len(capture.snap.Sections), receipt)
	}
	plans := map[string]string{}
	artifacts := model.NewAgentArtifactModel(db)
	storage := &attachmentMemoryStorage{objects: objects.objects}
	for i, page := range capture.snap.Pages {
		item := g.Items[i]
		if page.TargetID != item.ID || hashOf(reader.data[page.ArtifactID]) != digests[i] {
			t.Fatalf("wrong published image %s", item.ID)
		}
		artifact, err := artifacts.GetOwned(ctx, 1, cid, page.ArtifactID)
		if err != nil {
			t.Fatal(err)
		}
		storage.objects[artifact.Metadata.Raw.ObjectKey] = reader.data[page.ArtifactID]
		if comparison && page.PlanImage != "floor-"+item.ID {
			t.Fatalf("wrong source paired with %s", item.ID)
		}
		if item.Kind == "color_plan" {
			plans[item.ID] = page.Image
			continue
		}
		if page.PlanImage == "" || page.PlanImage != plans[item.pageKey()] || page.RoomBox == nil || item.RoomBox == nil || *page.RoomBox != *item.RoomBox {
			t.Fatalf("missing or wrong floor locator %s", item.ID)
		}
	}
	published, err := docs.FindByRun(ctx, 1, cid, last.Run.ID)
	if err != nil || published == nil {
		t.Fatal("missing publication", err)
	}
	document := objects.objects[published.ObjectKey]
	if hashOf(document) != receipt.SHA256 || !bytes.HasPrefix(document, []byte("%PDF-")) || len(objects.objects[published.CoverObjectKey]) == 0 {
		t.Fatal("stored document or cover mismatch")
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(out, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("booklet.pdf", document)
	write("cover.png", objects.objects[published.CoverObjectKey])
	audit := map[string]any{"input_sha256": hashOf(pdf), "scenario": scenario, "mode": "isolated MySQL, Poppler input pages, replayed model and drawing responses, memory storage", "pages": selected, "excluded": g.ExcludedPages, "batch_log": chain, "targets": fixture.Targets, "render": receipt}
	delivery := DeliverableService{Queries: query, Images: storage, PDF: storage, Docs: docs}
	audit["package"] = verifyReplayPackage(t, delivery, task, out, g.Items, digests, receipt.SHA256)
	if rooms != nil {
		rooms.finish(t, load(), lastProgress, audit)
		if os.Getenv("JDLG_REPLAY_PAGE_BOOK") == "1" {
			cfg := ProposalPDFConfig{PythonPath: python, ScriptPath: script, PDFToPPM: pub.PDFToPPM, AssetRoot: assetRoot, FontDir: fonts}
			replayPageBook(t, db, book, cfg, task, filepath.Join(out, "pages-checked"))
		}
	}
	write("receipt.json", mustJSON(t, audit))
}

// Read the closed archive back independently. Both the shared room names and
// the filenames must resolve to the same bytes as the accepted publication.
func verifyReplayPackage(t *testing.T, service DeliverableService, task, out string, items []DesignTarget, digests []string, pdfHash string) []string {
	t.Helper()
	file, err := os.CreateTemp(out, "package-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(file.Name())
	err = service.Write(context.Background(), file, 1, task, "")
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		t.Fatal("package write failed", err, closeErr)
	}
	z, err := zip.OpenReader(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if len(z.File) != len(items)+1 {
		t.Fatalf("package has %d entries", len(z.File))
	}
	var names []string
	for i, entry := range z.File {
		prefix, suffix, want := "设计方案-", ".pdf", pdfHash
		if i < len(items) {
			prefix, suffix, want = items[i].pageKey()+"/"+items[i].ID+"-", ".png", digests[i]
		}
		if !strings.HasPrefix(entry.Name, prefix) || !strings.HasSuffix(entry.Name, suffix) || strings.ContainsAny(entry.Name, "\\") || strings.Contains(entry.Name, "..") {
			t.Fatalf("unexpected package entry %s", entry.Name)
		}
		input, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(input)
		if closeErr := input.Close(); err != nil || closeErr != nil || hashOf(raw) != want {
			t.Fatalf("package entry %s bytes mismatch", entry.Name)
		}
		names = append(names, entry.Name)
	}
	if err := os.Rename(file.Name(), filepath.Join(out, "deliverables.zip")); err != nil {
		t.Fatal(err)
	}
	return names
}
