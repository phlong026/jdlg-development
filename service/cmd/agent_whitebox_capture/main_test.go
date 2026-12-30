package main

import (
	"math"
	"slices"
	"testing"

	"service/agent/whitebox"
)

func TestSceneForViewingRoomAllowsExternalObservationWithoutMutation(t *testing.T) {
	scene := &whitebox.Scene{
		Rooms: []string{"A", "B"},
		Components: []whitebox.Component{{
			Part: whitebox.Part{Kind: "cabinet"}, ID: "F-1", Rooms: []string{"B"}, Index: 7,
		}},
	}
	got, err := sceneForViewingRoom(scene, "A", []int{7})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(scene.Components[0].Rooms, "A") {
		t.Fatal("original scene membership was mutated")
	}
	if !slices.Contains(got.Components[0].Rooms, "A") || !slices.Contains(got.Components[0].Rooms, "B") {
		t.Fatalf("external subject was not made observable from the standing room: %#v", got.Components[0].Rooms)
	}
}

func TestMeasureIDReportsExactPixelsBoxAndTouchedEdges(t *testing.T) {
	width, height := 10, 10
	frame := whitebox.Frame{IDs: make([]int, width*height)}
	for _, p := range [][2]int{{0, 0}, {1, 0}, {2, 0}} {
		frame.IDs[p[1]*width+p[0]] = 7
	}
	got := measureID(frame, width, height, "F-1", 7, 12)
	if got.Pixels != 3 || got.Fraction != .03 || got.Unoccluded != .25 {
		t.Fatalf("bad exact visibility: %#v", got)
	}
	if got.Box != [4]float64{0, 0, 30, 10} {
		t.Fatalf("bad exact box: %#v", got.Box)
	}
	if !slices.Equal(got.TouchesFrame, []string{"left", "top"}) {
		t.Fatalf("bad frame edges: %#v", got.TouchesFrame)
	}
}

func TestAssessCandidateAcceptsTallDoorWhenOriginalBadEdgeIsResolved(t *testing.T) {
	c := candidate{
		Camera:             whitebox.Camera{Eye: whitebox.Vec{9, 5, 1.4}, Look: whitebox.Vec{10, 5, 1.4}, FOV: 90},
		Standing:           true,
		WithinLensAndAngle: true,
		Target:             exactMetric{ID: "D-1", Fraction: .09, Unoccluded: 1, TouchesFrame: []string{"top", "bottom"}},
		Discriminators:     []exactMetric{{ID: "P-1", Fraction: .04, Unoccluded: .7}},
	}
	req := request{
		Original: c.Camera, TargetFractionCurrent: .0057, TargetFractionGoal: .02,
		ProblemEdges: []string{"left", "bottom"},
	}
	req.Original.Look[0] = 9.5
	assessCandidate(&c, req)
	if !c.Accepted || !slices.Equal(c.ResolvedProblemEdges, []string{"left"}) {
		t.Fatalf("tall door evidence rejected: %#v", c)
	}
}

func TestAssessCandidateRejectsMissingDiscriminatorAndOriginalCamera(t *testing.T) {
	c := candidate{
		Camera:             whitebox.Camera{Eye: whitebox.Vec{9, 5, 1.4}, Look: whitebox.Vec{10, 5, 1.4}, FOV: 90},
		Standing:           true,
		WithinLensAndAngle: true,
		Target:             exactMetric{ID: "F-1", Fraction: .04, Unoccluded: 1},
		Discriminators:     []exactMetric{{ID: "B-1", Fraction: .001, Unoccluded: 1}},
	}
	req := request{
		Original: c.Camera, TargetFractionCurrent: .0013, TargetFractionGoal: .02,
		ProblemEdges: []string{"right"},
	}
	assessCandidate(&c, req)
	if c.Accepted {
		t.Fatalf("accepted original camera or invisible discriminator: %#v", c)
	}
}

func TestAimCameraRespectsHeadingAndPitchLimits(t *testing.T) {
	eye := whitebox.Vec{9, 5, 1.4}
	center := whitebox.Vec{8, 6, 5}
	camera := aimCamera(eye, center, 0, 96)
	yaw, pitch := cameraAngles(camera)
	if math.Abs(yaw*180/math.Pi-60) > 1e-9 {
		t.Fatalf("heading escaped yaw envelope: %.6f", yaw*180/math.Pi)
	}
	if math.Abs(pitch*180/math.Pi+20) > 1e-9 {
		t.Fatalf("pitch escaped vertical envelope: %.6f", pitch*180/math.Pi)
	}
}

func TestCandidateRankingPrefersSafeCompleteFraming(t *testing.T) {
	unsafe := candidate{
		Accepted: true, Standing: true,
		Target: exactMetric{Fraction: .09, Unoccluded: 1, Box: [4]float64{5, 5, 25, 95}},
	}
	safe := candidate{
		Accepted: true, Standing: true,
		Target: exactMetric{Fraction: .025, Unoccluded: 1, Box: [4]float64{40, 35, 60, 65}},
	}
	if !betterCandidate(safe, unsafe) {
		t.Fatalf("safe framing did not outrank larger cropped framing: %.2f <= %.2f",
			candidateScore(safe), candidateScore(unsafe))
	}
}

func TestAssessCandidateHonorsPlanMinimumScaleWithoutBadEdges(t *testing.T) {
	c := candidate{
		Camera:             whitebox.Camera{Eye: whitebox.Vec{9, 5, 1.4}, Look: whitebox.Vec{10, 5, 1.4}, FOV: 90},
		Standing:           true,
		WithinLensAndAngle: true,
		Target:             exactMetric{ID: "F-1", Fraction: .08, Unoccluded: 1},
	}
	req := request{
		Original: c.Camera, TargetFractionCurrent: .08, TargetFractionGoal: .08,
		MinimumFrameScale: 1.5,
	}
	req.Original.Look[0] = 9.5
	assessCandidate(&c, req)
	if c.Accepted || !slices.Contains(c.Reasons, "insufficient_improvement") {
		t.Fatalf("ignored requested linear enlargement: %#v", c)
	}
	req.MinimumFrameScale = 1
	assessCandidate(&c, req)
	if !c.Accepted {
		t.Fatalf("rejected already-large target at planned scale: %#v", c)
	}
}
