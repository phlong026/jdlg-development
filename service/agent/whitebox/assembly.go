package whitebox

import (
	"cmp"
	"fmt"
	"math"
	"slices"
)

// Space is a measured region on a single sheet. Space order is immaterial.
type Space struct {
	ID   string
	Plan Plan
}

// Index is the triangle-mask ID, not the ordinal of a room-local object.
// Lines without a physical surface have no mask and cannot hide a target.
type Component struct {
	Part
	ID       string   `json:"id"`
	Rooms    []string `json:"rooms"`
	Index    int      `json:"index"`
	Depth    float64  `json:"depth_m,omitempty"`
	Opposite *Part    `json:"opposite,omitempty"`
}
type Link struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Rooms   []string `json:"rooms"`
	Passage bool     `json:"passage"`
}
type Scene struct {
	Retained   [][]Point   `json:"retained,omitempty"`
	Landing    [][]Point   `json:"landing"`
	Mesh       *Mesh       `json:"-"`
	Rooms      []string    `json:"rooms"`
	Cells      []SlabCell  `json:"cells"`
	Owners     []int       `json:"owners"`
	Components []Component `json:"components"`
	Links      []Link      `json:"links"`
	Warnings   []string    `json:"warnings"`
}

// Outline walks clockwise on paper. sign is the direction of the OUTSIDE
// across the constant axis. This distinguishes facing walls from parallel
// outlines on opposite ends of the same room.
type edge struct {
	unpaired bool
	Part
	room, axis, sign, at, low, high int
}

func segment(p Part, room int) edge {
	e := edge{Part: p, room: room, axis: 0, sign: -1}
	if p.A[0] == p.B[0] {
		e.axis = 1
		e.sign = 1
	}
	if p.A[0] != p.B[0] && p.A[1] != p.B[1] {
		e.axis = -1
		return e
	}
	e.at = p.A[1-e.axis]
	e.low, e.high = p.A[e.axis], p.B[e.axis]
	if e.low > e.high {
		e.low, e.high = e.high, e.low
		e.sign = -e.sign
	}
	return e
}

func edgesOf(p Plan, room int) []edge {
	poly := slices.Clone(p.Outline)
	var area int64
	for i, q := range poly {
		area += planTurn(Point{}, q, poly[(i+1)%len(poly)])
	}
	if area < 0 {
		slices.Reverse(poly)
	}
	var out []edge
	for i, a := range poly {
		b := poly[(i+1)%len(poly)]
		var cuts []Part
		dist := func(q Point) int { return (q[0]-a[0])*(b[0]-a[0]) + (q[1]-a[1])*(b[1]-a[1]) }
		for _, c := range p.Cuts {
			if between(a, b, c.A) && between(a, b, c.B) {
				if dist(c.A) > dist(c.B) {
					c.A, c.B = c.B, c.A
				}
				if c.Kind == "open" {
					c.Kind = "virtual"
				}
				cuts = append(cuts, c)
			}
		}
		slices.SortFunc(cuts, func(a, b Part) int { return cmp.Compare(dist(a.A), dist(b.A)) })
		start := a
		for _, c := range cuts {
			if start != c.A {
				out = append(out, segment(Part{Kind: "wall", A: start, B: c.A}, room))
			}
			out = append(out, segment(c, room))
			start = c.B
		}
		if start != b {
			out = append(out, segment(Part{Kind: "wall", A: start, B: b}, room))
		}
	}
	return out
}

func (e edge) interval(lo, hi int) edge {
	if e.A[e.axis] > e.B[e.axis] {
		e.A[e.axis], e.B[e.axis] = hi, lo
	} else {
		e.A[e.axis], e.B[e.axis] = lo, hi
	}
	e.low, e.high = lo, hi
	return e
}

func touchRange(e edge, f Part, s float64) bool {
	i := 1 - e.axis
	return float64(max(0, f.A[i]-e.at, e.at-f.B[i]))*s <= .03+1e-9
}

func isFitted(k string) bool { return k == "cabinet" || k == "wardrobe" || k == "counter" }

