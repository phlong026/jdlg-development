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

	"service/model"
)

// Exercise real MySQL ownership, replay, accounting, artifact versioning and
// ReportLab preflight. Only the provider replies and blob stores are local fakes.
func TestSpatialMySQLChecksRepairsAndRepublishesBooklet(t *testing.T) {
	for _, scenario := range []string{"verified", "cancel_before_receipt", "split", "inspect_then_reject_repair", "unknown_initial_usage", "unknown_recheck_usage", "uncertain_child", "refunded_child"} {
		t.Run(scenario, func(t *testing.T) { testSpatialMySQLBooklet(t, scenario) })
	}
}

// Intercept only the final write, after the renderer has durably registered
// the child and before the run and its completion receipt commit.
type spatialCheckpointHook struct {
	model.AgentRunRepository
	before func(context.Context, int64) error
}

func (r *spatialCheckpointHook) Checkpoint(ctx context.Context, id int64, owner string, cp model.AgentRunCheckpoint) (*model.AgentRunRecord, error) {
	if cp.Status == model.AgentRunStatusCompleted && r.before != nil {
		before := r.before
		r.before = nil
		if err := before(ctx, id); err != nil {
			return nil, err
		}
	}
	return r.AgentRunRepository.Checkpoint(ctx, id, owner, cp)
}

