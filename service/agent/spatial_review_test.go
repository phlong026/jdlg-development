package agent

import (
	"encoding/json"
	"fmt"
	"service/model"
	"slices"
	"strings"
	"testing"
)

func spatialFixture(t *testing.T) designGoal {
	_, _, g, _ := designQueryFixture(t)
	g.Items = g.Items[:2]
	g.Document = publishedDesignNo
	g.Quote.Unit = 5
	g.Quote.Code = "1234567890"
	g.Intent.PreserveStructure = true
	return g
}
func TestSpatialReviewRequiresFrozenOfferAndSeparateBudget(t *testing.T) {
	g := spatialFixture(t)
	token, total := g.spatialOffer()
	if len(token) != 32 || total != 1 {
		t.Fatalf("offer %q total %d", token, total)
	}
	cmd := "空间核验 " + token
	for _, s := range []string{cmd, cmd + " 2 10", cmd + " -1 -5", cmd + " 0 5", cmd + " 1 5 extra", cmd + " 1 0.5", "继续"} {
		v := g
		if v.approveSpatial(s, 71, 72, 5) == nil {
			t.Fatal("accepted", s)
		}
	}
	for _, cap := range []int{0, 1} {
		v := g
		if err := v.approveSpatial(fmt.Sprintf("%s %d %d", cmd, cap, cap*5), 71, 72, 5); err != nil || v.Spatial.Limit != cap || v.LastRun != 72 || v.Document != g.Document {
			t.Fatal("valid offer failed", err)
		}
	}
	for _, mut := range []func(*designGoal){func(v *designGoal) { v.LastRun++ }, func(v *designGoal) { v.Document = "doc_" + strings.Repeat("5", 32) }, func(v *designGoal) { v.Items[1].ArtifactID = "art_" + strings.Repeat("b", 32) }, func(v *designGoal) { v.Items[1].RoomBox = nil }} {
		v := spatialFixture(t)
		mut(&v)
		if v.approveSpatial(cmd+" 1 5", 71, 72, 5) == nil {
			t.Fatal("stale selection accepted")
		}
	}
	if g.approveSpatial(cmd+" 1 5", 71, 72, 6) == nil {
		t.Fatal("price drift accepted")
	}
}
func TestSpatialReviewRejectsUnauthenticatedCommand(t *testing.T) {
	in := runServiceInputFixture()
	in.Prompt = "空间核验 " + strings.Repeat("a", 32) + " 1 5"
	if _, _, err := normalizeCreateRun(in); err == nil {
		t.Fatal("requires original conversation")
	}
	in.ConversationID = "conv_" + strings.Repeat("a", 32)
	if _, _, err := normalizeCreateRun(in); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(modelBatchText(in.Prompt), strings.Repeat("a", 32)) {
		t.Fatal("internal token visible")
	}
}
func TestSpatialReviewNeverApprovesAnUnverifiedCandidate(t *testing.T) {
	g := spatialFixture(t)
	a := g.Items[1].ArtifactID
	token, _ := g.spatialOffer()
	if err := g.approveSpatial("空间核验 "+token+" 1 5", 71, 72, 5); err != nil {
		t.Fatal(err)
	}
	initial := SpatialReview{TargetID: g.Items[1].ID, ArtifactID: a, Verdict: SpatialRepair, Issue: "whole_floor", Evidence: "画面是整层，未见独立空间", Correction: "只展示室内", Confidence: .98}
	if err := g.acceptSpatialReview(initial); err != nil {
		t.Fatal(err)
	}
	if g.Spatial.Status != "repairing" || g.Spatial.Checked != 1 {
		t.Fatal("missed repair")
	}
	b := "art_" + strings.Repeat("8", 32)
	if err := g.acceptSpatialImage(b, "tool_1"); err != nil {
		t.Fatal(err)
	}
	if g.Items[1].ArtifactID != a || g.Spatial.Status != "rechecking" {
		t.Fatal("candidate prematurely exposed")
	}
	if g.acceptSpatialReview(initial) == nil {
		t.Fatal("accepted result for stale image")
	}
	initial.ArtifactID = b
	if err := g.acceptSpatialReview(initial); err != nil {
		t.Fatal(err)
	}
	if g.Spatial.Status != "needs_review" || g.Spatial.Attempts != 1 || g.Items[1].ArtifactID != a || g.Document != publishedDesignNo {
		t.Fatal("failed candidate was published or retried")
	}
	state := &model.AgentTaskState{}
	if err := g.store(state); err != nil || !json.Valid(state.Goal) {
		t.Fatal("no durable receipt")
	}
}

