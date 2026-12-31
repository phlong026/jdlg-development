package whitebox

import (
	"errors"
	"maps"
	"math"
	"slices"
)

// Decoration is an entire accessory or tightly grouped set with one stable
// floor ID. Center and Size are the actual mesh bounds in world metres.
type Decoration struct {
	Index  int    `json:"index"`
	Host   int    `json:"host"`
	Kind   string `json:"kind"`
	Center Vec    `json:"center"`
	Size   Vec    `json:"size"`
}

type decorSupport struct {
	studioBox
	faces []Face
}

func decorBounds(f Face) studioBox {
	var b studioBox
	for a := range 3 {
		b.lo[a] = min(f.A[a], f.B[a], f.C[a])
		b.hi[a] = max(f.A[a], f.B[a], f.C[a])
	}
	return b
}

// Reject overlaps with closed solids, including an accessory that could fit
// wholly inside a larger appliance without crossing any of its faces.
func decorOverlap(a, b studioBox) bool {
	for k := range 3 {
		if a.lo[k] >= b.hi[k]-1e-7 || b.lo[k] >= a.hi[k]-1e-7 {
			return false
		}
	}
	return true
}

// Clip a flat support triangle to the proposed rectangular footprint. Checking
// area rather than just corner rays catches recessed bowls and missing strips.
func supportArea(f Face, b studioBox) float64 {
	points := []Vec{f.A, f.B, f.C}
	for axis := range 2 {
		for side, edge := range []float64{b.lo[axis], b.hi[axis]} {
			if len(points) < 3 {
				return 0
			}
			out := make([]Vec, 0, 8)
			prev := points[len(points)-1]
			for _, p := range points {
				a, c := prev[axis]-edge, p[axis]-edge
				if side == 1 {
					a, c = -a, -c
				}
				if (c < 0) != (a < 0) {
					out = append(out, studioPoint(prev, subtract(p, prev), a/(a-c)))
				}
				if c >= 0 {
					out = append(out, p)
				}
				prev = p
			}
			points = out
		}
	}
	var twice float64
	for i := 2; i < len(points); i++ {
		twice += cross(subtract(points[i-1], points[0]), subtract(points[i], points[0]))[2]
	}
	return math.Abs(twice) * .5
}

func (host *decorSupport) supports(b studioBox) bool {
	area := 0.
	for _, f := range host.faces {
		a := decorBounds(f)
		if decorOverlap(a, b) {
			return false
		}
		if math.Abs(a.hi[2]-b.lo[2]) < 1e-7 && a.hi[2] == a.lo[2] && a.lo[0] < b.hi[0] && a.hi[0] > b.lo[0] && a.lo[1] < b.hi[1] && a.hi[1] > b.lo[1] {
			area += supportArea(f, b)
		}
	}
	expected := (b.hi[0] - b.lo[0]) * (b.hi[1] - b.lo[1])
	return expected > 0 && math.Abs(area-expected) < expected*1e-6
}

type decorSite struct {
	kind  string
	point Vec
	swap  bool
}

func (s *decorSupport) sites(kind string, beds []studioBox) []decorSite {
	center := times(studioPoint(s.lo, s.hi, 1), .5)
	size := subtract(s.hi, s.lo)
	axis := 0
	if size[1] > size[0] {
		axis = 1
	}
	site := func(k string, dist float64) decorSite {
		p := center
		p[axis] += dist
		p[2] = s.hi[2]
		return decorSite{k, p, axis == 1}
	}
	switch kind {
	case "table":
		return []decorSite{site("vase", -.125), site("fruit", .125)}
	case "desk":
		return []decorSite{site("books", -.20*size[axis]), site("pencils", .26*size[axis])}
	case "cabinet":
		if !(.36 <= s.hi[2] && s.hi[2] <= .84) {
			return nil
		}
		for _, bed := range beds {
			dx := max(0, s.lo[0]-bed.hi[0], bed.lo[0]-s.hi[0])
			dy := max(0, s.lo[1]-bed.hi[1], bed.lo[1]-s.hi[1])
			if math.Hypot(dx, dy) < .08 {
				return []decorSite{site("lamp", 0)}
			}
		}
	case "basin":
		// The high faucet determines the back of the bowl, including sinks
		// rotated by 90 degrees. Never place an accessory on the recess floor.
		tap := emptyStudioBox()
		for _, f := range s.faces {
			if f.A[2] > counterTop+.17 {
				tap.include(decorBounds(f))
			}
		}
		if tap.lo[2] > tap.hi[2] {
			return nil
		}
		offset := subtract(times(studioPoint(tap.lo, tap.hi, 1), .5), center)
		if math.Abs(offset[0]) > math.Abs(offset[1]) {
			axis = 1
		} else {
			axis = 0
		}
		d := 1 - axis
		if math.Abs(offset[d]) < .035 {
			return nil
		}
		center[d] += math.Copysign(size[d]*.386, offset[d])
		left, right := site("diffuser", -.26*size[axis]), site("soap", .25*size[axis])
		left.point[2], right.point[2] = counterTop+.08, counterTop+.08
		return []decorSite{left, right}
	}
	return nil
}

