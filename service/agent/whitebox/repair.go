package whitebox

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
)

// Change is a local proposal produced from independent source observations.
// No alternate plan, score, executable instructions or camera is accepted.
type Change struct {
	Room   string `json:"room"`
	Action string `json:"action"`
	From   Part   `json:"from"`
	To     Part   `json:"to"`
}
type Decision struct {
	Change
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason"`
}

func (b *builder) interior(id string, p Plan) error {
	for _, f := range p.interior {
		if !b.clearDoor(p, f) {
			return errInput
		}
		if err := b.Mesh.boundaryDepth(f.A, f.B, []Part{f}, p, .075); err != nil {
			return err
		}
		b.record(Component{Part: f, Rooms: []string{id}, Index: len(b.Mesh.Parts), Depth: .075})
	}
	return nil
}

func jambPair(p Plan, door Part) bool {
	d := segment(door, 0)
	if door.Kind != "door" || door.Back != "" || d.axis < 0 || float64(d.high-d.low)*p.Scale < .4 || float64(d.high-d.low)*p.Scale > 2.5 {
		return false
	}
	before, after := false, false
	for _, f := range p.Furniture {
		if f.Kind != "partition" || d.at < f.A[1-d.axis] || d.at > f.B[1-d.axis] {
			continue
		}
		if f.B[d.axis] == d.low {
			before = true
		}
		if f.A[d.axis] == d.high {
			after = true
		}
	}
	for _, e := range edgesOf(p, 0) {
		if e.axis == d.axis && e.at == d.at && max(d.low, e.low) < min(d.high, e.high) {
			return false
		}
	}
	for _, q := range p.interior {
		e := segment(q, 0)
		if e.axis == d.axis && math.Abs(float64(e.at-d.at))*p.Scale <= .12 && max(d.low, e.low) < min(d.high, e.high) {
			return false
		}
	}
	return before && after
}

// Relocate a full virtual edge and trim only its incident edges. A physical
// opening cannot be dragged along with the boundary. Return a validated copy.
func moveZone(p *Plan, old, new Part) bool {
	if old.Kind != "open" || new.Kind != "open" {
		return false
	}
	a, b := segment(old, 0), segment(new, 0)
	if a.axis < 0 || a.axis != b.axis || a.low != b.low || a.high != b.high || a.sign != b.sign || math.Abs(float64(b.at-a.at))*p.Scale > 1.0 {
		return false
	}
	connected := false
	for j, q := range p.Outline {
		other := p.Outline[(j+1)%len(p.Outline)]
		if q == old.A && other == old.B || q == old.B && other == old.A {
			connected = true
		}
	}
	if !connected {
		return false
	}
	shift := func(x Point) Point {
		if x == old.A {
			return new.A
		}
		if x == old.B {
			return new.B
		}
		return x
	}
	var poly []Point
	for _, v := range p.Outline {
		poly = append(poly, shift(v))
	}
	poly = slices.Compact(poly)
	if len(poly) > 1 && poly[0] == poly[len(poly)-1] {
		poly = poly[:len(poly)-1]
	}
	var cuts []Part
	for _, c := range p.Cuts {
		a, b := shift(c.A), shift(c.B)
		if (a != c.A || b != c.B) && c.Kind != "open" {
			return false
		}
		c.A, c.B = a, b
		if a != b {
			cuts = append(cuts, c)
		}
	}
	p.Outline, p.Cuts = poly, cuts
	return true
}

func reveal(p *Plan, i int, to Part) bool {
	from := p.Cuts[i]
	a, b := segment(from, 0), segment(to, 0)
	if a.axis < 0 || a.axis != b.axis || a.sign != b.sign || a.low != b.low || a.high != b.high || a.Kind != "window" || b.Kind != "window" || math.Abs(float64(a.at-b.at))*p.Scale > .35 {
		return false
	}
	for j, q := range p.Outline {
		r := p.Outline[(j+1)%len(p.Outline)]
		if !between(q, r, a.A) || !between(q, r, a.B) {
			continue
		}
		start, end := a.A, a.B
		near, far := b.A, b.B
		if (q[a.axis] < r[a.axis]) != (start[a.axis] < end[a.axis]) {
			start, end = end, start
			near, far = far, near
		}
		poly := slices.Clone(p.Outline[:j])
		if q != start {
			poly = append(poly, q, start)
		}
		poly = append(poly, near, far)
		if r != end {
			poly = append(poly, end)
		}
		if r == end && j == len(p.Outline)-1 {
			poly = poly[1:]
		} else if r == end {
			j++
		}
		p.Outline = append(poly, p.Outline[j+1:]...)
		p.Cuts[i] = to
		return true
	}
	return false
}

func revised(p Plan, c Change) (Plan, bool) {
	if c.To.A == c.To.B || !valid(c.To.A) || !valid(c.To.B) || c.To == c.From {
		return p, false
	}
	if c.Action == "internal" {
		if c.From != (Part{}) || !jambPair(p, c.To) {
			return p, false
		}
		p.interior = append(slices.Clone(p.interior), c.To)
		return p, true
	}
	if c.Action == "round" {
		q := c.From
		q.Kind = "round"
		if c.From.Kind != "table" || !slices.Contains(p.Furniture, c.From) || q != c.To || slices.Contains(p.round, c.From) {
			return p, false
		}
		p.round = append(slices.Clone(p.round), c.From)
		return p, true
	}
	i := slices.Index(p.Cuts, c.From)
	if i < 0 || c.To.Back != "" {
		return p, false
	}
	p.Cuts = slices.Clone(p.Cuts)
	switch c.Action {
	case "zone":
		if !moveZone(&p, c.From, c.To) {
			return p, false
		}
	case "reveal":
		if !reveal(&p, i, c.To) {
			return p, false
		}
	case "glazing":
		q := c.From
		q.Kind = "window"
		if c.From.Kind != "unknown" || q != c.To {
			return p, false
		}
		p.Cuts[i] = q
	default:
		return p, false
	}
	return p, true
}

