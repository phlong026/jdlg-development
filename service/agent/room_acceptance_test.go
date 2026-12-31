package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Exercise the worker's result and document path before relying on the
// replay projection. The second fixture in the plan is behind a partition.
func TestRoomAcceptanceDoesNotPromoteAnUnseenRequiredInstance(t *testing.T) {
	f := structuralReviewFixture(t)
	g := &f.goal
	item := &g.Items[1]
	item.ViewKey = bookHash([]byte("approved view"))
	item.Structure.DimensionStatus = "unverified"
	f.model.answer = structureTestAnswer(*item)
	v := f.check(t, SpatialPass)
	g.RoomChecks = true
	item.Inspection = &v
	g.collectRoomChecks()
	if g.Spatial == nil || g.Spatial.Status != "needs_review" || !g.pendingSpatialReview() || !strings.Contains(g.editionReviewNote(false), "空间布局") {
		t.Fatalf("a visual A promoted an unseen required shower: %+v, %s", g.Spatial, g.editionReviewNote(false))
	}
	a := roomAcceptances(g.Items)[item.ID]
	if v.ImageSHA256 != bookHash(f.result) || a.Required != 2 || a.Covered != 1 || a.Verified != 1 || !strings.Contains(strings.Join(a.Notes, ""), "淋浴") {
		t.Fatal(a)
	}
	if v.Verdict != SpatialPass || g.Spatial.pendingRepairs() != 0 || g.Spatial.Attempts != 0 {
		t.Fatal("original receipt or repair budget changed")
	}
	s := f.in.Tasks.(*taskStateFake).state
	s.Document = mustJSON(t, map[string]any{"sections": []savedSection{
		{Kind: "concept", Content: "概念"}, {Kind: "design_note", Content: "设计"}, {Kind: "material_table", Content: "材料"},
		{Kind: "room_note", TargetID: item.ID, Title: item.Label, Content: "按原图说明空间意图。"},
	}})
	if err := g.store(s); err != nil {
		t.Fatal(err)
	}
	if _, err := filterDesignDocumentState(s); err != nil {
		t.Fatal("a complete reference booklet must remain deliverable", err)
	}
	archived, err := g.archivedReceipt()
	var saved designGoal
	if err != nil || json.Unmarshal(archived, &saved) != nil {
		t.Fatal("receipt did not round-trip", err)
	}
	p := QueryDesignProgress{Items: make([]QueryDesignItem, len(saved.Items))}
	p.Items[1].RoomCheck = SpatialPass
	p.attachRoomVisuals(saved.Items)
	got := p.Items[1]
	if got.RoomCheck != SpatialReviewNeeded || got.RoomAcceptance == nil || got.RoomAcceptance.Status != "review" ||
		got.RoomAcceptance.Covered != 1 || got.RoomVisual == nil || got.RoomVisual.Grade != "A" || strings.Contains(string(mustJSON(t, got)), v.ImageSHA256) {
		t.Fatal("query lost the distinction between a good shot and missing evidence", got)
	}
}

