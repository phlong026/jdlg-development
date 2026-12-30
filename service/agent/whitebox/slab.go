package whitebox

import (
	"cmp"
	"fmt"
	"math"
	"slices"
)

// SlabCell is one non-overlapping patch of a page. Indices refer to the
// original plan order. A fitted footprint can extend past the walking outline,
// including into an area measured by a different room.
type SlabCell struct {
	Polygon []Point `json:"polygon"`
	Rooms   []int   `json:"rooms"`
	Fitted  []int   `json:"fitted"`
}

// On an orthogonal outline, the minimum distance to a box can be measured
// on each edge's bounding box. The crossing count handles a fully inset unit.
func slabFitted(p Plan, f Part) bool {
	switch f.Kind {
	case "wardrobe", "cabinet", "counter":
	default:
		return false
	}
	inside := false
	for i, a := range p.Outline {
		b := p.Outline[(i+1)%len(p.Outline)]
		dx := max(0, min(a[0], b[0])-f.B[0], f.A[0]-max(a[0], b[0]))
		dy := max(0, min(a[1], b[1])-f.B[1], f.A[1]-max(a[1], b[1]))
		if math.Hypot(float64(dx), float64(dy))*p.Scale <= .03+1e-9 {
			return true
		}
		if (a[1] > f.A[1]) != (b[1] > f.A[1]) && a[0] > f.A[0] {
			inside = !inside
		}
	}
	return inside
}

// An outline toggles coverage at each crossing. Cabinet boxes instead use
// signed counts because more than one box can cover the same point.
type slabEdge struct {
	x, top, bottom, room, delta int
}

// slabBand sweeps the active edges from left to right, joining consecutive
// intervals with the same provenance.
func slabBand(edges []slabEdge, roomCount, top, bottom int) []SlabCell {
	active := make([]bool, roomCount)
	fitted := make([]int, roomCount)
	var band []SlabCell
	left := edges[0].x
	for _, e := range edges {
		if top < e.top || top >= e.bottom {
			continue
		}
		if left < e.x {
			c := SlabCell{Rooms: []int{}, Fitted: []int{}}
			for j, inside := range active {
				if inside {
					c.Rooms = append(c.Rooms, j)
				}
				if fitted[j] > 0 {
					c.Fitted = append(c.Fitted, j)
				}
			}
			if len(c.Rooms)+len(c.Fitted) > 0 {
				last := len(band) - 1
				if last >= 0 && band[last].Polygon[1][0] == left && c.sameOwners(band[last]) {
					band[last].Polygon[1][0], band[last].Polygon[2][0] = e.x, e.x
				} else {
					c.Polygon = []Point{{left, top}, {e.x, top}, {e.x, bottom}, {left, bottom}}
					band = append(band, c)
				}
			}
		}
		left = e.x
		if e.delta == 0 {
			active[e.room] = !active[e.room]
		} else {
			fitted[e.room] += e.delta
		}
	}
	return band
}

// slabCells uses exact source coordinates. Never snap distant edges or
// interpolate floor across a gap that was not in any footprint.
func slabCells(plans []Plan) ([]SlabCell, error) {
	if len(plans) == 0 || !(plans[0].Scale >= .0001 && plans[0].Scale <= 1) {
		return nil, errInput
	}
	var edges []slabEdge
	var ys []int
	for i, p := range plans {
		if p.Scale != plans[0].Scale || !simple(p.Outline) {
			return nil, errInput
		}
		for j, a := range p.Outline {
			b := p.Outline[(j+1)%len(p.Outline)]
			if a[0] != b[0] && a[1] != b[1] {
				// An angled singleton keeps its original floor. Splitting it
				// at a cabinet may require non-integral source coordinates.
				if len(plans) == 1 {
					return []SlabCell{{Polygon: slices.Clone(p.Outline), Rooms: []int{0}, Fitted: []int{}}}, nil
				}
				return nil, fmt.Errorf("%w: shared slabs require orthogonal outlines", errInput)
			}
			if a[0] == b[0] {
				edges = append(edges, slabEdge{a[0], min(a[1], b[1]), max(a[1], b[1]), i, 0})
				ys = append(ys, a[1], b[1])
			}
		}
		for _, f := range p.Furniture {
			if slabFitted(p, f) {
				edges = append(edges, slabEdge{f.A[0], f.A[1], f.B[1], i, 1}, slabEdge{f.B[0], f.A[1], f.B[1], i, -1})
				ys = append(ys, f.A[1], f.B[1])
			}
		}
	}
	slices.Sort(ys)
	ys = slices.Compact(ys)
	if len(ys) < 2 || len(ys)*len(edges)*len(plans) > 1<<25 {
		return nil, fmt.Errorf("%w: slab sweep size", errInput)
	}
	slices.SortFunc(edges, func(a, b slabEdge) int { return cmp.Compare(a.x, b.x) })
	var cells []SlabCell
	var previous map[int]int
	for i, top := range ys[:len(ys)-1] {
		bottom := ys[i+1]
		band := slabBand(edges, len(plans), top, bottom)
		// Merge vertically only when both ends and all owners agree.
		current := make(map[int]int, len(band))
		for _, c := range band {
			x := c.Polygon[0][0]
			if k, ok := previous[x]; ok && cells[k].Polygon[1][0] == c.Polygon[1][0] && c.sameOwners(cells[k]) {
				cells[k].Polygon[2][1], cells[k].Polygon[3][1] = bottom, bottom
				current[x] = k
				continue
			}
			current[x] = len(cells)
			cells = append(cells, c)
		}
		if len(cells) > 1<<14 {
			return nil, fmt.Errorf("%w: too many slab patches", errInput)
		}
		previous = current
	}
	return cells, nil
}

