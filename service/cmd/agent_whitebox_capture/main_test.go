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

func TestCaptureRequiresVisibleSurfacesWhenRequested(t *testing.T) {
	for _, tc := range []struct {
		need           string
		parts          map[string]int
		near, accepted bool
	}{
		{"", map[string]int{"jamb_a": 9000}, true, true},
		{"opening", map[string]int{"jamb_a": 9000}, false, false},
		{"opening", map[string]int{"jamb_a": 9000, "jamb_b": 1}, false, false},
		{"opening", map[string]int{"jamb_a": 9000, "jamb_b": 2}, false, true},
		{"opening", map[string]int{"jamb_b": 2, "header": 83}, false, true},
		{"opening", map[string]int{"jamb_a": 2, "bottom": 19}, false, true},
		{"opening", map[string]int{"jamb_a": 12, "header": 83}, true, false},
		{"opening", map[string]int{"other": 921, "header": 21}, false, false},
		{"front", map[string]int{"side": 6000}, false, false},
		{"front", map[string]int{"front": 1}, false, false},
		{"front", map[string]int{"front": 2}, false, true},
		{"front", map[string]int{"front": 9000}, true, false},
	} {
		c := candidate{Camera: whitebox.Camera{Eye: whitebox.Vec{1, 1, 1.4}, Look: whitebox.Vec{2, 1, 1.4}, FOV: 90},
			Standing: true, WithinLensAndAngle: true,
			Target: exactMetric{Fraction: .09, Unoccluded: 1, Surface: &whitebox.SurfaceEvidence{Parts: tc.parts, NearClipped: tc.near, InFrame: .7}}}
		req := request{Target: subject{RequiredSurface: tc.need}, TargetFractionCurrent: .005, TargetFractionGoal: .02, MinimumFrameScale: 1}
		assessCandidate(&c, req)
		if c.Accepted != tc.accepted || slices.Contains(c.Reasons, "required_surface_missing") == tc.accepted {
			t.Fatalf("surface %+v -> %+v", tc, c)
		}
	}
}

func TestCaptureSearchChecksHeaderFromTheSameLegalEye(t *testing.T) {
	scene := &whitebox.Scene{Mesh: &whitebox.Mesh{Faces: []whitebox.Face{
		{ID: 8, A: whitebox.Vec{1, -.5, 0}, B: whitebox.Vec{1, .5, 0}, C: whitebox.Vec{1, .5, 2.2}},
	}}}
	pose := whitebox.Camera{Eye: whitebox.Vec{0, 0, 1.1}, Look: whitebox.Vec{1, 0, 1.1}, FOV: 90}
	plan := whitebox.PhotoPlan{Camera: pose}
	req := request{Original: pose, Target: subject{Index: 8, RequiredSurface: "opening"}}
	seen := false
	for _, cam := range refinementCameras(scene, req, plan) {
		_, pitch := cameraAngles(cam)
		if cam.Eye != pose.Eye || math.Abs(pitch) > 20.0001*math.Pi/180 {
			t.Fatal("invalid pose", cam)
		}
		if pitch < -15*math.Pi/180 {
			seen = true
		}
	}
	if !seen {
		t.Fatal("search never looked up at the lintel")
	}
}

func TestOpeningCandidatePrefersMoreVisibleFrameForEqualEvidence(t *testing.T) {
	req := request{Target: subject{RequiredSurface: "opening"}, TargetFractionCurrent: .005, TargetFractionGoal: .02, MinimumFrameScale: 1}
	c := candidate{Camera: whitebox.Camera{Eye: whitebox.Vec{1, 1, 1.4}, Look: whitebox.Vec{2, 1, 1.4}, FOV: 90},
		Standing: true, WithinLensAndAngle: true,
		Target: exactMetric{Fraction: .09, Unoccluded: 1, TouchesFrame: []string{"bottom"},
			Surface: &whitebox.SurfaceEvidence{Parts: map[string]int{"jamb_a": 40, "jamb_b": 30, "header": 80}, InFrame: .06}}}
	assessCandidate(&c, req)
	wide := c
	wide.Target.Surface = &whitebox.SurfaceEvidence{Parts: c.Target.Surface.Parts, InFrame: .51}
	if !betterCandidate(wide, c) || betterCandidate(c, wide) {
		t.Fatal("narrow crop won against a wider view of all three strips")
	}
}

func TestCandidateSurfaceCountsOnlyNearestVisibleMeshFaces(t *testing.T) {
	// The front and back of a cabinet share an ID. A thin occluder covers
	// the left half of its front, and cannot be counted as panel evidence.
	panel := func(y, x1 float64, id int) []whitebox.Face {
		a, b, c, d := whitebox.Vec{-1, y, 0}, whitebox.Vec{x1, y, 0}, whitebox.Vec{x1, y, 2}, whitebox.Vec{-1, y, 2}
		return []whitebox.Face{{ID: id, A: a, B: b, C: c}, {ID: id, A: a, B: c, C: d}}
	}
	faces := append(panel(2, 1, 3), panel(1, 0, 7)...)
	faces = append(faces, panel(3, 1, 3)...)
	scene := &whitebox.Scene{Mesh: &whitebox.Mesh{Faces: faces}, Components: []whitebox.Component{
		{Part: whitebox.Part{Kind: "cabinet", Back: "c"}, ID: "panel", Index: 3},
	}}
	target := subject{ID: "panel", Index: 3, RequiredSurface: "front"}
	g, err := prepareTarget(scene, .01, target)
	if err != nil {
		t.Fatal(err)
	}
	cam := whitebox.Camera{Eye: whitebox.Vec{0, 0, 1}, Look: whitebox.Vec{0, 1, 1}, OrthoWidth: 4}
	frame, err := whitebox.RenderSurfaces(t.Context(), faces, cam, 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	actual := g.measure(frame, cam, 100, 100)
	if actual.Parts["front"] != 1250 || len(actual.Parts) != 1 || actual.NearClipped || actual.InFrame != 1 {
		t.Fatal("occluded panel contributed false evidence", actual)
	}
	target.ID = "different"
	if _, err := prepareTarget(scene, .01, target); err == nil {
		t.Fatal("target ID mismatch was accepted")
	}
}
