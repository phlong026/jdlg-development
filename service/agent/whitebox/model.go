// Package whitebox builds open-top, metric diagnostic meshes from measured
// floor plans. It does not infer missing elevations or approve construction.
package whitebox

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
)

type Point [2]int

// A and B are segment endpoints for openings, opposite corners for fixtures.
type Part struct {
	Kind string `json:"kind"`
	A    Point  `json:"a"`
	B    Point  `json:"b"`
	Back string `json:"back,omitempty"`
}

type Plan struct {
	interior, round []Part
	Outline         []Point
	Cuts, Furniture []Part
	Blockers        [][2]Point
	Scale, Height   float64
}

type Mesh struct {
	Parts  []Part
	Faces  []Face
	solids []prism
}
type prism struct {
	a, b                Vec
	left, right, z0, z1 float64
	kind                string
}

var errInput = errors.New("invalid white model geometry")

func planTurn(a, b, c Point) int64 {
	return int64(b[0]-a[0])*int64(c[1]-a[1]) - int64(b[1]-a[1])*int64(c[0]-a[0])
}
func between(a, b, p Point) bool {
	return planTurn(a, b, p) == 0 && min(a[0], b[0]) <= p[0] && p[0] <= max(a[0], b[0]) && min(a[1], b[1]) <= p[1] && p[1] <= max(a[1], b[1])
}
func valid(p Point) bool { return p[0] >= 0 && p[1] >= 0 && p[0] <= 100000 && p[1] <= 100000 }
func simple(poly []Point) bool {
	n := len(poly)
	if n < 3 || n > 64 || slices.ContainsFunc(poly, func(p Point) bool { return !valid(p) }) {
		return false
	}
	for i, a := range poly {
		b := poly[(i+1)%n]
		prev := poly[(i+n-1)%n]
		if a == b || between(a, b, prev) || between(prev, a, b) {
			return false
		}
		for j := i + 2; j < n; j++ {
			if i == 0 && j == n-1 {
				continue
			}
			c, d := poly[j], poly[(j+1)%n]
			if between(a, b, c) || between(a, b, d) || between(c, d, a) || between(c, d, b) ||
				(planTurn(a, b, c) > 0) != (planTurn(a, b, d) > 0) && (planTurn(c, d, a) > 0) != (planTurn(c, d, b) > 0) {
				return false
			}
		}
	}
	return true
}
func metric(p Point, s float64) Vec { return Vec{float64(p[0]) * s, float64(p[1]) * s, 0} }
func (m *Mesh) part(p Part)         { m.Parts = append(m.Parts, p) }
func (m *Mesh) tri(a, b, c Vec, tone uint8) {
	m.Faces = append(m.Faces, Face{A: a, B: b, C: c, ID: len(m.Parts), Tone: tone})
}
func (m *Mesh) quad(a, b, c, d Vec, tone uint8) { m.tri(a, b, c, tone); m.tri(a, c, d, tone) }

// Ear clipping keeps a re-entrant corner empty, including the notch in an L.
func (m *Mesh) floor(p []Point, s float64) error {
	p = slices.Clone(p)
	for len(p) > 2 {
		found := false
		for i, b := range p {
			a, c := p[(i+len(p)-1)%len(p)], p[(i+1)%len(p)]
			if planTurn(a, b, c) < 0 {
				continue
			}
			if planTurn(a, b, c) > 0 {
				if slices.ContainsFunc(p, func(q Point) bool {
					return q != a && q != b && q != c && planTurn(a, b, q) >= 0 && planTurn(b, c, q) >= 0 && planTurn(c, a, q) >= 0
				}) {
					continue
				}
				m.tri(metric(a, s), metric(b, s), metric(c, s), 211)
			}
			p = slices.Delete(p, i, i+1)
			found = true
			break
		}
		if !found {
			return errInput
		}
	}
	return nil
}

