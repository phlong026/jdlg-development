package whitebox

import (
	"math"
	"slices"
)

// Check the entire segment, including concave notches too narrow to sample.
// With no boundary intersection, testing either endpoint suffices.
func strictlyInterior(poly []Point, a, b Point) bool {
	inside := false
	for i, u := range poly {
		v := poly[(i+1)%len(poly)]
		if between(u, v, a) || between(u, v, b) || between(a, b, u) || between(a, b, v) ||
			(planTurn(a, b, u) > 0) != (planTurn(a, b, v) > 0) && (planTurn(u, v, a) > 0) != (planTurn(u, v, b) > 0) {
			return false
		}
		if (u[1] > a[1]) != (v[1] > a[1]) && (planTurn(u, v, a) > 0) == (v[1] > u[1]) {
			inside = !inside
		}
	}
	return inside
}

// Clip a segment against both local axes of the actual extruded strip. Keep
// end contact with the two supporting jambs, but no intrusion into the gap.
func obstructsDoor(s prism, a, b Vec) bool {
	if s.z1 <= 0 || s.z0 >= 1.90 {
		return false
	}
	dx, dy := s.b[0]-s.a[0], s.b[1]-s.a[1]
	length := math.Hypot(dx, dy)
	dx, dy = dx/length, dy/length
	lo, hi := 1e-8, 1-1e-8
	clip := func(x, y, minD, maxD float64) bool {
		start := (a[0]-s.a[0])*x + (a[1]-s.a[1])*y
		delta := (b[0]-a[0])*x + (b[1]-a[1])*y
		if math.Abs(delta) < 1e-12 {
			return start >= minD && start <= maxD
		}
		left, right := (minD-start)/delta, (maxD-start)/delta
		lo, hi = max(lo, min(left, right)), min(hi, max(left, right))
		return lo <= hi
	}
	return clip(dx, dy, 0, length) && clip(-dy, dx, s.left, s.right)
}

// Called on every assembly immediately before the interior frame is inserted.
// Test footprints too, as rounded fittings are not necessarily solid prisms.
func (b *builder) clearDoor(p Plan, door Part) bool {
	if !strictlyInterior(p.Outline, door.A, door.B) {
		return false
	}
	d := segment(door, 0)
	for _, f := range b.Components {
		if f.Back != "" && f.A[1-d.axis] <= d.at && d.at <= f.B[1-d.axis] && max(d.low, f.A[d.axis]) < min(d.high, f.B[d.axis]) {
			return false
		}
	}
	a, z := metric(door.A, p.Scale), metric(door.B, p.Scale)
	return !slices.ContainsFunc(b.Mesh.solids, func(s prism) bool { return obstructsDoor(s, a, z) })
}

// The normal model tolerates units fitted into a recess. A correction may not
// remove any previously covered part, even if a unit's centre stays inside.
func keepsFootprints(before, after Plan) bool {
	if slices.Equal(before.Outline, after.Outline) || len(before.Furniture) == 0 {
		return true
	}
	furniture := before.Furniture
	before.Furniture, after.Furniture = nil, nil
	cells, err := slabCells([]Plan{before, after})
	if err != nil {
		return false
	}
	for _, c := range cells {
		if len(c.Rooms) != 1 || c.Rooms[0] != 0 {
			continue
		}
		a, b := c.Polygon[0], c.Polygon[2]
		for _, f := range furniture {
			if max(a[0], f.A[0]) < min(b[0], f.B[0]) && max(a[1], f.A[1]) < min(b[1], f.B[1]) {
				return false
			}
		}
	}
	return true
}
