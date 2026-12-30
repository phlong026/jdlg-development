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

func jointDeliveryFixture(t *testing.T) (*RoomPreflightGate, *model.AgentTaskState, designGoal, model.AgentRun) {
	f, _, g := preflightBatchFixture(t)
	g.RoomChecks = true
	g.Quote.ApprovedRun = 0
	g.BatchRun, g.BatchTargets, g.OrderedBatch = 0, nil, false
	s := f.p.Tasks.(*taskStateFake).state
	gate := preflightGateFixture(t, g)
	v := gate.reports["D1P1R1"]
	v.Status, v.Guidance = "review", ""
	v.Control = &roomStructureControl{Mode: "joint"}
	for i, name := range []string{"左侧视角", "右侧视角"} {
		p := cameraPoint{60 + 50*i, 200}
		c := roomCameraResult{Origin: p, Facing: "a", FOV: 90, Targets: []cameraObservation{{roomCameraTarget{"sink", "a", cameraPoint{80, 110}, true}, "center", "visible"}}}
		ref := model.AgentPlanControl{Width: 400, Height: 400, Origin: p, Facing: "a", FOV: 90, Visible: [][2]int{{80, 110}}, Blockers: [][2][2]int{}}
		v.Control.Views = append(v.Control.Views, structureView{Camera: c, Reference: ref, Guidance: name})
	}
	gate.reports[v.ID] = v
	return gate, s, g, model.AgentRun{ID: 104, UserID: 42, ConversationID: 8}
}

func TestRoomDeliveryRequotesBeforeDispatch(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	old, token := g.Quote.Code, g.batchToken()
	if note := gate.prepareDelivery(run, s, &g); note != "" {
		t.Fatal(note)
	}
	g.refreshQuote(5, g.StyleHash, 104)
	g.LastRun = 104
	if len(g.Items) != 3 || g.Quote.Code == old || g.Quote.ApprovedRun != 0 || g.allowsDrawing(104) || g.acceptsBatch(mobileBatchPrefix+token+" D1P1R1", 104) {
		t.Fatal("stale approval, count or quote", g)
	}
	before := string(mustJSON(t, g))
	if gate.prepareDelivery(run, s, &g) != "" || string(mustJSON(t, g)) != before {
		t.Fatal("non-idempotent expansion")
	}
	_, targets, amount := g.fullBatchOffer()
	if len(targets) != 3 || amount != 15 {
		t.Fatal(targets, amount)
	}
	for i, id := range []string{"D1P1R1V1", "D1P1R1V2"} {
		item := g.Items[1+i]
		if item.ID != id || item.ViewIndex != i+1 || item.ViewCount != 2 || !item.matchesSource(g.Sources) || roomTargetID(id+" "+item.Label) != id || !g.acceptsBatch(mobileBatchPrefix+g.batchToken()+" "+id, 104) {
			t.Fatal("bad delivery", item)
		}
		guide, required := gate.checkRoom(run, s, &g, item, true)
		item.roomGuidanceRequired, item.roomGuidance, item.Box = required, guide, *item.RoomBox
		gate.bindStructure(&item)
		if !required || !strings.HasSuffix(guide, gate.reports["D1P1R1"].Control.Views[i].Guidance) || item.planControl == nil || item.Structure == nil || item.planControl.Origin[0] != 60+50*i {
			t.Fatal(id, guide, item)
		}
		if guide, required := (*RoomPreflightGate)(nil).guidance(run, s, &g, item); !required || guide != "" {
			t.Fatal("detached controlled frame")
		}
	}
	if g.approveBatch(mobileBatchPrefix+g.batchToken()+" D1P1R1V2", 104, 105) != nil || g.nextOrderedTarget() != "D1P1R1V2" || len(g.BatchTargets) != 1 {
		t.Fatal("scope grew")
	}
	g.Items[2].ArtifactID = "art_" + strings.Repeat("c", 32)
	if g.imagesReady() || g.nextOrderedTarget() != "" || !strings.Contains(g.statusText(), "镜头") {
		t.Fatal("one view completed the room", g.statusText())
	}
}

func TestRoomDeliveryRejectsMissingOrSubstitutedViews(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	gate.prepareDelivery(run, s, &g)
	if len(g.Items) != 3 {
		t.Fatal(g.Items)
	}
	g.Items[1].Structure = g.Items[2].Structure
	if v, req := gate.guidance(run, s, &g, g.Items[1]); v != "" || !req {
		t.Fatal("borrowed camera")
	}
	g.Items = g.Items[:2]
	for i := range g.Items {
		g.Items[i].ArtifactID = "art_" + strings.Repeat(string(rune('a'+i)), 32)
	}
	if g.imagesReady() || g.batchToken() != "" {
		t.Fatal("truncated room accepted")
	}
}

