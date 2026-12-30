package agent

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"service/model"
)

// Two different wall fixtures of the same type. Each view sees just one.
func jointReviewFrames() []DesignTarget {
	var views []DesignTarget
	for i := range 2 {
		id := fmt.Sprintf("D2P9R7V%d", i+1)
		image := fmt.Sprintf("art_%032x", i+1)
		view := &structureView{
			Reference: model.AgentPlanControl{Width: 300, Height: 200},
			Camera: roomCameraResult{Facing: []string{"a", "c"}[i], Origin: cameraPoint{100, 100}, FOV: 90, Targets: []cameraObservation{
				{roomCameraTarget{"window", "a", cameraPoint{90, 10}, true}, "left", "visible"},
				{roomCameraTarget{"window", "c", cameraPoint{90, 190}, true}, "right", "behind"},
			}},
			MustShow: []string{"window"},
		}
		if i == 1 {
			view.Camera.Targets[0].Visibility, view.Camera.Targets[1].Visibility = "behind", "visible"
		}
		visual := &RoomVisualAssessment{Grade: "A", Facing: view.Camera.Facing, Walls: []string{"a-", "-c"}[i], Covered: 1 << i}
		views = append(views, DesignTarget{
			Source: "att_" + strings.Repeat("8", 32), ID: id, Room: 7, Page: 9,
			RoomBox: &analyzePlanBox{X: 10, Y: 5, Width: 45, Height: 60}, ViewIndex: i + 1, ViewCount: 2, ViewKey: "frozen",
			Kind: "room_render", Label: fmt.Sprintf("房间（镜头 %d/2）", i+1), Structure: view, ArtifactID: image,
			Inspection: &SpatialReview{TargetID: id, ArtifactID: image, Confidence: .95, Visual: visual},
		})
	}
	return views
}

func TestRoomJointReviewCombinesInstancesWithoutChangingInput(t *testing.T) {
	items := jointReviewFrames()
	before := string(mustJSON(t, items))
	if got := jointRoomReviews(items); len(got) != 1 || got["D2P9R7"].Status != "pass" || before != string(mustJSON(t, items)) {
		t.Fatal(got)
	}
	v := items[1].Inspection.Visual
	// Seeing the first window a second time does not prove the opposite one.
	v.Walls, v.Covered = "a-", 1
	if r := jointRoomReviews(items)["D2P9R7"]; r.Status != "review" || len(r.Notes) == 0 {
		t.Fatal(r)
	}
	// The same physical target changed wall between the two views.
	v.Walls, v.Covered = "bc", 2
	if r := jointRoomReviews(items)["D2P9R7"]; r.Status != "conflict" || len(r.Notes) == 0 {
		t.Fatal(r)
	}
}

func TestRoomJointReviewRequiresCurrentDistinctReceipts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func([]DesignTarget)
	}{
		{"reused image", func(x []DesignTarget) {
			x[1].ArtifactID = x[0].ArtifactID
			x[1].Inspection.ArtifactID = x[0].ArtifactID
		}},
		{"prior version", func(x []DesignTarget) { x[1].Inspection.ArtifactID = x[0].ArtifactID }},
		{"missing receipt", func(x []DesignTarget) { x[0].Inspection = nil }},
		{"no observation", func(x []DesignTarget) { x[0].Inspection.Visual = nil }},
		{"missing projection", func(x []DesignTarget) { x[1].Structure = nil }},
		{"repeated planned camera", func(x []DesignTarget) { x[1].Structure = x[0].Structure.snapshot() }},
		{"wrong plan", func(x []DesignTarget) { x[1].ViewKey = "another" }},
		{"wrong sequence", func(x []DesignTarget) { slices.Reverse(x[1].Structure.Camera.Targets) }},
		{"misplaced point", func(x []DesignTarget) { x[1].Structure.Camera.Targets[0].Point[0]++ }},
		{"missing point", func(x []DesignTarget) { x[1].Structure.Camera.Targets = x[1].Structure.Camera.Targets[:1] }},
		{"missing obligation", func(x []DesignTarget) {
			for _, v := range x {
				v.Structure.MustShow = []string{"chair"}
			}
		}},
		{"unknown direction claims coverage", func(x []DesignTarget) { x[1].Inspection.Visual.Facing = "unknown" }},
		{"wrong wall claims coverage", func(x []DesignTarget) { x[1].Inspection.Visual.Walls = "-b" }},
		{"changed dimension binding", func(x []DesignTarget) { x[1].Structure.DimensionStatus = "other" }},
		{"changed floor binding", func(x []DesignTarget) { x[1].Structure.FloorAtRailing = true }},
		{"unknown wall covered", func(x []DesignTarget) { x[1].Inspection.Visual.Walls = "-?" }},
		{"short vector", func(x []DesignTarget) { x[1].Inspection.Visual.Walls = "c" }},
		{"extra bit", func(x []DesignTarget) { x[1].Inspection.Visual.Covered |= 4 }},
		{"misordered", func(x []DesignTarget) { slices.Reverse(x) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := jointReviewFrames()
			tc.change(x)
			if r := jointRoomReviews(x)["D2P9R7"]; r.Status != "review" || len(r.Notes) == 0 {
				t.Fatal(r)
			}
		})
	}
	if got := jointRoomReviews(jointReviewFrames()[:1]); got["D2P9R7"].Status != "review" {
		t.Fatal(got)
	}
}