func TestSpatialReviewPersistsCurrentInspection(t *testing.T) {
	g := spatialFixture(t)
	token, _ := g.spatialOffer()
	if err := g.approveSpatial("空间核验 "+token+" 0 0", 71, 72, 5); err != nil {
		t.Fatal(err)
	}
	review := SpatialReview{TargetID: g.Items[1].ID, ArtifactID: g.Items[1].ArtifactID, Verdict: SpatialReviewNeeded, Issue: "uncertain", Evidence: "尺寸链不可见，空间关系待核", Unverified: []string{"尺寸链"}, Confidence: .96}
	if err := g.acceptSpatialReview(review); err != nil {
		t.Fatal(err)
	}
	got := g.Items[1].currentInspection()
	if got == nil || got.Verdict != SpatialReviewNeeded || !slices.Equal(got.Unverified, []string{"尺寸链"}) {
		t.Fatalf("current inspection was not durably synchronized: %+v", g.Items[1].Inspection)
	}
}

func TestFrozenRoomInspectionRepairsWithoutRecheckingOldImage(t *testing.T) {
	setup := func(t *testing.T) (designGoal, string) {
		t.Helper()
		g := spatialFixture(t)
		old := g.Items[1].ArtifactID
		g.Items[1].Inspection = &SpatialReview{TargetID: g.Items[1].ID, ArtifactID: old, Verdict: SpatialRepair, Issue: "furniture_layout", Evidence: "原图一张床，效果图出现两张床", Conflicts: []string{"家具分区"}, Confidence: .97, Box: &analyzePlanBox{X: 5, Y: 21, Width: 13, Height: 28}, Correction: "仅修改局部家具数量。"}
		g.collectRoomChecks()
		if g.Spatial == nil || g.Spatial.Status != "needs_review" || g.Spatial.Checked != 1 || len(g.Spatial.Issues) != 1 {
			t.Fatalf("frozen inspection was not collected: %+v", g.Spatial)
		}
		token, _ := g.spatialOffer()
		if err := g.approveSpatial("空间核验 "+token+" 1 5", 71, 72, 5); err != nil || g.Spatial.Status != "repairing" || g.Spatial.Checked != 1 {
			t.Fatalf("repair approval repeated old review: %+v %v", g.Spatial, err)
		}
		return g, old
	}

	t.Run("candidate remains private when dimensions stay unknown", func(t *testing.T) {
		g, old := setup(t)
		candidate := "art_" + strings.Repeat("8", 32)
		if err := g.acceptSpatialImage(candidate, "repair_candidate"); err != nil {
			t.Fatal(err)
		}
		review := SpatialReview{TargetID: g.Items[1].ID, ArtifactID: candidate, Verdict: SpatialReviewNeeded, Issue: "uncertain", Evidence: "可见关系一致，但透视图无法核对尺寸链", Unverified: []string{"尺寸链"}, Confidence: .96}
		if err := g.acceptSpatialReview(review); err != nil {
			t.Fatal(err)
		}
		if g.Items[1].ArtifactID != old || g.Items[1].Inspection == nil || g.Items[1].Inspection.ArtifactID != old || g.Spatial.Status != "needs_review" || g.Spatial.Issues[0].Status != "unresolved" {
			t.Fatalf("unverified candidate replaced the current room: item=%+v spatial=%+v", g.Items[1], g.Spatial)
		}
	})

	t.Run("strong candidate moves with its inspection only at publication", func(t *testing.T) {
		g, old := setup(t)
		candidate := "art_" + strings.Repeat("9", 32)
		if err := g.acceptSpatialImage(candidate, "repair_candidate"); err != nil {
			t.Fatal(err)
		}
		pass := SpatialReview{TargetID: g.Items[1].ID, ArtifactID: candidate, Verdict: SpatialPass, Issue: "none", Evidence: "家具数量、墙面关系与原图一致", Confidence: .98}
		if err := g.acceptSpatialReview(pass); err != nil {
			t.Fatal(err)
		}
		if g.Items[1].ArtifactID != old || g.Items[1].Inspection == nil || g.Items[1].Inspection.ArtifactID != old || g.Spatial.Status != "publishing" {
			t.Fatalf("candidate escaped before publication: item=%+v spatial=%+v", g.Items[1], g.Spatial)
		}
		if err := g.applySpatialCandidates(); err != nil {
			t.Fatal(err)
		}
		inspection := g.Items[1].currentInspection()
		if g.Items[1].ArtifactID != candidate || inspection == nil || inspection.Verdict != SpatialPass || len(inspection.Unverified) != 0 || len(inspection.Conflicts) != 0 {
			t.Fatalf("published candidate lost its strong inspection: %+v", g.Items[1])
		}
		state := &model.AgentTaskState{}
		if err := g.store(state); err != nil {
			t.Fatal(err)
		}
		state.Document = mustJSON(t, map[string]any{"sections": []savedSection{
			{Kind: "design_note", Title: "设计说明", Content: "按原始平面组织空间。"},
			{Kind: "concept", Title: "设计理念", Content: "保持动线清晰。"},
			{Kind: "material_table", Title: "材料表", Content: "|部位|材料|\n|---|---|\n|地面|石材|"},
			{Kind: "room_note", Title: g.Items[1].Label, TargetID: g.Items[1].ID, Content: "家具数量已复核。"},
		}})
		filtered, err := filterDesignDocumentState(state)
		if err != nil {
			t.Fatal(err)
		}
		assets := map[string]map[string]string{
			"artifact-" + g.Items[0].ArtifactID: {}, "artifact-" + candidate: {}, "floor-" + g.Items[1].pageKey(): {},
		}
		snap, err := NewBuildDocumentTool(nil).buildSnapshot(filtered, "山居私宅", assets)
		if err != nil || len(snap.Pages) != len(g.Items) || snap.Pages[1].ArtifactID != candidate || snap.Pages[1].PlanImage == "" || snap.Pages[1].RoomBox == nil {
			t.Fatalf("complete reflow did not use the repaired room: pages=%+v err=%v", snap.Pages, err)
		}
	})
}