// Extrude an oriented strip, with signed offsets from the original inside face.
func (m *Mesh) strip(a, b Vec, left, right, z0, z1 float64, tone uint8) {
	dx, dy := b[0]-a[0], b[1]-a[1]
	l := math.Hypot(dx, dy)
	if l < 1e-6 || right-left < 1e-6 || z1-z0 < 1e-6 {
		return
	}
	kind := m.Parts[len(m.Parts)-1].Kind
	m.solids = append(m.solids, prism{a, b, left, right, z0, z1, kind})
	corner := func(p Vec, d float64) Vec { return Vec{p[0] - dy*d/l, p[1] + dx*d/l, z0} }
	base := [4]Vec{corner(a, left), corner(b, left), corner(b, right), corner(a, right)}
	top := base
	for i := range top {
		top[i][2] = z1
	}
	for i := range base {
		j := (i + 1) % 4
		m.quad(base[i], base[j], top[j], top[i], tone)
	}
	m.quad(base[3], base[2], base[1], base[0], tone)
	m.quad(top[0], top[1], top[2], top[3], tone)
}
func (s prism) contains(p Vec) bool {
	if p[2] < s.z0 || p[2] > s.z1 {
		return false
	}
	dx, dy := s.b[0]-s.a[0], s.b[1]-s.a[1]
	l := math.Hypot(dx, dy)
	x, y := p[0]-s.a[0], p[1]-s.a[1]
	d, t := (dx*y-dy*x)/l, (dx*x+dy*y)/l
	return d >= s.left-1e-8 && d <= s.right+1e-8 && t >= 0 && t <= l
}
func (m *Mesh) WallAt(p Vec) bool {
	return slices.ContainsFunc(m.solids, func(s prism) bool {
		return (s.kind == "wall" || s.kind == "partition" || s.kind == "column") && s.contains(p)
	})
}
func (m *Mesh) Intersects(p Vec) bool {
	return slices.ContainsFunc(m.solids, func(s prism) bool { return s.contains(p) })
}

func (m *Mesh) boundary(a, b Point, cuts []Part, p Plan) error {
	return m.boundaryDepth(a, b, cuts, p, .12)
}

func (m *Mesh) boundaryDepth(a, b Point, cuts []Part, p Plan, depth float64) error {
	dist := func(q Point) float64 { return math.Hypot(float64(q[0]-a[0]), float64(q[1]-a[1])) }
	slices.SortFunc(cuts, func(f, g Part) int {
		if dist(f.A) < dist(g.A) {
			return -1
		}
		if dist(f.A) > dist(g.A) {
			return 1
		}
		return 0
	})
	wall := func(x, y Point, low, high float64) {
		if x == y {
			return
		}
		m.part(Part{Kind: "wall", A: x, B: y})
		m.strip(metric(x, p.Scale), metric(y, p.Scale), -depth, 0, low, high, 240)
	}
	last := a
	for _, c := range cuts {
		if dist(c.A) < dist(last) || c.A == c.B {
			return errInput
		}
		wall(last, c.A, 0, p.Height)
		last = c.B
		switch c.Kind {
		case "open", "unknown":
			continue
		case "door", "window":
			x, y := metric(c.A, p.Scale), metric(c.B, p.Scale)
			l := math.Hypot(x[0]-y[0], x[1]-y[1])
			if l < .065 {
				return errInput
			}
			at := func(d float64) Vec { return Vec{x[0] + (y[0]-x[0])*d/l, x[1] + (y[1]-x[1])*d/l, 0} }
			sill, head := 0., math.Min(2.15, p.Height-.15)
			if c.Kind == "window" {
				sill = .85
				head = math.Min(2.35, p.Height-.1)
				wall(c.A, c.B, 0, sill)
			}
			wall(c.A, c.B, head, p.Height)
			m.part(c)
			// Only a frame for doors. An unmeasured door leaf would invent an obstruction.
			for _, t := range []float64{0, l - .028} {
				m.strip(at(t), at(t+.028), -depth-.001, .012, sill, head, 188)
			}
			m.strip(x, y, -depth, .013, head-.03, head, 187)
			if c.Kind == "window" {
				m.strip(x, y, -depth+.01, .042, sill, sill+.038, 196)
				m.strip(x, y, -.75*depth, -.75*depth+.005, sill+.038, head-.03, 254)
			}
		default:
			return errInput
		}
	}
	wall(last, b, 0, p.Height)
	return nil
}

