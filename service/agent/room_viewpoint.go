package agent

import (
	"fmt"
	"math"
	"slices"
	"unicode/utf8"
)

// The observed frame and the requested shot are different questions. A moved
// camera changes screen positions and visibility, never the installation wall.
// Seen and Covered use the frozen, zero-based instance order (at most 32).
type roomViewEstimate struct {
	Facing       string
	Origin       cameraPoint
	Located      bool
	Conflicts    []string
	Pending      []string
	Framing      []string
	RequiredMiss bool
	Seen         uint32
	Covered      uint32
}

// Without an explicit direction, require agreement across both wall axes.
// Parallel walls alone cannot disambiguate a turn from a reflection. Never
// select a different rotation just because it would hide a misplaced fixture.
func observedRoomFacing(c roomCameraResult, o structureObservation, seen uint32) string {
	if slices.Contains(paperSides, o.Facing) {
		return o.Facing
	}
	rotation, axes := -1, 0
	for i, t := range c.Targets {
		if seen&(1<<i) == 0 {
			continue
		}
		a := slices.Index(paperSides, t.Wall)
		b := slices.Index(shotSides, o.Observations[i].Wall)
		if a < 0 || b < 0 {
			continue
		}
		r := (a + 4 - b) % 4
		if rotation >= 0 && rotation != r {
			return "unknown"
		}
		rotation, axes = r, axes|(1<<(a%2))
	}
	if axes != 3 {
		return "unknown"
	}
	return paperSides[rotation]
}

// Return the horizontal pinhole projection in half-frame units. Zero is the
// optical axis and ±1 are the two frustum edges, regardless of plan scale.
func roomProjection(p, at cameraPoint, rotation, fov int) (float64, bool) {
	x, y := at[0]-p[0], at[1]-p[1]
	for r := 0; r < rotation; r++ {
		x, y = y, -x
	}
	if y >= 0 || fov < 1 || fov >= 180 || rotation < 0 || rotation >= 4 {
		return 0, false
	}
	return float64(x) / (-float64(y) * math.Tan(float64(fov)*math.Pi/360)), true
}

// Initial observation tolerances, independent of source image resolution.
// A near-axis point can appear on either side. "Center" covers a wider band
// since an object may straddle the axis. Allow small framing changes at the
// edge only, never a ray through an opaque blocker.
const (
	roomFrameEdge = 1.08
	roomAxisBand  = .12
)

func projectionMatches(x float64, side string) bool {
	switch side {
	case "left":
		return x <= roomAxisBand
	case "right":
		return x >= -roomAxisBand
	case "center":
		return math.Abs(x) <= .30
	}
	return false
}

// observe() classifies out-of-frustum points before testing blockers. A
// tolerated edge point must still pass the complete line-of-sight test.
func (v *structureView) clearRay(origin, point cameraPoint) bool {
	if len(v.Polygon) > 0 {
		c := roomCamera{Polygon: v.Polygon}
		if !c.clearOfWalls(origin, point) || c.location(point, point) < 0 {
			return false
		}
	}
	for _, b := range v.Reference.Blockers {
		if cameraTouch(origin, point, b[0], b[1]) {
			return false
		}
	}
	return true
}

func inferRoomView(view structureView, obs structureObservation) roomViewEstimate {
	c := view.Camera
	v := roomViewEstimate{Facing: "unknown"}
	if len(c.Targets) == 0 || len(c.Targets) > 32 || len(obs.Observations) != len(c.Targets) {
		v.Pending = []string{"镜头逐点证据"}
		v.RequiredMiss = true
		return v
	}
	for i, t := range c.Targets {
		o := obs.Observations[i]
		label := fmt.Sprintf("%s%d", roomObjectLabels[t.Kind], i+1)
		valid := o.No == i+1 && spatialEvidenceOK(o.Evidence) && utf8.RuneCountInString(o.Evidence) <= 32
		switch {
		case !valid || !oneOf(o.Visibility, "visible", "not_visible") ||
			o.Visibility == "not_visible" && (o.Wall != "unknown" || o.Side != "unknown"):
			v.Pending = append(v.Pending, label+"证据")
		case o.Visibility == "visible":
			v.Seen |= 1 << i
		case t.Visibility == "visible":
			v.Framing = append(v.Framing, label+"入镜")
		}
	}
	v.Facing = observedRoomFacing(c, obs, v.Seen)
	r := slices.Index(paperSides, v.Facing)
	if r < 0 {
		v.Pending = append(v.Pending, "镜头朝向")
		v.RequiredMiss = true
	} else if v.Facing != c.Facing {
		v.Framing = append(v.Framing, "镜头朝向")
		v.RequiredMiss = true
	}
	for i, t := range c.Targets {
		bit := uint32(1) << i
		if v.Seen&bit == 0 {
			if t.Visibility == "visible" && t.Required {
				v.RequiredMiss = true
			}
			continue
		}
		o := obs.Observations[i]
		label := fmt.Sprintf("%s%d", roomObjectLabels[t.Kind], i+1)
		switch {
		case r < 0:
			continue
		case o.Wall == "unknown":
			v.Pending = append(v.Pending, label+"墙位")
		case o.Wall != shotSide(t.Wall, r):
			v.Conflicts = append(v.Conflicts, label+"墙位")
		default:
			v.Covered |= bit
		}
		x, ok := sceneProjection(c.Origin, t.Point, slices.Index(paperSides, c.Facing), c.FOV, view.Reference.YawMilli)
		if t.Visibility != "visible" {
			clear := view.clearRay(c.Origin, t.Point)
			if (t.Visibility == "outside_fov" || t.Visibility == "incidental") && ok && math.Abs(x) <= roomFrameEdge && clear && projectionMatches(x, o.Side) {
				continue
			}
			v.Framing = append(v.Framing, label+"超出视线")
			v.RequiredMiss = v.RequiredMiss || !clear || t.Visibility == "occluded" || t.Required
		} else if !ok || !projectionMatches(x, o.Side) {
			v.Framing = append(v.Framing, label+"投影方位")
			v.RequiredMiss = v.RequiredMiss || t.Required
		}
	}
	for _, kind := range view.MustShow {
		required, seen := false, false
		for i, t := range c.Targets {
			if t.Kind == kind && t.Visibility == "visible" {
				required = true
				seen = seen || v.Covered&(1<<i) != 0
			}
		}
		if required && !seen {
			v.RequiredMiss = true
		}
	}
	v.checkWallOrder(c, obs, view.Reference.YawMilli)
	if r >= 0 && len(v.Conflicts) == 0 && len(v.Pending) == 0 {
		v.Origin, v.Located = locateRoomView(view, obs, v.Covered, r)
	}
	return v
}