func TestSpatialPublicationInheritsExactBookHeader(t *testing.T) {
	_, _, g, _ := spatialArtifactFixture(t)
	g.Spatial.Status, g.Spatial.Repaired, g.Spatial.Issues[0].Status = "publishing", 1, "repaired"
	g.BookHeader = &bookHeader{Document: g.Document, Title: "山居私宅", Subtitle: "四层住宅空间设计", Date: "2026年12月26日"}
	name, raw, err := g.spatialCall()
	var args map[string]any
	if err != nil || name != "build_document" || json.Unmarshal(raw, &args) != nil || args["title"] != g.BookHeader.Title || args["subtitle"] != g.BookHeader.Subtitle || args["date"] != g.BookHeader.Date {
		t.Fatalf("spatial publication lost book header: %s %s %v %+v", name, raw, err, args)
	}
}

func TestSpatialPublicationRejectsDuplicateOrReusedRepairs(t *testing.T) {
	for _, mode := range []string{"foreign_artifact", "duplicate_room", "partial", "old_version", "duplicate_execution", "same_candidate"} {
		_, _, g, _ := spatialArtifactFixture(t)
		s := g.Spatial
		s.Status, s.Repaired, s.Issues[0].Status = "publishing", 1, "repaired"
		second := g.Items[1]
		second.ID, second.Room, second.ArtifactID = "D1P1R2", 2, "art_"+strings.Repeat("8", 32)
		g.Items = append(g.Items, second)
		s.Total, s.Checked = 2, 2
		switch mode {
		case "partial":
			s.Total, s.Checked = 1, 1
		case "foreign_artifact":
			s.Issues[0].Candidate = second.ArtifactID
		case "old_version":
			g.Items[1].Previous = s.Issues[0].Candidate
		default:
			extra := s.Issues[0]
			extra.TargetID, extra.Candidate, extra.Execution = second.ID, "art_"+strings.Repeat("9", 32), "second"
			if mode == "duplicate_room" {
				extra.TargetID = s.Issues[0].TargetID
			}
			if mode == "duplicate_execution" {
				extra.Execution = s.Issues[0].Execution
			}
			if mode == "same_candidate" {
				extra.Candidate = s.Issues[0].Candidate
			}
			s.Issues = append(s.Issues, extra)
			s.Repaired = 2
		}
		before := string(mustJSON(t, g))
		if g.applySpatialCandidates() == nil || string(mustJSON(t, g)) != before {
			t.Errorf("accepted or partially committed %s", mode)
		}
	}
}

func TestSpatialPublicationPreservesApprovedRoomHash(t *testing.T) {
	_, _, g, _ := spatialArtifactFixture(t)
	g.Spatial.Status, g.Spatial.Repaired, g.Spatial.Issues[0].Status = "publishing", 1, "repaired"
	g.PlanRevision = 1
	room := &g.Items[1]
	room.Revision = 1
	ref := model.AgentInternalObject{SHA256: strings.Repeat("8", 64)}
	g.PageAssets = map[string]model.AgentInternalObject{room.pageKey(): ref}
	room.InputHash = reviewedRoomHash(*room, ref)
	if err := g.applySpatialCandidates(); err != nil || g.Items[1].InputHash != reviewedRoomHash(g.Items[1], ref) {
		t.Fatal("repair detached the approved crop", err)
	}
}

func TestSpatialNoticeRequiresReviewOfEveryCurrentRoom(t *testing.T) {
	g := spatialFixture(t)
	if !g.pendingSpatialReview() {
		t.Fatal("fresh PDF presented as verified")
	}
	g.Spatial = &spatialState{Total: 1, Checked: 1, Status: "completed"}
	if g.pendingSpatialReview() {
		t.Fatal("completed review ignored")
	}
	g.Spatial.Status = "needs_review"
	if !g.pendingSpatialReview() {
		t.Fatal("unresolved conflict hidden")
	}
	g.Spatial.Status = "completed"
	g.Items = append(g.Items, DesignTarget{ID: "D1P1R2", Kind: "room_render"})
	if !g.pendingSpatialReview() {
		t.Fatal("incomplete review accepted")
	}
	g.Items = g.Items[:1]
	if g.pendingSpatialReview() {
		t.Fatal("no perspective drawings")
	}
}