// Build uses paper coordinates in metres so rooms on the same page retain
// a common origin. No gap is inferred from a room name or a target alone.
func Build(p Plan) (*Mesh, error) {
	if !simple(p.Outline) || !(p.Scale >= .0001 && p.Scale <= 1) || !(p.Height >= 2.2 && p.Height <= 10) || len(p.Cuts) > 128 || len(p.Furniture) > 128 || len(p.Blockers) > 64 {
		return nil, errInput
	}
	poly := slices.Clone(p.Outline)
	var area int64
	for i, a := range poly {
		area += planTurn(Point{}, a, poly[(i+1)%len(poly)])
	}
	if area == 0 {
		return nil, errInput
	}
	if area < 0 {
		slices.Reverse(poly)
	}
	m := &Mesh{}
	m.part(Part{Kind: "floor"})
	if err := m.floor(poly, p.Scale); err != nil {
		return nil, err
	}
	used := 0
	for i, a := range poly {
		b := poly[(i+1)%len(poly)]
		var cuts []Part
		for _, q := range p.Cuts {
			if !valid(q.A) || !valid(q.B) {
				return nil, errInput
			}
			if !between(a, b, q.A) || !between(a, b, q.B) {
				continue
			}
			if math.Hypot(float64(q.A[0]-a[0]), float64(q.A[1]-a[1])) > math.Hypot(float64(q.B[0]-a[0]), float64(q.B[1]-a[1])) {
				q.A, q.B = q.B, q.A
			}
			cuts = append(cuts, q)
			used++
		}
		if err := m.boundary(a, b, cuts, p); err != nil {
			return nil, err
		}
	}
	if used != len(p.Cuts) {
		return nil, fmt.Errorf("%w: cuts outside edge", errInput)
	}
	for _, line := range p.Blockers {
		if !valid(line[0]) || !valid(line[1]) || line[0] == line[1] {
			return nil, errInput
		}
		// A measured partition can also appear as a 2D sight blocker.
		if slices.ContainsFunc(p.Furniture, func(f Part) bool {
			inside := func(q Point) bool { return q[0] >= f.A[0] && q[0] <= f.B[0] && q[1] >= f.A[1] && q[1] <= f.B[1] }
			return f.Kind == "partition" && inside(line[0]) && inside(line[1])
		}) {
			continue
		}
		m.part(Part{Kind: "partition", A: line[0], B: line[1]})
		m.strip(metric(line[0], p.Scale), metric(line[1], p.Scale), -.026, .026, 0, math.Min(p.Height, 2.1), 220)
	}
	for _, f := range p.Furniture {
		if !valid(f.A) || !valid(f.B) || f.B[0] <= f.A[0] || f.B[1] <= f.A[1] || !slices.Contains([]string{"a", "b", "c", "d", "m"}, f.Back) {
			return nil, errInput
		}
		if !belongs(f, poly, p.Scale) {
			return nil, fmt.Errorf("%w: detached %s", errInput, f.Kind)
		}
		m.part(f)
		if !m.fixture(f, p) {
			return nil, fmt.Errorf("%w: unsupported fixture %q", errInput, f.Kind)
		}
	}
	return m, nil
}

// OBJ is right handed, Z up, Y toward the top of the source sheet.
func (m *Mesh) OBJ(w io.Writer) error {
	b := bufio.NewWriter(w)
	fmt.Fprintln(b, "# metres, Z up, Y toward sheet top, open ceiling, schematic heights")
	id := 0
	for i, f := range m.Faces {
		if id != f.ID {
			id = f.ID
			fmt.Fprintf(b, "g %s_%d\n", m.Parts[id-1].Kind, id)
		}
		for _, p := range []Vec{f.A, f.C, f.B} {
			fmt.Fprintf(b, "v %.6f %.6f %.6f\n", p[0], -p[1], p[2])
		}
		fmt.Fprintf(b, "f %d %d %d\n", i*3+1, i*3+2, i*3+3)
	}
	return b.Flush()
}

// A fitted unit can occupy a recess behind the inside-face survey. Permit
// a small drawing gap to that boundary, not an item elsewhere on the page.
func belongs(f Part, poly []Point, s float64) bool {
	cx, cy := float64(f.A[0]+f.B[0])/2, float64(f.A[1]+f.B[1])/2
	inside := false
	minX, maxX, minY, maxY := poly[0][0], poly[0][0], poly[0][1], poly[0][1]
	dist := math.Inf(1)
	for i, a := range poly {
		b := poly[(i+1)%len(poly)]
		minX, maxX, minY, maxY = min(minX, a[0]), max(maxX, a[0]), min(minY, a[1]), max(maxY, a[1])
		x, y, dx, dy := float64(a[0]), float64(a[1]), float64(b[0]-a[0]), float64(b[1]-a[1])
		if (y > cy) != (float64(b[1]) > cy) && cx < x+(cy-y)*dx/dy {
			inside = !inside
		}
		t := min(1., max(0., ((cx-x)*dx+(cy-y)*dy)/(dx*dx+dy*dy)))
		dist = min(dist, math.Hypot(cx-x-t*dx, cy-y-t*dy))
	}
	margin := .12
	if slices.Contains([]string{"wardrobe", "cabinet", "partition", "column", "counter"}, f.Kind) {
		margin = 1.0
	}
	return (inside || dist*s <= margin) && float64(max(minX-f.A[0], minY-f.A[1], f.B[0]-maxX, f.B[1]-maxY))*s <= margin
}