// Split long shared walls and soft boundaries before matching. Keep openings
// atomic: two adjacent narrow doors cannot stand in for a wide one.
func fragments(edges []edge, furniture []Part, s float64) ([]edge, error) {
	var out []edge
	if len(edges) > 2048 || len(furniture) > 2048 {
		return nil, errInput
	}
	for _, e := range edges {
		if e.axis < 0 || (e.Kind != "wall" && e.Kind != "virtual") {
			out = append(out, e)
			continue
		}
		marks := []int{e.low, e.high}
		mark := func(t int) {
			if t > e.low && t < e.high {
				marks = append(marks, t)
			}
		}
		for _, q := range edges {
			if e.room == q.room || q.axis != e.axis || e.Kind != q.Kind {
				continue
			}
			limit := .30
			if e.Kind == "virtual" {
				limit = .03
			}
			if math.Abs(float64(e.at-q.at))*s <= limit+1e-9 {
				mark(q.low)
				mark(q.high)
			}
		}
		if e.Kind == "virtual" {
			for _, f := range furniture {
				if (isFitted(f.Kind) || f.Kind == "partition" || f.Kind == "column") && touchRange(e, f, s) {
					mark(f.A[e.axis])
					mark(f.B[e.axis])
				}
			}
		}
		slices.Sort(marks)
		marks = slices.Compact(marks)
		for i, lo := range marks[:len(marks)-1] {
			x := e.interval(lo, marks[i+1])
			if x.Kind == "virtual" {
				for _, f := range furniture {
					if !touchRange(x, f, s) || f.A[x.axis] > x.low || f.B[x.axis] < x.high {
						continue
					}
					switch {
					case isFitted(f.Kind):
						x.Kind = "cabinet_edge"
					case f.Kind == "column" || f.Kind == "partition":
						x.Kind = "partition_edge"
					}
				}
			}
			out = append(out, x)
			if len(out) > 4096 {
				return nil, fmt.Errorf("%w: too many boundary sections", errInput)
			}
		}
	}
	return out, nil
}

func (a edge) pair(b edge, s float64) bool {
	if a.unpaired || b.unpaired || a.axis < 0 || a.axis != b.axis || a.room == b.room || a.Kind != b.Kind || a.Kind == "unknown" {
		return false
	}
	// A coincident wall can also be reported twice from the same side.
	if a.sign == b.sign {
		return a.at == b.at && a.low == b.low && a.high == b.high && a.Kind == "wall"
	}
	d := float64((b.at-a.at)*a.sign) * s
	drift := max(math.Abs(float64(a.low-b.low)), math.Abs(float64(a.high-b.high))) * s
	switch a.Kind {
	case "door", "window":
		// Two-sided door jambs, or a deeper window reveal. Never match across
		// the interior or with a disjoint aperture.
		limit := .30
		if a.Kind == "window" {
			limit = .45
		}
		return d >= 0 && d <= limit && drift <= .08 && max(a.low, b.low) < min(a.high, b.high)
	case "wall":
		return d >= 0 && d <= .30 && drift == 0
	case "virtual":
		return math.Abs(d) <= .03+1e-9 && drift == 0
	}
	return false
}

func candidates(edges []edge, s float64) []int {
	partner := make([]int, len(edges))
	for i, a := range edges {
		partner[i] = -1
		for j, b := range edges {
			if !a.pair(b, s) {
				continue
			}
			if partner[i] >= 0 {
				partner[i] = -2
				break
			}
			partner[i] = j
		}
	}
	return partner
}

type builder struct {
	*Scene
	page string
	seq  map[string]int
}

func (b *builder) record(c Component) {
	prefix := map[string]string{"wall": "W", "door": "D", "window": "G", "virtual": "V", "cabinet_edge": "C", "unknown": "U", "partition_edge": "E"}[c.Kind]
	if prefix == "" {
		prefix = "F"
	}
	b.seq[prefix]++
	c.ID = fmt.Sprintf("%s-%s%02d", b.page, prefix, b.seq[prefix])
	b.Components = append(b.Components, c)
	if len(c.Rooms) == 2 && (c.Kind == "door" || c.Kind == "window" || c.Kind == "virtual") {
		b.Links = append(b.Links, Link{c.ID, c.Kind, c.Rooms, c.Kind != "window"})
	}
}