func TestRoomDeliveryBookRequiresBothImagesAndNotes(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	gate.prepareDelivery(run, s, &g)
	if len(g.Items) != 3 {
		t.Fatal(g.Items)
	}
	g.Selection = []string{"D1P1", "D1P1R1"}
	sections := []savedSection{{Kind: "concept", Content: "概念"}, {Kind: "design_note", Content: "设计"}, {Kind: "material_table", Content: "材料"}}
	for i := range g.Items {
		item := &g.Items[i]
		item.ArtifactID = "art_" + strings.Repeat(string(rune('a'+i)), 32)
		if i > 0 {
			title := item.ID + " " + item.Label
			sections = append(sections, savedSection{Kind: "room_note", Title: title, TargetID: roomTargetID(title), Content: "独立说明"})
		}
	}
	s.Goal = mustJSON(t, g)
	s.Document = mustJSON(t, map[string]any{"sections": sections[:4]})
	if _, err := filterDesignDocumentState(s); err == nil {
		t.Fatal("missing second section")
	}
	s.Document = mustJSON(t, map[string]any{"sections": sections})
	book, err := filterDesignDocumentState(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"D1P1R1V1", "D1P1R1V2"} {
		if !strings.Contains(string(book.Plan), id) || !strings.Contains(string(book.Document), id) {
			t.Fatal(id)
		}
	}
	g.Items[1].ArtifactID = g.Items[2].ArtifactID
	s.Goal = mustJSON(t, g)
	if _, err = filterDesignDocumentState(s); err == nil {
		t.Fatal("duplicated image")
	}
	g.Items[1].ArtifactID = ""
	s.Goal = mustJSON(t, g)
	if _, err = filterDesignDocumentState(s); err == nil {
		t.Fatal("missing first image")
	}
	if draft, _, err := draftDocumentState(s, g.Version); err != nil || !strings.Contains(string(draft.Document), "D1P1R1V1") {
		t.Fatal("draft must report missing view", err)
	}
}

func TestRoomDeliveryPreservesViewsOnReselection(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	gate.prepareDelivery(run, s, &g)
	g.Items[1].ArtifactID = "art_" + strings.Repeat("d", 32)
	g.Items[1].ExecutionID = "accepted"
	if note, err := g.refreshSelection(s, "选择 D1P1 D1P1R1"); note != "" || err != nil || len(g.Items) != 3 || g.Items[1].ExecutionID != "accepted" || g.Items[2].ViewIndex != 2 {
		t.Fatal("selection lost claimed frame", note, err, len(g.Items))
	}
}

func TestRoomDeliveryCannotQuoteUnverifiedDetail(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	r := gate.reports[g.Items[1].ID]
	r.Control = &roomStructureControl{Mode: "detail", Unresolved: []string{"enclosure_type", "installation_support"}}
	gate.reports[r.ID] = r
	gate.prepareDelivery(run, s, &g)
	g.refreshQuote(5, g.StyleHash, run.ID)
	g.LastRun = run.ID
	held := g.Items[1]
	prompt := mobileBatchPrefix + g.batchToken() + " "
	if g.acceptsBatch(prompt+held.ID, run.ID) || !g.acceptsBatch(prompt+g.Items[0].ID, run.ID) || !strings.Contains(g.statusText(), "围护") || !strings.Contains(g.statusText(), "支承") || !strings.Contains(g.statusText(), "还需 5 灵石") {
		t.Fatal(g.statusText())
	}
	if token, _, _ := g.fullBatchOffer(); token != "" {
		t.Fatal("whole batch includes unverified detail")
	}
	g.startBatch(run.ID)
	if len(g.BatchTargets) != 1 || g.BatchTargets[0] != g.Items[0].ID {
		t.Fatal(g.BatchTargets)
	}
	row, ok := designQueryItem(&g, held)
	if !ok || row.Question == "" || row.Status != "unavailable" {
		t.Fatal(row)
	}
	g.Quote.ApprovedRun = run.ID
	for _, ordered := range []bool{false, true} {
		g.OrderedBatch = ordered
		if !strings.Contains(g.statusText(), "已完成 0/1 张") {
			t.Fatal("progress includes unquoted rooms", g.statusText())
		}
	}
	g.Items = g.Items[1:]
	if g.batchToken() != "" || g.imagesReady() {
		t.Fatal("only pending evidence")
	}
}