func jointReviewNeighbors() []DesignTarget {
	items := jointReviewFrames()
	link := sharedRun{ID: "run12", Kind: "cabinet", Wall: "a", FromRoom: "D2P9R7", ToRoom: "D2P9R8",
		FromKind: "window", ToKind: "desk", Width: 300, Height: 200, Start: [2]int{90, 10}, End: [2]int{220, 10}}
	for i, v := range items {
		v.Structure.Shared = []sharedRun{link}
		v.Inspection.Visual.Shared = []string{"y", "-"}[i]
	}
	peer := DesignTarget{ID: link.ToRoom, Room: 8, Page: 9, Source: items[0].Source, Kind: "room_render", ArtifactID: "art_" + strings.Repeat("f", 32),
		Structure: &structureView{Shared: []sharedRun{link}, Reference: items[0].Structure.Reference, Camera: roomCameraResult{
			Facing: "a", Targets: []cameraObservation{{roomCameraTarget{"desk", "center", cameraPoint{220, 30}, true}, "center", "visible"}},
		}}}
	peer.Inspection = &SpatialReview{TargetID: peer.ID, ArtifactID: peer.ArtifactID, Confidence: .96, Visual: &RoomVisualAssessment{Grade: "A", Facing: "a", Covered: 1, Walls: "m", Shared: "y"}}
	return append(items, peer)
}

func TestRoomJointReviewSharedEndpoints(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		change     func([]DesignTarget)
	}{
		{"both visible", "pass", func([]DesignTarget) {}},
		{"abrupt stop", "conflict", func(x []DesignTarget) { x[2].Inspection.Visual.Shared = "n" }},
		{"conflicting alternate view", "conflict", func(x []DesignTarget) { x[1].Inspection.Visual.Shared = "n" }},
		{"endpoint not visible", "review", func(x []DesignTarget) { x[2].Inspection.Visual.Shared = "-" }},
		{"endpoint unknown", "review", func(x []DesignTarget) { x[2].Inspection.Visual.Shared = "?" }},
		{"different segment", "review", func(x []DesignTarget) { x[2].Structure.Shared[0].End[0]++ }},
		{"unbound source size", "review", func(x []DesignTarget) { x[2].Structure.Reference.Width++; x[2].Inspection.Visual.Shared = "n" }},
		{"other source", "review", func(x []DesignTarget) {
			x[2].Source = "att_" + strings.Repeat("1", 32)
			x[2].Inspection.Visual.Shared = "n"
		}},
		{"other page", "review", func(x []DesignTarget) { x[2].Page++; x[2].Inspection.Visual.Shared = "n" }},
		{"stale endpoint", "review", func(x []DesignTarget) {
			x[2].Inspection.ArtifactID = x[0].ArtifactID
			x[2].Inspection.Visual.Shared = "n"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := jointReviewNeighbors()
			tc.change(x)
			results := jointRoomReviews(x)
			for _, id := range []string{"D2P9R7", "D2P9R8"} {
				if r := results[id]; r.Status != tc.want || tc.want != "pass" && len(r.Notes) == 0 {
					t.Fatal(results)
				}
			}
		})
	}
	x := jointReviewNeighbors()
	x[2].Structure.Shared = nil
	x[2].Inspection.Visual.Shared = ""
	if got := jointRoomReviews(x); got["D2P9R7"].Status != "review" || len(got) != 1 {
		t.Fatal(got)
	}
	x[2].Structure = nil
	x[2].Inspection = nil
	if len(jointRoomReviews(x[2:])) != 0 {
		t.Fatal("unrelated room grouped")
	}
}

func TestRoomJointReviewLastBitAndMixedObligations(t *testing.T) {
	views := jointReviewFrames()
	for _, frame := range views {
		camera := &frame.Structure.Camera
		for j := 2; j < 32; j++ {
			camera.Targets = append(camera.Targets, cameraObservation{roomCameraTarget{"desk", "center", cameraPoint{20 + j, 120}, false}, "left", "behind"})
		}
		frame.Structure.MustShow = []string{"desk"}
		frame.Inspection.Visual.Walls += strings.Repeat("-", 30)
	}
	if got := jointRoomReviews(views)["D2P9R7"]; got.Status != "review" {
		t.Fatal(got)
	}
	v := views[1].Inspection.Visual
	v.Covered |= 1 << 31
	v.Walls = v.Walls[:31] + "m"
	if got := jointRoomReviews(views)["D2P9R7"]; got.Status != "pass" {
		t.Fatal(got)
	}
	for _, frame := range views {
		frame.Structure.Camera.Targets[30].Required = true
	}
	if got := jointRoomReviews(views)["D2P9R7"]; got.Status != "review" {
		t.Fatal(got)
	}
}
