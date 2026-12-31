package agent

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"service/model"
)

// Use a server-approved mobile batch, without a planning call. Every downstream
// collaborator is in memory, including the queue that would create a billed child.
func preflightBatchFixture(t *testing.T) (*processorTestFixture, *imageToolDrawFake, designGoal) {
	t.Helper()
	assets, registry := newInternalAssetsFake(), NewToolRegistry()
	draw := &imageToolDrawFake{}
	designTestRegister(t, registry, NewImageToolRuntime(draw, designTestArtifacts{}), ImageToolSpec())
	designTestRegister(t, registry, NewReadDocumentTool(&readDocumentFake{}), ReadDocumentToolSpec())
	designTestRegister(t, registry, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
	designTestRegister(t, registry, NewSaveSectionTool(), SaveSectionToolSpec())
	designTestRegister(t, registry, NewBuildDocumentTool(nil), BuildDocumentToolSpec())
	registry.Enable("read_document", "analyze_plan", "save_section", "build_document", "generate_image")
	ref, err := assets.Put(context.Background(), 42, 8, "image/png", []byte("frozen plan page"))
	if err != nil {
		t.Fatal(err)
	}
	src := "att_" + strings.Repeat("a", 32)
	page := designPage{Source: src, Page: 1, FloorName: "一层", Reference: ref, Spaces: []analyzePlanRoom{
		{Name: "厨房", Category: "kitchen", HasLabel: true, BBox: analyzePlanBox{X: 10, Y: 20, Width: 30, Height: 40}},
	}}
	source := readDocumentSource{AttachmentID: src, TotalPages: 1, Pages: []readDocumentSourcePage{{Page: 1, Reference: ref}}}
	s := &model.AgentTaskState{Plan: mustJSON(t, map[string]any{"pages": []designPage{page}, "sources": []readDocumentSource{source}})}
	g := designGoal{Version: 102, LastRun: 102, Sources: []string{src}, DrawScene: "ai_draw_single", StyleHash: bookHash(nil)[:16],
		Intent: model.AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "design_document", Scope: "all", ExpectedOutput: "pdf", PreserveStructure: true}}
	if note, err := g.refreshSelection(s, ""); err != nil || note != "" {
		t.Fatal(note, err)
	}
	g.refreshQuote(5, g.StyleHash, 102)
	cmd := mobileBatchPrefix + g.batchToken() + " D1P1R1"
	var approved designGoal
	raw, record, err := approved.prepareMobileBatch(cmd, 102, 103, mustJSON(t, g))
	if err != nil {
		t.Fatal(err)
	}
	s.Goal = raw
	f := designTestTurn(t, registry, &taskStateFake{state: s}, assets, 103, cmd)
	f.editState(t, func(_ *model.AgentRunRecord, state *RunExecutionContext) {
		for _, def := range registry.Definitions() {
			state.Tools = append(state.Tools, RunToolDefinition{def.Name, def.Description, def.Parameters})
		}
		state.DesignVersion, state.RequestPurpose, state.Intent = approved.Version, runPurposeExecution, record
	})
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if n != 1 || req.IntentFormat {
			t.Fatal("unexpected additional model request", n)
		}
		var args map[string]any
		if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
			t.Fatal(err)
		}
		args["step_name"], args["purpose"] = "D1P1R1", "room_render"
		args["generation_mode"], args["internal_references"] = "image_to_image", []model.AgentInternalObject{ref}
		return processorTestCallResult(n, "generate_image", string(mustJSON(t, args))), nil
	}
	return f, draw, approved
}

func preflightGateFixture(t *testing.T, g designGoal, changes ...string) *RoomPreflightGate {
	t.Helper()
	room := strings.NewReplacer(strings.Repeat("c", 64), bookHash([]byte(g.Items[1].Label)), "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", g.PageAssets["D1P1"].SHA256, "bed", "sink",
		`"x":0,`, `"x":0.1,`).Replace(preflightExample)
	if g.PlanRevision > 0 {
		room = strings.Replace(room, `"plan_id":`, `"plan_revision":`+strconv.Itoa(g.PlanRevision)+`,"plan_id":`, 1)
	}
	payload := []byte("[" + strings.NewReplacer(changes...).Replace(room) + "]")
	sources := append([]string(nil), g.Sources...)
	gate, err := NewRoomPreflightGate(context.Background(), 42, 8, g.Version, sources, payload)
	if err != nil {
		t.Fatal(err)
	}
	// Mutating the caller's inputs must not change a live gate.
	sources[0] = ""
	clear(payload)
	return gate
}

