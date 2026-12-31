package whitebox

import "math"

// A block is one existing box or vertical oval, in world metres. Refinement
// only rounds inside the block; its host, pose and silhouette limits stay put.
type furnitureBlock struct {
	lo, hi Vec
	oval   bool
}

func (b furnitureBlock) span(i int) float64 { return b.hi[i] - b.lo[i] }

func (b furnitureBlock) inset(x, y float64) furnitureBlock {
	b.lo[0] += x
	b.hi[0] -= x
	b.lo[1] += y
	b.hi[1] -= y
	return b
}

// Each rectangular strip in Mesh.OBJ is a complete six-sided box. Require
// eight corners and exactly two triangles on each side before replacing it.
func readFurnitureBlock(ff []Face, n int) (furnitureBlock, bool) {
	if len(ff) < n {
		return furnitureBlock{}, false
	}
	b := furnitureBlock{lo: ff[0].A, hi: ff[0].A, oval: n == 92}
	for _, f := range ff[:n] {
		for _, p := range [...]Vec{f.A, f.B, f.C} {
			for k, x := range p {
				b.lo[k] = min(b.lo[k], x)
				b.hi[k] = max(b.hi[k], x)
			}
		}
	}
	if !(min(b.span(0), b.span(1), b.span(2)) > .0001) {
		return b, false
	}
	var sides [6]int
	var corners [8]bool
	var caps [2]int
	for _, f := range ff[:n] {
		for _, p := range [...]Vec{f.A, f.B, f.C} {
			if b.oval {
				u := 2*(p[0]-b.lo[0])/b.span(0) - 1
				v := 2*(p[1]-b.lo[1])/b.span(1) - 1
				if (p[2] != b.lo[2] && p[2] != b.hi[2]) || math.Abs(u*u+v*v-1) > .0004 {
					return b, false
				}
				continue
			}
			idx := 0
			for k, x := range p {
				if x == b.hi[k] {
					idx |= 1 << k
				} else if x != b.lo[k] {
					return b, false
				}
			}
			corners[idx] = true
		}
		if b.oval {
			if f.A[2] == f.B[2] && f.B[2] == f.C[2] {
				if f.A[2] == b.lo[2] {
					caps[0]++
				} else {
					caps[1]++
				}
			}
			continue
		}
		for k := range 3 {
			if f.A[k] == f.B[k] && f.B[k] == f.C[k] {
				if f.A[k] == b.lo[k] {
					sides[2*k]++
				} else {
					sides[2*k+1]++
				}
			}
		}
	}
	if b.oval {
		return b, caps == [2]int{22, 22}
	}
	return b, sides == [6]int{2, 2, 2, 2, 2, 2} && corners == [8]bool{true, true, true, true, true, true, true, true}
}

type furnitureMesh struct {
	id    int
	tone  uint8
	faces []Face
}

func (m *furnitureMesh) tri(a, b, c Vec) {
	m.faces = append(m.faces, Face{a, b, c, m.id, m.tone})
}

func (m *furnitureMesh) join(first, second []Vec) {
	for i, a := range first {
		j := (i + 1) % len(first)
		m.tri(a, first[j], second[j])
		m.tri(a, second[j], second[i])
	}
}

func (m *furnitureMesh) cap(r []Vec, b furnitureBlock, z float64, upper bool) {
	center := Vec{(b.lo[0] + b.hi[0]) / 2, (b.lo[1] + b.hi[1]) / 2, z}
	for i, a := range r {
		next := r[(i+1)%len(r)]
		if upper {
			m.tri(a, next, center)
		} else {
			m.tri(next, a, center)
		}
	}
}

// All rings run counterclockwise. Matching sample counts allow a watertight
// transition from the outside of a basin into the inner recess.
func (b furnitureBlock) ring(z, radius float64, steps int) []Vec {
	out := make([]Vec, 0, 4*(steps+1))
	if b.oval {
		for i := range cap(out) {
			s, c := math.Sincos(2 * math.Pi * float64(i) / float64(cap(out)))
			out = append(out, Vec{b.lo[0] + .5*(1+c)*b.span(0), b.lo[1] + .5*(1+s)*b.span(1), z})
		}
		return out
	}
	radius = min(radius, .48*min(b.span(0), b.span(1)))
	for k, center := range [][2]float64{
		{b.hi[0] - radius, b.hi[1] - radius}, {b.lo[0] + radius, b.hi[1] - radius},
		{b.lo[0] + radius, b.lo[1] + radius}, {b.hi[0] - radius, b.lo[1] + radius},
	} {
		for j := 0; j <= steps; j++ {
			s, c := math.Sincos((float64(k) + float64(j)/float64(steps)) * math.Pi / 2)
			out = append(out, Vec{center[0] + radius*c, center[1] + radius*s, z})
		}
	}
	return out
}

