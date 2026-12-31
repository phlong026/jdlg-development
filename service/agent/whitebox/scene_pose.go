package whitebox

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// FurniturePose is relative to the original instance. Positive turns run
// clockwise on the source sheet (+Y down). Width and depth are the unturned
// X and Y spans in metres. Omit both to retain the original spans.
type FurniturePose struct {
	Index   int     `json:"index"`
	Degrees float64 `json:"degrees"`
	Asset   string  `json:"asset"`
	Width   float64 `json:"width"`
	Depth   float64 `json:"depth"`
}

func (p FurniturePose) valid(kind string) bool {
	switch kind {
	case "chair", "bench", "desk", "table", "sofa", "bed":
	default:
		return false
	}
	return p.Index > 0 && p.Index <= 65535 && !math.IsNaN(p.Degrees) && !math.IsInf(p.Degrees, 0) &&
		(p.Asset == "" || p.Asset == "lounge_chair" && kind == "chair" || p.Asset == "ottoman" && kind == "bench") &&
		(p.Width == 0 && p.Depth == 0 || p.Width > .0001 && p.Depth > .0001 && max(p.Width, p.Depth) <= 1e6)
}

// PoseFurniture changes only requested, contiguous OBJ groups. Authoritative
// structural and schematic meshes must remain available unmodified.
func PoseFurniture(faces []Face, spec MaterialSpec, poses []FurniturePose) ([]Face, error) {
	if len(faces) > 1<<17 || len(poses) > len(spec.Components) {
		return nil, errors.New("invalid furniture or triangle count")
	}
	pending := make(map[int]FurniturePose, len(poses))
	for _, p := range poses {
		if _, ok := pending[p.Index]; ok || !p.valid(spec.Components[p.Index].Kind) {
			return nil, fmt.Errorf("invalid furniture pose for instance %d", p.Index)
		}
		pending[p.Index] = p
	}
	if len(poses) == 0 {
		return slices.Clone(faces), nil
	}
	seen := make(map[int]bool, len(poses))
	out := make([]Face, 0, len(faces))
	for i := 0; i < len(faces); {
		id := faces[i].ID
		j := i + 1
		for j < len(faces) && faces[j].ID == id {
			j++
		}
		group := faces[i:j]
		if p, ok := pending[id]; ok {
			if seen[id] {
				return nil, fmt.Errorf("disjoint furniture instance %d", id)
			}
			seen[id] = true
			var err error
			group, err = p.transform(group, spec.Components[id])
			if err != nil {
				return nil, fmt.Errorf("instance %d: %w", id, err)
			}
		}
		if len(out)+len(group) > 1<<17 {
			return nil, errors.New("furniture exceeds triangle budget")
		}
		out = append(out, group...)
		i = j
	}
	if len(seen) != len(pending) {
		return nil, errors.New("missing furniture instance")
	}
	return out, nil
}

func (p FurniturePose) transform(group []Face, finish Finish) ([]Face, error) {
	bounds := furnitureBlock{lo: group[0].A, hi: group[0].A}
	for _, face := range group {
		for _, v := range [...]Vec{face.A, face.B, face.C} {
			for k, x := range v {
				bounds.lo[k] = min(bounds.lo[k], x)
				bounds.hi[k] = max(bounds.hi[k], x)
			}
		}
	}
	if !(min(bounds.span(0), bounds.span(1), bounds.span(2)) > .0001) {
		return nil, errors.New("empty furniture bounds")
	}
	angle := math.Remainder(p.Degrees, 360)
	if p.Asset == "" && p.Width == 0 && angle == 0 {
		return group, nil
	}
	cx, cy := (bounds.lo[0]+bounds.hi[0])/2, (bounds.lo[1]+bounds.hi[1])/2
	width, depth := p.Width, p.Depth
	if width == 0 {
		width, depth = bounds.span(0), bounds.span(1)
	}
	var back int
	if p.Asset != "" {
		if p.Asset == "lounge_chair" {
			// The native fixture has a narrow upper back rail. Infer its
			// existing orientation before applying the relative plan turn.
			back = chairBack(group, bounds)
			if back < 0 {
				return nil, errors.New("chair back is ambiguous")
			}
		}
		// Reuse the supporting feet and upholstery finishes, including
		// material tags supplied by the floor rather than default swatches.
		foot, top := group[0], group[0]
		for _, f := range group {
			if f.A[2]+f.B[2]+f.C[2] < foot.A[2]+foot.B[2]+foot.C[2] {
				foot = f
			}
			if f.A[2]+f.B[2]+f.C[2] > top.A[2]+top.B[2]+top.C[2] {
				top = f
			}
		}
		base, _ := studioFurnitureFinish(foot, finish, "")
		cloth, _ := studioFurnitureFinish(top, finish, "")
		group = upholsteredSeat(p.Index, p.Asset, base, cloth)
	} else {
		group = slices.Clone(group)
	}
	s, c := math.Sincos(angle * math.Pi / 180)
	for i := range group {
		f := &group[i]
		for _, v := range [...]*Vec{&f.A, &f.B, &f.C} {
			x, y := v[0], v[1]
			if p.Asset == "" {
				x = (x - cx) / bounds.span(0)
				y = (y - cy) / bounds.span(1)
			} else {
				for range back {
					x, y = -y, x
				}
				v[2] = bounds.lo[2] + v[2]*bounds.span(2)
			}
			x, y = x*width, y*depth
			v[0], v[1] = cx+c*x-s*y, cy+s*x+c*y
			if !validPosition(*v) {
				return nil, errors.New("invalid posed coordinate")
			}
		}
	}
	return group, nil
}

