package whitebox

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
)

// Finish maps one physical instance to its shared finish contract.
type Finish struct {
	Kind     string `json:"kind"`
	FinishID string `json:"finish_id"`
}

// FloorRegion uses source sheet coordinates, not screen pixels.
type FloorRegion struct {
	Polygon  [][2]float64 `json:"polygon"`
	FinishID string       `json:"finish_id"`
}

type MaterialSpec struct {
	StudioPalette string // Optional color scheme used only by StudioLight.
	Components    map[int]Finish
	Scale         float64
	FloorFinish   string
	FloorRegions  []FloorRegion
}

// MaterialFrame is an engineering preview of the schematic mesh. All passes
// share a centre ray. Zero means background in the three 16-bit buffers.
type MaterialFrame struct {
	Base, Normal              *image.RGBA
	Instance, Depth, Material *image.Gray16
	Materials                 map[uint16]string
	Background                int
}

// Material codes are stable across cameras, even if only one surface is visible.
const (
	neutral uint16 = iota + 1
	ivory
	oak
	floorOak
	stone
	quartz
	ceramic
	champagne
	linen
	blueLinen
	glazing
	charcoal
	flutedOak
)

var palette = [...]struct {
	name string
	rgb  Vec
}{
	neutral: {"neutral", Vec{199, 196, 190}}, ivory: {"ivory", Vec{238, 231, 216}},
	oak: {"oak", Vec{204, 157, 108}}, floorOak: {"floor_oak", Vec{212, 174, 132}},
	stone: {"stone", Vec{221, 203, 180}}, quartz: {"quartz", Vec{242, 231, 212}},
	ceramic: {"ceramic", Vec{248, 246, 238}}, champagne: {"champagne", Vec{164, 128, 87}},
	linen: {"linen", Vec{229, 215, 191}}, blueLinen: {"blue_linen", Vec{143, 169, 184}},
	glazing: {"glazing", Vec{230, 240, 243}}, charcoal: {"charcoal", Vec{65, 66, 68}},
	flutedOak: {"fluted_oak", Vec{191, 142, 92}},
}

var finishCodes = map[string]uint16{
	"unknown_neutral": neutral, "open_interior": neutral, "generic_oak": oak,
	"floor_common_oak": floorOak, "floor_bedroom_oak": floorOak, "floor_wet_stone": stone,
	"ceiling_ivory": ivory, "wall_ivory": ivory, "wall_wet_stone": stone,
	"partition_ivory": ivory, "partition_oak": flutedOak, "window_champagne": champagne,
	"door_oak": oak, "cabinet_oak": oak, "counter_quartz_oak": oak, "island_quartz_oak": oak,
	"fridge_integrated_oak": oak, "sink_champagne": champagne, "cooktop_black_glass": charcoal,
	"basin_vessel_oak": oak, "toilet_ceramic": ceramic, "shower_champagne": champagne,
	"table_round_oak": oak, "chair_oak_linen": linen, "bench_oak_linen": linen,
	"desk_oak": oak, "bed_linen_blue": linen, "sofa_beige_linen": linen,
	"washer_white": ceramic, "dryer_white": ceramic, "fitness_charcoal": charcoal,
}

func validateFloor(id string) error {
	switch id {
	case "floor_common_oak", "floor_bedroom_oak", "floor_wet_stone":
		return nil
	default:
		return fmt.Errorf("unsupported floor finish %q", id)
	}
}