func (b *builder) buildEdges(edges []edge, p Plan) error {
	partner := candidates(edges, p.Scale)
	m := b.Mesh
	for i, e := range edges {
		c := Component{Part: e.Part, Rooms: []string{b.Rooms[e.room]}}
		thickness := .12
		j := partner[i]
		if j >= 0 && partner[j] == i {
			if j < i {
				continue
			}
			q := edges[j]
			c.Opposite = &q.Part
			c.Rooms = append(c.Rooms, b.Rooms[q.room])
			if e.at != q.at && e.Kind != "virtual" {
				thickness = math.Abs(float64(e.at-q.at)) * p.Scale
			}
		} else if j != -1 {
			b.Warnings = append(b.Warnings, fmt.Sprintf("%s %s %v: ambiguous opposite", c.Rooms[0], e.Kind, e.A))
		}
		switch e.Kind {
		case "wall", "door", "window":
			var cuts []Part
			if e.Kind != "wall" {
				cuts = []Part{e.Part}
			}
			if err := m.boundaryDepth(e.A, e.B, cuts, p, thickness); err != nil {
				return err
			}
			c.Index = len(m.Parts)
			c.Depth = thickness
			if c.Kind == "door" && c.Opposite != nil && e.at != edges[j].at {
				// Bridge the wall reveal only. This is not part of either room area.
				m.part(Part{Kind: "threshold", A: e.A, B: e.B})
				m.strip(metric(e.A, p.Scale), metric(e.B, p.Scale), -thickness, 0, -.01, 0, 211)
			}
		}
		b.record(c)
	}
	return nil
}

// Assemble is page-local. Only the model reading is accepted here, never the
// independent survey or an image-dependent choice of a more visible target.
func Assemble(page string, spaces []Space) (*Scene, error) {
	if page == "" || len(spaces) == 0 || len(spaces) > 128 {
		return nil, errInput
	}
	spaces = slices.Clone(spaces)
	slices.SortFunc(spaces, func(a, b Space) int { return cmp.Compare(a.ID, b.ID) })
	b := builder{Scene: &Scene{Mesh: &Mesh{}, Links: []Link{}, Warnings: []string{}}, page: page, seq: map[string]int{}}
	var plans []Plan
	var edges []edge
	var furniture []Part
	objects := map[Part][]string{}
	var order []Part
	for i, r := range spaces {
		p := r.Plan
		if r.ID == "" || i > 0 && r.ID == spaces[i-1].ID || p.Scale != spaces[0].Plan.Scale || p.Height != spaces[0].Plan.Height {
			return nil, errInput
		}
		check, err := Build(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.ID, err)
		}
		plans = append(plans, p)
		b.Rooms = append(b.Rooms, r.ID)
		edges = append(edges, edgesOf(p, i)...)
		for _, f := range check.Parts {
			if f.Back == "" && f.Kind != "partition" {
				continue
			}
			if f.Back == "" && slices.ContainsFunc(p.Furniture, func(q Part) bool {
				if q.Kind != "partition" {
					return false
				}
				// Sight blockers can be a second reading of the same thin screen.
				near := func(x Point) bool {
					return float64(max(q.A[0]-x[0], x[0]-q.B[0], q.A[1]-x[1], x[1]-q.B[1]))*p.Scale <= .03
				}
				return near(f.A) && near(f.B)
			}) {
				continue
			}
			if len(objects[f]) == 0 {
				order = append(order, f)
				if f.Back != "" {
					furniture = append(furniture, f)
				}
			}
			if !slices.Contains(objects[f], r.ID) {
				objects[f] = append(objects[f], r.ID)
			}
		}
	}
	cells, err := b.Mesh.floorSlab(plans)
	if err != nil {
		return nil, err
	}
	b.Cells = cells
	b.Owners = ZoneOwners(cells, plans)
	p := plans[0]
	p.Furniture = furniture
	p.round = nil
	for _, space := range spaces {
		p.round = append(p.round, space.Plan.round...)
	}
	edges = realignOpen(edges, b.Cells, b.Owners)
	edges, apertureNotes := reconcileApertures(edges, b.Rooms, p.Scale)
	b.Warnings = append(b.Warnings, apertureNotes...)
	parts, err := fragments(edges, furniture, p.Scale)
	if err != nil {
		return nil, err
	}
	if err = b.buildEdges(parts, p); err != nil {
		return nil, err
	}
	for _, f := range order {
		if isFitted(f.Kind) {
			for _, wall := range b.Components {
				if FittedCrossesWall(f, wall) {
					b.Warnings = append(b.Warnings, fmt.Sprintf("%s: %s %v crosses shared wall", wall.ID, f.Kind, f.A))
				}
			}
		}
		b.Mesh.part(f)
		if f.Back == "" {
			b.Mesh.strip(metric(f.A, p.Scale), metric(f.B, p.Scale), -.026, .026, 0, math.Min(p.Height, 2.1), 220)
		} else if !b.Mesh.fixture(f, p) {
			return nil, errInput
		}
		b.record(Component{Part: f, Rooms: objects[f], Index: len(b.Mesh.Parts)})
		if len(b.Mesh.Faces) > 1<<17 {
			return nil, fmt.Errorf("%w: floor triangle limit", errInput)
		}
	}
	for _, space := range spaces {
		if err := b.interior(space.ID, space.Plan); err != nil {
			return nil, err
		}
	}
	b.checkPassages(p.Scale)
	return b.Scene, nil
}