func (m *furnitureMesh) rounded(b furnitureBlock, radius, bevel float64, steps int) {
	radius = min(radius, .46*min(b.span(0), b.span(1)))
	bevel = min(bevel, .72*radius, .43*b.span(2))
	var previous []Vec
	for _, row := range [][2]float64{{1, 0}, {.293, .293}, {0, 1}, {0, -1}, {.293, -.293}, {1, 0}} {
		z := b.lo[2] + bevel*row[1]
		if row[1] < 0 || (row[1] == 0 && previous != nil) {
			z = b.hi[2] + bevel*row[1]
		}
		d := row[0] * bevel
		r := b.inset(d, d).ring(z, radius-d, steps)
		if previous == nil {
			m.cap(r, b, z, false)
		} else {
			m.join(previous, r)
		}
		previous = r
	}
	m.cap(previous, b, b.hi[2], true)
}

// A metrical profile is swept over an existing footprint. Each pair is
// normalized height and width. The stitched edges separate the two faces of
// a cushion; smaller inward rings let its top roll towards the crown.
func (m *furnitureMesh) loft(b furnitureBlock, radius float64, steps int, profile [][2]float64) {
	var previous []Vec
	for _, row := range profile {
		d := (1 - row[1]) * .5
		z := b.lo[2] + row[0]*b.span(2)
		r := b.inset(d*b.span(0), d*b.span(1)).ring(z, radius*row[1], steps)
		if !b.oval && steps >= 6 {
			// Sample the straight runs too; long triangles otherwise flatten
			// cloth folds across the centre of the bed.
			dense := make([]Vec, 0, len(r)+4*steps)
			for i, point := range r {
				dense = append(dense, point)
				if (i+1)%(steps+1) != 0 {
					continue
				}
				delta := subtract(r[(i+1)%len(r)], point)
				for j := 1; j <= steps; j++ {
					t := float64(j) / float64(steps+1)
					dense = append(dense, Vec{point[0] + delta[0]*t, point[1] + delta[1]*t, z})
				}
			}
			r = dense
		}
		if previous == nil {
			m.cap(r, b, b.lo[2], false)
		} else {
			m.join(previous, r)
		}
		previous = r
	}
	m.cap(previous, b, b.hi[2], true)
}

func (m *furnitureMesh) cushion(b furnitureBlock, pillow bool) {
	r := .17 * min(b.span(0), b.span(1))
	if pillow {
		m.loft(b, r, 6, [][2]float64{{0, .30}, {.04, .54}, {.12, .76}, {.23, .90}, {.39, .979}, {.48, .985}, {.5, 1}, {.52, .985}, {.62, .98}, {.74, .935}, {.83, .84}, {.91, .71}, {.97, .51}, {.995, .24}})
		return
	}
	m.loft(b, r, 4, [][2]float64{{0, .88}, {.06, .94}, {.17, .985}, {.29, 1}, {.34, .99}, {.39, 1}, {.70, 1}, {.84, .985}, {.93, .944}, {.97, .82}, {.996, .46}})
}

// Gently varying transverse folds on the original duvet. The top edge is
// rolled by the loft, while the mattress contact and extrema stay fixed.
func (m *furnitureMesh) duvet(b furnitureBlock) {
	start := len(m.faces)
	m.loft(b, .046, 7, [][2]float64{{0, .93}, {.08, .975}, {.28, .996}, {.45, 1}, {.65, .998}, {.79, .991}, {.90, .973}, {.95, .94}, {.96, .84}, {.96, .74}, {.96, .64}, {.96, .54}, {.96, .44}, {.96, .34}, {.96, .24}, {.96, .14}})
	for i := start; i < len(m.faces); i++ {
		f := &m.faces[i]
		for _, p := range []*Vec{&f.A, &f.B, &f.C} {
			t := (p[2] - b.lo[2]) / b.span(2)
			if t <= .4 || t >= 1-1e-8 {
				continue
			}
			x, y := p[0]-b.lo[0], p[1]-b.lo[1]
			fold := .5 + .3*math.Sin(12*x+3*math.Sin(3*y)) + .2*math.Sin(15*y+2*x)
			p[2] -= .16 * fold * (t - .4) * b.span(2)
		}
	}
}
