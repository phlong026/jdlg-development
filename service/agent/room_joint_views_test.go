package agent

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
)

func jointViewFixture(t *testing.T, targets ...roomCameraTarget) preflightRoom {
	t.Helper()
	r := reframeFixture(t)
	r.Camera.Origins = []cameraPoint{{60, 50}}
	r.Camera.FOV = 60
	r.Camera.Targets = targets
	r.MustShow = nil
	r.Plan.Anchors, r.Shot.Anchors = nil, nil
	for _, target := range targets {
		if i := findAnchor(r.Plan.Anchors, target.Kind, target.Wall); i >= 0 {
			r.Plan.Anchors[i].Count++
			r.Shot.Anchors[i].Count++
			continue
		}
		a := roomAnchor{Kind: target.Kind, Wall: target.Wall, Count: 1}
		r.Plan.Anchors = append(r.Plan.Anchors, a)
		a.Wall = shotSide(a.Wall, slices.Index(paperSides, r.Facing))
		r.Shot.Anchors = append(r.Shot.Anchors, a)
	}
	if !r.valid() {
		t.Fatal("invalid joint view fixture")
	}
	return r
}

func TestJointViewsCoverRequiredInstancesAndMustShowKinds(t *testing.T) {
	r := jointViewFixture(t,
		roomCameraTarget{"chair", "center", cameraPoint{60, 10}, true},
		roomCameraTarget{"chair", "center", cameraPoint{60, 90}, true},
		roomCameraTarget{"desk", "center", cameraPoint{100, 50}, false},
		roomCameraTarget{"desk", "center", cameraPoint{20, 50}, false},
	)
	r.MustShow = []string{"desk"}
	frozen := string(mustJSON(t, r))
	views, err := planJointViews(context.Background(), r, nil)
	if err != nil || len(views) != 3 {
		t.Fatalf("want three views, got %+v, %v", views, err)
	}
	for i, v := range views {
		if v.Facing != paperSides[i] || v.Origin != r.Camera.Origins[0] || v.FOV != r.Camera.FOV || len(v.Targets) != len(r.Camera.Targets) {
			t.Fatalf("unexpected view %d: %+v", i, v)
		}
		for j, target := range r.Camera.Targets {
			if v.Targets[j] != r.Camera.observe(v.Origin, i, target) {
				t.Fatalf("changed target or projection %d in view %d: %+v", j, i, v.Targets[j])
			}
		}
	}
	again, err := planJointViews(context.Background(), r, nil)
	if err != nil || !reflect.DeepEqual(views, again) || string(mustJSON(t, r)) != frozen {
		t.Fatal("joint planning changed the input or the tie break")
	}
	r.Camera.Targets[2].Required, r.Camera.Targets[3].Required = true, true
	if views, err := planJointViews(context.Background(), r, nil); err != nil || views != nil {
		t.Fatalf("four directions cannot fit the three-view limit: %+v, %v", views, err)
	}
}

func TestJointViewsMinimizeShotsBeforeMaximizingCoverage(t *testing.T) {
	r := jointViewFixture(t,
		roomCameraTarget{"chair", "center", cameraPoint{60, 10}, true},
		roomCameraTarget{"desk", "center", cameraPoint{90, 10}, false},
		roomCameraTarget{"bed", "center", cameraPoint{60, 90}, false},
		roomCameraTarget{"table", "center", cameraPoint{90, 90}, false},
	)
	r.Camera.Origins = []cameraPoint{{60, 50}, {75, 50}, {74, 50}}
	for _, count := range []int{1, 2} {
		r.Camera.Targets[2].Required = count == 2
		views, err := planJointViews(context.Background(), r, nil)
		if err != nil || len(views) != count {
			t.Fatalf("want %d views, got %+v, %v", count, views, err)
		}
		for i, v := range views {
			if v.Origin != r.Camera.Origins[1] || v.Facing != paperSides[2*i] || !v.visible([]string{"desk", "table"}[i]) {
				t.Fatalf("expected first maximum-coverage view: %+v", v)
			}
		}
	}
}