// realignOpen applies only to overlapping virtual edges. The two readings
// remain in the delivery plan. Move the losing edge over the resolved patch
// only, never across an exterior gap or an unresolved cell.
func realignOpen(edges []edge, cells []SlabCell, owners []int) []edge {
	for i, c := range cells {
		if len(c.Rooms) != 2 || len(c.Fitted) > 0 || owners[i] < 0 || len(c.Polygon) != 4 {
			continue
		}
		win := owners[i]
		lose := c.Rooms[0] + c.Rooms[1] - win
		for _, a := range edges {
			if a.room != win || a.Kind != "virtual" || a.axis < 0 {
				continue
			}
			lo, hi := c.Polygon[0][a.axis], c.Polygon[2][a.axis]
			x, y := c.Polygon[0][1-a.axis], c.Polygon[2][1-a.axis]
			if a.sign > 0 {
				x, y = y, x
			}
			if a.at != x || a.low > lo || a.high < hi {
				continue
			}
			for k, b := range edges {
				if b.room != lose || b.Kind != "virtual" || a.axis != b.axis || a.sign == b.sign || b.at != y || b.low > lo || b.high < hi {
					continue
				}
				if b.low < lo {
					edges = append(edges, b.interval(b.low, lo))
				}
				if hi < b.high {
					edges = append(edges, b.interval(hi, b.high))
				}
				t := b.interval(lo, hi)
				t.at = x
				t.A[1-a.axis] = x
				t.B[1-a.axis] = x
				edges[k] = t
				break
			}
		}
	}
	return edges
}

// A link describes adjacency. Test actual floor-level obstructions before
// classifying it as a possible passage, not a claim about clear widths or code.
func (b *builder) checkPassages(s float64) {
	components := map[string]Component{}
	for _, c := range b.Components {
		components[c.ID] = c
	}
	for i, l := range b.Links {
		if !l.Passage {
			continue
		}
		c := components[l.ID]
		e := segment(c.Part, 0)
		a, z := metric(e.A, s), metric(e.B, s)
		length := math.Abs(z[e.axis] - a[e.axis])
		depth := float64(c.Opposite.A[1-e.axis]-e.at) * s
		possible := false
		// Sample across both faces and the middle of the reveal. Do not count
		// edge slivers around an occluder as evidence of access.
		for j := 1; j <= 9 && !possible; j++ {
			pos := a
			pos[e.axis] += (z[e.axis] - a[e.axis]) * float64(j) / 10
			clear := length > .10
			for _, t := range []float64{0, .5, 1} {
				pos[1-e.axis] = a[1-e.axis] + depth*t
				for _, h := range []float64{.35, 1.4} {
					pos[2] = h
					if b.Mesh.Intersects(pos) {
						clear = false
						break
					}
				}
				if !clear {
					break
				}
			}
			possible = clear
		}
		if !possible {
			b.Links[i].Passage = false
			b.Warnings = append(b.Warnings, l.ID+": blocked or uncertain passage")
		}
	}
}