func TestRoomPreflightRuntimeStopsBeforeExecutionAndCharge(t *testing.T) {
	for _, mode := range []string{"conflict", "unknown", "missing-room", "moved-box", "new-page", "foreign-user", "foreign-page", "changed-source", "stale-version", "missing-plan", "changed-plan"} {
		t.Run(mode, func(t *testing.T) {
			f, draw, g := preflightBatchFixture(t)
			s := f.p.Tasks.(*taskStateFake).state
			gate := preflightGateFixture(t, g)
			switch mode {
			case "conflict":
				gate = preflightGateFixture(t, g, `"wall":"left"`, `"wall":"right"`)
			case "unknown":
				gate = preflightGateFixture(t, g, `"wall":"left"`, `"wall":"unknown"`)
			case "missing-room":
				gate = preflightGateFixture(t, g, "D1P1R1", "D1P1R2")
			case "moved-box":
				gate = preflightGateFixture(t, g, `"x":0.1`, `"x":0.101`)
			case "new-page":
				gate = preflightGateFixture(t, g, g.PageAssets["D1P1"].SHA256, strings.Repeat("b", 64))
			case "foreign-user":
				gate.userID++
			case "foreign-page":
				// The page and its receipt agree, but the object belongs to another conversation.
				ref := g.PageAssets["D1P1"]
				other := model.AgentInternalObjectKey(42, 9, ref.SHA256, ref.MIMEType)
				s.Plan = []byte(strings.ReplaceAll(string(s.Plan), ref.ObjectKey, other))
				s.Goal = []byte(strings.ReplaceAll(string(s.Goal), ref.ObjectKey, other))
			case "changed-source":
				gate.sources[0] = "att_" + strings.Repeat("b", 32)
			case "stale-version":
				gate.designVersion++
			case "missing-plan":
				s.Plan = nil
			case "changed-plan":
				s.Plan = []byte(strings.Replace(string(s.Plan), `"width":30`, `"width":31`, 1))
			}
			f.p.RoomPreflight = gate
			f.editState(t, func(_ *model.AgentRunRecord, state *RunExecutionContext) { state.RoomChecks = true })
			designTestRun(t, f)
			rec, _, _ := f.repo.snapshot()
			_, usage := f.usage.snapshot()
			got, err := loadDesignGoal(s)
			if err != nil || rec.Run.Status != model.AgentRunStatusFailed || rec.Run.ErrorCode != "room_plan_unclear" ||
				f.responder.calls.Load() != 0 || len(usage) != 0 || f.p.Assets.(*internalAssetsFake).reads != 0 ||
				draw.createCalls != 0 || draw.newTasks != 0 || got.Attempts != 0 || got.Items[1].ExecutionID != "" {
				t.Fatalf("preflight failed open: status=%s/%s calls=%d usage=%d creates=%d attempts=%d err=%v",
					rec.Run.Status, rec.Run.ErrorCode, f.responder.calls.Load(), len(usage), draw.createCalls, got.Attempts, err)
			}
		})
	}
}

func TestRoomPreflightRuntimeRechecksBeforeClaim(t *testing.T) {
	f, draw, g := preflightBatchFixture(t)
	f.p.RoomPreflight = preflightGateFixture(t, g)
	f.editState(t, func(_ *model.AgentRunRecord, state *RunExecutionContext) { state.RoomChecks = true })
	s := f.p.Tasks.(*taskStateFake).state
	reply := f.responder.fn
	f.responder.fn = func(ctx context.Context, req ResponsesRequest, delta func(string) error, n int) (*ResponsesResult, error) {
		s.Plan = nil // The earlier preflight is no longer proof at claim time.
		return reply(ctx, req, delta, n)
	}
	designTestRun(t, f)
	rec, _, _ := f.repo.snapshot()
	got, err := loadDesignGoal(s)
	if err != nil || rec.Run.Status != model.AgentRunStatusFailed || rec.Run.ErrorCode != "room_plan_unclear" ||
		f.responder.calls.Load() != 1 || f.p.Assets.(*internalAssetsFake).reads != 0 || draw.createCalls != 0 ||
		got.Attempts != 0 || got.Items[1].ExecutionID != "" {
		t.Fatalf("stale room reached the drawing pipeline: %+v %s/%s %v", got.Items[1], rec.Run.Status, rec.Run.ErrorCode, err)
	}
}

