package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"service/model"
	"slices"
	"strings"
	"testing"
)

// Reproduce an ordinary new design that has rooms but no trusted session file.
// A missing file used to give the same authority as a passed preflight.
func TestRoomWorkflowMissingEvidenceCannotReachRoomQueue(t *testing.T) {
	_, state, g, run := jointDeliveryFixture(t)
	raw := map[string]any{}
	if err := json.Unmarshal(mustJSON(t, g), &raw); err != nil {
		t.Fatal(err)
	}
	raw["room_workflow_required"] = true
	state.Goal = mustJSON(t, raw)
	g, err := loadDesignGoal(state)
	if err != nil {
		t.Fatal(err)
	}
	if note := (*RoomPreflightGate)(nil).prepareDelivery(run, state, &g); !strings.HasPrefix(note, "房间结构") {
		t.Fatalf("missing preflight silently allowed a new interior delivery: %q", note)
	}
	if guide, required := (*RoomPreflightGate)(nil).guidance(run, state, &g, g.Items[1]); !required || guide != "" {
		t.Fatal("unbound room could dispatch")
	}
}

func workflowFixture(t *testing.T) (*model.AgentTaskState, designGoal, model.AgentRun, roomWorkflowPacket) {
	_, s, g, run := jointDeliveryFixture(t)
	g.RoomWorkflowRequired = true
	report := preflightGateFixture(t, g)
	var rooms []preflightRoom
	if err := json.Unmarshal(report.payload, &rooms); err != nil {
		t.Fatal(err)
	}
	r := &rooms[0]
	r.Camera = &roomCamera{Polygon: []cameraPoint{{40, 80}, {159, 80}, {159, 239}, {40, 239}}, Origins: []cameraPoint{{60, 158}}, FOV: 90,
		Targets: []roomCameraTarget{{"sink", "b", cameraPoint{145, 160}, true}, {"window", "a", cameraPoint{145, 85}, false}}, Blockers: &[][2]cameraPoint{}}
	r.Structure = &structureInput{Width: 400, Height: 400}
	payload := mustJSON(t, rooms)
	packet := roomWorkflowPacket{Owner: run.UserID, Payload: payload, Scene: roomSceneEvidence{Version: "scene-gate-v1", Digest: bookHash([]byte("scene")), PayloadHash: bookHash(payload),
		Rooms: []roomSceneRow{{ID: r.ID, Page: r.PlanID, PageHash: r.PageSHA256, Frames: 1, Poses: []roomScenePose{testScenePose()}, Blockers: []string{}}}}}
	return s, g, run, packet
}
func TestRoomWorkflowBindsOnlyCurrentOriginalAndOwner(t *testing.T) {
	state, g, run, packet := workflowFixture(t)
	dir := t.TempDir()
	worker := &RunProcessor{RoomDeliveryDir: dir}
	name := workflowFilename(run.UserID, g.roomPages())
	file := filepath.Join(dir, name)
	for _, test := range []string{"missing", "other-owner", "other-page", "extra", "duplicate", "unknown", "unbound", "stale", "camera-count", "blocked", "clear"} {
		t.Run(test, func(t *testing.T) {
			goal := g
			goal.Items = slices.Clone(g.Items)
			var b roomWorkflowPacket
			if json.Unmarshal(mustJSON(t, packet), &b) != nil {
				t.Fatal("fixture")
			}
			first := &b.Scene.Rooms[0]
			switch test {
			case "other-owner":
				b.Owner++
			case "other-page":
				first.PageHash = bookHash([]byte("prior"))
			case "extra":
				b.Scene.Rooms = append(b.Scene.Rooms, *first)
			case "unbound":
				b.Scene.PayloadHash = bookHash([]byte("old"))
			case "stale":
				goal.PlanRevision++
			case "camera-count":
				first.Frames = 2
			case "blocked":
				first.Blockers = []string{"unresolved_edges"}
			}
			raw := mustJSON(t, b)
			if test == "duplicate" {
				raw = append([]byte(`{"owner":42,`), raw[1:]...)
			}
			if test == "unknown" {
				raw = append([]byte(`{"approve":true,`), raw[1:]...)
			}
			if test != "missing" {
				if err := os.WriteFile(file, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			gate := worker.workflowGate(t.Context(), run, &goal)
			if worker.RoomPreflight != nil {
				t.Fatal("worker retained another conversation")
			}
			note := gate.prepareDelivery(run, state, &goal)
			switch test {
			case "clear":
				if note != "" || goal.Items[1].Structure == nil || goal.Items[1].Question != "" {
					t.Fatal("not bound", note, goal.Items[1].Question)
				}
				if guide, required := gate.guidance(run, state, &goal, goal.Items[1]); guide == "" || !required {
					t.Fatal("missing control")
				}
				if guide, _ := gate.guidance(model.AgentRun{UserID: run.UserID, ConversationID: run.ConversationID + 1}, state, &goal, goal.Items[1]); guide != "" {
					t.Fatal("session leak")
				}
			case "blocked", "camera-count":
				if note != "" || goal.Items[1].Question == "" || goal.Items[1].Structure != nil {
					t.Fatal("held room was quoted", note)
				}
				goal.LastRun = run.ID
				goal.refreshQuote(5, goal.StyleHash, run.ID)
				if token, _, _ := goal.fullBatchOffer(); token != "" || goal.batchToken() == "" {
					t.Fatal("partial quote invalid")
				}
			default:
				if note == "" {
					t.Fatal("stale or unsupported evidence accepted")
				}
			}
		})
	}
}
func TestRoomWorkflowHistoricalAndFloorOnlyNotMigrated(t *testing.T) {
	s, g, run, _ := workflowFixture(t)
	g.RoomWorkflowRequired = false
	if note := (*RoomPreflightGate)(nil).prepareDelivery(run, s, &g); note != "" {
		t.Fatal(note)
	}
	g.RoomWorkflowRequired = true
	g.Items = g.Items[:1]
	if note := (*RoomPreflightGate)(nil).prepareDelivery(run, s, &g); note != "" {
		t.Fatal(note)
	}
}

func TestRoomWorkflowReprojectsSceneBeforePricing(t *testing.T) {
	s, g, run, packet := workflowFixture(t)
	dir := t.TempDir()
	worker := RunProcessor{RoomDeliveryDir: dir}
	var code string
	for _, test := range []string{"valid", "yaw", "duplicate", "no-coverage", "reversed", "empty"} {
		t.Run(test, func(t *testing.T) {
			pose := testScenePose()
			row := &packet.Scene.Rooms[0]
			switch test {
			case "yaw":
				pose.YawMilli = 8500
			case "duplicate":
				pose.Visible = []int{0, 0}
			case "no-coverage":
				pose.Visible = []int{1}
			case "reversed":
				pose.Facing = "d"
			}
			row.Poses = []roomScenePose{pose}
			if test == "empty" {
				row.Poses = nil
			}
			if err := os.WriteFile(filepath.Join(dir, workflowFilename(run.UserID, g.roomPages())), mustJSON(t, packet), 0600); err != nil {
				t.Fatal(err)
			}
			local := g
			local.Items = slices.Clone(g.Items)
			gate := worker.workflowGate(t.Context(), run, &local)
			note := gate.prepareDelivery(run, s, &local)
			frame := local.Items[1]
			if test != "valid" && test != "yaw" {
				if note == "" && frame.Question == "" {
					t.Fatal("invalid pose entered the quote")
				}
				return
			}
			if note != "" || frame.Structure == nil || frame.Structure.Reference.Origin != pose.Origin || frame.Structure.Reference.YawMilli != pose.YawMilli {
				t.Fatal(note, frame.Question)
			}
			local.refreshQuote(5, local.StyleHash, run.ID)
			if local.Quote.Code == code || local.Quote.ApprovedRun != 0 {
				t.Fatal("new pose reused price approval")
			}
			code = local.Quote.Code
		})
	}
}
func testScenePose() roomScenePose {
	return roomScenePose{Origin: cameraPoint{63, 161}, Facing: "b", Height: 1500, FOV: 84, Visible: []int{0}}
}

func TestRoomWorkflowRecheckOnlyForStaleCompletedReceipt(t *testing.T) {
	service, record, g, _ := designQueryFixture(t)
	g.Items = g.Items[:2]
	g.Document = publishedDesignNo
	g.Spatial = &spatialState{Status: "completed", Total: 1, Checked: 1}
	record.Run.IsCurrent = true
	record.Run.Status = model.AgentRunStatusCompleted
	item := &g.Items[1]
	item.Structure = jointReviewFrames()[0].Structure
	item.ViewKey = bookHash([]byte("view"))
	item.Inspection = &SpatialReview{TargetID: item.ID, ArtifactID: item.ArtifactID, Visual: &RoomVisualAssessment{Grade: "D"}, Verdict: SpatialRepair, Conflicts: []string{"old conflict"}}
	item.Inspection.bindRoomImage(*item, bookHash([]byte("test")))
	item.Revision++
	service.SetSpatialPrice(func(context.Context, string) (int64, error) { t.Fatal("must not offer a repair"); return 0, nil })
	p := &QueryDesignProgress{Items: make([]QueryDesignItem, len(g.Items)), Total: 2, Completed: 2}
	p.Items[1], _ = designQueryItem(&g, *item)
	p.attachRoomVisuals(g.Items)
	v := service.spatialView(t.Context(), record, &g, p)
	if v == nil || v.Status != "needs_review" || v.ReviewToken == "" || v.RepairCount != 0 || g.Spatial.Status != "completed" {
		t.Fatalf("no safe recheck %+v", v)
	}
	row := p.Items[1]
	if row.RoomVisual != nil || row.RoomCheck != SpatialReviewNeeded || len(row.RoomNotes) > 0 || row.RoomAcceptance == nil || row.RoomAcceptance.Status != "review" {
		t.Fatal("stale conflict leaked", row)
	}
	copy := g
	if err := copy.approveSpatial("空间核验 "+v.ReviewToken+" 1 5", 71, 72, 5); err == nil {
		t.Fatal("stale completion granted repair")
	}
	if err := g.approveSpatial("空间核验 "+v.ReviewToken+" 0 0", 71, 72, 5); err != nil {
		t.Fatal(err)
	}
}

func TestRoomWorkflowRequoteOnlyUntouchedJointRooms(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	gate.scene = &roomSceneEvidence{Digest: bookHash([]byte("v1"))}
	g.RoomWorkflowRequired = true
	if note := gate.prepareDelivery(run, s, &g); note != "" {
		t.Fatal(note)
	}
	g.refreshQuote(5, g.StyleHash, run.ID)
	old := g.Quote.Code
	oldItems := slices.Clone(g.Items)
	gate.scene.Digest = bookHash([]byte("v2"))
	if note := gate.prepareDelivery(run, s, &g); note != "" {
		t.Fatal(note)
	}
	g.refreshQuote(5, g.StyleHash, run.ID+1)
	if g.Quote.Code == old || g.Quote.ApprovedRun != 0 || len(g.Items) != len(oldItems) || !g.validViews() {
		t.Fatal("no new joint quote")
	}
	for _, idx := range []int{1, 2} {
		g.Items = slices.Clone(oldItems)
		g.Items[idx].ExecutionID = "pending"
		if note := gate.prepareDelivery(run, s, &g); note == "" || g.Items[idx].ExecutionID != "pending" {
			t.Fatal("replaced a pending room")
		}
	}
}

func TestRoomWorkflowReviewAndReviseRespectWithdrawal(t *testing.T) {
	s, g, run, packet := workflowFixture(t)
	worker := &RunProcessor{RoomDeliveryDir: t.TempDir(), Tasks: &taskStateFake{state: s}}
	path := filepath.Join(worker.RoomDeliveryDir, workflowFilename(run.UserID, g.roomPages()))
	if err := os.WriteFile(path, mustJSON(t, packet), 0600); err != nil {
		t.Fatal(err)
	}
	gate := worker.workflowGate(t.Context(), run, &g)
	if note := gate.prepareDelivery(run, s, &g); note != "" {
		t.Fatal(note)
	}
	t0 := &g.Items[1]
	guide, required := gate.checkRoom(run, s, &g, *t0, true)
	if !required || guide == "" {
		t.Fatal("missing brief")
	}
	t0.ArtifactID = "art_" + strings.Repeat("8", 32)
	t0.Inspection = &SpatialReview{Verdict: SpatialRepair, Issue: "orientation", TargetID: t0.ID, ArtifactID: t0.ArtifactID, Confidence: .96, Correction: "修正位置"}
	t0.Inspection.bindRoomImage(*t0, bookHash([]byte("photo")))
	frame := *t0
	frame.roomGuidanceRequired, frame.roomGuidance, frame.Previous, frame.Box = true, guide, t0.ArtifactID, *t0.RoomBox
	gate.bindStructure(&frame)
	if frame.planControl != nil || frame.roomGuidance == "" {
		t.Error("revision carries first-draw marker or lost camera")
	}
	g.Document = publishedDesignNo
	g.LastRun = run.ID
	g.Spatial = &spatialState{Status: "repairing", Total: 1, Checked: 1, Limit: 1, Unit: 5, Issues: []spatialIssue{{TargetID: t0.ID, Status: "repair", Correction: "修正位置"}}}
	name, raw, err := g.spatialCall()
	if err != nil {
		t.Fatal(err)
	}
	s.Goal = mustJSON(t, g)
	for _, withdrawn := range []bool{false, true} {
		if withdrawn {
			worker.RoomDeliveryDir = t.TempDir()
		}
		x := runProcessorExecution{p: worker, state: &RunExecutionContext{Intent: &model.AgentIntentRecord{}, DesignVersion: g.Version}, lease: &runProcessorLease{}}
		x.lease.claim.Run = run
		in := ToolInvocation{Claim: x.lease.claim, ExecutionID: "repair", Call: ToolCall{Name: name, Arguments: raw}}
		if _, err := x.bindSpatial(t.Context(), &in); err != nil {
			t.Fatal(err)
		}
		if in.DesignTarget == nil || !in.DesignTarget.roomGuidanceRequired || (in.DesignTarget.roomGuidance == "") != withdrawn || in.DesignTarget.planControl != nil {
			t.Fatal("unexpected paid authorization", withdrawn)
		}
	}
}

func TestRoomWorkflowReplansKeepConstructionAndFloorSupport(t *testing.T) {
	_, g, run, packet := workflowFixture(t)
	gate, err := NewRoomPreflightGate(t.Context(), run.UserID, run.ConversationID, g.Version, g.Sources, packet.Payload)
	if err != nil {
		t.Fatal(err)
	}
	r := gate.reports[packet.Scene.Rooms[0].ID]
	r.Control.Screen = "opaque"
	r.Control.Views[0].FloorAtRailing = true
	if !r.useScenePoses(packet.Scene.Rooms[0].Poses) {
		t.Fatal("projection")
	}
	for _, need := range []string{"不得固定于护栏", "不透光隔屏", "不得镜像", "水槽", "机位参考"} {
		if !strings.Contains(r.Guidance, need) {
			t.Errorf("lost %q from %s", need, r.Guidance)
		}
	}
}

func TestRoomWorkflowShiftedRayHonorsBothReaderEndpoints(t *testing.T) {
	_, g, run, packet := workflowFixture(t)
	gate, err := NewRoomPreflightGate(t.Context(), run.UserID, run.ConversationID, g.Version, g.Sources, packet.Payload)
	if err != nil {
		t.Fatal(err)
	}
	r := gate.reports[packet.Scene.Rooms[0].ID]
	r.layout.Structure.Detail.Partitions = [][2]cameraPoint{{{95, 100}, {95, 162}}}
	r.layout.Structure.Survey.Partitions = [][2]cameraPoint{{{95, 100}, {95, 159}}}
	r.Control.Views[0].Reference.Blockers = [][2][2]int{{{95, 100}, {95, 159}}}
	if r.useScenePoses([]roomScenePose{testScenePose()}) {
		t.Fatal("ray crossed one reader's longer partition")
	}
}

func TestRoomWorkflowIndexedPacketCanReplaceLegacyFileForNewDesign(t *testing.T) {
	state, g, run, packet := workflowFixture(t)
	dir := t.TempDir()
	worker := RunProcessor{RoomDeliveryDir: dir, RequireRoomWorkflow: true}
	legacy := roomDeliveryRequest{UserID: run.UserID, ConversationID: run.ConversationID, DesignVersion: g.Version - 1, Sources: g.Sources, Payload: packet.Payload}
	for name, raw := range map[string]any{workflowFilename(run.UserID, g.roomPages()): packet, "42-8.json": legacy} {
		if err := os.WriteFile(filepath.Join(dir, name), mustJSON(t, raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := worker.withDelivery(t.Context(), run)
	if w.RoomPreflight == nil || w.RoomPreflight.designVersion != legacy.DesignVersion {
		t.Fatal("lost old replay")
	}
	gate := w.workflowGate(t.Context(), run, &g)
	if note := gate.prepareDelivery(run, state, &g); note != "" || g.Items[1].Structure == nil {
		t.Fatal("old conversation file hid a valid new plan", note)
	}
	if w.RoomPreflight.designVersion != legacy.DesignVersion {
		t.Fatal("old version was overwritten")
	}
}

func TestRoomWorkflowDirectRoomCannotBypass(t *testing.T) {
	state, g, run, _ := workflowFixture(t)
	g.Intent.Workflow = "room_render"
	g.Items = g.Items[1:]
	if note := (*RoomPreflightGate)(nil).prepareDelivery(run, state, &g); note == "" {
		t.Fatal("single-room path skipped gate")
	}
	if guide, required := (*RoomPreflightGate)(nil).guidance(run, state, &g, g.Items[0]); guide != "" || !required {
		t.Fatal("direct room escaped")
	}
}

func TestRoomWorkflowRequireAtLeastOneVerifiableSubject(t *testing.T) {
	_, g, run, packet := workflowFixture(t)
	gate, err := NewRoomPreflightGate(t.Context(), run.UserID, run.ConversationID, g.Version, g.Sources, packet.Payload)
	if err != nil {
		t.Fatal(err)
	}
	r := gate.reports[packet.Scene.Rooms[0].ID]
	base := &r.Control.Views[0]
	base.MustShow = nil
	for i := range base.Camera.Targets {
		base.Camera.Targets[i].Required = false
	}
	if r.useScenePoses(packet.Scene.Rooms[0].Poses) {
		t.Fatal("impossible to accept a room with no mandatory subject")
	}
}

func TestRoomWorkflowStaleCorrectionNeedsFreshReview(t *testing.T) {
	for _, mode := range []string{"old", "changed", "replacement", "different-issue", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			service, record, g, _ := designQueryFixture(t)
			record.Run.Status, record.Run.IsCurrent = model.AgentRunStatusCompleted, true
			g.Items = g.Items[:2]
			g.Document = publishedDesignNo
			item := &g.Items[1]
			item.Structure = jointReviewFrames()[0].Structure
			item.ViewKey = bookHash([]byte("snapshot"))
			issue := spatialIssue{Status: "repair", TargetID: item.ID, Reason: "旧版问题", Correction: "局部修正"}
			item.Inspection = &SpatialReview{TargetID: item.ID, ArtifactID: item.ArtifactID, Verdict: SpatialRepair, Confidence: .96, Correction: issue.Correction, Issue: "orientation"}
			item.Inspection.bindRoomImage(*item, bookHash([]byte("photo")))
			switch mode {
			case "old":
				item.Inspection.RoomBinding = ""
			case "changed":
				item.Revision++
			case "replacement":
				item.ArtifactID = "art_" + strings.Repeat("9", 32)
			case "different-issue":
				issue.Correction = "changed"
			case "revoked":
				item.Inspection.Verdict = SpatialReviewNeeded
			}
			g.Spatial = &spatialState{Status: "needs_review", Checked: 1, Total: 1, Issues: []spatialIssue{issue}}
			service.SetSpatialPrice(func(context.Context, string) (int64, error) { return 5, nil })
			v := service.spatialView(t.Context(), record, &g, &QueryDesignProgress{Total: 2, Completed: 2})
			if v == nil || v.ReviewToken == "" || v.RepairCount != 0 || len(v.Issues) != 0 {
				t.Errorf("obsolete quote or issue %+v", v)
			}
			old := g
			if old.approveSpatial("空间核验 "+v.ReviewToken+" 1 5", 71, 72, 5) == nil {
				t.Error("stale issue still payable")
			}
			if g.approveSpatial("空间核验 "+v.ReviewToken+" 0 0", 71, 72, 5) != nil || g.Spatial.Status != "checking" || g.Spatial.Checked != 0 {
				t.Fatal("verification-only recovery lost")
			}
		})
	}
}

func TestRoomWorkflowStartAndResumeUsingPageEvidence(t *testing.T) {
	for _, flow := range []string{"design_document", "room_render", "floorplan_color"} {
		t.Run(flow, func(t *testing.T) {
			s, g, run, packet := workflowFixture(t)
			s.Goal = mustJSON(t, g)
			dir := t.TempDir()
			worker := RunProcessor{RequireRoomWorkflow: true, RoomDeliveryDir: dir, Tasks: &taskStateFake{state: s}, DesignPrice: func(context.Context, string) (int64, error) { return 5, nil }}
			x := runProcessorExecution{p: &worker, lease: &runProcessorLease{}, state: &RunExecutionContext{DesignPolicy: true, RoomChecks: true}}
			x.lease.claim.Run = run
			intent := g.Intent
			intent.Workflow = flow
			if flow == "room_render" {
				intent.ExpectedOutput = "image"
			}
			if err := x.startDesign(t.Context(), &model.AgentIntentRecord{Decision: "execute", Plan: intent}); err != nil {
				t.Fatal(err)
			}
			if err := x.refreshDesign(t.Context()); err != nil {
				t.Fatal(err)
			}
			if flow == "floorplan_color" {
				if x.design.RoomWorkflowRequired || x.design.Quote.Code == "" {
					t.Fatal("floor comparison stopped", x.design.Note)
				}
				return
			}
			if !x.design.RoomWorkflowRequired || x.design.Quote.Code != "" || x.design.Note != missingRoomWorkflow || x.design.batchToken() != "" {
				t.Fatal("missing data was quoted", x.design.Note)
			}
			req := roomDeliveryRequest{UserID: run.UserID, ConversationID: run.ConversationID + 1, DesignVersion: run.ID - 1, Sources: g.Sources, Payload: packet.Payload}
			raw, err := PrepareRoomWorkflow(t.Context(), mustJSON(t, map[string]any{"delivery": req, "scene": packet.Scene}))
			if err != nil {
				t.Fatal(err)
			}
			var compiled struct {
				Filename string
				Packet   json.RawMessage
				Plans    []RoomDeliveryPlan
			}
			if err = json.Unmarshal(raw, &compiled); err != nil || len(compiled.Plans) != 1 || len(compiled.Plans[0].Targets) != 1 || strings.Contains(string(compiled.Packet), "conversation_id") {
				t.Fatal("invalid packet", err)
			}
			if err = os.WriteFile(filepath.Join(dir, compiled.Filename), compiled.Packet, 0600); err != nil {
				t.Fatal(err)
			}
			x.lease.claim.Run.ID++
			x.state.Prompt = "继续"
			if err = x.refreshDesignWithPreflight(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			current := x.design
			if current.Quote.Code == "" || current.Quote.ApprovedRun != 0 || current.Note != "" || current.Items[len(current.Items)-1].Structure == nil || worker.RoomPreflight != nil {
				t.Fatal("new approval or control lost", current.Note)
			}
		})
	}
}

func TestRoomWorkflowClarificationLocatesUncertainBoundaries(t *testing.T) {
	s, g, run, packet := workflowFixture(t)
	packet.Scene.Rooms[0].Blockers = []string{"unresolved_edges", "edge_right", "edge_bottom", "possible_corner"}
	gate, err := NewRoomPreflightGate(t.Context(), run.UserID, run.ConversationID, g.Version, g.Sources, packet.Payload)
	if err != nil || gate.bindScene(packet.Scene) != nil {
		t.Fatal("invalid test data")
	}
	if note := gate.prepareDelivery(run, s, &g); note != "" {
		t.Fatal(note)
	}
	q := g.Items[1].Question
	if !strings.Contains(q, "右侧") || !strings.Contains(q, "下侧") || !strings.Contains(q, "转角窗") {
		t.Fatal(q)
	}
}

func TestRoomWorkflowStaleCandidatesDoNotRestartPublicationOrCarryCorrections(t *testing.T) {
	for _, status := range []string{"completed", "publishing", "needs_review"} {
		t.Run(status, func(t *testing.T) {
			service, record, g, _ := designQueryFixture(t)
			record.Run.Status, record.Run.IsCurrent = model.AgentRunStatusCompleted, true
			g.Items = g.Items[:2]
			g.Document = publishedDesignNo
			item := &g.Items[1]
			item.Structure = jointReviewFrames()[0].Structure
			item.ViewKey = bookHash([]byte("snapshot"))
			candidate := "art_" + strings.Repeat("7", 32)
			issue := spatialIssue{Status: "repaired", TargetID: item.ID, Reason: "old issue", Candidate: candidate, RunID: 71, Execution: "formerly-accepted", Inspection: &SpatialReview{TargetID: item.ID, ArtifactID: candidate, Verdict: SpatialPass, Issue: "none", Confidence: 1, Evidence: "原审核通过"}}
			g.Spatial = &spatialState{Status: status, Checked: 1, Total: 1, Attempts: 1, Repaired: 1, Issues: []spatialIssue{issue}}
			service.SetSpatialPrice(func(context.Context, string) (int64, error) { return 5, nil })
			v := service.spatialView(t.Context(), record, &g, &QueryDesignProgress{Total: 2, Completed: 2})
			if v == nil || v.Status != "needs_review" || v.ReviewToken == "" || v.RepairCount != 0 || v.Repaired != 0 || v.Attempts != 0 || len(v.Issues) != 0 {
				t.Errorf("old corrections displayed %+v", v)
			}
			if status == "publishing" {
				for _, pending := range []string{"", publishedDesignNo} {
					restore := g
					checkpoint := *g.Spatial
					checkpoint.PendingDocument = pending
					restore.Spatial = &checkpoint
					if !restore.holdStalePublication() || checkpoint.Status != "needs_review" || checkpoint.PendingDocument != "" || restore.Document != g.Document || restore.Items[1].ArtifactID == candidate || restore.holdStalePublication() {
						t.Fatal("publication cannot be recovered safely")
					}
				}
			}
			copy := g
			if copy.approveSpatial("空间核验 "+v.ReviewToken+" 1 5", 71, 72, 5) == nil {
				t.Error("stale proposal can charge again")
			}
			if g.approveSpatial("空间核验 "+v.ReviewToken+" 0 0", 71, 72, 5) != nil || g.Spatial.Status != "checking" || g.Spatial.Checked != 0 || g.Items[1].ArtifactID == candidate {
				t.Fatal("stale publication resumed")
			}
		})
	}
}

func TestRoomWorkflowSingleImageCeilingCannotQuoteTwoShots(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	gate.scene = &roomSceneEvidence{Digest: bookHash([]byte("pair"))}
	g.RoomWorkflowRequired = true
	g.Items = g.Items[1:]
	one := int64(1)
	g.Intent.Workflow, g.Intent.ExpectedOutput, g.Intent.ExpectedCount = "room_render", "image", &one
	g.Note = gate.prepareDelivery(run, s, &g)
	if g.Note == "" {
		g.refreshQuote(5, g.StyleHash, run.ID)
	}
	g.LastRun = run.ID
	if g.batchToken() != "" || g.Quote.ApprovedRun != 0 || !strings.Contains(g.statusText(), "张") {
		t.Fatal("inconsistent paid order", g.statusText())
	}
}

func TestRoomWorkflowSampleRetainsUnchangedJointVersion(t *testing.T) {
	for _, index := range []int{1, 2} {
		gate, s, g, run := jointDeliveryFixture(t)
		gate.scene = &roomSceneEvidence{Digest: bookHash([]byte("frozen"))}
		g.RoomWorkflowRequired = true
		g.PlanRevision = 1
		r := gate.reports["D1P1R1"]
		r.PlanRevision = 1
		gate.reports[r.ID] = r
		if note := gate.prepareDelivery(run, s, &g); note != "" {
			t.Fatal(note)
		}
		g.LastRun = run.ID
		g.refreshQuote(5, g.StyleHash, g.LastRun)
		if err := g.approveBatch(mobileBatchPrefix+g.batchToken()+" "+g.Items[index].ID, g.LastRun, g.LastRun+1); err != nil {
			t.Fatal(err)
		}
		g.Items[index].ArtifactID = "art_" + strings.Repeat("6", 32)
		g.Items[index].RunID = g.LastRun
		form, err := g.reviewForm(s)
		if err != nil || form.Sample == "" {
			t.Fatal(err)
		}
		form.AcceptSample = form.Sample
		if err = g.applyPlanReview(s, form); err != nil {
			t.Fatal(err)
		}
		next, err := loadDesignGoal(s)
		if err != nil || next.PlanEditedRun != next.LastRun || next.PlanRevision != g.PlanRevision || next.Quote.ApprovedRun != 0 || next.batchToken() == "" || next.Note != "" || next.Items[index].ArtifactID != form.Sample {
			t.Fatal("approval changed frozen geometry", err, next.Note)
		}
		if note := gate.prepareDelivery(run, s, &next); note != "" {
			t.Fatal(note)
		}
		if !next.acceptsBatch(mobileBatchPrefix+next.batchToken()+" "+next.Items[3-index].ID, next.LastRun) {
			t.Fatal("remaining shot unavailable")
		}
	}
}
func TestRoomWorkflowSceneArchiveDoesNotHijackNewVersion(t *testing.T) {
	_, g, run, packet := workflowFixture(t)
	dir := t.TempDir()
	worker := RunProcessor{RoomDeliveryDir: dir}
	prior := roomDeliveryRequest{UserID: run.UserID, ConversationID: run.ConversationID, DesignVersion: g.Version - 1, Sources: g.Sources, Payload: packet.Payload, Scene: &packet.Scene}
	for name, raw := range map[string]any{workflowFilename(run.UserID, g.roomPages()): packet, "42-8.json": prior} {
		if err := os.WriteFile(filepath.Join(dir, name), mustJSON(t, raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := worker.withDelivery(t.Context(), run)
	if p.RoomPreflight.designVersion != prior.DesignVersion || p.workflowGate(t.Context(), run, &g).designVersion != g.Version {
		t.Fatal("old session shadowed current pages")
	}
}

func TestRoomWorkflowUnassignedWindowNotAnOcclusion(t *testing.T) {
	_, g, run, packet := workflowFixture(t)
	gate, err := NewRoomPreflightGate(t.Context(), run.UserID, run.ConversationID, g.Version, g.Sources, packet.Payload)
	if err != nil {
		t.Fatal(err)
	}
	r := gate.reports[packet.Scene.Rooms[0].ID]
	packet.Scene.Rooms[0].Poses[0].FOV = 96
	if !r.useScenePoses(packet.Scene.Rooms[0].Poses) {
		t.Fatal("valid pose held")
	}
	v := r.Control.Views[0]
	if v.Camera.Targets[1].Visibility != "incidental" || len(v.Reference.Visible) != 1 {
		t.Fatal("secondary window declared hidden or mandatory")
	}
	var obs structureObservation
	raw := []byte(`{"facing":"b","observations":[{"no":1,"visibility":"visible","wall":"front","side":"center","evidence":"前方可见水槽"},{"no":2,"visibility":"visible","wall":"left","side":"left","evidence":"左边可见一扇窗"}]}`)
	if json.Unmarshal(raw, &obs) != nil {
		t.Fatal("fixture")
	}
	if got := inferRoomView(v, obs); len(got.Framing) > 0 || len(got.Conflicts) > 0 {
		t.Fatalf("real window rejected: %+v", got)
	}
	r.layout.Structure.Detail.Partitions = [][2]cameraPoint{{{104, 100}, {104, 124}}}
	r.layout.Structure.Survey.Partitions = [][2]cameraPoint{{{104, 100}, {104, 122}}}
	v.Reference.Blockers = [][2][2]int{{{104, 100}, {104, 122}}}
	for _, fov := range []int{96, 84} {
		pose := packet.Scene.Rooms[0].Poses[0]
		pose.FOV = fov
		obstructed, ok := pose.project(v, r.layout)
		if !ok || obstructed.Camera.Targets[1].Visibility != "occluded" || len(inferRoomView(obstructed, obs).Framing) == 0 {
			t.Fatalf("a longer endpoint in the second reading was ignored at %d degrees", fov)
		}
	}
}

func TestRoomWorkflowSceneRevisionCannotShadowUpdatedPlan(t *testing.T) {
	state, g, run, packet := workflowFixture(t)
	dir := t.TempDir()
	worker := RunProcessor{RoomDeliveryDir: dir}
	prior := roomDeliveryRequest{UserID: run.UserID, ConversationID: run.ConversationID, DesignVersion: g.Version, Sources: g.Sources, Payload: packet.Payload, Scene: &packet.Scene}
	if err := os.WriteFile(filepath.Join(dir, "42-8.json"), mustJSON(t, prior), 0600); err != nil {
		t.Fatal(err)
	}
	var rooms []preflightRoom
	if err := json.Unmarshal(packet.Payload, &rooms); err != nil {
		t.Fatal(err)
	}
	g.PlanRevision++
	rooms[0].PlanRevision = g.PlanRevision
	packet.Payload = mustJSON(t, rooms)
	packet.Scene.PayloadHash = bookHash(packet.Payload)
	if err := os.WriteFile(filepath.Join(dir, workflowFilename(run.UserID, g.roomPages())), mustJSON(t, packet), 0600); err != nil {
		t.Fatal(err)
	}
	p := worker.withDelivery(t.Context(), run)
	if note := p.workflowGate(t.Context(), run, &g).prepareDelivery(run, state, &g); note != "" {
		t.Fatal(note)
	}
}

func TestRoomWorkflowHeldSceneNeverRequiresAnInventedImage(t *testing.T) {
	_, g, run, packet := workflowFixture(t)
	packet.Scene.Rooms[0].Blockers = []string{"unresolved_edges"}
	d := roomDeliveryRequest{UserID: run.UserID, ConversationID: run.ConversationID, DesignVersion: g.Version, Sources: g.Sources, Payload: packet.Payload, Scene: &packet.Scene}
	input := func() []byte { return mustJSON(t, map[string]any{"delivery": d, "frames": []replayImage{}}) }
	rows, err := ReviewRoomVisuals(t.Context(), input())
	if err != nil || len(rows) != 1 || rows[0].MatchesPlan || rows[0].Acceptance == nil || rows[0].Acceptance.Status != "review" || len(rows[0].Frames) > 0 {
		t.Fatal(rows, err)
	}
	packet.Scene.Rooms[0].Blockers = []string{}
	if _, err := ReviewRoomVisuals(t.Context(), input()); err == nil {
		t.Fatal("a dispatchable view requires its real image")
	}
}

func TestRoomWorkflowReplacedSinglesNeedNewEvidenceBeforeAnyOffer(t *testing.T) {
	s, g := reviewFixture(t)
	g.RoomWorkflowRequired = true
	for i := range g.Items {
		if g.Items[i].Kind == "room_render" {
			g.Items[i].ViewKey = bookHash([]byte(g.Items[i].ID))
		}
	}
	g.refreshQuote(20, "style", g.LastRun)
	form, err := g.reviewForm(s)
	if err != nil || !form.CanAdd {
		t.Fatal(err)
	}
	form.Floors[0].Rooms = []PlanRoom{{Name: "茶室", Box: &analyzePlanBox{X: 10, Y: 20, Width: 14, Height: 11}}}
	if err := g.applyPlanReview(s, form); err != nil {
		t.Fatal(err)
	}
	edited, err := loadDesignGoal(s)
	if err != nil || len(edited.Items) != 2 || edited.Items[1].ID != "D1P2R3" {
		t.Fatal("room replacement was not saved", err)
	}
	token, ids, cost := edited.fullBatchOffer()
	if edited.batchToken() != "" || token != "" || edited.Quote.Code != "" || edited.FullBatch != nil || !strings.HasPrefix(edited.Note, "房间结构") {
		t.Fatalf("unmeasured room produced an offer for %v at cost %d", ids, cost)
	}
}