func (c SlabCell) sameOwners(other SlabCell) bool {
	return slices.Equal(c.Rooms, other.Rooms) && slices.Equal(c.Fitted, other.Fitted)
}

// floorSlab takes plans already validated by Build, one page at a time.
func (m *Mesh) floorSlab(plans []Plan) ([]SlabCell, error) {
	cells, err := slabCells(plans)
	if err != nil {
		return nil, err
	}
	m.part(Part{Kind: "floor"})
	for _, c := range cells {
		var area int64
		for i, p := range c.Polygon {
			area += planTurn(Point{}, p, c.Polygon[(i+1)%len(c.Polygon)])
		}
		if area < 0 {
			slices.Reverse(c.Polygon)
		}
		if err := m.floor(c.Polygon, plans[0].Scale); err != nil {
			return nil, err
		}
	}
	return cells, nil
}

// ZoneOwners attributes slab patches without moving their measured geometry.
// It takes the same plan order as floorSlab. A negative result preserves a
// disputed patch; plan order and area are never tie-breakers.
func ZoneOwners(cells []SlabCell, plans []Plan) []int {
	owners := make([]int, len(cells))
	for i, c := range cells {
		owners[i] = -1
		switch {
		case len(c.Fitted) == 1:
			// A fitted recess may extend the floor, but its measurement
			// cannot reassign a neighbour's exclusive space.
			if len(c.Rooms) == 0 || slices.Contains(c.Rooms, c.Fitted[0]) {
				owners[i] = c.Fitted[0]
			}
		case len(c.Fitted) > 1:
			continue
		case len(c.Rooms) == 1:
			owners[i] = c.Rooms[0]
		case len(c.Rooms) == 2 && len(c.Polygon) == 4:
			var supported [2]bool
			for axis := 0; axis < 2; axis++ {
				for j, r := range c.Rooms {
					other := c.Rooms[1-j]
					a, left := zoneEdge(plans[r], c.Polygon, axis, false)
					b, right := zoneEdge(plans[other], c.Polygon, axis, true)
					if a && b {
						supported[j] = supported[j] || left
						supported[1-j] = supported[1-j] || right
					}
				}
			}
			if supported[0] != supported[1] {
				owners[i] = c.Rooms[slices.Index(supported[:], true)]
			}
		}
	}
	return owners
}

// A competing split must explicitly span this side of the overlap. A cabinet
// supports it only if its end continues the split outward from a corner, on
// the room's side. A cabinet front running along the overlap is not an end.
func zoneEdge(p Plan, poly []Point, axis int, high bool) (open, supported bool) {
	dir := 1 - axis
	n, lo, hi := poly[0][axis], poly[0][dir], poly[2][dir]
	if high {
		n = poly[2][axis]
	}
	for _, cut := range p.Cuts {
		if cut.Kind != "open" || cut.A[axis] != cut.B[axis] {
			continue
		}
		gap := max(0, min(cut.A[dir], cut.B[dir])-lo, hi-max(cut.A[dir], cut.B[dir]))
		if math.Hypot(float64(cut.A[axis]-n), float64(gap))*p.Scale > .03+1e-9 {
			continue
		}
		open = true
		for _, f := range p.Furniture {
			if f.Kind != "wardrobe" && f.Kind != "cabinet" && f.Kind != "counter" {
				continue
			}
			end := f.A[axis]
			if high {
				end = f.B[axis]
			}
			d := min(math.Abs(float64(f.B[dir]-lo)), math.Abs(float64(f.A[dir]-hi)))
			if math.Hypot(float64(end-cut.A[axis]), d)*p.Scale <= .03+1e-9 && math.Hypot(float64(end-n), d)*p.Scale <= .03+1e-9 {
				return true, true
			}
		}
	}
	return open, false
}

// FittedCrossesWall reports a measured cabinet spanning both faces of a
// solid shared wall. Contact and intrusion into the reveal alone do not prove
// the unit crossed into the neighbour. Do not infer an unmeasured back face.
func FittedCrossesWall(f Part, wall Component) bool {
	if !isFitted(f.Kind) || wall.Kind != "wall" || wall.Opposite == nil || wall.Opposite.Kind != "wall" {
		return false
	}
	a, b := segment(wall.Part, 0), segment(*wall.Opposite, 0)
	if a.axis < 0 || a.axis != b.axis || a.sign == b.sign {
		return false
	}
	normal := 1 - a.axis
	return f.A[normal] < min(a.at, b.at) && f.B[normal] > max(a.at, b.at) &&
		max(a.low, b.low, f.A[a.axis]) < min(a.high, b.high, f.B[a.axis])
}

// AddLanding intersects two independent common-area readings and subtracts
// all room and fitted regions. This does not invent walls or a new room.
func (m *Scene) AddLanding(spaces []Space, a, b []Point) error {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	if len(spaces) != len(m.Rooms) || len(spaces) == 0 || len(m.Landing) != 0 {
		return errInput
	}
	s := spaces[0].Plan.Scale
	plans := []Plan{{Outline: a, Scale: s}, {Outline: b, Scale: s}}
	for _, poly := range m.Retained {
		plans = append(plans, Plan{Outline: poly, Scale: s})
	}
	for _, r := range spaces {
		plans = append(plans, r.Plan)
	}
	cells, err := slabCells(plans)
	if err != nil {
		return err
	}
	for _, c := range cells {
		if len(c.Fitted) > 0 || len(c.Rooms) != 2 || c.Rooms[0] != 0 || c.Rooms[1] != 1 {
			continue
		}
		if len(m.Landing) == 0 {
			m.Mesh.part(Part{Kind: "landing"})
		}
		if err := m.Mesh.floor(c.Polygon, s); err != nil {
			return err
		}
		m.Landing = append(m.Landing, c.Polygon)
	}
	return nil
}
