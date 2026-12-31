package agent

import "slices"

// Project an observed point onto a unique axis-aligned face of the free
// floor polygon. The point must be outside, on the correct side, and away
// from corners. Door centres lie in the wall, cabinet centres behind the
// front panel. The limits are tolerances in page pixels, not dimensions.
func (c *roomCamera) face(p cameraPoint, side int, cabinet bool) (cameraPoint, bool) {
	axis := 1 - side%2
	along := 1 - axis
	sign := []int{-1, 1, 1, -1}[side]
	lo, hi := c.Polygon[0][axis], c.Polygon[0][axis]
	for _, v := range c.Polygon {
		lo = min(lo, v[axis])
		hi = max(hi, v[axis])
	}
	limit := min(16, (hi-lo)/20)
	if cabinet {
		limit = min(48, (hi-lo)/10)
	}
	var face cameraPoint
	found := false
	if c.location(p, p) > 0 {
		return face, false
	}
	for i, a := range c.Polygon {
		b := c.Polygon[(i+1)%len(c.Polygon)]
		if a[axis] != b[axis] || p[along] <= min(a[along], b[along]) || p[along] >= max(a[along], b[along]) {
			continue
		}
		delta := (p[axis] - a[axis]) * sign
		if delta < 0 || delta > limit {
			continue
		}
		q := p
		q[axis] = a[axis]
		inside := q
		inside[axis] -= sign
		if c.location(inside, inside) != 1 || !c.clearOfWalls(p, q) {
			continue
		}
		if found {
			return cameraPoint{}, false
		}
		face, found = q, true
	}
	return face, found
}

// A door in a recessed south-facing return cannot be ordered against a
// farther window by splitting one imaginary wall into equal thirds.
func (r preflightRoom) offsetDoor(wall string, face cameraPoint) bool {
	a, b := r.Replan.Locate, r.Replan.Confirm
	if wall != "c" || a.BathSide != "right" || b.BathSide != "right" || a.BathSegment != "offset" || b.BathSegment != "offset" ||
		!r.singlePair("window", wall) || findAnchor(r.Plan.Anchors, "bed", "") < 0 {
		return false
	}
	for _, v := range r.Camera.Targets {
		if v.Kind != "window" || v.Wall != wall || v.Point[0] >= face[0] || v.Point[1] <= face[1] {
			continue
		}
		// A camera target can be just inside the window. Require a real,
		// separate south-facing wall there, not merely a lower interior point.
		for inset := 0; inset <= 4; inset++ {
			window := cameraPoint{v.Point[0], v.Point[1] + inset}
			if r.Camera.location(window, window) != 0 {
				continue
			}
			edge, ok := r.Camera.face(window, 2, false)
			if !ok || edge != window || window[1]-face[1] <= 4 {
				return false
			}
			q := cameraPoint{window[0], face[1] + 1}
			below := cameraPoint{face[0], window[1]}
			return r.Camera.location(q, q) == 1 && r.Camera.location(below, below) < 0 && r.Camera.clearOfWalls(q, window)
		}
	}
	return false
}

func (r preflightRoom) portalFace(other preflightRoom, wall string, p cameraPoint) (cameraPoint, bool) {
	i := slices.Index(paperSides, wall)
	rot := slices.Index(paperSides, r.Facing)
	n := 0
	for _, link := range r.Plan.Neighbors {
		if link.Wall == wall {
			n++
		}
	}
	if n != 1 || neighborWall(r.Plan, other.ID) != wall || neighborWall(r.Shot, other.ID) != shotSide(wall, rot) ||
		r.resolved.portal != "" || !r.singlePair("door", wall) || r.hasTarget("door", wall) {
		return cameraPoint{}, false
	}
	a, b := r.Plan.Walls[i], r.Shot.Walls[(i+4-rot)%4]
	if a != "solid" || b != "solid" {
		if a != "unknown" || b != "unknown" || r.Replan.Locate.edges()[i] != "mixed" || r.Replan.Confirm.edges()[i] != "mixed" ||
			findAnchor(r.Plan.Anchors, "window", wall) >= 0 {
			return cameraPoint{}, false
		}
	}
	return r.Camera.face(p, i, false)
}