func TestRoomPreflightRuntimeCameraAndDefault(t *testing.T) {
	for _, mode := range []string{"disabled", "other-conversation", "ready", "ready-with-saved-brief"} {
		t.Run(mode, func(t *testing.T) {
			f, draw, g := preflightBatchFixture(t)
			gate := preflightGateFixture(t, g)
			want := gate.reports["D1P1R1"].Guidance
			switch mode {
			case "disabled":
			case "other-conversation":
				gate.conversationID++
				f.p.RoomPreflight = gate
			default:
				f.p.RoomPreflight = gate
			}
			if mode == "ready-with-saved-brief" {
				f.editState(t, func(_ *model.AgentRunRecord, state *RunExecutionContext) { state.RoomChecks = true })
				s := f.p.Tasks.(*taskStateFake).state
				g.RoomChecks = true
				if err := g.store(s); err != nil {
					t.Fatal(err)
				}
				room := g.Items[1]
				var b roomBrief
				if err := json.Unmarshal([]byte(roomBriefAnswer), &b); err != nil {
					t.Fatal(err)
				}
				b.Openings[0].Wall = "a"
				b.FixedFeatures, b.Relations = b.FixedFeatures[:1], nil
				b.Camera.LooksToward, b.Camera.MustShow = "sink", []string{"sink"}
				b.Binding = roomBriefBinding{Version: 1, TargetID: room.ID, Label: room.Label, Source: room.Source, Page: room.Page,
					Room: room.Room, SourceSHA256: g.PageAssets["D1P1"].SHA256, RoomBox: *room.RoomBox}
				s.Counters = mustJSON(t, map[string]any{"room_briefs": roomBriefEnvelope{Version: 1, Items: map[string]roomBrief{room.ID: b}}})
			}
			designTestRun(t, f)
			rec, _, _ := f.repo.snapshot()
			prompt, _ := draw.last.Payload["prompt"].(string)
			if f.responder.calls.Load() != 1 || rec.Run.Status != model.AgentRunStatusWaitingChildTask ||
				draw.createCalls != 1 || draw.newTasks != 1 || want == "" || strings.HasSuffix(prompt, want) != strings.HasPrefix(mode, "ready") {
				t.Fatalf("unexpected prompt or charge %s/%s creates=%d prompt=%s", rec.Run.Status, rec.Run.ErrorCode, draw.createCalls, prompt)
			}
			if mode == "ready-with-saved-brief" {
				// A compatible brief stays available without appending a second camera.
				saved := savedRoomBrief(f.p.Tasks.(*taskStateFake).state, g.Items[1], g.PageAssets["D1P1"])
				if saved == nil || saved.Openings[0].Wall != "a" || !strings.Contains(prompt, "镜头与设施方位以下列核对结果为准") ||
					strings.Contains(prompt, "B墙") || strings.Contains(prompt, "3900毫米") || strings.Contains(prompt, "建议镜头从") {
					t.Fatalf("old wall or camera leaked into verified guidance, or original was lost: %s", prompt)
				}
			}
		})
	}
}

func TestRoomPreflightRuntimeLostReplyStillReconciles(t *testing.T) {
	for _, committed := range []bool{false, true} {
		f, draw, g := preflightBatchFixture(t)
		f.p.RoomPreflight = preflightGateFixture(t, g)
		if committed {
			draw.loseReply = true
		} else {
			draw.createErr = context.DeadlineExceeded
		}
		designTestRun(t, f)
		rec, _, _ := f.repo.snapshot()
		if rec.Run.Status != model.AgentRunStatusRetryWaiting || draw.createCalls != 1 {
			t.Fatalf("missing interruption: %s/%s", rec.Run.Status, rec.Run.ErrorCode)
		}
		draw.createErr = nil
		f.p.RoomPreflight = preflightGateFixture(t, g, `"wall":"left"`, `"wall":"right"`)
		designTestRun(t, f)
		rec, _, _ = f.repo.snapshot()
		if f.responder.calls.Load() != 1 {
			t.Fatal("issued another execution request during recovery")
		}
		if committed {
			if rec.Run.Status != model.AgentRunStatusWaitingChildTask || draw.newTasks != 1 || draw.createCalls != 2 {
				t.Fatalf("committed child was lost or duplicated: %+v %s/%s", draw, rec.Run.Status, rec.Run.ErrorCode)
			}
		} else if rec.Run.ErrorCode != "room_plan_unclear" || draw.newTasks != 0 || draw.createCalls != 1 {
			t.Fatalf("new child created after evidence expired: %+v %s/%s", draw, rec.Run.Status, rec.Run.ErrorCode)
		}
	}
}

