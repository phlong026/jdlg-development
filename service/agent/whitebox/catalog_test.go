package whitebox

import (
	"math"
	"slices"
	"testing"
)

func TestCatalogBedThrowHasGravityFoldsWithinPillowHeight(t *testing.T) {
	m := furnitureMesh{id: 1}
	m.catalogDetails("bed")
	lo, hi := 1., 0.
	for _, f := range m.faces {
		if f.Tone == studioFinishTag+uint8(linen) && f.A[1] > .70 {
			lo = min(lo, f.A[2])
			hi = max(hi, f.A[2])
		}
	}
	if lo > .49 || hi < .505 || hi > .535 {
		t.Fatalf("missing or unbounded cloth relief %v %v", lo, hi)
	}
}

func TestCatalogPreservesPosedBoundsAndSupport(t *testing.T) {
	for profile, kind := range map[string]string{"dining_chair": "chair", "lounge_chair": "chair", "ottoman": "bench", "bench": "bench", "round_table": "table", "rectangular_table": "table", "desk": "desk", "bed": "bed", "fridge": "fridge", "sofa": "sofa"} {
		for _, back := range []string{"a", "b", "c", "d"} {
			spec := MaterialSpec{Components: map[int]Finish{1: {Kind: kind}, 8: {Kind: "wall"}}}
			mesh := fixtureOnly(t, kind, back)
			if profile == "round_table" {
				f := Part{Kind: kind, Back: back, A: Point{100, 100}, B: Point{200, 200}}
				mesh = &Mesh{}
				mesh.part(f)
				mesh.fixture(f, Plan{Scale: .01, Height: 2.9, round: []Part{f}})
			}
			input, _ := RefineFurniture(mesh.Faces, spec)
			binding := CatalogBinding{Index: 1, Profile: profile, Back: back}
			if kind == "chair" || kind == "bench" {
				pose := FurniturePose{Index: 1, Degrees: 31, Width: .53, Depth: .67}
				if profile == "lounge_chair" || profile == "ottoman" {
					pose.Asset = profile
				}
				var err error
				input, err = PoseFurniture(input, spec, []FurniturePose{pose})
				if err != nil {
					t.Fatal(err)
				}
				binding.Degrees = pose.Degrees
			}
			source := append(renderPanel(-1, 8), input...)
			before := slices.Clone(source)
			got, err := ApplyCatalog(source, spec, []CatalogBinding{binding})
			if err != nil || slices.Equal(got, source) || !slices.Equal(got[:2], source[:2]) || !slices.Equal(source, before) {
				t.Fatalf("%s/%s: changed input / static geometry or no detail: %v", profile, back, err)
			}
			old := furnitureBounds(input)
			after := furnitureBounds(got[2:])
			if math.Abs(old[0][2]-after[0][2]) > 1e-7 || math.Abs(old[1][2]-after[1][2]) > 1e-7 {
				t.Fatalf("%s support height changed", profile)
			}
			for _, face := range got[2:] {
				if face.ID != 1 || unit(cross(subtract(face.B, face.A), subtract(face.C, face.A))) == (Vec{}) {
					t.Fatalf("%s bad triangle: %v", profile, face)
				}
				for _, v := range []Vec{face.A, face.B, face.C} {
					if binding.Degrees == 0 {
						for i, x := range v {
							if x < old[0][i]-1e-7 || x > old[1][i]+1e-7 {
								t.Fatalf("%s: %v outside bounds", profile, v)
							}
						}
					} else {
						s, c := math.Sincos(binding.Degrees * math.Pi / 180)
						x, y := v[0]-1.5, v[1]-1.5
						if math.Abs(x*c+y*s) > .265001 || math.Abs(-x*s+y*c) > .335001 {
							t.Fatalf("%s outside original rotated bounds: %v", profile, v)
						}
					}
				}
			}
			if kind == "fridge" {
				marks := SurfaceParts(Part{Kind: kind, Back: back}, got[2:], .01)
				if !slices.Contains(marks, "front") {
					t.Fatal("lost appliance front")
				}
			}
		}
	}
}