func (s MaterialSpec) validate() error {
	if s.FloorFinish != "" {
		if err := validateFloor(s.FloorFinish); err != nil {
			return err
		}
	}
	if len(s.FloorRegions) > 128 || len(s.FloorRegions) > 0 && !(s.Scale >= .0001 && s.Scale <= 1) {
		return errors.New("invalid plan scale or floor region count")
	}
	for _, region := range s.FloorRegions {
		if err := validateFloor(region.FinishID); err != nil {
			return err
		}
		p := region.Polygon
		if len(p) < 3 || len(p) > 256 {
			return errors.New("invalid floor polygon size")
		}
		area := 0.
		for i, a := range p {
			if !(math.Abs(a[0]) <= 1e6 && math.Abs(a[1]) <= 1e6) {
				return errors.New("invalid floor point")
			}
			b := p[(i+1)%len(p)]
			area += a[0]*b[1] - b[0]*a[1]
		}
		if math.Abs(area) < 1e-9 {
			return errors.New("degenerate floor polygon")
		}
	}
	for id, c := range s.Components {
		if id <= 0 || id > 65535 {
			return errors.New("component ID exceeds instance channel")
		}
		if c.FinishID != "" && finishCodes[c.FinishID] == 0 {
			return fmt.Errorf("unsupported finish %q", c.FinishID)
		}
	}
	return nil
}

// Resolve the same visible portion of the slab to the same material when
// looking through a portal. Region order breaks ties on overlapping plans.
func (s MaterialSpec) floorAt(p Vec, fallback uint16) uint16 {
	if len(s.FloorRegions) == 0 {
		return fallback
	}
	x, y := p[0]/s.Scale, p[1]/s.Scale
	for _, r := range s.FloorRegions {
		inside := false
		b := r.Polygon[len(r.Polygon)-1]
		for _, a := range r.Polygon {
			if (b[1] > y) != (a[1] > y) && x < (a[0]-b[0])*(y-b[1])/(a[1]-b[1])+b[0] {
				inside = !inside
			}
			b = a
		}
		if inside {
			return finishCodes[r.FinishID]
		}
	}
	return fallback
}

// Resolve compound finishes on the actual mesh triangles. Height bands below
// follow fixture()'s schematic blocks; they never create or move geometry.
func faceFinish(f Face, c Finish, floor string) (uint16, bool) {
	m := finishCodes[c.FinishID]
	if m == 0 {
		switch c.Kind {
		case "wall", "column", "partition":
			m = ivory
		case "door", "cabinet", "wardrobe", "table", "desk":
			m = oak
		case "window":
			m = champagne
		case "floor", "landing", "retained", "threshold":
			m = finishCodes[floor]
		}
		if m == 0 {
			m = neutral
		}
	}
	lo, hi := min(f.A[2], f.B[2], f.C[2]), max(f.A[2], f.B[2], f.C[2])
	switch c.Kind {
	case "floor", "landing", "retained", "threshold":
		return m, true
	case "window":
		// Only broad vertical pane faces get glass. Do not infer a window
		// simply because an unoccupied ray was bright.
		span := max(math.Hypot(f.B[0]-f.A[0], f.B[1]-f.A[1]), math.Hypot(f.C[0]-f.A[0], f.C[1]-f.A[1]), math.Hypot(f.B[0]-f.C[0], f.B[1]-f.C[1]))
		if hi-lo > .12 && span > .3 && m == champagne {
			m = glazing
		}
	}
	switch c.FinishID {
	case "counter_quartz_oak", "island_quartz_oak":
		if lo >= .84 {
			m = quartz
		}
	case "basin_vessel_oak":
		switch {
		case hi > counterTop+.08+1e-6:
			m = champagne
		case lo >= counterTop:
			m = ceramic
		case lo >= .84:
			m = quartz
		}
	case "shower_champagne":
		if hi < .03 {
			m = stone
		}
	case "chair_oak_linen", "bench_oak_linen", "sofa_beige_linen":
		if hi <= .35 {
			m = oak
		}
	case "bed_linen_blue":
		if lo >= .49 && hi <= .56 {
			m = blueLinen
		}
		if hi <= .28 || hi > 1 {
			m = oak
		}
	}
	return m, false
}