func TestRoomPreflightRuntimePercentRoundTrip(t *testing.T) {
	f, _, g := preflightBatchFixture(t)
	run := f.repo.record.Run
	s := f.p.Tasks.(*taskStateFake).state
	for _, tc := range []struct {
		x    float64
		want bool
	}{{0.374, true}, {0.329, true}, {0.32900000001, false}} {
		room := g.Items[1]
		room.RoomBox.X = tc.x * 100
		// Manual corrections preserve the page binding and their own exact room hash.
		g.PlanRevision, room.Revision = 1, 1
		room.InputHash = reviewedRoomHash(room, g.PageAssets["D1P1"])
		raw := "0.329"
		if tc.x == 0.374 {
			raw = "0.374"
		}
		gate := preflightGateFixture(t, g, `"x":0.1`, `"x":`+raw)
		guide, required := gate.guidance(run, s, &g, room)
		if !required || (guide != "") != tc.want {
			t.Errorf("x=%.17g serialized fraction=%.17g expected ready=%v", tc.x, room.RoomBox.X/100, tc.want)
		}
	}
}

func TestRoomPreflightRuntimeScope(t *testing.T) {
	f, _, g := preflightBatchFixture(t)
	gate := preflightGateFixture(t, g, `"wall":"left"`, `"wall":"right"`)
	run, s := f.repo.record.Run, f.p.Tasks.(*taskStateFake).state
	if gate.permitsBatch(run, s, &g) {
		t.Fatal("bad room accepted in its approved batch")
	}
	g.BatchTargets = []string{"D1P1"}
	if !gate.permitsBatch(run, s, &g) {
		t.Fatal("unselected rooms blocked an approved color plan")
	}
	g.BatchTargets = []string{"D1P1R1"}
	for _, name := range []string{"room_render", "floorplan_color"} {
		g.Intent.Workflow = name
		if !gate.permitsBatch(run, s, &g) {
			t.Fatal("preflight leaked outside design_document", name)
		}
	}
}

func TestRoomPreflightRuntimeReviewedLabel(t *testing.T) {
	f, _, g := preflightBatchFixture(t)
	gate := preflightGateFixture(t, g)
	s, run := f.p.Tasks.(*taskStateFake).state, f.repo.record.Run
	room := g.Items[1]
	room.Label = "一层·书房"
	room.Revision++
	room.InputHash = reviewedRoomHash(room, g.PageAssets[room.pageKey()])
	g.Items[1] = room
	g.PlanRevision++
	g.refreshQuote(g.Quote.Unit, g.StyleHash, g.LastRun)
	if !spatialSourceMatches(&g, s, room, g.PageAssets[room.pageKey()]) {
		t.Fatal("expected valid manual update")
	}
	if guide, required := gate.guidance(run, s, &g, room); !required || guide != "" {
		t.Fatal("old kitchen preflight authorized renamed study", guide)
	}
}