func contested(s *Scene) int64 {
	var area int64
	for i, c := range s.Cells {
		if len(c.Rooms) < 2 && s.Owners[i] >= 0 {
			continue
		}
		for j, a := range c.Polygon {
			area += planTurn(Point{}, a, c.Polygon[(j+1)%len(c.Polygon)])
		}
	}
	return area
}

// A reveal shifts only the normal coordinate. Translate the old trim label
// by exactly that change. Both rooms, endpoint order, amounts clipped and the
// retained interval must otherwise match. No other warning is rewritten.
func movedTrim(w string, change Change) string {
	if change.Action != "reveal" || !strings.Contains(w, ": trimmed to shared interval ") {
		return w
	}
	a, b := change.From, change.To
	for range 2 {
		left := fmt.Sprintf("%s window %v-%v / ", change.Room, a.A, a.B)
		if rest, ok := strings.CutPrefix(w, left); ok {
			return fmt.Sprintf("%s window %v-%v / ", change.Room, b.A, b.B) + rest
		}
		right := fmt.Sprintf(" / %s %v-%v: trimmed to shared interval ", change.Room, a.A, a.B)
		if prefix, end, ok := strings.Cut(w, right); ok {
			return prefix + fmt.Sprintf(" / %s %v-%v: trimmed to shared interval ", change.Room, b.A, b.B) + end
		}
		a.A, a.B, b.A, b.B = a.B, a.A, b.B, b.A
	}
	return w
}
func preservesScene(before, after *Scene, change Change) bool {
	if contested(after) > contested(before) {
		return false
	}
	// Preserve connection multiplicity, including two doors between one pair.
	counts := map[[4]string]int{}
	for i, scene := range []*Scene{after, before} {
		for _, l := range scene.Links {
			key := [4]string{l.Rooms[0], l.Rooms[1], l.Kind, fmt.Sprint(l.Passage)}
			counts[key] += 1 - i*2
			if counts[key] < 0 {
				return false
			}
		}
	}
	warnings := map[string]int{}
	for _, w := range before.Warnings {
		warnings[movedTrim(w, change)]++
	}
	for _, w := range after.Warnings {
		warnings[w]--
		if warnings[w] < 0 {
			return false
		}
	}
	return true
}

// Repair rebuilds the entire page after each local edit. The original inputs
// are never mutated. Reject only the failed step, retaining earlier valid edits.
func Repair(ctx context.Context, page string, spaces []Space, changes []Change) (*Scene, []Space, []Decision, error) {
	if ctx == nil || len(changes) > 128 {
		return nil, nil, nil, errInput
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	sc, err := Assemble(page, spaces)
	if err != nil {
		return nil, nil, nil, err
	}
	current := slices.Clone(spaces)
	var decisions []Decision
	var released []Plan
	for _, c := range changes {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		k := slices.IndexFunc(current, func(s Space) bool { return s.ID == c.Room })
		if k < 0 {
			return nil, nil, nil, errInput
		}
		d := Decision{Change: c, Reason: "unsupported_edit"}
		if next, ok := revised(current[k].Plan, c); ok {
			test := slices.Clone(current)
			test[k].Plan = next
			trial, e := Assemble(page, test)
			switch {
			case e != nil:
				d.Reason = "geometry_invalid"
			case !keepsFootprints(current[k].Plan, next):
				d.Reason = "fixture_clipped"
			case !preservesScene(sc, trial, c):
				d.Reason = "overlap_or_topology"
			default:
				if c.Action == "zone" {
					released = append(released, Plan{Outline: []Point{c.From.A, c.From.B, c.To.B, c.To.A}, Scale: next.Scale})
				}
				d.Accepted = true
				d.Reason = "rebuilt"
				sc = trial
				current = test
			}
		}
		decisions = append(decisions, d)
	}
	if len(released) > 0 {
		if err := sc.keepGround(spaces, current, released); err != nil {
			return nil, nil, nil, err
		}
	}
	return sc, current, decisions, nil
}

// An open boundary divides uses, not concrete. The portion swept by a
// virtual edge retains its old slab where no new room or fitted unit claims
// it. Keep these patches out of the ownership and tripod search domains.
func (sc *Scene) keepGround(before, after []Space, strips []Plan) error {
	n := len(after)
	var layers []Plan
	for _, sp := range after {
		layers = append(layers, sp.Plan)
	}
	for _, sp := range before {
		layers = append(layers, Plan{Outline: sp.Plan.Outline, Scale: sp.Plan.Scale})
	}
	layers = append(layers, strips...)
	cells, err := slabCells(layers)
	if err != nil {
		return err
	}
	for _, c := range cells {
		// Sorted layer indices must contain an old outline AND a swept strip.
		if len(c.Fitted) != 0 || len(c.Rooms) < 2 || c.Rooms[0] < n || c.Rooms[0] >= 2*n || c.Rooms[len(c.Rooms)-1] < 2*n {
			continue
		}
		if len(sc.Retained) == 0 {
			sc.Mesh.part(Part{Kind: "retained"})
		}
		if err := sc.Mesh.floor(c.Polygon, layers[0].Scale); err != nil {
			return err
		}
		sc.Retained = append(sc.Retained, c.Polygon)
	}
	return nil
}
