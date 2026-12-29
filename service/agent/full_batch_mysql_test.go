package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"service/component"
	"service/model"
)

// The provider is local test data. Exercise the real charge, settlement,
// artifact registration and replay of a lost submission reply.
func fullBatchTestImage(t *testing.T, ctx context.Context, store *model.AIDrawStore, in ToolInvocation, reader *proposalImageReaderFake, status string, data []byte) (ToolOutcome, error) {
	t.Helper()
	runtime := NewImageToolRuntime(component.NewAIDrawService(store), model.NewAgentArtifactModel(store.DB))
	started, err := runtime.Advance(ctx, in)
	if err != nil || started.Status != "pending" {
		t.Fatalf("child admission: %s %s %v", started.Status, started.ErrorCode, err)
	}
	replay, err := runtime.Advance(ctx, in)
	if err != nil || replay.ChildTaskNo != started.ChildTaskNo {
		t.Fatalf("submission not idempotent: %v", err)
	}
	in.ChildTaskNo = started.ChildTaskNo
	child, err := store.BeginDispatch(ctx, in.ChildTaskNo)
	if err != nil {
		t.Fatal(err)
	}
	// Check what the executor actually receives after billing strips
	// untrusted agent_* fields, including on replay of the admission.
	if target := in.DesignTarget; target != nil && target.Kind == "color_plan" {
		var frozen struct {
			Kind    string `json:"agent_target_kind"`
			Purpose string `json:"agent_purpose"`
			Index   *int   `json:"agent_target_reference_index"`
		}
		want := 0
		if target.Previous != "" {
			want = 1
		}
		if json.Unmarshal([]byte(child.RequestPayload), &frozen) != nil || frozen.Kind != target.Kind ||
			frozen.Purpose != target.Kind || frozen.Index == nil || *frozen.Index != want {
			t.Fatal("dispatch lost the authenticated color-plan binding")
		}
	}
	if in.SpatialParent != "" || in.DesignTarget != nil && in.DesignTarget.RepairBox != nil {
		plan, err := model.NewAgentDrawReferenceModel(store.DB).OwnedPlan(ctx, in.Claim.Run.UserID, in.ChildTaskNo)
		if err != nil || plan.SourceArtifactID != in.DesignTarget.Previous || len(plan.InternalReferences) != 1 || plan.InternalReferences[0] != in.DesignTarget.Reference {
			t.Fatalf("dispatch must resolve only the current approved image and original plan: %v", err)
		}
	}
	settlement := model.AIDrawSettlement{TaskNo: in.ChildTaskNo, Status: status}
	if status == "success" {
		folder := fmt.Sprintf("ai_assets/agent/results/1/%s/%s/", in.ChildTaskNo, in.ExecutionID[5:37])
		raw := model.AgentStoredObject{ObjectKey: folder + "raw.png", MIMEType: "image/png", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
		preview := raw
		preview.ObjectKey = folder + "preview.png"
		manifest := model.AgentImageManifest{Version: 1, Images: []model.AgentStoredImage{{Raw: raw, Preview: &preview}}}
		settlement.GeneratedCount = 1
		settlement.ResultPayload, err = json.Marshal(map[string]any{"agent_storage": manifest})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err = store.Settle(ctx, settlement); err != nil {
		t.Fatal(err)
	}
	out, err := runtime.Advance(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if status == "success" {
		var result struct {
			Images []model.AgentArtifactSummary `json:"images"`
		}
		if json.Unmarshal(out.Output, &result) != nil || len(result.Images) != 1 {
			t.Fatal("artifact was not registered")
		}
		reader.data[result.Images[0].ArtifactID] = data
	}
	return out, nil
}

// Real MySQL admission, lease, usage, encrypted context, task and publication
// flow with the real preflight renderer. AI and file stores are fakes.
func TestFullBatchMySQLDrawsThenPublishes(t *testing.T) {
	for _, scenario := range []string{"complete", "booklet", "images_only", "reprice", "unknown_usage", "cancel", "quota", "drawing_failed", "model_changed", "refused"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("AGENT_RUN_MAX_TOOL_CALLS", "12")
			t.Setenv("AGENT_RUN_MAX_MODEL_REQUESTS", "16")
			t.Setenv("AGENT_RUNS_PER_USER_DAY", "20")
			if scenario == "quota" {
				t.Setenv("AGENT_RUNS_PER_USER_DAY", "2")
			}
			numImages := 4
			if scenario == "booklet" {
				numImages = 27
			}
			ctx := context.Background()
			registry, assets := NewToolRegistry(), newInternalAssetsFake()
			reader := &proposalImageReaderFake{data: map[string][]byte{}}
			var drawStore *model.AIDrawStore
			var draws []string
			images := &processorTestTool{testToolSteps: testToolSteps{defs: []ToolDefinition{ImageToolDefinition()}}, advance: func(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
				if in.DesignTarget == nil || in.DesignTarget.UnitStones != 5 || slices.Contains(draws, in.DesignTarget.ID) {
					t.Fatalf("unpriced or repeated drawing: %v", draws)
				}
				draws = append(draws, in.DesignTarget.ID)
				status := "success"
				if scenario == "drawing_failed" && len(draws) == 2 {
					status = "failed"
				}
				data := thumbnailTestImage(t, 240+len(draws), 180, "png")
				return fullBatchTestImage(t, ctx, drawStore, in, reader, status, data)
			}}
			book := NewBuildDocumentTool(nil)
			book.AssetRoot, book.InternalAssets, book.Images = t.TempDir(), assets, reader
			python, err := exec.LookPath("python3")
			if err != nil {
				t.Skip("python3 unavailable")
			}
			script, err := filepath.Abs("../designproposalpdf/render.py")
			if err != nil {
				t.Fatal(err)
			}
			book.renderer, err = NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: python, ScriptPath: script, AssetRoot: book.AssetRoot})
			if err != nil {
				t.Fatal(err)
			}
			published := 0
			book.Publish = func(_ context.Context, in ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error) {
				published++
				if len(draws) != numImages || scenario != "complete" && scenario != "booklet" || published != 1 || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
					t.Fatal("premature or repeated publication")
				}
				t.Logf("assembled %d images, %d PDF bytes, SHA-256=%x", numImages, len(pdf), sha256.Sum256(pdf))
				return &model.AgentDocument{DocumentNo: publishedDesignNo, Title: title, VersionNo: 1}, nil
			}
			designTestRegister(t, registry, NewReadDocumentTool(nil), ReadDocumentToolSpec())
			designTestRegister(t, registry, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
			designTestRegister(t, registry, images, ImageToolSpec())
			designTestRegister(t, registry, NewSaveSectionTool(), SaveSectionToolSpec())
			designTestRegister(t, registry, book, BuildDocumentToolSpec())
			registry.Enable("read_document", "analyze_plan", "generate_image", "save_section", "build_document")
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
			drawStore = model.NewAIDrawStore(db)
			if _, err := db.Exec("UPDATE ai_pricing SET stones=5 WHERE scene='ai_draw_single'"); err != nil {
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
			plan := model.AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "floorplan_color", Scope: "all", ExpectedOutput: "pdf", Target: "每层原图和彩平对比", PreserveStructure: true}
			onePDF := int64(1)
			plan.ExpectedCount = &onePDF
			if scenario == "images_only" {
				plan.ExpectedOutput, plan.ExpectedCount, plan.Target = "image", nil, "每层生成彩平"
			}
			var sections [][2]string
			if scenario == "booklet" {
				plan.Workflow, plan.Target = "design_document", "逐层彩平和逐房间效果图方案册"
				sections = [][2]string{{"design_note", "设计说明"}, {"concept", "设计理念"}, {"material_table", "材料表"}}
			}
			g := designGoal{Version: id, LastRun: id, Intent: plan, Sources: []string{"att_" + strings.Repeat("1", 32)}, PageAssets: map[string]model.AgentInternalObject{}, DrawScene: "ai_draw_single"}
			var pages []designPage
			for i := 1; i <= 4; i++ {
				page := designFixturePage(i, fmt.Sprintf("%d层", i), []int{6, 7, 6, 4}[i-1])
				page.Source = g.Sources[0]
				page.Reference, err = assets.Put(ctx, 1, cid, "image/png", thumbnailTestImage(t, 200+i, 180, "png"))
				if err != nil {
					t.Fatal(err)
				}
				g.PageAssets[page.key()] = page.Reference
				pages = append(pages, page)
			}
			g.Items, _ = g.selectTargets(pages)
			for _, item := range g.Items {
				if item.Kind == "room_render" {
					sections = append(sections, [2]string{"room_note", item.ID + " " + item.Label})
				}
			}
			hash := sha256.Sum256(nil)
			g.StyleHash = fmt.Sprintf("%x", hash[:8])
			g.refreshQuote(5, g.StyleHash, id)
			raw, err := json.Marshal(g)
			if err != nil || len(g.Items) != numImages {
				t.Fatal("invalid fixture", err)
			}
			if _, err = db.Exec("INSERT INTO agent_tasks(user_id,conversation_id,goal_json) VALUES(1,?,?)", cid, raw); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("UPDATE agent_runs SET status='completed' WHERE id=?", id); err != nil {
				t.Fatal(err)
			}
			in := runServiceInputFixture()
			in.ConversationID = initial.ConversationID
			token, ids, ceiling := g.fullBatchOffer()
			in.Prompt = fmt.Sprintf("整套出图 %s %d %d", token, len(ids), ceiling)
			svc := NewRunService(repo, worker.catalog, cipher, registry)
			first, err := svc.Create(ctx, 1, in)
			if err != nil {
				t.Fatal(err)
			}
			if reused, err := svc.Create(ctx, 1, in); err != nil || !reused.Reused || reused.TaskNo != first.TaskNo {
				t.Fatal("lost idempotency", err)
			}
			requests := 0
			worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
				return runMySQLResponder(func(_ context.Context, req ResponsesRequest, _ func(string) error) (*ResponsesResult, error) {
					requests++
					if req.IntentFormat || requests > numImages+len(sections)+1 {
						t.Fatal("unexpected planning or excess request")
					}
					if requests > numImages {
						if slices.Contains(registryToolNames(req.Tools), "generate_image") {
							t.Fatal("completed list offered a new drawing")
						}
						if requests == numImages+len(sections)+1 {
							response := processorTestResult(requests, "请交付成册")
							response.Refused = scenario == "refused"
							return response, nil
						}
						if !slices.Contains(registryToolNames(req.Tools), "save_section") {
							t.Fatalf("wasted closing request with no available chapter budget: %d", requests)
						}
						section := sections[requests-numImages-1]
						raw, _ := json.Marshal(map[string]string{"kind": section[0], "title": section[1], "content": section[1] + "的内容"})
						return processorTestCallResult(requests, "save_section", string(raw)), nil
					}
					if !slices.Contains(registryToolNames(req.Tools), "generate_image") {
						t.Fatalf("missing drawing tool, request=%d", requests)
					}
					var args map[string]any
					if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
						t.Fatal(err)
					}
					target := g.Items[requests-1]
					args["step_name"], args["purpose"] = target.ID, target.Kind
					args["generation_mode"], args["internal_references"] = "image_to_image", []model.AgentInternalObject{g.PageAssets[target.pageKey()]}
					raw, _ := json.Marshal(args)
					result := processorTestCallResult(requests, "generate_image", string(raw))
					if scenario == "unknown_usage" {
						result.Usage = ResponsesUsage{State: "missing"}
					}
					return result, nil
				}), nil
			}
			once := func(taskNo string) *model.AgentRunRecord {
				t.Helper()
				claimed, err := worker.RunOnce(ctx)
				if err != nil || !claimed {
					t.Fatalf("claimed=%v err=%v", claimed, err)
				}
				r, err := repo.Find(ctx, 1, taskNo)
				if err != nil {
					t.Fatal(err)
				}
				var balance, count int
				want := 1000 - len(draws)*5
				if scenario == "drawing_failed" && len(draws) == 2 {
					want += 5
				}
				if err := db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM ai_tasks WHERE user_id=1) FROM users WHERE id=1").Scan(&balance, &count); err != nil || balance != want || count != len(draws) {
					t.Fatalf("status=%s error=%s balance=%d want=%d charged jobs=%d draws=%d err=%v", r.Run.Status, r.Run.ErrorCode, balance, want, count, len(draws), err)
				}
				return r
			}
			parent := once(first.TaskNo)
			second, err := repo.ByIdempotency(ctx, 1, "auto_batch_"+first.TaskNo)
			query := NewQueryService(model.NewAgentQueryModel(db), &querySignerFixture{}, &querySignerFixture{}, registry)
			checkPaused := func(task string, want bool, maxCost int64) {
				t.Helper()
				snap, err := model.NewAgentQueryModel(db).OwnedRunSnapshot(ctx, 1, task)
				if err != nil {
					t.Fatal(err)
				}
				var receipt designGoal
				if json.Unmarshal(snap.DesignGoal, &receipt) != nil {
					t.Fatal("missing design receipt")
				}
				view, err := query.RunSnapshot(ctx, 1, task)
				if err != nil || view.DesignProgress == nil {
					t.Fatalf("missing progress %v", err)
				}
				if view.DesignProgress.FullBatchPaused != want {
					t.Fatalf("want pause=%t, got %t", want, view.DesignProgress.FullBatchPaused)
				}
				if !want && (view.DesignProgress.Completed != numImages || view.DesignProgress.PDFState != "generated") {
					t.Fatalf("final public receipt lost images or PDF: completed=%d state=%s", view.DesignProgress.Completed, view.DesignProgress.PDFState)
				}
				if want {
					token, targets, total := receipt.fullBatchOffer()
					if len(targets) != 1 || total != maxCost || token == "" || view.DesignProgress.FullBatchToken != token || len(snap.NextBatchTaskNo) != 0 {
						t.Fatalf("stale offer after pause: %v cap=%d", targets, total)
					}
					t.Setenv("AGENT_RUNS_PER_USER_DAY", "20")
					in.ClientRequestID = "reconfirm_batch_01"
					in.Prompt = fmt.Sprintf("整套出图 %s %d %d", token, len(targets), total)
					if _, err := svc.Create(ctx, 1, in); err != nil {
						t.Fatal("cannot confirm remaining work", err)
					}
				}
			}
			if scenario == "quota" {
				if second != nil || parent.Run.Status != "completed" || len(draws) != 3 {
					t.Fatal("quota did not preserve finished parent and stop the chain")
				}
				checkPaused(first.TaskNo, true, 5)
				return
			}
			if scenario == "drawing_failed" {
				if second != nil || parent.Run.Status != "failed" || len(draws) != 2 || requests != 2 {
					t.Fatalf("drawing failure issued more paid requests: %v %d", draws, requests)
				}
				return
			}
			if scenario == "unknown_usage" {
				if parent.Run.Status != "failed" || len(draws) != 0 || second != nil || requests != 1 {
					t.Fatalf("usage status=%s code=%s draws=%v requests=%d", parent.Run.Status, parent.Run.ErrorCode, draws, requests)
				}
				return
			}
			if parent.Run.Status != "completed" || len(draws) != 3 || requests != 3 || err != nil || second.Run.Status != "queued" || second.Run.ParentRunID == nil || *second.Run.ParentRunID != parent.Run.ID {
				t.Fatalf("first status=%s code=%s draws=%v requests=%d next=%v", parent.Run.Status, parent.Run.ErrorCode, draws, requests, err)
			}
			if scenario == "reprice" {
				if _, err := db.Exec("UPDATE ai_pricing SET stones=6 WHERE scene='ai_draw_single'"); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "model_changed" {
				worker.catalog, _ = agentCatalogTestService() // same code, different token prices
			}
			if scenario == "cancel" {
				if _, err := svc.Cancel(ctx, 1, first.TaskNo); err != nil {
					t.Fatal(err)
				}
				if claimed, err := worker.RunOnce(ctx); claimed || err != nil || len(draws) != 3 {
					t.Fatal("cancelled chain resumed", err)
				}
				return
			}
			child := once(second.Run.TaskNo)
			if scenario == "images_only" {
				if requests != 4 || !slices.Equal(draws, ids) || published != 0 || child.Run.Status != "completed" {
					t.Fatalf("unexpected request after image-only delivery: requests=%d status=%s", requests, child.Run.Status)
				}
				return
			}
			if scenario == "model_changed" || scenario == "refused" {
				if child.Run.Status != "failed" || published != 0 || scenario == "model_changed" && (requests != 3 || len(draws) != 3) {
					t.Fatalf("invalid continuation: status=%s requests=%d draws=%v", child.Run.Status, requests, draws)
				}
				if claimed, err := worker.RunOnce(ctx); claimed || err != nil {
					t.Fatal("continued after invalidation", err)
				}
				return
			}
			if scenario == "booklet" {
				for turn := 3; turn <= 11; turn++ {
					next, err := repo.ByIdempotency(ctx, 1, "auto_batch_"+child.Run.TaskNo)
					if child.Run.Status != "completed" || err != nil || next.Run.Status != "queued" || next.Run.ParentRunID == nil || *next.Run.ParentRunID != child.Run.ID || len(draws) != min(3*(turn-1), numImages) {
						t.Fatalf("turn=%d prior=%s code=%s requests=%d draws=%d err=%v", turn, child.Run.Status, child.Run.ErrorCode, requests, len(draws), err)
					}
					if turn == 11 {
						stale, err := query.RunSnapshot(ctx, 1, first.TaskNo)
						if err != nil || stale.NextBatchTaskNo != next.Run.TaskNo || stale.DesignProgress == nil || stale.DesignProgress.FullBatchPaused {
							t.Fatalf("offline client could not find last run from first receipt: turn=%d err=%v", turn, err)
						}
						live, err := query.RunSnapshot(ctx, 1, next.Run.TaskNo)
						if err != nil || live.DesignProgress == nil || !live.DesignProgress.FullBatchActive || live.DesignProgress.PDFState != "pending" || live.DesignProgress.Completed != 27 {
							t.Fatalf("missing live booklet state: %v", err)
						}
					}
					child = once(next.Run.TaskNo)
				}
			}
			state, err := worker.Tasks.Load(ctx, 1, cid)
			if err != nil {
				t.Fatal(err)
			}
			saved, err := loadDesignGoal(state)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "reprice" {
				if len(draws) != 3 || requests != 3 || saved.Quote.ApprovedRun != 0 || saved.Quote.Unit != 6 || published != 0 || saved.Document != "" {
					t.Fatalf("price changed but execution continued draws=%v requests=%d", draws, requests)
				}
				checkPaused(child.Run.TaskNo, true, 6)
				return
			} else if child.Run.Status != "completed" || !slices.Equal(draws, ids) || saved.Document != publishedDesignNo || !saved.imagesReady() || published != 1 {
				t.Fatalf("last status=%s code=%s draws=%v requests=%d document=%s published=%d", child.Run.Status, child.Run.ErrorCode, draws, requests, saved.Document, published)
			}
			if claimed, err := worker.RunOnce(ctx); claimed || err != nil {
				t.Fatal("extra continuation", err)
			}
			checkPaused(child.Run.TaskNo, false, 0)
		})
	}
}
