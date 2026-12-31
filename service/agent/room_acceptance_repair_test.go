package agent

import (
	"slices"
	"strings"
	"testing"
)

func TestRoomAcceptanceRepairRechecksProjectedRoom(t *testing.T) {
	for _, tc := range []struct {
		name     string
		complete bool
		mutate   func(*SpatialReview)
	}{
		{"repaired view complements sibling", true, func(*SpatialReview) {}},
		{"candidate lost required window", false, func(v *SpatialReview) { v.Visual.Covered = 0; v.Visual.Walls = "--" }},
		{"candidate moved to wrong wall", false, func(v *SpatialReview) { v.Visual.Walls = "b-" }},
		{"candidate duplicates sibling", false, func(v *SpatialReview) { v.ImageSHA256 = bookHash([]byte("D2P9R7V2")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := designGoal{Items: boundRoomFrames(jointReviewFrames()), RoomChecks: true, LastRun: 7, Version: 7, Document: publishedDesignNo, Sources: []string{"att_" + strings.Repeat("1", 32), "att_" + strings.Repeat("8", 32)}}
			g.Intent.Workflow = "design_document"
			original := g.Items[0]
			candidate := cloneSpatialReview(*original.Inspection)
			r := original.Inspection
			r.Verdict, r.Issue, r.Correction = SpatialRepair, "furniture_layout", "仅修正该处家具数量"
			r.Conflicts = []string{"家具分区"}
			r.Box = &analyzePlanBox{X: 5, Y: 5, Width: 12, Height: 20}
			r.Visual.Grade = "B"
			g.collectRoomChecks()
			s := g.Spatial
			if s == nil || s.Status != "needs_review" || s.pendingRepairs() != 1 || len(s.Issues) != 1 || s.Issues[0].TargetID != original.ID || s.Attempts != 0 {
				t.Fatalf("passed sibling permanently blocked a repair: %+v", s)
			}
			before := mustJSON(t, g.Items)
			token, total := g.spatialOffer()
			if total != 2 || g.approveSpatial("空间核验 "+token+" 1 5", 7, 8, 5) != nil || s.Status != "repairing" {
				t.Fatalf("no explicit repair available: %+v", s)
			}
			id := "art_" + repeatHex('c')
			if err := g.acceptSpatialImage(id, "candidate_1"); err != nil {
				t.Fatal(err)
			}
			target, _ := g.spatialTarget()
			g.advanceCandidateVersion(&target)
			candidate.ArtifactID = id
			candidate.ImageSHA256 = bookHash([]byte("changed"))
			tc.mutate(candidate)
			candidate.bindRoomImage(target, candidate.ImageSHA256)
			if err := g.acceptSpatialReview(*candidate); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(before, mustJSON(t, g.Items)) || s.Attempts != 1 || s.pendingRepairs() != 0 {
				t.Fatal("publication mutated source or authorized another repair")
			}
			if !tc.complete {
				if s.Status != "needs_review" || g.applySpatialCandidates() == nil || !slices.Equal(before, mustJSON(t, g.Items)) {
					t.Fatalf("invalid group published: %+v", s)
				}
				return
			}
			if s.Status != "publishing" || s.Repaired != 1 || g.holdStalePublication() || g.applySpatialCandidates() != nil || g.Items[0].ArtifactID != id || g.Items[0].Previous != original.ArtifactID || g.Items[1].Revision != 0 || g.pendingSpatialReview() {
				t.Fatalf("current candidate did not clear the group: %+v", s)
			}
		})
	}
}

func TestRoomAcceptanceDistinguishesObliqueCameraDirections(t *testing.T) {
	x := jointReviewFrames()
	for i, item := range x {
		view := item.Structure
		view.Camera.Facing = "a"
		view.Reference.YawMilli = []int{-30000, 30000}[i]
		view.Camera.Targets[0].Point = cameraPoint{45, 10}
		view.Camera.Targets[1].Point = cameraPoint{155, 10}
		view.Camera.Targets[1].Wall = "a"
		v := item.Inspection.Visual
		v.Facing, v.Walls = "a", []string{"a-", "-a"}[i]
		v.Located = true
		v.Origin = &view.Camera.Origin
	}
	boundRoomFrames(x)
	room := x[0].roomID()
	if result := roomAcceptances(x)[room]; result.Status != "pass" || result.Verified != 2 {
		t.Fatal("two different oblique views rejected", result)
	}
	// A quarter turn in the cardinal label can describe the same diagonal.
	for _, pair := range [][2]string{{"a", "b"}, {"d", "a"}} {
		for i, item := range x {
			item.Structure.Camera.Facing = pair[i]
			item.Inspection.Visual.Facing = pair[i]
			item.Structure.Reference.YawMilli = []int{45000, -45000}[i]
		}
		boundRoomFrames(x)
		if result := roomAcceptances(x)[room]; result.Status != "review" || !jointRoomReviews(x)[room].blocked() {
			t.Fatal("same optical axis counted twice", result)
		}
	}
}