func TestCatalogAcceptsBoundLocalMeshAndRejectsInvalidInput(t *testing.T) {
	spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "chair"}, 2: {Kind: "wall"}, 3: {Kind: "chair"}}}
	input := fixtureOnly(t, "chair", "a").Faces
	a, b, c, d := Vec{}, Vec{1, 0, 0}, Vec{0, 1, 0}, Vec{0, .5, 1}
	mesh := []CatalogTriangle{{a, b, c, "oak"}, {a, b, d, "linen"}, {a, c, d, "oak"}, {b, c, d, "oak"}}
	asset := CatalogBinding{Index: 1, Profile: "dining_chair", Back: "a", Triangles: mesh, DimensionsMM: [3]int{1000, 1000, 880}}
	badHeight := asset
	badHeight.DimensionsMM[2] = 600
	if _, err := ApplyCatalog(input, spec, []CatalogBinding{badHeight}); err == nil {
		t.Fatal("stretched product to a different height")
	}
	out, err := ApplyCatalog(input, spec, []CatalogBinding{asset})
	if err != nil || len(out) != 4 || out[0].ID != 1 || out[1].Tone != studioFinishTag+uint8(linen) || furnitureBounds(input) != furnitureBounds(out) {
		t.Fatalf("invalid mapped asset %v %v", err, out)
	}
	for _, bad := range [][]CatalogBinding{{asset, asset}, {{Index: 2, Profile: "bed"}}, {{Index: 3, Profile: "dining_chair"}}, {{Index: 1, Profile: "unknown"}}, {{Index: 1, Profile: "bed"}}, {{Index: 1, Profile: "dining_chair", Degrees: math.NaN()}}, {{Index: 1, Profile: "dining_chair", Triangles: []CatalogTriangle{}}}} {
		if _, err := ApplyCatalog(input, spec, bad); err == nil {
			t.Fatalf("accepted bad binding %v", bad)
		}
	}
	for _, bad := range []CatalogTriangle{{a, b, c, "unknown"}, {a, a, c, "oak"}, {a, b, Vec{0, 2, 0}, "oak"}, {a, b, Vec{0, math.NaN(), 0}, "oak"}} {
		asset.Triangles[0] = bad
		if _, err := ApplyCatalog(input, spec, []CatalogBinding{asset}); err == nil {
			t.Fatal("accepted invalid triangle")
		}
	}
}

func TestCatalogRejectsDisjointInstancesAndExcessTrianglesAtomically(t *testing.T) {
	spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "chair"}, 8: {Kind: "wall"}}}
	chair := fixtureOnly(t, "chair", "a").Faces
	binding := []CatalogBinding{{Index: 1, Profile: "dining_chair", Back: "a"}}
	split := append(slices.Clone(chair), renderPanel(-1, 8)...)
	split = append(split, chair...)
	full := make([]Face, 1<<17)
	for i := range full {
		full[i].ID = 8
	}
	copy(full, chair)
	for _, input := range [][]Face{split, full} {
		if out, err := ApplyCatalog(input, spec, binding); err == nil || out != nil {
			t.Fatalf("partial or over-budget import allowed: %d", len(out))
		}
	}
}

func TestCatalogKeepsDeskSupportAndFurnishingSchedule(t *testing.T) {
	spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "desk", FinishID: "desk_oak"}}}
	input, _ := RefineFurniture(fixtureOnly(t, "desk", "d").Faces, spec)
	_, _, prior, err := FurnishScene(input, spec)
	if err != nil || len(prior) == 0 {
		t.Fatal(err, prior)
	}
	placed, err := ApplyCatalog(input, spec, []CatalogBinding{{Index: 1, Profile: "desk", Back: "d"}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, current, err := FurnishScene(placed, spec)
	if err != nil || !slices.Equal(prior, current) {
		t.Fatalf("desk support changed: %v %v %v", err, prior, current)
	}
}
