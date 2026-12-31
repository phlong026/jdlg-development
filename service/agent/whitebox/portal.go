package whitebox

import (
	"cmp"
	"math"
	"slices"
)

// A portal binds an opening of the subject room to exactly one standing
// domain. The physical mesh and its instance IDs never change between shots.
type photoPortal struct {
	ID, Source string
	Scene      *Scene
	Owner      int
	face       edge // points out of the subject room
	outside    int  // coordinate of the second face
	scale      float64
	transit    *Scene // physical support, never an authorization to stand
	stations   []Vec
	reachable  map[[2]int]bool
}

// A landing already represents the intersection of two measurements. A
// released patch is only a candidate where independent access readings
// also agree. Neither type changes the original room ownership.
func portalGround(scene *Scene, scale float64, confirmed [][]Point) ([][]Point, [][]Point) {
	if len(scene.Retained) == 0 || len(confirmed) == 0 || len(confirmed) > 128 || len(scene.Retained) > 128 {
		return scene.Landing, nil
	}
	var layers []Plan
	for _, group := range [][][]Point{scene.Retained, confirmed} {
		for _, poly := range group {
			layers = append(layers, Plan{Outline: poly, Scale: scale})
		}
	}
	cells, err := slabCells(layers)
	if err != nil {
		return scene.Landing, nil
	}
	var patches [][]Point
	for _, c := range cells {
		if c.Rooms[0] < len(scene.Retained) && c.Rooms[len(c.Rooms)-1] >= len(scene.Retained) {
			patches = append(patches, c.Polygon)
		}
	}
	return scene.Landing, patches
}

func portalDomain(scene *Scene, name string, patches [][]Point) *Scene {
	if len(patches) == 0 {
		return nil
	}
	s := *scene
	owner := len(scene.Rooms)
	s.Rooms = append(slices.Clone(scene.Rooms), name)
	s.Cells, s.Owners = slices.Clone(scene.Cells), slices.Clone(scene.Owners)
	for _, poly := range patches {
		s.Cells = append(s.Cells, SlabCell{Polygon: poly, Rooms: []int{owner}})
		s.Owners = append(s.Owners, owner)
	}
	return &s
}

func photoPortals(scene *Scene, room string, scale float64, confirmed [][]Point) []photoPortal {
	if scene == nil || scene.Mesh == nil || len(scene.Cells) != len(scene.Owners) || !(scale >= .0001 && scale <= 1) {
		return nil
	}
	target := slices.Index(scene.Rooms, room)
	if target < 0 {
		return nil
	}
	landing, retained := portalGround(scene, scale, confirmed)
	domains := []*Scene{portalDomain(scene, "landing", landing), portalDomain(scene, "retained", retained)}
	var transit *Scene
	if len(retained) > 0 {
		transit = portalDomain(scene, "transit", scene.Retained)
	}
	var result []photoPortal
	for _, c := range scene.Components {
		if len(result) >= 32 {
			break
		}
		i := slices.Index(c.Rooms, room)
		if i < 0 || (c.Kind != "door" && c.Kind != "virtual") {
			continue
		}
		a := segment(c.Part, target)
		if a.axis < 0 {
			continue
		}
		if len(c.Rooms) == 1 && c.Kind == "virtual" && c.Opposite == nil {
			for _, s := range domains {
				if s == nil {
					continue
				}
				n := len(scene.Rooms)
				p := photoPortal{ID: c.ID, Source: s.Rooms[n], Scene: s, Owner: n, face: a, outside: a.at, scale: scale}
				if s == domains[1] {
					p.transit = transit
				}
				if len(result) < 32 && p.clear() {
					result = append(result, p)
				}
			}
			continue
		}
		if len(c.Rooms) != 2 || c.Opposite == nil || !slices.ContainsFunc(scene.Links, func(l Link) bool {
			return l.ID == c.ID && l.Kind == c.Kind && l.Passage && slices.Equal(l.Rooms, c.Rooms)
		}) {
			continue
		}
		source := slices.Index(scene.Rooms, c.Rooms[1-i])
		if source < 0 || source == target {
			continue
		}
		b := segment(*c.Opposite, source)
		if i == 1 {
			a, b = b, a
		}
		a.room, b.room = target, source
		if !a.pair(b, scale) {
			continue
		}
		a.low, a.high = max(a.low, b.low), min(a.high, b.high)
		p := photoPortal{ID: c.ID, Source: c.Rooms[1-i], Scene: scene, Owner: source, face: a, outside: b.at, scale: scale}
		if p.clear() {
			result = append(result, p)
		}
	}
	return result
}