// Return the clockwise quarter turns from a back at negative Y. Using the
// upper envelope avoids vertex density bias on rounded upholstery.
func chairBack(group []Face, bounds furnitureBlock) int {
	lo, hi := bounds.hi, bounds.lo
	for _, f := range group {
		for _, v := range [...]Vec{f.A, f.B, f.C} {
			if v[2] < bounds.hi[2]-.1*bounds.span(2) {
				continue
			}
			for i := range 2 {
				lo[i], hi[i] = min(lo[i], v[i]), max(hi[i], v[i])
			}
		}
	}
	dx := (hi[0] + lo[0] - bounds.hi[0] - bounds.lo[0]) / bounds.span(0)
	dy := (hi[1] + lo[1] - bounds.hi[1] - bounds.lo[1]) / bounds.span(1)
	for i, d := range [...]float64{-dy, dx, dy, -dx} {
		if d > .4 && math.Abs(dx)+math.Abs(dy)-d < .15 {
			return i
		}
	}
	return -1
}

// Normalized local coordinates keep the entire new asset inside the
// footprint checked by the planner, including the upholstered arm caps.
func upholsteredSeat(id int, asset string, base, cloth uint16) []Face {
	m := furnitureMesh{id: id, tone: studioFinishTag + uint8(base)}
	if asset == "ottoman" {
		m.rounded(furnitureBlock{lo: Vec{-.41, -.41, 0}, hi: Vec{.41, .41, .17}}, .15, .02, 4)
		m.tone = studioFinishTag + uint8(cloth)
		m.rounded(furnitureBlock{lo: Vec{-.49, -.49, .17}, hi: Vec{.49, .49, .74}}, .17, .055, 5)
		m.cushion(furnitureBlock{lo: Vec{-.5, -.5, .74}, hi: Vec{.5, .5, 1}}, false)
		return m.faces
	}
	m.loft(furnitureBlock{lo: Vec{-.37, -.37, 0}, hi: Vec{.37, .37, .19}, oval: true}, 0, 7,
		[][2]float64{{0, .99}, {.08, 1}, {.45, .82}, {1, .78}})
	m.tone = studioFinishTag + uint8(cloth)
	m.rounded(furnitureBlock{lo: Vec{-.46, -.46, .19}, hi: Vec{.46, .46, .38}, oval: true}, .1, .04, 7)
	m.cushion(furnitureBlock{lo: Vec{-.41, -.39, .38}, hi: Vec{.41, .5, .54}, oval: true}, false)
	m.wraparoundBack()
	return m.faces
}

// Sweep a rounded padded section round the rear and taper the upper edge
// towards both arms. Cap the ends to keep the joined shell closed.
func (m *furnitureMesh) wraparoundBack() {
	const steps = 28
	var prev []Vec
	for i := 0; i <= steps; i++ {
		angle := float64(i-steps/2) * 8 * math.Pi / 180
		s, c := math.Sincos(angle)
		top := .67 + .33*math.Pow(max(0, c), 2)
		ring := []Vec{}
		for _, profile := range [][2]float64{
			{.49, .29}, {.385, .29}, {.37, .33}, {.37, top - .07}, {.385, top - .022},
			{.418, top}, {.46, top - .005}, {.49, top - .028}, {.5, top - .067}, {.5, .33},
		} {
			ring = append(ring, Vec{profile[0] * s, -profile[0] * c, profile[1]})
		}
		if prev != nil {
			m.join(prev, ring)
		}
		if i == 0 || i == steps {
			center := Vec{.435 * s, -.435 * c, (top + .29) / 2}
			for k, a := range ring {
				b := ring[(k+1)%len(ring)]
				if i == 0 {
					a, b = b, a
				}
				m.tri(a, b, center)
			}
		}
		prev = ring
	}
}