// A change of camera cannot reverse the order of distinct installations on
// one straight wall. Do not infer sequence from a center estimate, a stepped
// wall or overlapping points. Identical fixtures may have ambiguous identity.
func (v *roomViewEstimate) checkWallOrder(c roomCameraResult, o structureObservation, yaw int) {
	var reversed uint32
	for i, a := range c.Targets {
		if v.Covered&(1<<i) == 0 || !slices.Contains(paperSides, a.Wall) || o.Observations[i].Side != "left" {
			continue
		}
		for j, b := range c.Targets {
			if v.Covered&(1<<j) == 0 || a.Wall != b.Wall || o.Observations[j].Side != "right" {
				continue
			}
			normal := (slices.Index(paperSides, a.Wall) + 1) % 2
			if a.Point[normal] != b.Point[normal] || a.alongWall() <= b.alongWall() {
				continue
			}
			reversed |= 1<<i | 1<<j
			r := slices.Index(paperSides, c.Facing)
			x, okA := sceneProjection(c.Origin, a.Point, r, c.FOV, yaw)
			y, okB := sceneProjection(c.Origin, b.Point, r, c.FOV, yaw)
			if a.Kind == b.Kind || (v.Facing == c.Facing && okA && okB && math.Abs(x) <= roomAxisBand && math.Abs(y) <= roomAxisBand) {
				if !slices.Contains(v.Pending, "同墙设施顺序") {
					v.Pending = append(v.Pending, "同墙设施顺序")
				}
			} else if !slices.Contains(v.Conflicts, "同墙设施顺序") {
				v.Conflicts = append(v.Conflicts, "同墙设施顺序")
			}
		}
	}
	v.Covered &^= reversed
}

// Location means a unique supported candidate from the frozen plan, never a
// metric reconstruction. Unseen points do not constitute negative evidence.
// Reject candidates that require crossing walls or partitions, even when the
// point is near the image edge. Do not choose arbitrarily between ties.
func locateRoomView(v structureView, o structureObservation, mask uint32, rotation int) (cameraPoint, bool) {
	if len(v.Origins) < 2 || len(v.Origins) > 25 || !simpleCameraPolygon(v.Polygon) {
		return cameraPoint{}, false
	}
	c := roomCamera{Polygon: v.Polygon}
	// A cross-space camera is not among the in-room alternatives. Estimating
	// it by voting only over those alternatives would guarantee a false match.
	if c.location(v.Camera.Origin, v.Camera.Origin) != 1 {
		return cameraPoint{}, false
	}
	var answer cameraPoint
	found := false
	candidates := 0
next:
	for i, p := range v.Origins {
		if !p.valid() || c.location(p, p) != 1 || slices.Contains(v.Origins[:i], p) {
			continue
		}
		candidates++
		var first cameraPoint
		n := 0
		for i, t := range v.Camera.Targets {
			if mask&(1<<i) == 0 {
				continue
			}
			x, ok := sceneProjection(p, t.Point, rotation, v.Camera.FOV, v.Reference.YawMilli)
			if !ok || math.Abs(x) > roomFrameEdge || !v.clearRay(p, t.Point) {
				continue next
			}
			s := o.Observations[i].Side
			if s == "unknown" {
				continue
			}
			if !projectionMatches(x, s) {
				continue next
			}
			if n == 0 {
				first = t.Point
				n++
			} else if t.Point != first {
				n++
			}
		}
		if n < 2 {
			continue
		}
		if found {
			return cameraPoint{}, false
		}
		answer, found = p, true
	}
	if candidates < 2 {
		return cameraPoint{}, false
	}
	return answer, found
}