// Validate both jambs as well as the centre against both floor polygons.
// A pair of matching labels or a point near a corner is insufficient.
func resolveSharedDoor(r, s *preflightRoom, wall string) bool {
	a := r.Replan.Locate
	for _, b := range []constraintRead{r.Replan.Confirm, s.Replan.Locate, s.Replan.Confirm} {
		if !samePoint(a.BathDoor, b.BathDoor) || !samePoint(a.JambStart, b.JambStart) || !samePoint(a.JambEnd, b.JambEnd) {
			return false
		}
	}
	start, p, end := *a.JambStart, *a.BathDoor, *a.JambEnd
	axis := slices.Index(paperSides, wall) % 2
	if r.PlanID != s.PlanID || r.PageSHA256 != s.PageSHA256 || start[axis] >= end[axis] || start[1-axis] != end[1-axis] ||
		!p.on(start, end) || 2*p[axis] != start[axis]+end[axis] {
		return false
	}
	back := paperSides[(slices.Index(paperSides, wall)+2)%4]
	f, ok := r.portalFace(*s, wall, p)
	g, otherOK := s.portalFace(*r, back, p)
	if !ok || !otherOK || !p.on(f, g) {
		return false
	}
	left, ok := r.bindDoor(wall, start, end, f)
	right, otherOK := s.bindDoor(back, start, end, g)
	if !ok || !otherOK {
		return false
	}
	*r, *s = left, right
	return true
}

func (r preflightRoom) bindDoor(wall string, start, end, face cameraPoint) (preflightRoom, bool) {
	side := slices.Index(paperSides, wall)
	axis := 1 - side%2
	for _, jamb := range []cameraPoint{start, end} {
		q, ok := r.Camera.face(jamb, side, false)
		if !ok || q[axis] != face[axis] || !r.Camera.clearOfWalls(q, face) {
			return r, false
		}
	}
	i := findAnchor(r.Plan.Anchors, "door", wall)
	j := findAnchor(r.Shot.Anchors, "door", shotSide(wall, slices.Index(paperSides, r.Facing)))
	d := &resolvedDoor{Wall: wall, JambStart: start, JambEnd: end, Face: face, PlanPosition: r.Plan.Anchors[i].Position, ShotPosition: r.Shot.Anchors[j].Position}
	if findAnchor(r.Plan.Anchors, "window", wall) >= 0 {
		if !r.offsetDoor(wall, face) || slices.ContainsFunc(r.Plan.Anchors, func(v roomAnchor) bool { return v.Wall == wall && !oneOf(v.Kind, "window", "door") }) {
			return r, false
		}
		// This ordinal referred to the wrong line. Preserve both readings on
		// the segment record and use the measured face for projection instead.
		d.Offset = true
		r.Plan.Anchors = slices.Clone(r.Plan.Anchors)
		r.Shot.Anchors = slices.Clone(r.Shot.Anchors)
		r.Plan.Anchors[i].Position = "unknown"
		r.Shot.Anchors[j].Position = "unknown"
	}
	c := *r.Camera
	c.Targets = append(slices.Clone(c.Targets), roomCameraTarget{Kind: "door", Wall: wall, Point: face})
	if !c.valid(r) {
		return r, false
	}
	r.Camera = &c
	r.resolved.portal, r.resolved.offset, r.resolved.door = wall, d.Offset, d
	return r, true
}