// RenderMaterials uses the same clipped centre samples as RenderSurfaces.
// Texture coordinates are reconstructed in metres from forward depth, with
// diffuse light and contact shading. This is not a photometric simulation.
func RenderMaterials(ctx context.Context, faces []Face, camera Camera, width, height int, spec MaterialSpec) (MaterialFrame, error) {
	if err := spec.validate(); err != nil {
		return MaterialFrame{}, err
	}
	r, err := rasterize(ctx, faces, camera, width, height, false)
	if err != nil {
		return MaterialFrame{}, err
	}
	rect := image.Rect(0, 0, width, height)
	out := MaterialFrame{
		Base: image.NewRGBA(rect), Normal: image.NewRGBA(rect),
		Instance: image.NewGray16(rect), Depth: image.NewGray16(rect),
		Material: image.NewGray16(rect), Materials: map[uint16]string{},
	}
	type coating struct {
		code   uint16
		floor  bool
		normal Vec
	}
	coats := make([]coating, len(faces)+1)
	for i, f := range faces {
		if f.ID > 65535 {
			return MaterialFrame{}, errors.New("OBJ group exceeds instance channel")
		}
		m, floor := faceFinish(f, spec.Components[f.ID], spec.FloorFinish)
		coats[i+1] = coating{m, floor, r.fromView(r.materials[i+1].normal)}
	}
	// Resolve the rasterizer's nine rotated contact-shadow samples without
	// borrowing light or texture from a neighbouring physical component.
	lighting := make([]float32, len(r.center))
	for y := range height {
		if err := ctx.Err(); err != nil {
			return MaterialFrame{}, err
		}
		for x := range width {
			i := y*width + x
			if h := r.center[i]; h.triangle != 0 {
				lighting[i] = float32(r.shading(x, y, h))
			}
		}
	}
	for y := range height {
		if err := ctx.Err(); err != nil {
			return MaterialFrame{}, err
		}
		for x := range width {
			h := r.center[y*width+x]
			if h.triangle == 0 {
				out.Background++
				out.Base.SetRGBA(x, y, color.RGBA{239, 237, 230, 255})
				out.Normal.SetRGBA(x, y, color.RGBA{0, 0, 0, 255})
				continue
			}
			z := float64(h.depth)
			mm := math.Round(z * 1000)
			if !(mm > 0 && mm <= 65535) {
				return MaterialFrame{}, errors.New("depth outside 16-bit millimetre range")
			}
			scale := 1 / r.focal
			if !r.ortho {
				scale *= z
			}
			q := r.fromView(Vec{(float64(x) + .5 - float64(width)*.5) * scale, (float64(y) + .5 - float64(height)*.5) * scale, z})
			p := Vec{r.eye[0] + q[0], r.eye[1] + q[1], r.eye[2] + q[2]}
			c := coats[h.triangle]
			if c.floor {
				c.code = spec.floorAt(p, c.code)
			}
			n := c.normal
			out.Materials[c.code] = palette[c.code].name
			out.Instance.SetGray16(x, y, color.Gray16{Y: uint16(r.materials[h.triangle].id)})
			out.Depth.SetGray16(x, y, color.Gray16{Y: uint16(mm)})
			out.Material.SetGray16(x, y, color.Gray16{Y: c.code})
			out.Normal.SetRGBA(x, y, color.RGBA{normalByte(n[0]), normalByte(n[1]), normalByte(n[2]), 255})
			sum, weight := 0., 0.
			for yy := max(0, y-1); yy <= min(height-1, y+1); yy++ {
				for xx := max(0, x-1); xx <= min(width-1, x+1); xx++ {
					j := yy*width + xx
					if r.materials[r.center[j].triangle].id == r.materials[h.triangle].id {
						sum += float64(lighting[j])
						weight++
					}
				}
			}
			shade := .82*sum/weight + .18*float64(lighting[y*width+x])
			out.Base.SetRGBA(x, y, texture(c.code, p, n, shade, scale))
		}
	}
	return out, nil
}

func (p projection) fromView(v Vec) Vec {
	var q Vec
	for i := range q {
		q[i] = p.right[i]*v[0] + p.down[i]*v[1] + p.forward[i]*v[2]
	}
	return q
}

func normalByte(n float64) uint8 { return uint8(math.Round((min(1, max(-1, n)) + 1) * 127.5)) }
