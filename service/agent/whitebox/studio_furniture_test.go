package whitebox

import (
	"bytes"
	"math"
	"slices"
	"testing"
)

func TestStudioBlockFinishDoesNotSplitPillowAtHeightBand(t *testing.T) {
	f := Face{A: Vec{0, 0, .49}, B: Vec{0, 1, .50}, C: Vec{1, 0, .54}, ID: 42, Tone: 200}
	finish := Finish{Kind: "bed", FinishID: "bed_linen_blue"}
	if m, _ := studioFurnitureFinish(f, finish, ""); m != blueLinen {
		t.Fatal("changed original material")
	}
	f.Tone = studioFinishTag + uint8(linen)
	if m, _ := studioFurnitureFinish(f, finish, ""); m != linen {
		t.Fatal("height band overrode original pillow material")
	}
}

func furnitureBounds(ff []Face) [2]Vec {
	b := [2]Vec{ff[0].A, ff[0].A}
	for _, f := range ff {
		for _, v := range []Vec{f.A, f.B, f.C} {
			for i, x := range v {
				b[0][i] = min(b[0][i], x)
				b[1][i] = max(b[1][i], x)
			}
		}
	}
	return b
}

func TestRefineFurniturePreservesEnvelopeIDsAndOpening(t *testing.T) {
	for _, kind := range []string{"bed", "chair", "bench", "sofa", "table", "desk", "counter", "island", "wardrobe", "cabinet", "fridge", "toilet", "basin", "sink", "cooktop", "shower", "washer"} {
		for _, back := range []string{"a", "b", "c", "d"} {
			m := fixtureOnly(t, kind, back)
			var obj bytes.Buffer
			if err := m.OBJ(&obj); err != nil {
				t.Fatal(err)
			}
			ff, _, err := ParseOBJ(obj.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			for i := range ff {
				ff[i].ID = 183
			}
			wall := renderPanel(-1, 8)
			spec := MaterialSpec{Components: map[int]Finish{183: {Kind: kind}, 8: {Kind: "window"}}}
			input := append(slices.Clone(wall), ff...)
			copyOfInput := slices.Clone(input)
			got, count := RefineFurniture(input, spec)
			if count != 1 || len(got) <= len(input) || !slices.Equal(input, copyOfInput) || !slices.Equal(got[:2], wall) {
				t.Fatalf("%s/%s invalid refinement %d %d", kind, back, count, len(got))
			}
			before, after := furnitureBounds(ff), furnitureBounds(got[2:])
			for k := range before {
				for i, v := range before[k] {
					if math.Abs(after[k][i]-v) > 1e-8 {
						t.Fatalf("%s/%s envelope %+v -> %+v", kind, back, before, after)
					}
				}
			}
			for _, f := range got[2:] {
				if f.ID != 183 || !validPosition(f.A) || unit(cross(subtract(f.B, f.A), subtract(f.C, f.A))) == (Vec{}) {
					t.Fatalf("%s/%s bad triangle %#v", kind, back, f)
				}
			}
			again, n := RefineFurniture(got, spec)
			if n != 0 || !slices.Equal(again, got) {
				t.Fatalf("%s/%s refined twice", kind, back)
			}
		}
	}
}

func TestRefineFurnitureKeepsBasinRecessAndDrapesPillow(t *testing.T) {
	for _, kind := range []string{"bed", "basin"} {
		m := fixtureOnly(t, kind, "a")
		g, _ := RefineFurniture(m.Faces, MaterialSpec{Components: map[int]Finish{1: {Kind: kind}}})
		frame, err := RenderSurfaces(t.Context(), g, Camera{Eye: Vec{1.5, 1.5, 2}, Look: Vec{1.5, 1.5, 0}, OrthoWidth: 1}, 200, 200)
		if err != nil {
			t.Fatal(err)
		}
		z := func(x, y int) float64 { return 2 - frame.Depth[y*200+x] }
		if kind == "basin" && (z(100, 110) > .925 || z(100, 110) < .89 || z(16, 110) < .95) {
			t.Fatal("basin recess sealed", z(100, 110), z(16, 110))
		}
		if kind == "bed" && (z(53, 36) < .595 || z(53, 36)-z(53, 19) < .02 || z(105, 126) > .561) {
			t.Fatal("pillow or duvet profile", z(53, 36), z(53, 19), z(105, 126))
		}
	}
}

func TestRefineFurnitureUnknownMeshAndBudget(t *testing.T) {
	m := fixtureOnly(t, "bed", "d")
	spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "bed"}}}
	unknown := slices.Clone(m.Faces[:12])
	unknown[0].A[0] += .02
	got, n := RefineFurniture(unknown, spec)
	if n != 0 || !slices.Equal(got, unknown) {
		t.Fatal("changed an unrecognized mesh")
	}
	large := make([]Face, 1<<17)
	copy(large, m.Faces)
	got, n = RefineFurniture(large, spec)
	if n != 0 || !slices.Equal(got, large) {
		t.Fatal("ran out of the renderer budget")
	}
}

func TestDuvetHasInteriorFoldSamplesAlongLongPanels(t *testing.T) {
	m := fixtureOnly(t, "bed", "b")
	out, _ := RefineFurniture(m.Faces, MaterialSpec{Components: map[int]Finish{1: {Kind: "bed", FinishID: "bed_linen_blue"}}})
	heights := map[int]bool{}
	for _, f := range out {
		for _, p := range []Vec{f.A, f.B, f.C} {
			if p[0] > 1.11 && p[0] < 1.29 && p[1] > 1.38 && p[1] < 1.62 && p[2] > .53 && p[2] <= .56 {
				heights[int(math.Round(p[2]*10000))] = true
			}
		}
	}
	if len(heights) < 5 {
		t.Fatal("fold detail limited to corner profiles", heights)
	}
}