// Confirm an internal doorway between two collinear, recorded partition
// segments. Both segments remain blockers for every view candidate.
func (r preflightRoom) wetGap(p cameraPoint) bool {
	if r.hasTarget("door", "c") || !r.hasTarget("toilet", "b") || !r.hasTarget("basin", "b") || r.Camera.location(p, p) != 1 {
		return false
	}
	left, right := -1, 100001
	for _, seg := range r.Camera.blockers() {
		a, b := seg[0], seg[1]
		if p.on(a, b) {
			return false
		}
		if a[1] != p[1] || b[1] != p[1] {
			continue
		}
		if max(a[0], b[0]) < p[0] {
			left = max(left, a[0], b[0])
		}
		if min(a[0], b[0]) > p[0] {
			right = min(right, a[0], b[0])
		}
	}
	if left < 0 || right > 100000 || left+right != 2*p[0] {
		return false
	}
	for _, v := range r.Camera.Targets {
		if v.Kind == "toilet" && v.Point[1] >= p[1] || v.Kind == "basin" && v.Point[1] <= p[1] {
			return false
		}
	}
	return true
}

func (r *preflightRoom) addCabinet(p cameraPoint) bool {
	face, ok := r.Camera.face(p, 3, true)
	if !ok || r.Plan.Walls[3] != "solid" || !r.hasTarget("door", "c") ||
		slices.ContainsFunc(r.Plan.Anchors, func(a roomAnchor) bool { return !oneOf(a.Kind, "door", "window") }) ||
		slices.ContainsFunc(r.Shot.Anchors, func(a roomAnchor) bool { return !oneOf(a.Kind, "door", "window") }) {
		return false
	}
	next := *r
	c := *r.Camera
	next.Camera = &c
	next.Plan.Anchors = append(slices.Clone(r.Plan.Anchors), roomAnchor{Kind: "cabinet", Wall: "d", Count: 1})
	next.Shot.Anchors = append(slices.Clone(r.Shot.Anchors), roomAnchor{Kind: "cabinet", Wall: shotSide("d", slices.Index(paperSides, r.Facing)), Count: 1})
	c.Targets = append(slices.Clone(c.Targets), roomCameraTarget{Kind: "cabinet", Wall: "d", Point: face, Required: true})
	if !next.valid() {
		return false
	}
	*r = next
	return true
}

// A suite entry can occur in the adjoining circulation space. Only relocate
// an extra door when both rooms independently identify the same doorway,
// and the other room's own camera target corroborates its entrance.
func (r *preflightRoom) resolveCorridor(other preflightRoom, wall string) bool {
	a, b := r.Replan.Locate, r.Replan.Confirm
	x, y := other.Replan.Locate, other.Replan.Confirm
	if wall != "a" || neighborWall(other.Plan, r.ID) != "c" || !r.confirmsPassage(wall) || !other.confirmsPassage("c") ||
		r.Plan.Walls[0] != "open" || other.Plan.Walls[2] != "open" || a.Door != "corridor" || b.Door != "corridor" ||
		x.Door != "corridor" || y.Door != "corridor" || !samePoint(a.SuiteDoor, b.SuiteDoor) || !samePoint(a.SuiteDoor, x.SuiteDoor) ||
		!samePoint(a.SuiteDoor, y.SuiteDoor) || !samePoint(a.WardrobePoint, b.WardrobePoint) || a.Wardrobe != "left" || b.Wardrobe != "left" ||
		!other.singlePair("door", "d") || !r.singlePair("wardrobe", "d") || findAnchor(r.Plan.Anchors, "door", "") >= 0 ||
		findAnchor(r.Plan.Anchors, "bed", "") < 0 || r.Camera.location(*a.SuiteDoor, *a.SuiteDoor) != -1 {
		return false
	}
	entry, ok := other.Camera.face(*a.SuiteDoor, 3, false)
	if !ok || !slices.ContainsFunc(other.Camera.Targets, func(t roomCameraTarget) bool {
		return t.Kind == "door" && t.Wall == "d" && t.Point[1] == entry[1] && t.Point[0] >= entry[0] && t.Point[0] <= entry[0]+4
	}) {
		return false
	}
	panel, ok := r.Camera.face(*a.WardrobePoint, 3, true)
	if !ok || entry[1] >= panel[1] || entry[0] >= panel[0] {
		return false
	}
	side := shotSide("d", slices.Index(paperSides, r.Facing))
	i, j := findAnchor(r.Shot.Anchors, "door", side), findAnchor(r.Shot.Anchors, "wardrobe", side)
	if i < 0 || r.Shot.Anchors[i].Count != 1 || r.Shot.Anchors[i].Position != "end" || r.Shot.Anchors[j].Position != "middle" ||
		r.Plan.Anchors[findAnchor(r.Plan.Anchors, "wardrobe", "d")].Position != "" {
		return false
	}
	// The two objects are in different spaces. A common ordinal is inapplicable.
	r.Shot.Anchors = slices.Clone(r.Shot.Anchors)
	r.Shot.Anchors[j].Position = ""
	r.Shot.Anchors = slices.Delete(r.Shot.Anchors, i, i+1)
	r.resolved.corridor = true
	return true
}

