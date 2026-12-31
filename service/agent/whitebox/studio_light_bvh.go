package whitebox

import (
	"context"
	"math"
)

// Secondary rays use the whole floor, including occluders outside the image.
// Store the plane and its dual basis so a hit needs only one division.
type studioTriangle struct {
	a, n, u, v Vec
	face       int
}

type studioBox struct{ lo, hi Vec }

func emptyStudioBox() studioBox {
	return studioBox{Vec{1e30, 1e30, 1e30}, Vec{-1e30, -1e30, -1e30}}
}

func (b *studioBox) include(other studioBox) {
	for i := range 3 {
		b.lo[i] = min(b.lo[i], other.lo[i])
		b.hi[i] = max(b.hi[i], other.hi[i])
	}
}

func (b studioBox) area() float64 {
	d := subtract(b.hi, b.lo)
	return d[0]*d[1] + d[1]*d[2] + d[2]*d[0]
}

type studioNode struct {
	studioBox
	first, end        int
	left, right, axis int
}

type studioBVH struct {
	nodes []studioNode
	tris  []studioTriangle
}

type studioPrimitive struct {
	box    studioBox
	center Vec
	tri    studioTriangle
}

func makeStudioBVH(ctx context.Context, faces []Face) (*studioBVH, error) {
	primitives := make([]studioPrimitive, 0, len(faces))
	for i, f := range faces {
		e, g := subtract(f.B, f.A), subtract(f.C, f.A)
		n := cross(e, g)
		sq := dot(n, n)
		if sq <= 1e-24 {
			continue
		}
		t := studioTriangle{f.A, times(n, 1/math.Sqrt(sq)), times(cross(g, n), 1/sq), times(cross(n, e), 1/sq), i}
		p := studioPrimitive{tri: t}
		for k := range 3 {
			// Include the boundary for rays parallel to a zero-thickness face.
			p.box.lo[k] = min(f.A[k], f.B[k], f.C[k]) - 1e-7
			p.box.hi[k] = max(f.A[k], f.B[k], f.C[k]) + 1e-7
			p.center[k] = .5 * (p.box.lo[k] + p.box.hi[k])
		}
		primitives = append(primitives, p)
	}
	b := &studioBVH{tris: make([]studioTriangle, 0, len(primitives))}
	if len(primitives) > 0 {
		b.build(ctx, primitives, 0)
	}
	return b, ctx.Err()
}

// Binned surface-area splitting keeps long walls and tiny furniture faces
// from sharing large leaves. Stop at a fixed depth to bound the traversal stack.
func (b *studioBVH) build(ctx context.Context, ps []studioPrimitive, depth int) int {
	index := len(b.nodes)
	b.nodes = append(b.nodes, studioNode{})
	box, centers := emptyStudioBox(), emptyStudioBox()
	for i := range ps {
		box.include(ps[i].box)
		centers.include(studioBox{ps[i].center, ps[i].center})
	}
	node := studioNode{studioBox: box}
	const bins = 10
	best := box.area() * float64(len(ps))
	axis, cut := -1, 0.
	if len(ps) > 4 && depth < 48 && ctx.Err() == nil {
		for a := range 3 {
			extent := centers.hi[a] - centers.lo[a]
			if extent < 1e-8 {
				continue
			}
			var bounds [bins]studioBox
			var counts [bins]int
			for i := range bounds {
				bounds[i] = emptyStudioBox()
			}
			for i := range ps {
				k := min(bins-1, int((ps[i].center[a]-centers.lo[a])*(bins/extent)))
				bounds[k].include(ps[i].box)
				counts[k]++
			}
			var cost [bins]float64
			left, right := emptyStudioBox(), emptyStudioBox()
			n := 0
			for k := 0; k < bins-1; k++ {
				left.include(bounds[k])
				n += counts[k]
				cost[k] = left.area() * float64(n)
			}
			n = 0
			for k := bins - 1; k > 0; k-- {
				right.include(bounds[k])
				n += counts[k]
				if score := cost[k-1] + right.area()*float64(n); score < best {
					best, axis, cut = score, a, centers.lo[a]+float64(k)*extent/bins
				}
			}
		}
	}
	middle := 0
	if axis >= 0 {
		for i := range ps {
			if ps[i].center[axis] < cut {
				ps[middle], ps[i] = ps[i], ps[middle]
				middle++
			}
		}
	}
	if middle == 0 || middle == len(ps) {
		node.first = len(b.tris)
		for i := range ps {
			b.tris = append(b.tris, ps[i].tri)
		}
		node.end = len(b.tris)
	} else {
		node.axis = axis
		node.left = b.build(ctx, ps[:middle], depth+1)
		node.right = b.build(ctx, ps[middle:], depth+1)
	}
	b.nodes[index] = node
	return index
}

// trace returns the original face index and a metric distance. Shadow rays
// may terminate on the first blocker, bounce rays need the nearest surface.
func (b *studioBVH) trace(p, d Vec, limit float64, shadow bool) (int, float64) {
	if len(b.nodes) == 0 {
		return -1, limit
	}
	var inv Vec
	for a := range 3 {
		if math.Abs(d[a]) < 1e-15 {
			inv[a] = 1e30
		} else {
			inv[a] = 1 / d[a]
		}
	}
	var stack [50]int
	top, best := 1, -1
	for top > 0 {
		top--
		node := &b.nodes[stack[top]]
		t0, t1 := 0., limit
		for a := range 3 {
			l, h := (node.lo[a]-p[a])*inv[a], (node.hi[a]-p[a])*inv[a]
			t0 = max(t0, min(l, h))
			t1 = min(t1, max(l, h))
		}
		if t1 < t0 {
			continue
		}
		if node.right != 0 {
			near, far := node.left, node.right
			if d[node.axis] < 0 {
				near, far = far, near
			}
			stack[top], stack[top+1] = far, near
			top += 2
			continue
		}
		for i := node.first; i < node.end; i++ {
			t := &b.tris[i]
			divisor := dot(t.n, d)
			if math.Abs(divisor) < 1e-10 {
				continue
			}
			q := subtract(p, t.a)
			distance := -dot(q, t.n) / divisor
			if distance <= .00002 || distance >= limit {
				continue
			}
			v := studioPoint(q, d, distance)
			u := dot(t.u, v)
			if u < -1e-8 || u > 1+1e-8 {
				continue
			}
			w := dot(t.v, v)
			if w < -1e-8 || u+w > 1+1e-8 {
				continue
			}
			best, limit = t.face, distance
			if shadow {
				return best, limit
			}
		}
	}
	return best, limit
}

func studioPoint(p, d Vec, t float64) Vec {
	return Vec{p[0] + d[0]*t, p[1] + d[1]*t, p[2] + d[2]*t}
}