// Check an unobstructed 0.60 m strip through the reveal, including both
// approaches. This is a tripod planning margin, not a building-code check.
func (p *photoPortal) clear() bool {
	e, s := p.face, p.scale
	lo, hi := float64(e.low)*s+.34, float64(e.high)*s-.34
	if hi+1e-9 < lo {
		return false
	}
	n := 1 - e.axis
	for j := 0; j <= 16; j++ {
		a := Vec{0, 0, 1.65}
		a[e.axis] = lo + (hi-lo)*float64(j)/16
		b := a
		a[n] = float64(e.at)*s - float64(e.sign)*.18
		b[n] = float64(p.outside)*s + float64(e.sign)*.18
		walk := p.Scene
		if p.transit != nil {
			walk = p.transit
			var ok bool
			b, ok = p.firstStand(b)
			if !ok {
				continue
			}
		}
		var pad [2]float64
		pad[e.axis] = .30
		if !p.clearStrip(a, b, pad) {
			continue
		}
		ok := true
		for _, shift := range []float64{-.18, 0, .18} {
			x, y := a, b
			x[e.axis] += shift
			y[e.axis] += shift
			if !photoStanding(p.Scene, e.room, s, x) || !photoStanding(walk, p.Owner, s, y) || !p.reaches(y, y) {
				ok = false
				break
			}
		}
		if ok && p.walkable(b, b) {
			p.stations = append(p.stations, b)
		}
	}
	if len(p.stations) == 0 {
		return false
	}
	p.connectStations()
	return true
}

// Search along the opening normal. A retained surface may support a path
// to a smaller station footprint; the latter still has to contain the
// tripod and its 12 cm margin. A missing floor patch cannot carry the path.
func (p photoPortal) firstStand(near Vec) (Vec, bool) {
	k, n := p.face.axis, 1-p.face.axis
	sign := float64(p.face.sign)
	best := math.Inf(1)
	for i, c := range p.Scene.Cells {
		if p.Scene.Owners[i] != p.Owner {
			continue
		}
		a, b := metric(c.Polygon[0], p.scale), metric(c.Polygon[2], p.scale)
		if near[k] < a[k] || near[k] > b[k] {
			continue
		}
		pos := max(sign*near[n], min(sign*a[n], sign*b[n])+.120001)
		trial := near
		trial[n] = pos * sign
		if pos < best && photoStanding(p.Scene, p.Owner, p.scale, trial) {
			best = pos
		}
	}
	if math.IsInf(best, 1) {
		return near, false
	}
	near[n] = best * sign
	// Retained patches are disjoint slab cells. Sum clipped areas for the
	// whole lane, not only sample lines that could miss a slit between them.
	start := float64(p.outside)*p.scale*sign + .04
	area := 0.
	for _, v := range p.transit.Retained {
		a, b := metric(v[0], p.scale), metric(v[2], p.scale)
		across := max(0, min(b[k], near[k]+.30)-max(a[k], near[k]-.30))
		along := max(0, min(best, max(sign*a[n], sign*b[n]))-max(start, min(sign*a[n], sign*b[n])))
		area += along * across
	}
	return near, area+1e-8 >= (best-start)*.60
}