// FurnishScene places the floor schedule once, before any camera is projected.
// Unknown hosts and unsupported sites keep the existing geometry. A full ID
// channel or triangle budget skips the complete accessory, never half a mesh.
func FurnishScene(faces []Face, spec MaterialSpec) ([]Face, MaterialSpec, []Decoration, error) {
	if err := spec.validate(); err != nil {
		return nil, spec, nil, err
	}
	if len(faces) > 1<<17 {
		return nil, spec, nil, errors.New("scene exceeds whitebox triangle limit")
	}
	next := 0
	for id := range spec.Components {
		next = max(next, id)
	}
	components := map[int]*decorSupport{}
	headboards := map[int]studioBox{}
	for _, f := range faces {
		if f.ID < 1 || f.ID > 65535 || !validPosition(f.A) || !validPosition(f.B) || !validPosition(f.C) {
			return nil, spec, nil, errors.New("invalid decor host geometry")
		}
		next = max(next, f.ID)
		part := components[f.ID]
		if part == nil {
			part = &decorSupport{studioBox: emptyStudioBox()}
			components[f.ID] = part
		}
		part.include(decorBounds(f))
		switch spec.Components[f.ID].Kind {
		case "basin", "table", "cabinet", "desk":
			part.faces = append(part.faces, f)
		case "bed":
			// The raised headboard, not the entire bed footprint,
			// distinguishes a nightstand from a cabinet near the foot.
			if min(f.A[2], f.B[2], f.C[2]) > .8 {
				head, ok := headboards[f.ID]
				if !ok {
					head = emptyStudioBox()
				}
				head.include(decorBounds(f))
				headboards[f.ID] = head
			}
		}
	}
	ids := slices.Sorted(maps.Keys(components))
	beds := slices.Collect(maps.Values(headboards))
	result := slices.Clone(faces)
	spec.Components = maps.Clone(spec.Components)
	items := []Decoration{}
	for _, id := range ids {
		host := components[id]
		if len(host.faces) == 0 {
			continue
		}
		candidates := host.sites(spec.Components[id].Kind, beds)
		for _, site := range candidates {
			if next >= 65535 || len(result) >= 1<<17 {
				break
			}
			mesh := decorAsset(next+1, site)
			if len(mesh) == 0 || len(result)+len(mesh) > 1<<17 {
				continue
			}
			b := emptyStudioBox()
			for _, f := range mesh {
				b.include(decorBounds(f))
			}
			if !host.supports(b) {
				continue
			}
			blocked := false
			for other, body := range components {
				if other != id && decorOverlap(b, body.studioBox) {
					blocked = true
					break
				}
			}
			if blocked {
				continue
			}
			next++
			components[next] = &decorSupport{studioBox: b}
			spec.Components[next] = Finish{Kind: "decoration", FinishID: "generic_oak"}
			result = append(result, mesh...)
			items = append(items, Decoration{Index: next, Host: id, Kind: site.kind, Center: times(studioPoint(b.lo, b.hi, 1), .5), Size: subtract(b.hi, b.lo)})
		}
	}
	return result, spec, items, nil
}