func TestRoomAcceptanceReplayReportsBoundDecision(t *testing.T) {
	room := withRoomCamera(strings.Replace(preflightExample, `"x":0,"y":0.2,"width":0.3,"height":0.4`, `"x":0,"y":0,"width":0.75,"height":0.75`, 1), strings.Replace(cameraExample, `"fov"`, `"blockers":[],"fov"`, 1))
	d := mustJSON(t, roomDeliveryRequest{UserID: 4, ConversationID: 9, DesignVersion: 5, Sources: []string{"att_" + strings.Repeat("1", 32)}, Payload: json.RawMessage("[" + withStructureFixture(room, "{}") + "]")})
	plans, err := ReviewRoomDelivery(t.Context(), d)
	if err != nil || len(plans) != 1 {
		t.Fatal(err)
	}
	k := plans[0].Room.ID
	digest := bookHash([]byte("render"))
	frame := bookHash([]byte(plans[0].ReviewKey + "/" + k + "/" + digest))[:16]
	ans := `{"spatial":` + spatialTestAnswer + `,"frame":"` + frame + `","facing":"b","partition":"none","observations":[{"no":1,"visibility":"visible","wall":"front","side":"center","evidence":"床头在正面墙中部"},{"no":2,"visibility":"visible","wall":"left","side":"left","evidence":"侧窗位于画面左侧"}]}`
	for _, tc := range []struct{ answer, status string }{
		{ans, "pass"},
		{strings.Replace(ans, `"confidence":0.96`, `"confidence":0.72`, 1), "review"},
		{strings.Replace(ans, `"layout":"match"`, `"layout":"conflict"`, 1), "conflict"},
	} {
		raw := mustJSON(t, map[string]any{"delivery": json.RawMessage(d), "frames": []any{map[string]any{"id": k, "image_sha256": digest, "answer": json.RawMessage(tc.answer)}}})
		out, err := ReviewRoomVisuals(t.Context(), raw)
		if err != nil || len(out) != 1 || out[0].Acceptance == nil || out[0].Acceptance.Status != tc.status || out[0].MatchesPlan != (tc.status == "pass") {
			t.Fatalf("expected %s, got %s (%v)", tc.status, mustJSON(t, out), err)
		}
	}
}

func TestRoomAcceptanceRequiresSeparateEvidenceForEachImage(t *testing.T) {
	g := designGoal{Items: jointReviewFrames(), RoomChecks: true}
	g.Intent.Workflow = "design_document"
	for i := range g.Items {
		item := &g.Items[i]
		item.Structure.DimensionStatus = "unverified"
		r := item.Inspection
		r.Verdict, r.Issue, r.Evidence = SpatialPass, "none", "可见空间吻合"
		r.Visual.Dimensions, r.Visual.Framing = "unverified", "match"
		r.Visual.Score, r.Visual.Coverage = 100, 100
	}
	// An old receipt lacking image bytes must remain available as a
	// reference. A different artifact number alone cannot confirm a view.
	before := slices.Clone(mustJSON(t, g.Items))
	g.collectRoomChecks()
	if g.Spatial == nil || g.Spatial.Status != "needs_review" || !g.pendingSpatialReview() || !slices.Equal(before, mustJSON(t, g.Items)) {
		t.Fatalf("unbound historical receipts counted as distinct: %+v", g.Spatial)
	}
}

func boundRoomFrames(items []DesignTarget) []DesignTarget {
	for i := range items {
		item := &items[i]
		item.Structure.DimensionStatus = "unverified"
		if item.ViewKey == "" {
			item.ViewKey = bookHash([]byte(item.ID))
		}
		if item.RoomBox == nil {
			item.RoomBox = &analyzePlanBox{Width: 100, Height: 100}
		}
		r := item.Inspection
		r.Verdict, r.Issue, r.Evidence = SpatialPass, "none", "可见空间吻合"
		r.Visual.Dimensions, r.Visual.Framing = "unverified", "match"
		r.Visual.Score, r.Visual.Coverage = 100, 100
		r.bindRoomImage(*item, bookHash([]byte(item.ID)))
	}
	return items
}

