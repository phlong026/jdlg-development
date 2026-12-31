package whitebox

import (
	"bytes"
	"reflect"
	"testing"
)

func TestStudioPaletteContract(t *testing.T) {
	if !StudioPaletteValid("") || StudioPaletteColors("") != nil || StudioPaletteValid("missing") || StudioPaletteColors("missing") != nil {
		t.Fatal("legacy or unknown palette silently selected a different scheme")
	}
	for _, name := range []string{"oak_mist", "walnut_sage"} {
		swatches := StudioPaletteColors(name)
		if !StudioPaletteValid(name) || len(swatches) != 14 {
			t.Fatal("palette missing", name, swatches)
		}
		seen := map[string]bool{}
		for _, role := range []string{"floor", "table", "panel", "frame", "bed", "textile", "accent", "wall", "fluted", "stone", "quartz", "ceramic", "metal", "charcoal"} {
			hex := swatches[role]
			if len(hex) != 7 || hex[0] != '#' || seen[hex] {
				t.Fatal("indistinct or invalid role", role, hex)
			}
			seen[hex] = true
		}
		swatches["table"] = "changed"
		if StudioPaletteColors(name)["table"] == "changed" {
			t.Fatal("palette mutable from caller")
		}
	}
	faces, cam, spec := studioTestRoom()
	spec.StudioPalette = "missing"
	if _, err := StudioLight(t.Context(), faces, cam, 32, 24, spec); err == nil {
		t.Fatal("invalid palette accepted")
	}
}

func TestStudioPaletteObjectRolesAndEngineeringChannels(t *testing.T) {
	faces, cam, spec := studioTestRoom()
	spec.Components[1] = Finish{Kind: "desk", FinishID: "desk_oak"}
	ref, err := RenderMaterials(t.Context(), faces, cam, 64, 48, spec)
	if err != nil {
		t.Fatal(err)
	}
	render := func(name, kind string) []byte {
		spec.Components[1] = Finish{Kind: kind, FinishID: "generic_oak"}
		spec.StudioPalette = name
		img, err := StudioLight(t.Context(), faces, cam, 64, 48, spec)
		if err != nil {
			t.Fatal(err)
		}
		return img.Pix
	}
	plain := render("", "desk")
	if !bytes.Equal(plain, render("", "cabinet")) {
		t.Fatal("unexpected role override in legacy studio")
	}
	mist := render("oak_mist", "desk")
	if bytes.Equal(plain, mist) || bytes.Equal(mist, render("oak_mist", "cabinet")) ||
		bytes.Equal(mist, render("walnut_sage", "desk")) || !bytes.Equal(mist, render("oak_mist", "table")) {
		t.Fatal("inconsistent timber selections")
	}
	spec.Components[1] = Finish{Kind: "desk", FinishID: "desk_oak"}
	got, err := RenderMaterials(t.Context(), faces, cam, 64, 48, spec)
	if err != nil || !reflect.DeepEqual(got, ref) {
		t.Fatal("studio styling mutated engineering channels", err)
	}
}

func TestStudioPaletteReflectedWood(t *testing.T) {
	_, cam, spec := studioTestRoom()
	spec.StudioPalette = "walnut_sage"
	// Only the glass is in front of the camera. The panel is reflected.
	faces := append(renderPanel(-1, 2), renderPanel(1, 1)...)
	render := func(kind string) []byte {
		spec.Components[1] = Finish{Kind: kind, FinishID: "generic_oak"}
		m, err := StudioLight(t.Context(), faces, cam, 64, 48, spec)
		if err != nil {
			t.Fatal(err)
		}
		return m.Pix
	}
	if bytes.Equal(render("table"), render("cabinet")) {
		t.Fatal("reflections ignore material roles")
	}
}

func TestStudioPaletteFloorAcrossCameras(t *testing.T) {
	// The same slab spans a wet region at the left and a wood region at
	// the right. Both cameras see both finishes through the room boundary.
	faces := []Face{
		{Vec{0, 0, 0}, Vec{6, 0, 0}, Vec{0, 3, 0}, 1, 200},
		{Vec{6, 0, 0}, Vec{6, 3, 0}, Vec{0, 3, 0}, 1, 200},
	}
	spec := MaterialSpec{StudioPalette: "oak_mist", Components: map[int]Finish{1: {Kind: "floor"}}, Scale: .01, FloorFinish: "floor_common_oak",
		FloorRegions: []FloorRegion{{Polygon: [][2]float64{{0, 0}, {300, 0}, {300, 300}, {0, 300}}, FinishID: "floor_wet_stone"}}}
	for _, offset := range []float64{0, .5} {
		cam := Camera{Eye: Vec{3 + offset, 1.5, 2}, Look: Vec{3 + offset, 1.5, 0}, OrthoWidth: 4}
		r, err := rasterize(t.Context(), faces, cam, 160, 80, false)
		if err != nil {
			t.Fatal(err)
		}
		s := studioLighting{raster: r, spec: spec}
		s.prepare(faces)
		for x, code := range map[int]uint16{32: stone, 120: floorOak} {
			pixel := x - int(offset*40)
			h := s.center[40*160+pixel]
			point, _, _ := s.position(float64(pixel)+.5, 40.5, h)
			m := s.coating(int(h.triangle)-1, point)
			if m.code != code || m.role != code || s.colors[m.role] == studioSwatches[code] {
				t.Fatalf("wrong world-space floor role for %v at %v", point, offset)
			}
		}
	}
}

func TestStudioPaletteIndirectLighting(t *testing.T) {
	faces, cam, spec := studioTestRoom()
	spec.StudioPalette = "walnut_sage"
	// An off-screen wooden reflector bounces light onto the visible wall.
	faces = append(faces[:2:2],
		Face{Vec{-1.201, -2, -2}, Vec{-1.201, 0, -2}, Vec{-1.201, 0, 2}, 3, 240},
		Face{Vec{-1.201, -2, -2}, Vec{-1.201, 0, 2}, Vec{-1.201, -2, 2}, 3, 240})
	render := func(kind string) []byte {
		spec.Components[3] = Finish{Kind: kind, FinishID: "generic_oak"}
		m, err := StudioLight(t.Context(), faces, cam, 64, 48, spec)
		if err != nil {
			t.Fatal(err)
		}
		return m.Pix
	}
	if bytes.Equal(render("table"), render("cabinet")) {
		t.Fatal("indirect bounce ignores wood finish")
	}
}
