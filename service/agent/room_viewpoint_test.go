package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A synthetic plan. The two wall anchors identify orientation without
// relying on a project, room name, expected image or target order.
func viewpointScene(t *testing.T) (structureView, structureObservation) {
	t.Helper()
	v := structureView{
		Camera: roomCameraResult{Origin: cameraPoint{100, 160}, Facing: "a", FOV: 90, Targets: []cameraObservation{
			{roomCameraTarget{"window", "a", cameraPoint{45, 10}, true}, "left", "visible"},
			{roomCameraTarget{"basin", "b", cameraPoint{190, 50}, true}, "right", "visible"},
		}},
	}
	var o structureObservation
	if err := json.Unmarshal([]byte(`{"facing":"a","observations":[
		{"no":1,"visibility":"visible","wall":"front","side":"left","evidence":"正墙可见窗扇"},
		{"no":2,"visibility":"visible","wall":"right","side":"right","evidence":"台盆贴右侧墙"}
	]}`), &o); err != nil {
		t.Fatal(err)
	}
	return v, o
}

func TestRoomViewpointFacingFromOrthogonalAnchors(t *testing.T) {
	v, o := viewpointScene(t)
	for r, face := range paperSides {
		o.Facing = "unknown"
		for i, p := range v.Camera.Targets {
			o.Observations[i].Wall = shotSide(p.Wall, r)
		}
		got := inferRoomView(v, o)
		if got.Facing != face || got.Seen != 3 || got.Covered != 3 || len(got.Conflicts)+len(got.Pending) != 0 {
			t.Fatalf("wall correspondence at %s: %+v", face, got)
		}
		if r != 0 && (!got.RequiredMiss || !slices.Contains(got.Framing, "镜头朝向")) {
			t.Fatalf("wrong shot must be separate from geometry: %+v", got)
		}
	}
}

func TestRoomViewpointRejectsAmbiguousRotationAndWrongWall(t *testing.T) {
	v, o := viewpointScene(t)
	o.Observations[1].Wall = "left"
	got := inferRoomView(v, o)
	if len(got.Conflicts) != 1 || !strings.Contains(got.Conflicts[0], "墙位") || got.Covered != 1 {
		t.Fatalf("mirror silently fitted: %+v", got)
	}
	o.Facing = "unknown"
	got = inferRoomView(v, o)
	if got.Facing != "unknown" || got.Covered != 0 || len(got.Pending) == 0 {
		t.Fatalf("inconsistent anchors: %+v", got)
	}
	v.Camera.Targets[1].Wall, o.Observations[1].Wall = "a", "front"
	if got = inferRoomView(v, o); got.Facing != "unknown" || len(got.Pending) == 0 {
		t.Fatalf("single-wall evidence cannot select a pose: %+v", got)
	}
}

func TestRoomViewpointScaleIndependentProjectionAndEdge(t *testing.T) {
	for _, k := range []int{1, 20} {
		v, o := viewpointScene(t)
		v.Camera.Origin = cameraPoint{100 * k, 160 * k}
		v.Camera.Targets[0].Point = cameraPoint{99 * k, 10 * k}
		v.Camera.Targets[1].Point = cameraPoint{190 * k, 72 * k}
		v.Camera.Targets[1].Visibility = "outside_fov"
		o.Observations[0].Side = "right"
		got := inferRoomView(v, o)
		if got.RequiredMiss || len(got.Framing)+len(got.Pending)+len(got.Conflicts) > 0 || got.Covered != 3 {
			t.Fatalf("near axis or frustum edge at scale %d: %+v", k, got)
		}
		v.Camera.Targets[0].Point = cameraPoint{10 * k, 10 * k}
		got = inferRoomView(v, o)
		if !got.RequiredMiss || len(got.Framing) != 1 || len(got.Conflicts) != 0 {
			t.Fatalf("gross framing error must not be lost or called a moved wall: %+v", got)
		}
		v.Camera.Targets[1].Visibility = "occluded"
		got = inferRoomView(v, o)
		if len(got.Framing) != 2 || !got.RequiredMiss {
			t.Fatalf("occlusion is not a field of view tolerance: %+v", got)
		}
	}
}

func TestRoomViewpointVisibleCoverageAndMissing(t *testing.T) {
	v, o := viewpointScene(t)
	p := &o.Observations[1]
	p.Visibility, p.Wall, p.Side = "not_visible", "unknown", "unknown"
	got := inferRoomView(v, o)
	if !got.RequiredMiss || got.Covered != 1 || got.Seen != 1 || len(got.Framing) != 1 || len(got.Conflicts) != 0 {
		t.Fatalf("required point missing in frame: %+v", got)
	}
	v.Camera.Targets[1].Required = false
	got = inferRoomView(v, o)
	if got.RequiredMiss || len(got.Framing) != 1 {
		t.Fatalf("optional point: %+v", got)
	}
	v.Camera.Targets[1].Visibility = "occluded"
	got = inferRoomView(v, o)
	if got.Covered != 1 || len(got.Conflicts)+len(got.Pending)+len(got.Framing) != 0 {
		t.Fatalf("outside this shot: %+v", got)
	}
	p.No = 1
	if got = inferRoomView(v, o); len(got.Pending) == 0 {
		t.Fatalf("repeated identity: %+v", got)
	}
	p.No, p.Visibility, p.Evidence = 2, "visible", "?"
	if got = inferRoomView(v, o); len(got.Pending) == 0 || got.Covered != 1 {
		t.Fatalf("unsupported observation: %+v", got)
	}
	o.Observations = o.Observations[:1]
	if got = inferRoomView(v, o); len(got.Pending) == 0 || got.Covered != 0 {
		t.Fatalf("truncated answer: %+v", got)
	}
}