func TestRoomAcceptanceRequiresBoundObservations(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		change       func([]DesignTarget)
	}{
		{"two windows", "pass", func(x []DesignTarget) {}},
		{"identical file under another artifact", "review", func(x []DesignTarget) {
			x[1].Inspection.bindRoomImage(x[1], x[0].Inspection.ImageSHA256)
		}},
		{"absent digest", "review", func(x []DesignTarget) { x[0].Inspection.ImageSHA256 = "" }},
		{"substituted digest", "review", func(x []DesignTarget) { x[0].Inspection.ImageSHA256 = bookHash([]byte("other")) }},
		{"changed origin", "review", func(x []DesignTarget) { x[0].Structure.Camera.Origin[0]++ }},
		{"changed revision", "review", func(x []DesignTarget) { x[0].Revision++ }},
		{"changed plan in both", "review", func(x []DesignTarget) {
			for i := range x {
				x[i].ViewKey = "another"
			}
		}},
		{"missing projection", "review", func(x []DesignTarget) { x[0].Structure = nil }},
		{"wrong view under visual A", "review", func(x []DesignTarget) { x[0].Inspection.Visual.Facing = "c" }},
		{"different located position", "review", func(x []DesignTarget) { v := x[0].Inspection.Visual; v.Located = true; v.Origin = &cameraPoint{40, 90} }},
		{"unknown direction", "review", func(x []DesignTarget) { x[0].Inspection.Visual.Facing = "unknown" }},
		{"missing required observation", "review", func(x []DesignTarget) { x[0].Inspection.Visual.Covered = 0 }},
		{"second view covers first window again", "review", func(x []DesignTarget) { x[1].Inspection.Visual.Covered = 1; x[1].Inspection.Visual.Walls = "a-" }},
		{"low confidence", "review", func(x []DesignTarget) { x[1].Inspection.Confidence = .79 }},
		{"window switched walls", "conflict", func(x []DesignTarget) { x[1].Inspection.Visual.Walls = "-b" }},
		{"conflict outranks unknown", "conflict", func(x []DesignTarget) { x[0].Inspection.Conflicts = []string{"门窗"}; x[1].Inspection = nil }},
		{"zoom only", "review", func(x []DesignTarget) {
			x[1].Structure.Camera.Facing, x[1].Inspection.Visual.Facing = "a", "a"
			x[1].Structure.Camera.FOV++
			boundRoomFrames(x)
		}},
		{"empty requirements", "review", func(x []DesignTarget) {
			for _, t := range x {
				t.Structure.MustShow = nil
				for i := range t.Structure.Camera.Targets {
					t.Structure.Camera.Targets[i].Required = false
				}
			}
			boundRoomFrames(x)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := boundRoomFrames(jointReviewFrames())
			tc.change(items)
			before := mustJSON(t, items)
			got := roomAcceptances(items)[items[0].roomID()]
			if got.Status != tc.status || got.Views != 2 || got.blocked() != (tc.status != "pass") || got.blocked() && len(got.Notes) == 0 || !slices.Equal(before, mustJSON(t, items)) {
				t.Fatal(got)
			}
			if tc.status == "pass" && (got.Required != 2 || got.Covered != 2 || got.Verified != 2) {
				t.Fatal(got)
			}
		})
	}
}

func TestRoomAcceptanceChecksBothEndsOfSharedRun(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		change       func([]DesignTarget)
	}{
		{"continuous", "pass", func(x []DesignTarget) {}},
		{"interruption", "conflict", func(x []DesignTarget) { x[2].Inspection.Visual.Shared = "n" }},
		{"unknown", "review", func(x []DesignTarget) { x[2].Inspection.Visual.Shared = "?" }},
		{"new revision not reviewed", "review", func(x []DesignTarget) { x[2].Revision++ }},
		{"same image across rooms", "review", func(x []DesignTarget) { x[2].Inspection.bindRoomImage(x[2], x[0].Inspection.ImageSHA256) }},
		{"lost peer obligation", "review", func(x []DesignTarget) {
			x[2].Structure.Shared = nil
			x[2].Inspection.Visual.Shared = ""
			boundRoomFrames(x)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := boundRoomFrames(jointReviewNeighbors())
			tc.change(x)
			got := roomAcceptances(x)
			if len(got) != 2 || got[x[0].roomID()].Status != tc.status || got[x[2].ID].Status != tc.status {
				t.Fatal(got)
			}
		})
	}
}