func testSpatialMySQLBooklet(t *testing.T, scenario string) {
	t.Setenv("AGENT_RUN_MAX_TOOL_CALLS", "12")
	t.Setenv("AGENT_RUN_MAX_MODEL_REQUESTS", "16")
	t.Setenv("AGENT_RUNS_PER_USER_DAY", "20")
	ctx := context.Background()
	registry, assets := NewToolRegistry(), newInternalAssetsFake()
	db, repo, cipher, worker, initial := runMySQLV2Fixture(t, registry)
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
	if _, err := db.Exec("UPDATE ai_pricing SET stones=IF(scene='ai_draw_multi',7,5) WHERE scene IN ('ai_draw_single','ai_draw_multi')"); err != nil {
		t.Fatal(err)
	}
	worker.Tasks, worker.Assets = model.NewAgentTaskModel(db), assets
	worker.DesignPrice = func(ctx context.Context, scene string) (int64, error) {
		var price int64
		err := db.QueryRowContext(ctx, "SELECT stones FROM ai_pricing WHERE scene=?", scene).Scan(&price)
		return price, err
	}
	prior, err := repo.Find(ctx, 1, initial.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	id, cid := prior.Run.ID, prior.Run.ConversationID
	page := designFixturePage(1, "一层", 1)
	page.Source = "att_" + repeatHex('1')
	page.Spaces[0].Name, page.Spaces[0].Category = "卫生间", "bathroom"
	page.Reference, err = assets.Put(ctx, 1, cid, "image/png", thumbnailTestImage(t, 512, 384, "png"))
	if err != nil {
		t.Fatal(err)
	}
	one := int64(1)
	g := designGoal{Version: id, LastRun: id, Sources: []string{page.Source}, DrawScene: "ai_draw_single",
		Intent:     model.AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "design_document", Scope: "all", ExpectedOutput: "pdf", ExpectedCount: &one, Target: "彩平和卫生间效果图方案册", PreserveStructure: true},
		PageAssets: map[string]model.AgentInternalObject{page.key(): page.Reference}}
	g.Items, _ = g.selectTargets([]designPage{page})
	if len(g.Items) != 2 {
		t.Fatal("need floor and room")
	}
	hash := sha256.Sum256(nil)
	g.StyleHash = fmt.Sprintf("%x", hash[:8])
	g.refreshQuote(5, g.StyleHash, id)
	sections := []savedSection{
		{Kind: "design_note", Title: "设计说明", Content: "一层以原始平面图为准。"},
		{Kind: "concept", Title: "设计理念", Content: "卫生间干湿分离。"},
		{Kind: "material_table", Title: "材料表", Content: "|部位|材料|\n|---|---|\n|地面|防滑砖|"},
		{Kind: "room_note", Title: g.Items[1].Label, TargetID: g.Items[1].ID, Content: "洗手盆靠左，淋浴间在内侧。"},
	}
	marshal := func(v any) []byte {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	source := readDocumentSource{AttachmentID: page.Source, TotalPages: 1, Pages: []readDocumentSourcePage{{Page: 1, Reference: page.Reference}}}
	plan := marshal(map[string]any{"sources": []readDocumentSource{source}, "pages": []designPage{page}})
	if _, err = db.Exec("INSERT INTO agent_tasks(user_id,conversation_id,goal_json,plan_json,document_json) VALUES(1,?,?,?,?)", cid, marshal(g), plan, marshal(map[string]any{"sections": sections})); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE agent_runs SET status='completed' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}

	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	script, err := filepath.Abs("../designproposalpdf/render.py")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	renderer, err := NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: python, ScriptPath: script, AssetRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	capture := &draftCapture{next: renderer}
	book := NewBuildDocumentTool(capture)
	reader := &proposalImageReaderFake{data: map[string][]byte{}}
	book.AssetRoot, book.InternalAssets, book.Images = root, assets, reader
	docs, objects := model.NewAgentDocumentModel(db), &proposalWriterFake{}
	publisher := &ProposalPublisher{Objects: objects, Documents: docs}
	publisher.PDFToPPM, _ = exec.LookPath("pdftoppm")
	book.FindPublished, book.FindParent, book.Publish = docs.FindAnyByRun, docs.GetOwned, publisher.Publish
	store := model.NewAIDrawStore(db)
	draws, checks, requests := 0, 0, 0
	patch := model.AgentImageRegion{X: 5, Y: 21, Width: 13, Height: 28}
	var oldRoom string
	images := &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{ImageToolDefinition()}}, advance: func(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
		draws++
		target := in.DesignTarget
		if target == nil || draws > 3 {
			t.Fatal("unbound or repeated drawing")
		}
		if draws <= 2 {
			if target.ID != g.Items[draws-1].ID || target.UnitStones != 5 {
				t.Fatal("wrong initial quote")
			}
		} else if checks != 1 || target.ID != g.Items[1].ID || target.Previous != oldRoom || target.UnitStones != 7 || target.Box != page.Spaces[0].BBox || target.RepairBox == nil || *target.RepairBox != patch {
			t.Fatal("repair lacks the approved source, current result or separate mask")
		}
		status := "success"
		if draws == 3 {
			switch scenario {
			case "uncertain_child":
				status = "uncertain"
			case "refunded_child":
				status = "failed"
			}
		}
		return fullBatchTestImage(t, ctx, store, in, reader, status, thumbnailTestImage(t, 240+draws, 180, "png"))
	}}
	designTestRegister(t, registry, NewReadDocumentTool(nil), ReadDocumentToolSpec())
	designTestRegister(t, registry, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
	designTestRegister(t, registry, images, ImageToolSpec())
	designTestRegister(t, registry, NewSaveSectionTool(), SaveSectionToolSpec())
	designTestRegister(t, registry, book, BuildDocumentToolSpec())
	designTestRegister(t, registry, NewSpatialReviewTool(reader.Read), SpatialReviewToolSpec())
	registry.Enable("read_document", "analyze_plan", "generate_image", "save_section", "build_document", "review_space")
	svc := NewRunService(repo, worker.catalog, cipher, registry)
	svc.SetSpatialPrice(worker.DesignPrice)
	query := NewQueryService(model.NewAgentQueryModel(db), &querySignerFixture{}, &querySignerFixture{}, registry)
	query.SetDocuments(docs)
	query.SetSpatialPrice(worker.DesignPrice)
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(_ context.Context, req ResponsesRequest, _ func(string) error) (*ResponsesResult, error) {
			requests++
			if req.IntentFormat || slices.Contains(registryToolNames(req.Tools), "review_space") {
				t.Fatal("unexpected planner or model-selected review")
			}
			if oldRoom != "" {
				checks++
				widths := imageWidths(t, req.InputItems)
				if req.SchemaName != "spatial_check" || len(req.Tools) != 0 || checks > 2 || !slices.Equal(widths, []int{512, 241 + checks}) {
					t.Fatalf("review %d must receive the original plan and current result, got schema=%q tools=%v widths=%v", checks, req.SchemaName, registryToolNames(req.Tools), widths)
				}
				answer := spatialTestAnswer
				if checks == 1 || scenario == "inspect_then_reject_repair" {
					answer = strings.NewReplacer(`"layout":"match"`, `"layout":"conflict"`, `"x":0,"y":0,"width":0,"height":0`, `"x":5,"y":21,"width":13,"height":28`, "成图中洗手盆靠左，淋浴间也在内侧", "成图将淋浴间画到了门外").Replace(answer)
				}
				response := processorTestResult(requests, answer)
				if checks == 1 && scenario == "unknown_initial_usage" || checks == 2 && scenario == "unknown_recheck_usage" {
					response.Usage = ResponsesUsage{State: "missing"}
				}
				return response, nil
			}
			if requests > 2 {
				return processorTestResult(requests, "请交付方案册"), nil
			}
			var args map[string]any
			if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
				t.Fatal(err)
			}
			args["step_name"], args["purpose"] = g.Items[requests-1].ID, g.Items[requests-1].Kind
			args["generation_mode"], args["internal_references"] = "image_to_image", []model.AgentInternalObject{page.Reference}
			return processorTestCallResult(requests, "generate_image", string(marshal(args))), nil
		}), nil
	}
	failure := map[string]string{
		"unknown_initial_usage": "provider_outcome_unknown",
		"unknown_recheck_usage": "provider_outcome_unknown",
		"uncertain_child":       "provider_outcome_unknown",
		"refunded_child":        "image_generation_failed",
	}[scenario]
	execute := func(key, prompt string) (designGoal, RunSnapshotView) {
		t.Helper()
		in := runServiceInputFixture()
		in.ClientRequestID, in.ConversationID, in.Prompt = key, initial.ConversationID, prompt
		r, err := svc.Create(ctx, 1, in)
		if err != nil {
			t.Fatal("create", key, err)
		}
		if replay, err := svc.Create(ctx, 1, in); err != nil || !replay.Reused || replay.TaskNo != r.TaskNo {
			t.Fatal("duplicate submission", err)
		}
		tail, batches := r.TaskNo, 1
		if scenario == "cancel_before_receipt" && key == "spatial_repair_01" {
			worker.repo = &spatialCheckpointHook{AgentRunRepository: repo, before: func(c context.Context, id int64) error {
				unpublished, err := docs.FindAnyByRun(c, 1, cid, id)
				if err != nil || unpublished == nil || unpublished.ParentDocumentNo == "" {
					return fmt.Errorf("missing staged edition: %v", err)
				}
				if _, err := docs.GetOwned(c, 1, cid, unpublished.DocumentNo); !errors.Is(err, model.ErrAgentDocumentNotFound) {
					return fmt.Errorf("edition was visible before completion: %v", err)
				}
				view, err := query.RunSnapshot(c, 1, tail)
				if err != nil || view.DesignProgress == nil || view.DesignProgress.Items[1].Artifact.ArtifactID != oldRoom || len(view.Documents) != 1 {
					t.Error("a revision became visible ahead of its completed PDF", err)
				}
				_, err = repo.Cancel(c, 1, tail)
				return err
			}}
		}
		if scenario == "split" && key == "spatial_repair_01" {
			// Force all three boundaries, including the handoff of an
			// uncommitted candidate from the draw run to the review run.
			t.Setenv("AGENT_RUN_MAX_TOOL_CALLS", "1")
			batches = 4
		}
		for batch := 1; batch <= batches; batch++ {
			if claimed, err := worker.RunOnce(ctx); err != nil || !claimed {
				t.Fatal("claim", key, batch, err)
			}
			if batch < batches {
				original, err := query.RunSnapshot(ctx, 1, r.TaskNo)
				if err != nil || original.NextBatchTaskNo == "" || original.NextBatchTaskNo == tail || capture.calls != 1 {
					t.Fatalf("lost next batch at %d or published before verification: %v", batch, err)
				}
				tail = original.NextBatchTaskNo
			}
		}
		record, err := repo.Find(ctx, 1, tail)
		if err != nil {
			t.Fatal(err)
		}
		want, code := "completed", ""
		if key == "spatial_repair_01" && failure != "" {
			want, code = "failed", failure
		}
		if key == "spatial_repair_01" && scenario == "cancel_before_receipt" {
			want, code = "cancelled", "user_cancelled"
		}
		if record.Run.Status != want || record.Run.ErrorCode != code {
			t.Fatalf("%s status=%s code=%s requests=%d checks=%d draws=%d", key, record.Run.Status, record.Run.ErrorCode, requests, checks, draws)
		}
		view, err := query.RunSnapshot(ctx, 1, tail)
		if err != nil || view.DesignProgress == nil || view.DesignProgress.Completed != 2 || view.DesignProgress.PDFState != "generated" {
			t.Fatalf("%s invalid public receipt: %v", key, err)
		}
		task, err := worker.Tasks.Load(ctx, 1, cid)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := loadDesignGoal(task)
		if err != nil || len(saved.Items) != 2 || !model.IsAgentDocumentNo(saved.Document) {
			t.Fatalf("%s missing delivery: %v", key, err)
		}
		return saved, view
	}
	token, ids, stones := g.fullBatchOffer()
	first, view := execute("spatial_original_01", fmt.Sprintf("整套出图 %s %d %d", token, len(ids), stones))
	if capture.calls != 1 || draws != 2 || checks != 0 {
		t.Fatal("failed to create baseline")
	}
	oldRoom = first.Items[1].ArtifactID
	capture.snap = proposalSnapshot{}
	offer := view.DesignProgress.SpatialReview
	want, count := first.spatialOffer()
	if count != 1 || offer == nil || offer.ReviewToken != want || offer.RepairCount != 1 || offer.UnitStones != 7 || offer.MaxStones != 7 {
		t.Fatal("missing or stale public repair quote")
	}
	if scenario == "inspect_then_reject_repair" {
		inspected, report := execute("spatial_audit_01", "空间核验 "+offer.ReviewToken+" 0 0")
		next := report.DesignProgress.SpatialReview
		if draws != 2 || checks != 1 || capture.calls != 1 || inspected.Document != first.Document || next == nil || next.Status != "needs_review" || next.Attempts != 0 || next.ReviewToken == "" || next.ReviewToken == offer.ReviewToken || next.RepairCount != 1 || next.MaxStones != 7 {
			t.Fatal("an inspection alone must preserve the book and request a new approval before repair")
		}
		offer = next
	}
	saved, result := execute("spatial_repair_01", fmt.Sprintf("空间核验 %s %d %d", offer.ReviewToken, offer.RepairCount, offer.MaxStones))
	var balance, jobs, usage int
	wantBalance, wantJobs, wantChecks := 983, 3, 2
	switch scenario {
	case "unknown_initial_usage":
		wantBalance, wantJobs, wantChecks = 990, 2, 1
	case "uncertain_child":
		wantChecks = 1
	case "refunded_child":
		wantBalance, wantChecks = 990, 1
	}
	if err := db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM ai_tasks WHERE user_id=1),(SELECT COUNT(*) FROM agent_model_usage WHERE run_id>?) FROM users WHERE id=1", first.LastRun).Scan(&balance, &jobs, &usage); err != nil || balance != wantBalance || jobs != wantJobs || usage != wantChecks || draws != jobs || checks != usage {
		t.Fatalf("unexpected charge: balance=%d jobs=%d review usage=%d error=%v", balance, jobs, usage, err)
	}
	if claimed, err := worker.RunOnce(ctx); claimed || err != nil {
		t.Fatal("unexpected extra work", err)
	}
	report := result.DesignProgress.SpatialReview
	if scenario == "cancel_before_receipt" {
		if capture.calls != 2 || saved.Document != first.Document || saved.Items[1].ArtifactID != oldRoom || len(result.Documents) != 1 || result.Documents[0].DocumentNo != first.Document || result.DesignProgress.Items[1].Artifact.ArtifactID != oldRoom || report == nil || report.Status != "stopped" || report.ReviewToken == "" || report.RepairCount != 0 {
			t.Fatal("cancellation changed the original room, PDF or resume offer")
		}
		resumed, view := execute("spatial_resume_02", "空间核验 "+report.ReviewToken+" 0 0")
		if draws != 3 || checks != 2 || resumed.Document == first.Document || resumed.Items[1].ArtifactID == oldRoom || len(view.Documents) != 2 || view.Documents[0].DocumentNo != resumed.Document || view.DesignProgress.Items[1].Artifact.ArtifactID != resumed.Items[1].ArtifactID {
			t.Fatal("resume must publish only the previously checked candidate and its matching PDF")
		}
		return
	}
	if failure != "" {
		if saved.Document != first.Document || saved.Items[1].ArtifactID != oldRoom || capture.calls != 1 || len(result.Documents) != 1 || result.Documents[0].DocumentNo != first.Document || result.Usage.Unknown != strings.HasSuffix(scenario, "_usage") {
			t.Fatal("rejected or unknown operation changed the published version or usage")
		}
		if failure == "provider_outcome_unknown" {
			if report != nil && report.ReviewToken != "" {
				t.Fatal("offered a retry while awaiting reconciliation")
			}
			token, _ := saved.spatialOffer()
			retry := runServiceInputFixture()
			retry.ClientRequestID, retry.ConversationID, retry.Prompt = "spatial_replay_02", initial.ConversationID, "空间核验 "+token+" 1 7"
			if _, err := svc.Create(ctx, 1, retry); token == "" || !errors.Is(err, model.ErrAgentRunConflict) {
				t.Fatal("re-admitted unknown provider outcome", err)
			}
		}
		return
	}
	var payload []byte
	var frozen struct {
		Index int                    `json:"agent_target_reference_index"`
		Room  model.AgentImageRegion `json:"agent_crop_box"`
		Patch model.AgentImageRegion `json:"agent_repair_box"`
	}
	if err := db.QueryRow("SELECT request_payload FROM ai_tasks WHERE user_id=1 AND agent_run_id>? AND scene='ai_draw_multi'", first.LastRun).Scan(&payload); err != nil || json.Unmarshal(payload, &frozen) != nil || frozen.Index != 1 || frozen.Room != model.AgentImageRegion(page.Spaces[0].BBox) || frozen.Patch != patch {
		t.Fatal("drawing queue lost or confused the plan crop and result mask", err)
	}
	if checks != 2 || draws != 3 || report == nil || report.Checked != 1 || report.Attempts != 1 || len(report.Issues) != 1 {
		t.Fatal("unexpected attempts or missing inspection receipt")
	}
	if scenario == "inspect_then_reject_repair" {
		if report.Status != "needs_review" || report.Repaired != 0 || report.Issues[0].Status != "unresolved" || saved.Document != first.Document || saved.Items[1].ArtifactID != oldRoom || capture.calls != 1 || len(result.Documents) != 1 || result.Documents[0].DocumentNo != first.Document || result.DesignProgress.Items[1].Artifact.ArtifactID != oldRoom {
			t.Fatal("rejected candidate changed the current room or published a second booklet")
		}
		return
	}
	if saved.Spatial == nil || saved.Spatial.Status != "completed" || saved.Spatial.Repaired != 1 || saved.Spatial.Attempts != 1 || saved.Items[1].Previous != oldRoom || saved.Items[1].ArtifactID == oldRoom || saved.Items[0].ArtifactID != first.Items[0].ArtifactID || saved.Document == first.Document {
		t.Fatal("unverified or incomplete replacement")
	}
	if report.Status != "completed" || report.Repaired != 1 || len(result.Documents) != 2 || !result.Documents[0].CurrentRun || result.Documents[0].DocumentNo != saved.Document || result.Documents[1].DocumentNo != first.Document || result.DesignProgress.Items[1].Artifact.ArtifactID != saved.Items[1].ArtifactID {
		t.Fatal("public receipt did not select the corrected room and latest PDF")
	}
	snap := capture.snap
	if capture.calls != 2 || snap.Draft || len(snap.Sections) != 4 || len(snap.Pages) != 2 || snap.Pages[1].ArtifactID != saved.Items[1].ArtifactID || snap.Pages[1].PlanImage != "artifact-"+first.Items[0].ArtifactID || snap.Pages[1].RoomBox == nil || *snap.Pages[1].RoomBox != page.Spaces[0].BBox {
		t.Fatal("the new booklet must keep the original plan, location and sections with the rechecked room")
	}
	for i, no := range []string{first.Document, saved.Document} {
		doc, err := docs.GetOwned(ctx, 1, cid, no)
		if err != nil || doc.VersionNo != uint32(i+1) || i == 1 && doc.ParentDocumentNo != first.Document || !bytes.HasPrefix(objects.objects[doc.ObjectKey], []byte("%PDF-")) || bytes.Count(objects.objects[doc.ObjectKey], []byte("/Subtype /Image")) != 2 {
			t.Fatalf("version %d missing or incomplete: %v", i+1, err)
		}
		t.Logf("booklet v%d passed PDF preflight, %d bytes", doc.VersionNo, len(objects.objects[doc.ObjectKey]))
	}
}