// Clip the full approach strip against each extruded solid. Projecting
// its half-width onto the solid's local axes is exact for orthogonal strips
// and conservative for angled obstructions.
func (p photoPortal) clearStrip(a, b Vec, pad [2]float64) bool {
	for _, solid := range p.Scene.Mesh.solids {
		dx, dy := solid.b[0]-solid.a[0], solid.b[1]-solid.a[1]
		length := math.Hypot(dx, dy)
		along := (pad[0]*math.Abs(dx) + pad[1]*math.Abs(dy)) / length
		across := (pad[1]*math.Abs(dx) + pad[0]*math.Abs(dy)) / length
		solid.left -= across
		solid.right += across
		for k, v := range [2]float64{dx, dy} {
			solid.a[k] -= v * along / length
			solid.b[k] += v * along / length
		}
		if obstructsDoor(solid, a, b) {
			return false
		}
	}
	return true
}

// For every station and every short step check all the floor inside the
// swept tripod footprint. The source cells are disjoint rectangles; lack
// of coverage anywhere, even between two sampled positions, blocks a step.
func (p photoPortal) walkable(a, b Vec) bool {
	const pad = .12
	x0, x1 := min(a[0], b[0])-pad, max(a[0], b[0])+pad
	y0, y1 := min(a[1], b[1])-pad, max(a[1], b[1])+pad
	walk := p.Scene
	if p.transit != nil {
		walk = p.transit
	}
	var area float64
	for i, c := range walk.Cells {
		if walk.Owners[i] != p.Owner || len(c.Polygon) != 4 {
			continue
		}
		x, y := metric(c.Polygon[0], p.scale), metric(c.Polygon[2], p.scale)
		area += max(0, min(x1, y[0])-max(x0, x[0])) * max(0, min(y1, y[1])-max(y0, x[1]))
	}
	if area+1e-9 < (x1-x0)*(y1-y0) {
		return false
	}
	// Rounded and open-frame objects are not always filled solid prisms.
	for _, f := range p.Scene.Components {
		if f.Back != "" && float64(f.A[0])*p.scale < x1 && float64(f.B[0])*p.scale > x0 && float64(f.A[1])*p.scale < y1 && float64(f.B[1])*p.scale > y0 {
			return false
		}
	}
	return p.clearStrip(a, b, [2]float64{pad, pad})
}

const portalGridStep = .20

func portalGridPoint(q [2]int) Vec {
	return Vec{float64(q[0]) * portalGridStep, float64(q[1]) * portalGridStep, 1.65}
}

func nearbyPortalGrid(a Vec) [4][2]int {
	x, y := int(math.Floor(a[0]/portalGridStep)), int(math.Floor(a[1]/portalGridStep))
	return [4][2]int{{x, y}, {x + 1, y}, {x, y + 1}, {x + 1, y + 1}}
}

// Flood from the real clear strips, never from an arbitrary free cell.
// Four-neighbour edges prevent cutting diagonally through obstacles.
// The bounded grid may miss long routes, but never invents a connection.
func (p *photoPortal) connectStations() {
	const limit = 4096
	p.reachable = make(map[[2]int]bool)
	var queue [][2]int
	visit := func(from Vec, to [2]int) {
		if len(queue) < limit && !p.reachable[to] && p.walkable(from, portalGridPoint(to)) {
			p.reachable[to] = true
			queue = append(queue, to)
		}
	}
	for _, v := range p.stations {
		for _, q := range nearbyPortalGrid(v) {
			visit(v, q)
		}
	}
	for i := 0; i < len(queue) && len(queue) < limit; i++ {
		q := queue[i]
		for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			visit(portalGridPoint(q), [2]int{q[0] + d[0], q[1] + d[1]})
		}
	}
}

func (p photoPortal) accessible(eye Vec) bool {
	for _, q := range nearbyPortalGrid(eye) {
		if p.reachable[q] && p.walkable(eye, portalGridPoint(q)) {
			return true
		}
	}
	// A short narrow approach may not contain a grid point at all.
	return slices.ContainsFunc(p.stations, func(v Vec) bool { return p.walkable(eye, v) })
}

// Require continuous support from the tripod to the source face. Orthogonal
// slab cells can be split arbitrarily; only the terminal survey gap may be
// up to 4 cm along the face normal. Never bridge a missing patch in between.
func (p photoPortal) reaches(eye, at Vec) bool {
	normal := 1 - p.face.axis
	at[normal] = float64(p.outside) * p.scale
	return p.supported(eye, at, .04)
}