func TestRoomPreflightRuntimeConsistentBrief(t *testing.T) {
	for _, mode := range []string{"window-wall", "window-count", "sink-wall", "sink-count", "new-brief", "after-commit", "lost-brief"} {
		t.Run(mode, func(t *testing.T) {
			f, draw, g := preflightBatchFixture(t)
			s := f.p.Tasks.(*taskStateFake).state
			g.RoomChecks = true
			if err := g.store(s); err != nil {
				t.Fatal(err)
			}
			f.editState(t, func(_ *model.AgentRunRecord, state *RunExecutionContext) { state.RoomChecks = true })
			f.p.RoomPreflight = preflightGateFixture(t, g)
			room, ref := g.Items[1], g.PageAssets["D1P1"]
			var b roomBrief
			if err := json.Unmarshal([]byte(roomBriefAnswer), &b); err != nil {
				t.Fatal(err)
			}
			b.Binding = roomBriefBinding{Version: 1, TargetID: room.ID, Label: room.Label, Source: room.Source,
				Page: room.Page, Room: room.Room, SourceSHA256: ref.SHA256, RoomBox: *room.RoomBox}
			b.Openings[0].Wall = "a"
			b.FixedFeatures, b.Relations = b.FixedFeatures[:1], nil
			switch mode {
			case "window-wall", "after-commit":
				b.Openings[0].Wall = "b"
			case "window-count":
				b.Openings[0].Count++
			case "sink-wall":
				b.FixedFeatures[0].Wall = "c"
			case "sink-count":
				b.FixedFeatures[0].Count++
			}
			conflict := mustJSON(t, map[string]any{"room_briefs": roomBriefEnvelope{Version: 1, Items: map[string]roomBrief{room.ID: b}}})
			if mode != "new-brief" && mode != "after-commit" && mode != "lost-brief" {
				s.Counters = conflict
				designTestRun(t, f)
				rec, _, _ := f.repo.snapshot()
				if rec.Run.ErrorCode != "room_plan_unclear" || draw.createCalls != 0 || f.responder.calls.Load() != 0 || string(s.Counters) != string(conflict) {
					t.Fatalf("stale evidence used or replaced: %s/%s draws=%d models=%d", rec.Run.Status, rec.Run.ErrorCode, draw.createCalls, f.responder.calls.Load())
				}
				return
			}
			s.Counters = json.RawMessage(`{"rounds":2}`)
			draw.loseReply = mode != "new-brief"
			designTestRun(t, f)
			saved := savedRoomBrief(s, room, ref)
			if saved == nil || !strings.Contains(saved.guidance(), "A墙") || !strings.Contains(saved.guidance(), "B墙") ||
				len(saved.Dimensions) != 0 || !strings.Contains(string(s.Counters), `"rounds":2`) || draw.newTasks != 1 || f.responder.calls.Load() != 1 {
				t.Fatalf("missing frozen plan projection: brief=%+v charges=%d models=%d", saved, draw.newTasks, f.responder.calls.Load())
			}
			if mode == "new-brief" {
				if guide := g.roomWritingGuide(s, room.ID+" "+room.Label); !strings.Contains(guide, "窗数量1，位于A墙") {
					t.Fatalf("chapter does not share the verified location: %s", guide)
				}
				return
			}
			if mode == "lost-brief" {
				conflict = nil
			}
			s.Counters = conflict
			draw.child.Status = "success"
			designTestRun(t, f)
			rec, _, _ := f.repo.snapshot()
			got, err := loadDesignGoal(s)
			if err != nil || rec.Run.Status != model.AgentRunStatusCompleted || got.Items[1].ArtifactID == "" || got.Items[1].Inspection != nil ||
				draw.newTasks != 1 || f.responder.calls.Load() != 1 || string(s.Counters) != string(conflict) {
				t.Fatalf("successful child must settle without judging against changed facts: %s/%s %+v %v", rec.Run.Status, rec.Run.ErrorCode, got.Items[1], err)
			}
			got.Items[0].ArtifactID = "art_" + strings.Repeat("c", 32)
			s.Document = mustJSON(t, map[string]any{"sections": []savedSection{{Kind: "design_note", Content: "说明"}, {Kind: "concept", Content: "理念"}, {Kind: "material_table", Content: "材料"}}})
			x := runProcessorExecution{p: f.p, state: &RunExecutionContext{}, design: &got, budget: runBudget{toolCalls: 12}, lease: &runProcessorLease{claim: model.AgentRunClaim{AgentRunRecord: rec}}}
			if text := x.designReadout(s); strings.Contains(text, "B墙") || !strings.Contains(text, "待核") {
				t.Fatalf("stale brief published in chapter: %s", text)
			}
		})
	}
}