func TestRoomDeliveryReplayQuestionsAndScopedSupplement(t *testing.T) {
	gate := clarificationFixture(t)
	request := map[string]any{"user_id": gate.userID, "conversation_id": gate.conversationID, "design_version": gate.designVersion, "sources": gate.sources, "payload": json.RawMessage(gate.payload)}
	result, err := ReviewRoomDelivery(context.Background(), mustJSON(t, request))
	if err != nil || len(result) != 2 || result[0].Question == nil || result[0].Question.Token != gate.Clarifications()[0].Token || len(result[0].Targets) != 0 {
		t.Fatal(result, err)
	}
	request["evidence"] = []RoomEvidence{clarificationAnswer(*result[0].Question, "railing", "floor")}
	after, err := ReviewRoomDelivery(context.Background(), mustJSON(t, request))
	if err != nil || after[0].Question != nil || len(after[0].Targets) != 1 || after[0].Targets[0] != "D1P1R1" || after[1].Question == nil {
		t.Fatal(after, err)
	}
	request["approved"] = true
	if rows, err := ReviewRoomDelivery(context.Background(), mustJSON(t, request)); err == nil || len(rows) != 0 {
		t.Fatal("injected approval")
	}
}

func TestRoomDeliveryFileBindingAndLostSnapshot(t *testing.T) {
	gate := clarificationFixture(t)
	req := roomDeliveryRequest{UserID: gate.userID, ConversationID: gate.conversationID, DesignVersion: gate.designVersion, Sources: gate.sources, Payload: gate.payload}
	root := t.TempDir()
	path := filepath.Join(root, "42-8.json")
	p := &RunProcessor{RoomDeliveryDir: root}
	run := model.AgentRun{UserID: 42, ConversationID: 8, ID: 102}
	if p.withDelivery(context.Background(), run) != p {
		t.Fatal("unexpected ordinary claim")
	}
	req.UserID, req.ConversationID = 42, 8
	write := func() {
		if err := os.WriteFile(path, mustJSON(t, req), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	loaded := p.withDelivery(context.Background(), run)
	if p.RoomPreflight != nil || loaded.RoomPreflight == nil || len(loaded.RoomPreflight.Clarifications()) != 2 {
		t.Fatal("shared worker or missing gate")
	}
	req.Evidence = []RoomEvidence{clarificationAnswer(loaded.RoomPreflight.Clarifications()[0], "railing", "floor")}
	write()
	if next := p.withDelivery(context.Background(), run); len(next.RoomPreflight.Clarifications()) != 1 || len(loaded.RoomPreflight.Clarifications()) != 2 {
		t.Fatal("stale or mutated gate")
	}
	req.UserID = 77
	write()
	invalid := p.withDelivery(context.Background(), run)
	if invalid.RoomPreflight == nil || len(invalid.RoomPreflight.reports) > 0 {
		t.Fatal("wrong user")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if p.withDelivery(context.Background(), run).RoomPreflight == nil {
		t.Fatal("bad evidence failed open")
	}
	gate, s, g, run := jointDeliveryFixture(t)
	gate.prepareDelivery(run, s, &g)
	for _, stale := range []*RoomPreflightGate{nil, invalid.RoomPreflight, gate} {
		g.PlanRevision = 12
		if note := stale.prepareDelivery(run, s, &g); note == "" {
			t.Fatal("stale snapshot still quoted")
		}
	}
}

func TestRoomDeliveryRevisionPausesStaleQuote(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	gate.prepareDelivery(run, s, &g)
	g.refreshQuote(5, g.StyleHash, 104)
	g.LastRun = 104
	form, err := g.reviewForm(s)
	if err != nil {
		t.Fatal(err)
	}
	if !form.Floors[0].Rooms[0].Locked {
		t.Fatal("cannot detach the second frame")
	}
	if err = g.applyPlanReview(s, form); err != nil {
		t.Fatal(err)
	}
	saved, err := loadDesignGoal(s)
	if err != nil || saved.batchToken() != "" || saved.Quote.ApprovedRun != 0 || saved.Note == "" {
		t.Fatal("stale quote available", err, saved.Note)
	}
}

func TestRoomDeliveryBindsSupplementSource(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	gate.evidence = []RoomEvidence{{ID: "D1P1R1", DocumentSHA256: bookHash([]byte("first"))}}
	gate.prepareDelivery(run, s, &g)
	item := g.Items[1]
	gate.evidence[0].DocumentSHA256 = bookHash([]byte("different"))
	if guide, _ := gate.guidance(run, s, &g, item); guide != "" {
		t.Fatal("same geometry but replaced evidence")
	}
}

func TestRoomDeliveryRequiresStructureAndReviewCapacity(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	g.Intent.PreserveStructure = false
	if note := gate.prepareDelivery(run, s, &g); note == "" {
		t.Error("cannot fulfill structure control without preservation")
	}
	g.Intent.PreserveStructure = true
	gate.prepareDelivery(run, s, &g)
	var large []DesignTarget
	for i := 0; i < 32; i++ {
		frame := g.Items[1]
		frame.Structure = frame.Structure.snapshot()
		frame.Structure.Camera.Targets = slices.Repeat(frame.Structure.Camera.Targets, 6)
		large = append(large, frame)
	}
	if note := g.capacityNote(large); note == "" {
		t.Error("no room reserved for reviews")
	}
}

func TestRoomDeliveryVisionRequiredForCurrentSelection(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	gate.prepareDelivery(run, s, &g)
	g.refreshQuote(5, g.StyleHash, run.ID)
	g.BatchTargets = []string{g.Items[0].ID}
	if g.requiresStructureReview() {
		t.Fatal("floor plan does not need room review")
	}
	g.BatchTargets = []string{g.Items[1].ID}
	if !g.requiresStructureReview() {
		t.Fatal("controlled view missing review")
	}
}

func TestRoomDeliveryLongInspectionsStayWithinReservedBytes(t *testing.T) {
	target := DesignTarget{ID: "D1P2R1V1", Label: "二层·主卫（镜头 1/2）", Structure: &structureView{}}
	v := SpatialReview{TargetID: target.ID, ArtifactID: "art_" + strings.Repeat("a", 32), Verdict: SpatialReviewNeeded, Issue: "uncertain", Confidence: .9, Evidence: strings.Repeat("冲突", 155), Conflicts: slices.Repeat([]string{"淋浴区32投影方位"}, 32), Unverified: slices.Repeat([]string{"台盆29入镜"}, 32)}
	v.fitStructureReceipt(target)
	issue := spatialIssue{TargetID: target.ID, Label: target.Label, Reason: v.Evidence, Status: "uncertain"}
	if len(mustJSON(t, v))+len(mustJSON(t, issue)) > 1200+len(target.Label) || len(v.Conflicts) == 0 || len(v.Unverified) == 0 || v.Verdict != SpatialReviewNeeded || !strings.Contains(v.Evidence, "…") {
		t.Fatal("unsafe compressed review")
	}
}

func TestRoomDeliverySingleAfterRevisionStillRequiresApproval(t *testing.T) {
	_, _, g, _ := jointDeliveryFixture(t)
	g.Items = g.Items[1:]
	g.Items[0].ViewKey = bookHash([]byte("updated"))
	g.Items[0].Structure = &structureView{}
	g.PlanRevision = 1
	g.Quote = designQuote{}
	g.refreshQuote(6, g.StyleHash, 109)
	if g.authorize("继续", 109, nil) || g.Quote.ApprovedRun != 0 || g.allowsDrawing(109) {
		t.Fatal("continuation authorized a new controlled image")
	}
	if !g.authorize("确认报价 "+g.Quote.Code, 110, nil) || !g.allowsDrawing(110) {
		t.Fatal("fresh consent rejected")
	}
}

func TestRoomDeliveryOldGrantCannotUseNewSingleFrame(t *testing.T) {
	gate, s, g, run := jointDeliveryFixture(t)
	r := gate.reports["D1P1R1"]
	r.Status, r.Control.Mode, r.Control.Views = "ready", "single", r.Control.Views[:1]
	r.Guidance = r.Control.Views[0].Guidance
	gate.reports[r.ID] = r
	g.BatchRun, g.Quote.ApprovedRun, g.BatchTargets = run.ID, run.ID, []string{r.ID}
	if gate.permitsBatch(run, s, &g) {
		t.Fatal("old grant changed scope")
	}
	if guide, _ := gate.checkRoom(run, s, &g, g.Items[1], true); guide != "" {
		t.Fatal("old grant acquired new controls")
	}
	g.Items[1].ExecutionID = "existing"
	if !gate.permitsBatch(run, s, &g) {
		t.Fatal("reconciliation must remain possible")
	}
}

func TestRoomDeliveryRejectsUnsupportedReviewBeforeClaim(t *testing.T) {
	gate, _, g, run := jointDeliveryFixture(t)
	f, draw, _ := preflightBatchFixture(t)
	s := f.p.Tasks.(*taskStateFake).state
	gate.prepareDelivery(run, s, &g)
	g.refreshQuote(5, g.StyleHash, 102)
	g.LastRun = 102
	cmd := mobileBatchPrefix + g.batchToken() + " D1P1R1V1"
	if g.approveBatch(cmd, 102, 103) != nil {
		t.Fatal("approval")
	}
	s.Goal = mustJSON(t, g)
	f.p.RoomPreflight = gate
	f.editState(t, func(rec *model.AgentRunRecord, state *RunExecutionContext) {
		rec.Run.UserPrompt = cmd
		state.RoomChecks = true
		state.Prompt = cmd
	})
	designTestRun(t, f)
	rec, _, _ := f.repo.snapshot()
	if rec.Run.ErrorCode != "room_plan_unclear" || draw.newTasks != 0 || f.responder.calls.Load() != 0 {
		t.Fatal(rec.Run.Status, rec.Run.ErrorCode)
	}
}