// A screen inside an open suite is distinct from its outer wall. Verify the
// entry, recorded sight blocker, and a clear route around its lower end.
func (r preflightRoom) studyEntry() bool {
	a, b := r.Replan.Locate, r.Replan.Confirm
	if a.EntryZone != "around_end" || b.EntryZone != "around_end" || !samePoint(a.ScreenStart, b.ScreenStart) || !samePoint(a.ScreenEnd, b.ScreenEnd) ||
		!oneOf(a.Left, "mixed", "solid") || !oneOf(b.Left, "mixed", "solid") || a.Door != "corridor" || b.Door != "corridor" || !samePoint(a.SuiteDoor, b.SuiteDoor) ||
		r.Plan.Walls[3] != "unknown" || r.Shot.Walls[(7-slices.Index(paperSides, r.Facing))%4] != "solid" || !r.singlePair("door", "d") || !r.singlePair("desk", "center") ||
		slices.ContainsFunc(r.Plan.Anchors, func(v roomAnchor) bool { return v.Wall == "d" && v.Kind != "door" }) {
		return false
	}
	c := r.Camera
	entry, ok := c.face(*a.SuiteDoor, 3, false)
	if !ok {
		return false
	}
	var door, desk cameraPoint
	for _, t := range c.Targets {
		if t.Kind == "desk" && t.Wall == "center" {
			desk = t.Point
		}
		if t.Kind == "door" && t.Wall == "d" {
			door = t.Point
		}
	}
	top, end := *a.ScreenStart, *a.ScreenEnd
	if top[0] != end[0] || top[1] >= end[1] || door[0] < entry[0] || door[0] > entry[0]+4 || door[1] != entry[1] ||
		door[0] >= end[0] || desk[0] <= end[0] || door[1] >= end[1] || desk[1] >= end[1] {
		return false
	}
	// The recorded blocker may be clipped just inside the room perimeter.
	matched := false
	for _, s := range c.blockers() {
		u, v := s[0], s[1]
		if u[1] > v[1] {
			u, v = v, u
		}
		if v == end && u[0] == top[0] && u[1] >= top[1] && u[1] <= top[1]+4 && cameraCross(door, desk, u, v) {
			matched = true
		}
	}
	if !matched {
		return false
	}
	y := end[1] + max(2, (end[1]-top[1])/10)
	x := (door[0] + end[0]) / 2
	prev := door
	for _, q := range []cameraPoint{{x, door[1]}, {x, y}, {desk[0], y}, desk} {
		if c.location(q, q) != 1 || !c.clearOfWalls(prev, q) || slices.ContainsFunc(c.blockers(), func(s [2]cameraPoint) bool { return cameraTouch(prev, q, s[0], s[1]) }) {
			return false
		}
		prev = q
	}
	return true
}