func (p photoPortal) supported(eye, at Vec, slack float64) bool {
	normal := 1 - p.face.axis
	walk := p.Scene
	if p.transit != nil {
		walk = p.transit
	}
	var spans [][2]float64
	for i, c := range walk.Cells {
		if walk.Owners[i] != p.Owner || len(c.Polygon) != 4 {
			continue
		}
		start, end := 0., 1.
		for k := 0; k < 2; k++ {
			x, y := float64(c.Polygon[0][k])*p.scale, float64(c.Polygon[2][k])*p.scale
			d := at[k] - eye[k]
			if math.Abs(d) < 1e-9 {
				if eye[k] < x || eye[k] > y {
					end = -1
				}
				continue
			}
			u, v := (x-eye[k])/d, (y-eye[k])/d
			start, end = max(start, min(u, v)), min(end, max(u, v))
		}
		if start < end {
			spans = append(spans, [2]float64{start, end})
		}
	}
	slices.SortFunc(spans, func(a, b [2]float64) int { return cmp.Compare(a[0], b[0]) })
	coverage := 0.
	for _, span := range spans {
		if span[0] > coverage+1e-8 {
			break
		}
		coverage = max(coverage, span[1])
	}
	if slack == 0 {
		return coverage >= 1-1e-8
	}
	return coverage > 0 && (1-coverage)*math.Abs(at[normal]-eye[normal]) <= slack+1e-9
}

// Clip against the height of each structural strip before checking its
// footprint. A camera can see over a low sill, not through a divider.
func blocksPortalRay(s prism, eye, subject Vec) bool {
	switch s.kind {
	case "wall", "door", "window", "column", "partition":
	default:
		return false
	}
	if max(eye[2], subject[2]) < s.z0 || min(eye[2], subject[2]) > s.z1 {
		return false
	}
	a, b := eye, subject
	if dz := subject[2] - eye[2]; math.Abs(dz) > 1e-10 {
		u, v := (s.z0-eye[2])/dz, (s.z1-eye[2])/dz
		for k := 0; k < 2; k++ {
			a[k] = eye[k] + max(0, min(u, v))*(subject[k]-eye[k])
			b[k] = eye[k] + min(1, max(u, v))*(subject[k]-eye[k])
		}
	}
	// Height is already accounted for. Reuse the plan clipping calculation
	// without applying the 1.90 m pedestrian clearance test to the sightline.
	s.z0, s.z1 = 0, 1
	return obstructsDoor(s, a, b)
}

// Check every assigned subject against both opening faces. Actual cropping
// and partial occlusion are measured later by the full shared depth buffer.
func (p photoPortal) allows(eye, subject Vec) bool {
	if p.Scene == nil || !validPosition(eye) || !validPosition(subject) || !photoStanding(p.Scene, p.Owner, p.scale, eye) {
		return false
	}
	if !p.accessible(eye) {
		return false
	}
	e, s := p.face, p.scale
	k, n := e.axis, 1-e.axis
	for i, pos := range []int{p.outside, e.at} {
		plane := float64(pos) * s
		if (eye[n]-plane)*float64(e.sign) <= 0 || (subject[n]-plane)*float64(e.sign) > 0 {
			return false
		}
		t := (plane - eye[n]) / (subject[n] - eye[n])
		hit := Vec{eye[0] + t*(subject[0]-eye[0]), eye[1] + t*(subject[1]-eye[1]), eye[2] + t*(subject[2]-eye[2])}
		if hit[k] < float64(e.low)*s+.04 || hit[k] > float64(e.high)*s-.04 {
			return false
		}
		if i == 0 && !p.reaches(eye, hit) {
			return false
		}
	}
	// A physical target can touch a virtual boundary. Its visibility and
	// occlusion are measured by the renderer, separately from structural access.
	return !slices.ContainsFunc(p.Scene.Mesh.solids, func(s prism) bool { return blocksPortalRay(s, eye, subject) })
}
