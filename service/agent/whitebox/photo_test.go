package whitebox

import (
	"context"
	"math"
	"reflect"
	"testing"
)

func studioScene(t *testing.T, fixtures ...Part) (*Scene, []int) {
	t.Helper()
	room := Plan{Outline: []Point{{20, 20}, {320, 20}, {320, 410}, {20, 410}}, Scale: .01, Height: 2.85, Furniture: fixtures}
	scene, err := Assemble("demo", []Space{{ID: "unit", Plan: room}})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int
	for _, c := range scene.Components {
		if c.Back != "" && c.Kind != "partition" {
			ids = append(ids, c.Index)
		}
	}
	return scene, ids
}

func TestPhotoRecoverLowHiddenSubject(t *testing.T) {
	scene, ids := studioScene(t, Part{"washer", Point{130, 20}, Point{210, 87}, "a"})
	start := Camera{Eye: Vec{1.7, 1.12, 1.55}, Look: Vec{1.7, .12, 1.55}, FOV: 80}
	got, err := PlanPhoto(t.Context(), scene, "unit", .01, start, ids)
	if err != nil {
		t.Fatal(err)
	}
	if got.Original.Pass || got.Original.Visible != 0 || !got.Selected.Pass || !got.Selected.Standing || got.Tried < 2 || got.Camera == start {
		t.Fatal(got)
	}
	q := got.Selected
	if q.Visible != 1 || math.Abs(q.PitchDeg) > 20.0001 || math.Abs(q.YawDeltaDeg) > 60.0001 || q.Blank > .30 || q.Targets[0].InFrame < .88 || q.Targets[0].Fraction < .02 {
		t.Fatal(q)
	}
	frame, e := Render(t.Context(), scene.Mesh.Faces, got.Camera, 960, 720)
	if e != nil {
		t.Fatal(e)
	}
	n := 0
	for _, id := range frame.IDs {
		if id == ids[0] {
			n++
		}
	}
	if n != q.Targets[0].Pixels {
		t.Fatalf("planned %d actual %d", q.Targets[0].Pixels, n)
	}
}

func TestPhotoStanceAndSubjectOcclusion(t *testing.T) {
	scene, ids := studioScene(t, Part{"bed", Point{85, 20}, Point{255, 210}, "a"}, Part{"partition", Point{20, 225}, Point{320, 240}, "m"})
	start := Camera{Eye: Vec{1.7, 3.7, 1.5}, Look: Vec{1.7, 2.7, 1.42}, FOV: 88}
	plan, err := PlanPhoto(t.Context(), scene, "unit", .01, start, ids)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Original.Visible != 0 || plan.Original.Targets[0].Unoccluded != 0 || plan.Original.Pass || plan.Selected.Pass {
		t.Fatal("barrier did not obstruct", plan)
	}
	if photoStanding(scene, 0, .01, Vec{1.7, 1.0, 1.5}) || photoStanding(scene, 0, .01, Vec{.22, 3, 1.5}) || photoStanding(scene, 0, .01, Vec{1.65, 2.30, 1.5}) || photoStanding(scene, 0, .01, Vec{1.65, 4.9, 1.5}) || !photoStanding(scene, 0, .01, start.Eye) {
		t.Fatal("standing check")
	}
}

func TestPhotoNeverTradesAwayVisibleSubjects(t *testing.T) {
	scene, ids := studioScene(t, Part{"basin", Point{55, 20}, Point{112, 85}, "a"}, Part{"toilet", Point{230, 20}, Point{280, 100}, "a"})
	start := Camera{Eye: Vec{1.7, 2.6, 1.5}, Look: Vec{1.7, 1.6, 1.5}, FOV: 90}
	a, err := PlanPhoto(t.Context(), scene, "unit", .01, start, ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Selected.Targets) != 2 || a.Original.Visible != 2 || a.Selected.Visible != 2 || !a.Selected.Pass {
		t.Fatal(a)
	}
	b, err := PlanPhoto(t.Context(), scene, "unit", .01, start, ids)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("nondeterministic", a, b, err)
	}
	if photoPreserves(PhotoQuality{Targets: []PhotoTarget{{Index: 4, Visible: true}, {Index: 7}}}, PhotoQuality{Targets: []PhotoTarget{{Index: 4}, {Index: 7, Visible: true}}}) {
		t.Fatal("traded instance")
	}
}