func TestRoomPreflightRuntimeBriefBinding(t *testing.T) {
	for _, mode := range []string{"another-source", "another-page", "old-same-wall", "old-different-wall", "camera-back", "same-room-conflict", "claimed-other-source"} {
		t.Run(mode, func(t *testing.T) {
			f, _, g := preflightBatchFixture(t)
			gate := preflightGateFixture(t, g)
			s, run := f.p.Tasks.(*taskStateFake).state, f.repo.record.Run
			g.RoomChecks = true
			room := g.Items[1]
			ref := g.PageAssets[room.pageKey()]
			old := gate.reports[room.ID].planBrief(room, ref)
			old.Evidence.Relations = old.Evidence.FixedFeatures
			want := false
			switch mode {
			case "another-source", "claimed-other-source":
				old.Binding.Source = "att_" + strings.Repeat("b", 32)
				if mode == "another-source" {
					want = true
				} else {
					room.ExecutionID = "exists"
				}
			case "another-page":
				old.Binding.SourceSHA256 = strings.Repeat("a", 64)
				want = true
			case "old-same-wall":
				old.Relations = []roomBriefRelation{{Kind: "same_wall", First: "sink", Second: "window"}}
			case "old-different-wall":
				old.Relations = []roomBriefRelation{{Kind: "different_wall", First: "sink", Second: "window"}}
				want = true
			case "camera-back":
				old.Evidence.Camera = old.Evidence.FixedFeatures
				old.Camera = roomBriefCamera{Origin: "entrance", LooksToward: "window", MustShow: []string{"sink"}}
			case "same-room-conflict":
				old.Openings[0].Wall = "d"
			}
			s.Counters = mustJSON(t, map[string]any{"room_briefs": roomBriefEnvelope{Version: 1, Items: map[string]roomBrief{room.ID: old}}})
			before := string(s.Counters)
			guide, required := gate.guidance(run, s, &g, room)
			if !required || (guide != "") != want || before != string(s.Counters) {
				t.Fatalf("incorrect read-only status %t guide %q", want, guide)
			}
			if want {
				guide, _ = gate.checkRoom(run, s, &g, room, true)
				if guide == "" || savedRoomBrief(s, room, ref) == nil {
					t.Fatal("fresh binding missing")
				}
			}
		})
	}
}

func TestRoomPreflightRuntimeCameraEvidence(t *testing.T) {
	for _, mode := range []string{"visible", "blocked", "old-must-show"} {
		t.Run(mode, func(t *testing.T) {
			f, draw, g := preflightBatchFixture(t)
			camera := strings.Replace(cameraExample, "bed", "sink", 1)
			switch mode {
			case "blocked":
				camera = strings.Replace(camera, `"fov":90`, `"fov":90,"blockers":[[[50,1],[50,99]]]`, 1)
			case "old-must-show":
				camera = strings.Replace(camera, `"fov":90`, `"fov":30`, 1)
			}
			gate := preflightGateFixture(t, g, `"facing":"b"`, `"facing":"b","camera":`+camera)
			f.p.RoomPreflight = gate
			if mode == "old-must-show" {
				target := g.Items[1]
				report := gate.reports[target.ID]
				if report.Status != "ready" || report.Camera.visible("window") {
					t.Fatal(report)
				}
				old := report.planBrief(target, g.PageAssets["D1P1"])
				old.Camera.MustShow = []string{"window"}
				old.Camera.Origin = "entrance"
				old.Evidence.Camera = old.Evidence.FixedFeatures
				if !old.valid() {
					t.Fatal("fixture lacks trusted camera")
				}
				f.p.Tasks.(*taskStateFake).state.Counters = mustJSON(t, map[string]any{"room_briefs": roomBriefEnvelope{Version: 1, Items: map[string]roomBrief{target.ID: old}}})
			}
			designTestRun(t, f)
			rec, _, _ := f.repo.snapshot()
			if mode == "visible" {
				prompt, _ := draw.last.Payload["prompt"].(string)
				if draw.newTasks != 1 || !strings.Contains(prompt, "水平视场角90°") {
					t.Fatal(prompt, rec.Run.ErrorCode)
				}
			} else if f.responder.calls.Load() != 0 || draw.createCalls != 0 || rec.Run.ErrorCode != "room_plan_unclear" {
				t.Fatal("unexpected side effects", rec.Run.ErrorCode)
			}
		})
	}
}
