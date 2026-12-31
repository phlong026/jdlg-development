package agent

import (
	"slices"
	"strings"
	"testing"
)

// Every candidate passes the image-level scorer. Only the complete proposed
// delivery can tell whether all required instances and shared runs are proven.
func TestRoomAcceptanceAttributesCandidateFailuresToTheirActualViews(t *testing.T) {
	for _, tc := range []struct {
		name    string
		order   []int
		missing int
		want    []string
	}{
		{"first candidate missing", []int{0, 1}, 0, []string{"unresolved", "repaired"}},
		{"same failure processed last", []int{1, 0}, 0, []string{"unresolved", "repaired"}},
		{"second candidate missing", []int{0, 1}, 1, []string{"repaired", "unresolved"}},
		{"all repaired", []int{1, 0}, -1, []string{"repaired", "repaired"}},
		{"group obligation", []int{0, 1}, -1, []string{"unresolved", "unresolved"}},
		{"malformed group receipt", []int{0, 1}, -1, []string{"unresolved", "unresolved"}},
		{"other room still valid", []int{0, 1, 2}, 0, []string{"unresolved", "repaired", "repaired"}},
		{"other room missing", []int{2, 1, 0}, 2, []string{"repaired", "repaired", "unresolved"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := jointReviewFrames()
			if len(tc.order) == 3 {
				items = jointReviewNeighbors()
			}
			if tc.name == "group obligation" {
				for i := range items {
					items[i].Structure.MustShow = []string{"window", "desk"}
				}
			}
			g := designGoal{Items: boundRoomFrames(items), RoomChecks: true, LastRun: 9, Document: publishedDesignNo}
			g.Intent.Workflow = "design_document"
			candidates := make([]*SpatialReview, len(items))
			for i, item := range items {
				candidates[i] = cloneSpatialReview(*item.Inspection)
				r := item.Inspection
				r.Verdict, r.Issue, r.Correction = SpatialRepair, "furniture_layout", "仅修正此处家具数量"
				r.Conflicts = []string{"家具分区"}
				r.Box = &analyzePlanBox{X: 5, Y: 5, Width: 12, Height: 20}
				r.Visual.Grade = "B"
			}
			g.collectRoomChecks()
			s := g.Spatial
			if s == nil || s.pendingRepairs() != len(items) {
				t.Fatalf("unexpected initial status %+v", s)
			}
			issues := slices.Clone(s.Issues)
			for i, n := range tc.order {
				s.Issues[i] = issues[n]
			}
			s.Limit = len(items)
			s.advance()
			before := mustJSON(t, g.Items)
			for _, n := range tc.order {
				id := "art_" + repeatHex(byte('a'+n))
				execID := "fix_" + items[n].ID
				if tc.name == "malformed group receipt" {
					execID = "reused"
				}
				if err := g.acceptSpatialImage(id, execID); err != nil {
					t.Fatal(err)
				}
				target, _ := g.spatialTarget()
				g.advanceCandidateVersion(&target)
				v := candidates[n]
				v.ArtifactID = id
				if n == tc.missing {
					v.Visual.Covered = 0
					v.Visual.Walls = strings.Repeat("-", len(v.Visual.Walls))
				}
				v.bindRoomImage(target, bookHash([]byte("candidate_"+id)))
				if err := g.acceptSpatialReview(*v); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(before, mustJSON(t, g.Items)) || s.Attempts != len(items) || s.pendingRepairs() != 0 {
				t.Fatal("mutated original receipt or authorized further spending")
			}
			repaired := 0
			for i, n := range tc.order {
				issue := s.Issues[i]
				if issue.TargetID != items[n].ID || issue.Status != tc.want[n] || (issue.Inspection != nil) != (issue.Status == "repaired") {
					t.Fatalf("wrong attribution for %s, expected %s: %+v", items[n].ID, tc.want[n], s)
				}
				if issue.Status == "repaired" {
					repaired++
				} else if tc.missing < 0 && !strings.Contains(issue.Reason, "整组") {
					t.Errorf("ambiguous failure blamed one shot: %s", issue.Reason)
				}
			}
			if s.Repaired != repaired {
				t.Fatalf("wrong repair count %+v", s)
			}
			if repaired == len(items) {
				if s.Status != "publishing" || g.applySpatialCandidates() != nil || g.pendingSpatialReview() {
					t.Fatal("valid room not publishable", s)
				}
			} else if s.Status != "needs_review" || g.applySpatialCandidates() == nil || !slices.Equal(before, mustJSON(t, g.Items)) {
				t.Fatal("invalid room accepted", s)
			}
		})
	}
}