func TestRoomAcceptanceCandidateBelongsToPublishedRevisionOnly(t *testing.T) {
	for _, tc := range []struct{ same, legacy bool }{{false, false}, {true, false}, {true, true}, {false, true}} {
		same := tc.same
		f := structuralReviewFixture(t)
		g := &f.goal
		room := &g.Items[1]
		room.ViewKey = bookHash([]byte("approved"))
		room.Structure.DimensionStatus = "checked"
		room.Structure.Camera.Targets[1].Required = false
		room.InputHash = "pre-repair"
		f.model.answer = structureTestAnswer(*room)
		original := f.check(t, SpatialPass)
		if tc.legacy {
			original.ImageSHA256, original.RoomBinding = "", ""
		}
		room.Inspection = &original
		previous := room.ArtifactID
		candidate := "art_" + repeatHex('c')
		g.Spatial = &spatialState{Status: "rechecking", Total: 1, Checked: 1, InspectionBound: true, Issues: []spatialIssue{{TargetID: room.ID, Status: "repairing", Candidate: candidate, RunID: 4, Execution: "candidate"}}}
		target, _ := g.spatialTarget()
		f.in.DesignTarget = &target
		f.model.answer = structureTestAnswer(target)
		if !same {
			f.result = thumbnailTestImage(t, 375, 250, "jpeg")
		}
		check := f.check(t, SpatialPass)
		if check.RoomBinding == roomBinding(target, check.ImageSHA256) || g.acceptSpatialReview(check) != nil {
			t.Fatal("new receipt was bound to old revision")
		}
		if err := g.applySpatialCandidates(); same || tc.legacy {
			if err == nil || g.Items[1].ArtifactID != previous || g.Items[1].Revision != 0 ||
				g.Spatial.Status != "needs_review" || g.Spatial.Repaired != 0 || g.Spatial.Issues[0].Status != "unresolved" {
				t.Fatalf("reused image reached publication: %+v", g.Spatial)
			}
			// Recheck at the publication boundary even for an old checkpoint
			// which already has a candidate marked as repaired.
			g.Spatial.Status, g.Spatial.Repaired = "publishing", 1
			g.Spatial.Issues[0].Status, g.Spatial.Issues[0].Inspection = "repaired", &check
			if g.applySpatialCandidates() == nil || g.Items[1].ArtifactID != previous {
				t.Fatal("a saved duplicate was published")
			}
		} else if err != nil || g.Items[1].Revision != 1 || g.Items[1].InputHash != "" || g.Items[1].ArtifactID != candidate || roomAcceptances(g.Items)[room.ID].Status != "pass" {
			t.Fatalf("valid candidate failed publication: %v, %+v", err, g.Items[1])
		}
	}
}

func TestRoomAcceptancePreservesConflictsWithoutCreditingRepeatedImages(t *testing.T) {
	x := boundRoomFrames(jointReviewFrames())
	x[0].Inspection.Visual.Grade = "D"
	x[0].Inspection.Conflicts = []string{"布局"}
	x[1].Inspection.bindRoomImage(x[1], x[0].Inspection.ImageSHA256)
	a := roomAcceptances(x)[x[0].roomID()]
	if a.Status != "conflict" || a.Verified != 0 || a.Covered != 0 || !strings.Contains(strings.Join(a.Notes, ""), "重复") {
		t.Fatal(a)
	}
	// An independently observed conflict does not disappear when an
	// unrelated construction detail is still outstanding.
	x = boundRoomFrames(jointReviewNeighbors())[2:]
	x[0].Question = "请补充安装构造"
	boundRoomFrames(x)
	x[0].Inspection.Visual.Grade = "D"
	if got := roomAcceptances(x)[x[0].ID]; got.Status != "conflict" || got.Verified != 0 {
		t.Fatal(got)
	}
	// Conversely a stale conflict is not evidence about the new version.
	x[0].Revision++
	if got := roomAcceptances(x)[x[0].ID]; got.Status != "review" {
		t.Fatal(got)
	}
}

func TestRoomAcceptanceJointSummaryCannotApproveReusedOrStaleBytes(t *testing.T) {
	for _, mutate := range []func([]DesignTarget){
		func(x []DesignTarget) { x[1].Inspection.bindRoomImage(x[1], x[0].Inspection.ImageSHA256) },
		func(x []DesignTarget) { x[1].Revision++ },
		func(x []DesignTarget) {
			x[1].Structure.Camera.Facing = x[0].Structure.Camera.Facing
			x[1].Structure.Camera.FOV++
			boundRoomFrames(x)
		},
	} {
		x := boundRoomFrames(jointReviewFrames())
		mutate(x)
		if got := jointRoomReviews(x)[x[0].roomID()]; got.Status != "review" {
			t.Fatal(got)
		}
	}
}