func TestPhotoInvalidBindingsAndCancellation(t *testing.T) {
	scene, ids := studioScene(t, Part{"toilet", Point{180, 20}, Point{240, 100}, "a"})
	start := Camera{Eye: Vec{1.7, 2.6, 1.5}, Look: Vec{1.7, 1.6, 1.5}, FOV: 90}
	for _, bad := range [][]int{{}, {0}, {1}, {10000}, {ids[0], ids[0]}} {
		if _, e := PlanPhoto(t.Context(), scene, "unit", .01, start, bad); e == nil {
			t.Fatal(bad)
		}
	}
	if _, e := PlanPhoto(t.Context(), scene, "other", .01, start, ids); e == nil {
		t.Fatal("room")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := PlanPhoto(ctx, scene, "unit", .01, start, ids); e != context.Canceled {
		t.Fatal(e)
	}
}

func TestPhotoVisibleFragmentDoesNotPass(t *testing.T) {
	scene, ids := studioScene(t, Part{"bed", Point{80, 20}, Point{260, 210}, "a"})
	start := Camera{Eye: Vec{1.7, 2.8, 1.45}, Look: Vec{2.55, 1.8, 1.45}, FOV: 75}
	plan, err := PlanPhoto(t.Context(), scene, "unit", .01, start, ids)
	if err != nil {
		t.Fatal(err)
	}
	subject := plan.Original.Targets[0]
	if !subject.Visible || subject.InFrame >= .88 || subject.Pass || plan.Original.Pass {
		t.Fatalf("visible crop passed: %+v", plan)
	}
}

func TestPhotoConservesFailedControlAndRoomScope(t *testing.T) {
	scene, ids := studioScene(t, Part{"wardrobe", Point{20, 20}, Point{320, 410}, "m"})
	start := Camera{Eye: Vec{1.7, 2.1, 1.35}, Look: Vec{1.7, 1.1, 1.35}, FOV: 74}
	plan, err := PlanPhoto(t.Context(), scene, "unit", .01, start, ids)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Tried != 1 || plan.Camera != start || plan.Selected.Pass || plan.Selected.Standing || !reflect.DeepEqual(plan.Original, plan.Selected) {
		t.Fatal("invented space", plan)
	}
	scene.Rooms = append(scene.Rooms, "other")
	if _, err := PlanPhoto(t.Context(), scene, "other", .01, start, ids); err == nil {
		t.Fatal("borrowed target from neighbour")
	}
	bad := start
	bad.FOV = math.NaN()
	if _, err := PlanPhoto(t.Context(), scene, "unit", .01, bad, ids); err == nil {
		t.Fatal("invalid lens")
	}
}

func TestPhotoRevisitFlatSubjectFromHigherStand(t *testing.T) {
	scene, ids := studioScene(t, Part{"cooktop", Point{151, 35}, Point{189, 69}, "a"}, Part{"counter", Point{20, 20}, Point{320, 156}, "a"})
	start := Camera{Eye: Vec{1.7, 3.8, 1.5}, Look: Vec{1.7, 2.8, 1.5}, FOV: 90}
	a, err := PlanPhoto(t.Context(), scene, "unit", .01, start, ids[:1])
	if err != nil || !a.Selected.Pass || a.Tried <= 21 || a.Tried > 41 {
		t.Fatalf("thin counter subject: %+v %v", a, err)
	}
}

func TestPhotoFailedStanceCannotSwapForPartialCoverage(t *testing.T) {
	scene, ids := studioScene(t, Part{"washer", Point{35, 20}, Point{90, 90}, "a"}, Part{"wardrobe", Point{40, 360}, Point{280, 410}, "c"}, Part{"partition", Point{20, 200}, Point{320, 215}, "a"})
	start := Camera{Eye: Vec{1.6, .21, 1.5}, Look: Vec{1.6, -.79, 1.5}, FOV: 80}
	a, err := PlanPhoto(t.Context(), scene, "unit", .01, start, ids)
	if err != nil || a.Selected.Pass || a.Camera != start || a.Original.Standing || !reflect.DeepEqual(a.Original, a.Selected) {
		t.Fatalf("invented fallback: %+v %v", a, err)
	}
}

func TestPhotoMustNotWorsenTheWeakestSubjectForAHigherAverage(t *testing.T) {
	before := PhotoQuality{Standing: true, Visible: 2, Score: 82, Targets: []PhotoTarget{
		{Index: 1, Fraction: .07, InFrame: 1, Unoccluded: .82, Pass: true}, {Index: 2, Fraction: .04, InFrame: 1, Unoccluded: .56}}}
	after := PhotoQuality{Standing: true, Visible: 2, Score: 85, Targets: []PhotoTarget{
		{Index: 1, Fraction: .09, InFrame: 1, Unoccluded: 1, Pass: true}, {Index: 2, Fraction: .04, InFrame: 1, Unoccluded: .3}}}
	if betterPhoto(after, before) || !betterPhoto(before, after) {
		t.Fatal("traded the obscured subject for the average")
	}
}

func TestPhotoLocalAdjustmentRetainsLensAndWalkablePosition(t *testing.T) {
	scene, _ := studioScene(t, Part{"desk", Point{20, 20}, Point{150, 100}, "a"})
	cam := Camera{Eye: Vec{.38, 1.16, 1.45}, Look: Vec{.38, .16, 1.2}, FOV: 84}
	search := photoSearch{scene: scene, room: 0, scale: .01, original: cam}
	neighbors := search.nearby(cam)
	seen := map[Camera]bool{cam: true}
	side, higher := false, false
	for _, cand := range neighbors {
		c := cand.camera
		if seen[c] || c.FOV != cam.FOV || !photoStanding(scene, 0, .01, c.Eye) || math.Abs(turnAngle(heading(c)-heading(cam))) > 1e-7 {
			t.Fatal(c)
		}
		seen[c] = true
		side = side || c.Eye[0] != cam.Eye[0]
		higher = higher || c.Eye[2] > cam.Eye[2]
	}
	if !side || !higher || len(neighbors) > 24 {
		t.Fatal(neighbors)
	}
}

func TestPhotoMeasuresNearClippedSubjectWithoutCallingItWhole(t *testing.T) {
	scene, ids := studioScene(t, Part{"bed", Point{80, 20}, Point{260, 210}, "a"})
	cam := Camera{Eye: Vec{1.7, 2, 1.4}, Look: Vec{1.7, 1, 1.4}, FOV: 90}
	subjects, err := photoSubjects(scene, "unit", ids)
	if err != nil {
		t.Fatal(err)
	}
	search := photoSearch{scene: scene, room: 0, scale: .01, original: cam, subjects: subjects}
	q, err := search.measure(t.Context(), cam, 160)
	if err != nil {
		t.Fatal(err)
	}
	target := q.Targets[0]
	if target.Pixels == 0 || !target.NearClipped || target.InFrame <= 0 || target.InFrame >= .88 || target.Pass {
		t.Fatalf("expected visible but cropped fragment, got %+v", target)
	}
}

func TestNearClippedSubjectCannotImproveFramingRank(t *testing.T) {
	// A disconnected piece behind the camera can leave the remaining
	// projection entirely within the image. That is not a complete subject.
	cam := Camera{Look: Vec{0, -1, 0}, FOV: 90}
	faces := append(renderPanel(-2, 2), renderPanel(1, 2)...)
	fraction, clipped := ProjectedFraming(cam, 160, 120, faces)
	if fraction != 1 || !clipped {
		t.Fatal("crop evidence lost", fraction, clipped)
	}
	a := PhotoQuality{Standing: true, Visible: 1, Score: 99, Targets: []PhotoTarget{{NearClipped: clipped, InFrame: fraction, Visible: true, Unoccluded: 1, Fraction: .15}}}
	b := PhotoQuality{Standing: true, Visible: 1, Score: 80, Targets: []PhotoTarget{{InFrame: .8, Visible: true, Unoccluded: 1, Fraction: .15}}}
	if betterPhoto(a, b) {
		t.Fatal("near clipping counted as full coverage")
	}
}