func TestJointViewsRejectFalseCoverage(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*preflightRoom)
	}{
		{"outside-fov", func(r *preflightRoom) { r.Camera.Targets[0].Point = cameraPoint{80, 30} }},
		{"blocked", func(r *preflightRoom) { r.Camera.Blockers = &[][2]cameraPoint{{{40, 30}, {80, 30}}} }},
		{"wrong-wall", func(r *preflightRoom) {
			r.Camera.Targets[0].Wall = "c"
			r.Plan.Anchors[0].Wall, r.Shot.Anchors[0].Wall = "c", "left"
		}},
		{"window-only-view", func(r *preflightRoom) { r.MustShow = []string{"window"} }},
		{"unobserved-kind", func(r *preflightRoom) { r.MustShow = []string{"sofa"} }},
		{"partial-count", func(r *preflightRoom) { r.Plan.Anchors[0].Count, r.Shot.Anchors[0].Count = 2, 2 }},
		{"unknown-blockers", func(r *preflightRoom) { r.Camera.Blockers = nil }},
		{"unknown-facing", func(r *preflightRoom) { r.Facing = "unknown" }},
		{"no-origins", func(r *preflightRoom) { r.Camera.Origins = []cameraPoint{} }},
		{"no-targets", func(r *preflightRoom) { r.Camera.Targets = nil }},
		{"no-camera", func(r *preflightRoom) { r.Camera = nil }},
		{"bad-fov", func(r *preflightRoom) { r.Camera.FOV = 180 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := jointViewFixture(t,
				roomCameraTarget{"chair", "center", cameraPoint{60, 10}, true},
				roomCameraTarget{"window", "b", cameraPoint{120, 50}, false},
			)
			tc.edit(&r)
			if views, err := planJointViews(context.Background(), r, nil); err != nil || views != nil {
				t.Fatalf("unsafe plan: %+v, %v", views, err)
			}
		})
	}
}

func TestJointViewsAddConfirmedOriginsWithoutMutatingOriginal(t *testing.T) {
	r := jointViewFixture(t, roomCameraTarget{"chair", "center", cameraPoint{80, 30}, true})
	r.Camera.Blockers = &[][2]cameraPoint{{{50, 0}, {50, 100}}}
	origins := make([]cameraPoint, 22)
	for i := range origins[:16] {
		origins[i] = cameraPoint{i + 1, 50}
	}
	r.Camera.Origins = origins[:16]
	extra := []cameraPoint{{80, 50}, {81, 50}, {82, 50}, {83, 50}, {84, 50}, {85, 50}}
	before := string(mustJSON(t, r))
	views, err := planJointViews(context.Background(), r, extra)
	if err != nil || len(views) != 1 || views[0].Origin != extra[0] || views[0].Facing != "a" ||
		string(mustJSON(t, r)) != before || origins[16] != (cameraPoint{}) {
		t.Fatalf("expected a separate valid extra origin: %+v, %v", views, err)
	}
	for _, invalid := range [][]cameraPoint{
		nil, {{80, 50}, {80, 50}}, {{80, 50}, {50, 50}}, {{80, 50}, {80, 30}}, {{80, 50}, {0, 50}},
		append(slices.Clone(extra), cameraPoint{86, 50}),
	} {
		if views, err := planJointViews(context.Background(), r, invalid); err != nil || views != nil {
			t.Fatalf("unverified origins %v: %+v, %v", invalid, views, err)
		}
	}
}

func TestJointViewsRespectCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if views, err := planJointViews(ctx, reframeFixture(t), nil); views != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %+v, %v", views, err)
	}
}

func TestJointViewsScoreDistinctTargetsAcrossFrames(t *testing.T) {
	// A+B repeats the two northeast targets. A+C covers the same required
	// targets and additionally sees the south target, despite fewer sightings.
	r := jointViewFixture(t,
		roomCameraTarget{"chair", "center", cameraPoint{60, 10}, true},
		roomCameraTarget{"chair", "center", cameraPoint{80, 70}, true},
		roomCameraTarget{"chair", "center", cameraPoint{80, 30}, false},
		roomCameraTarget{"chair", "center", cameraPoint{90, 20}, false},
		roomCameraTarget{"chair", "center", cameraPoint{60, 90}, false},
	)
	r.Camera.FOV = 120
	views, err := planJointViews(context.Background(), r, nil)
	if err != nil || len(views) != 2 || views[0].Facing != "a" || views[1].Facing != "c" {
		t.Fatalf("want full union A+C: %+v, %v", views, err)
	}
}

func TestJointViewsKeepAllTargetAndKindBits(t *testing.T) {
	kinds := []string{"bed", "chair", "table", "desk", "bench", "sofa", "basin", "cabinet"}
	targets := make([]roomCameraTarget, 32)
	for i := range targets {
		targets[i] = roomCameraTarget{kinds[i%len(kinds)], "center", cameraPoint{44 + i, 10}, false}
	}
	targets[31].Point, targets[31].Required = cameraPoint{60, 90}, true
	r := jointViewFixture(t, targets...)
	r.MustShow = kinds
	views, err := planJointViews(context.Background(), r, nil)
	if err != nil || len(views) != 2 || views[1].Targets[31].Visibility != "visible" {
		t.Fatalf("lost required instance 32: %+v, %v", views, err)
	}
	r.MustShow[7] = "toilet"
	if views, err := planJointViews(context.Background(), r, nil); err != nil || views != nil {
		t.Fatalf("lost unsatisfied MustShow kind 8: %+v, %v", views, err)
	}
}
