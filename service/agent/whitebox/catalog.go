package whitebox

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// CatalogBinding is applied to a single posed instance. Back and Degrees
// describe the fixture and its existing turn, not an extra camera rotation.
// Omit Triangles to use the built-in detailing for Profile.
type CatalogBinding struct {
	DimensionsMM [3]int            `json:"dimensions_mm"`
	Index        int               `json:"index"`
	Profile      string            `json:"profile"`
	Back         string            `json:"back"`
	Degrees      float64           `json:"degrees"`
	Triangles    []CatalogTriangle `json:"triangles,omitempty"`
}

// CatalogTriangle uses the unit box, with the back at Y=0 and Z up.
// The caller validates the local asset's provenance and physical dimensions.
type CatalogTriangle struct {
	A        Vec    `json:"a"`
	B        Vec    `json:"b"`
	C        Vec    `json:"c"`
	Material string `json:"material"`
}

var catalogKinds = map[string]string{
	"dining_chair": "chair", "lounge_chair": "chair", "ottoman": "bench", "round_table": "table",
	"rectangular_table": "table", "desk": "desk", "bed": "bed", "fridge": "fridge", "sofa": "sofa", "bench": "bench",
}

// ApplyCatalog never mutates the input. A failed or missing reference
// invalidates the whole floor, so a partial catalog cannot masquerade as a
// successful replacement in another view.
func ApplyCatalog(posed []Face, spec MaterialSpec, assets []CatalogBinding) ([]Face, error) {
	if len(posed) > 1<<17 || len(assets) > len(spec.Components) {
		return nil, errors.New("invalid catalog size")
	}
	if len(assets) == 0 {
		return posed, nil
	}
	pending := make(map[int]CatalogBinding, len(assets))
	for _, a := range assets {
		kind, ok := catalogKinds[a.Profile]
		if _, dup := pending[a.Index]; dup || !ok || a.Index < 1 || a.Index > 65535 || kind != spec.Components[a.Index].Kind || math.IsNaN(a.Degrees) || math.IsInf(a.Degrees, 0) {
			return nil, fmt.Errorf("invalid catalog binding for instance %d", a.Index)
		}
		pending[a.Index] = a
	}
	used := make(map[int]bool, len(assets))
	out := make([]Face, 0, len(posed))
	for i := 0; i < len(posed); {
		id := posed[i].ID
		j := i + 1
		for j < len(posed) && posed[j].ID == id {
			j++
		}
		group := posed[i:j]
		if a, ok := pending[id]; ok {
			if used[id] {
				return nil, fmt.Errorf("disjoint catalog instance %d", id)
			}
			used[id] = true
			var err error
			group, err = a.build(group)
			if err != nil {
				return nil, fmt.Errorf("catalog instance %d: %w", id, err)
			}
		}
		if len(out)+len(group) > 1<<17 {
			return nil, errors.New("catalog exceeds triangle budget")
		}
		out = append(out, group...)
		i = j
	}
	if len(used) != len(pending) {
		return nil, errors.New("missing catalog instance")
	}
	return out, nil
}

// Work in the oriented box of the final asset. An axis-aligned world box
// would widen chairs at oblique angles, potentially crossing a checked wall.
func (a CatalogBinding) build(src []Face) ([]Face, error) {
	s, c := math.Sincos(math.Remainder(a.Degrees, 360) * math.Pi / 180)
	switch a.Back {
	case "", "m", "a":
	case "b":
		s, c = c, -s
	case "c":
		s, c = -s, -c
	case "d":
		s, c = -c, s
	default:
		return nil, errors.New("invalid furniture back")
	}
	box := emptyStudioBox()
	for _, f := range src {
		for _, p := range [...]Vec{f.A, f.B, f.C} {
			if !validPosition(p) {
				return nil, errors.New("invalid host geometry")
			}
			q := Vec{p[0]*c + p[1]*s, p[1]*c - p[0]*s, p[2]}
			box.include(studioBox{lo: q, hi: q})
		}
	}
	size := subtract(box.hi, box.lo)
	if min(size[0], size[1], size[2]) < .001 {
		return nil, errors.New("empty catalog bounds")
	}
	m := furnitureMesh{id: a.Index}
	if a.Triangles != nil {
		for j, nominal := range a.DimensionsMM {
			if nominal < 1 || nominal > 20000 || math.Abs(1000*size[j]-float64(nominal)) > .02*float64(nominal)+1e-6 {
				return nil, errors.New("licensed mesh outside two percent dimensional tolerance")
			}
		}
		if err := m.importCatalog(a.Triangles); err != nil {
			return nil, err
		}
	} else {
		m.catalogDetails(a.Profile)
	}
	for i := range m.faces {
		f := &m.faces[i]
		for _, p := range [...]*Vec{&f.A, &f.B, &f.C} {
			for j, v := range *p {
				if !(v >= 0 && v <= 1) {
					return nil, errors.New("vertex outside catalog bounds")
				}
				p[j] = box.lo[j] + v*size[j]
			}
			p[0], p[1] = c*p[0]-s*p[1], s*p[0]+c*p[1]
			if !validPosition(*p) {
				return nil, errors.New("invalid catalog coordinate")
			}
		}
		if unit(cross(subtract(f.B, f.A), subtract(f.C, f.A))) == (Vec{}) {
			return nil, errors.New("degenerate catalog face")
		}
	}
	if a.Triangles != nil || a.Profile == "fridge" {
		return m.faces, nil
	}
	return append(slices.Clone(src), m.faces...), nil
}

func (m *furnitureMesh) importCatalog(triangles []CatalogTriangle) error {
	if len(triangles) < 4 || len(triangles) > 8192 {
		return errors.New("invalid asset triangle count")
	}
	box := emptyStudioBox()
	for _, tri := range triangles {
		var code uint16
		for _, candidate := range [...]uint16{ivory, oak, stone, quartz, ceramic, champagne, linen, blueLinen, charcoal, flutedOak} {
			if palette[candidate].name == tri.Material {
				code = candidate
				break
			}
		}
		if code == 0 {
			return errors.New("unknown furniture material")
		}
		m.tone = studioFinishTag + uint8(code)
		m.tri(tri.A, tri.B, tri.C)
		box.include(decorBounds(m.faces[len(m.faces)-1]))
	}
	for i := range 3 {
		if box.lo[i] > 1e-6 || box.hi[i] < 1-1e-6 {
			return errors.New("local mesh does not span its advertised bounds")
		}
	}
	return nil
}