func TestRoomViewpointRejectsReversedOrder(t *testing.T) {
	v, o := viewpointScene(t)
	v.Camera.Targets[1].Wall, v.Camera.Targets[1].Point = "a", cameraPoint{165, 10}
	o.Observations[1].Wall = "front"
	o.Observations[0].Side, o.Observations[1].Side = "right", "left"
	got := inferRoomView(v, o)
	if len(got.Conflicts) == 0 || !strings.Contains(got.Conflicts[0], "顺序") || got.Covered != 0 {
		t.Fatalf("same-wall reversal: %+v", got)
	}
}

func TestRoomViewpointLocationRequiresDistinctUniqueEvidence(t *testing.T) {
	v, o := viewpointScene(t)
	v.Polygon = []cameraPoint{{0, 0}, {200, 0}, {200, 200}, {0, 200}}
	v.Origins = []cameraPoint{{100, 160}, {20, 160}}
	got := inferRoomView(v, o)
	if !got.Located || got.Origin != v.Camera.Origin {
		t.Fatalf("unique candidate: %+v", got)
	}
	v.Origins = append(v.Origins, cameraPoint{98, 160})
	if got = inferRoomView(v, o); got.Located {
		t.Fatalf("several candidates consistent with image: %+v", got)
	}
	v.Origins = v.Origins[:2]
	v.Reference.Blockers = [][2][2]int{{{60, 100}, {125, 100}}}
	if got = inferRoomView(v, o); got.Located {
		t.Fatalf("ray crossed a blocker: %+v", got)
	}
}

func TestRoomViewpointEdgeToleranceCannotSeeThroughDivider(t *testing.T) {
	v, o := viewpointScene(t)
	v.Camera.Targets[1].Point = cameraPoint{190, 72}
	v.Camera.Targets[1].Visibility = "outside_fov"
	v.Reference.Blockers = [][2][2]int{{{150, 95}, {150, 155}}}
	got := inferRoomView(v, o)
	if !got.RequiredMiss || len(got.Framing) != 1 {
		t.Fatalf("edge tolerance hid an intersected divider: %+v", got)
	}
}

func TestRoomViewpointMustShowKindsAreFrameScoped(t *testing.T) {
	v, o := viewpointScene(t)
	v.MustShow = []string{"basin"}
	v.Camera.Targets[1].Required = false
	p := &o.Observations[1]
	p.Visibility, p.Wall, p.Side = "not_visible", "unknown", "unknown"
	if got := inferRoomView(v, o); !got.RequiredMiss {
		t.Fatalf("must-show kind omitted: %+v", got)
	}
	v.Camera.Targets[1].Visibility = "behind"
	if got := inferRoomView(v, o); got.RequiredMiss {
		t.Fatalf("other shot's obligation charged to this frame: %+v", got)
	}
}

func TestRoomViewpointIndistinguishableObjectsAndScaleNoise(t *testing.T) {
	v, o := viewpointScene(t)
	v.Camera.Targets[1].Wall, v.Camera.Targets[1].Point = "a", cameraPoint{170, 10}
	v.Camera.Targets[1].Kind = v.Camera.Targets[0].Kind
	o.Observations[1].Wall = "front"
	o.Observations[0].Side, o.Observations[1].Side = "right", "left"
	got := inferRoomView(v, o)
	if len(got.Pending) == 0 || len(got.Conflicts) > 0 || got.Covered != 0 {
		t.Fatalf("same-kind jumble treated as definite swap: %+v", got)
	}
	v.Camera.Targets[1].Kind = "basin"
	v.Camera.Targets[0].Point = cameraPoint{99, 10}
	v.Camera.Targets[1].Point = cameraPoint{101, 10}
	got = inferRoomView(v, o)
	if len(got.Pending) == 0 || len(got.Conflicts) > 0 || got.Covered != 0 {
		t.Fatalf("near-axis estimates treated as definite swap: %+v", got)
	}
}

func TestRoomViewpointLocatesAlternativeWithoutChangingPlan(t *testing.T) {
	v, o := viewpointScene(t)
	v.Polygon = []cameraPoint{{0, 0}, {200, 0}, {200, 200}, {0, 200}}
	other := cameraPoint{40, 160}
	v.Origins = []cameraPoint{v.Camera.Origin, other}
	v.Camera.Targets[0].Point = cameraPoint{75, 10}
	v.Camera.Targets[1].Point = cameraPoint{165, 20}
	o.Observations[0].Side = "right"
	for i := 0; i < 2; i++ {
		got := inferRoomView(v, o)
		if !got.Located || got.Origin != other || !got.RequiredMiss || got.Covered != 3 || len(got.Conflicts) != 0 || v.Camera.Origin == other {
			t.Fatalf("moved camera must not change planned origin: %+v", got)
		}
		slices.Reverse(v.Origins)
	}
	v.Origins = []cameraPoint{other, other}
	if got := inferRoomView(v, o); got.Located {
		t.Fatalf("duplicate origin cannot provide independent candidates: %+v", got)
	}
}
