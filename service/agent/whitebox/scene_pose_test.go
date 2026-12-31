package whitebox

import (
	"math"
	"slices"
	"testing"
)

func TestPoseFurnitureRotationPreservesSourceAndStaticFaces(t *testing.T) {
	for _, kind := range []string{"chair", "bench", "desk", "table", "sofa", "bed"} {
		spec := MaterialSpec{Components: map[int]Finish{1: {Kind: kind}, 8: {Kind: "window"}}}
		ff, _ := RefineFurniture(fixtureOnly(t, kind, "a").Faces, spec)
		ff = append(renderPanel(-1, 8), ff...)
		frozen := slices.Clone(ff)
		got, err := PoseFurniture(ff, spec, []FurniturePose{{Index: 1, Degrees: 90, Width: .6, Depth: .8}})
		if err != nil || !slices.Equal(ff, frozen) || len(got) != len(ff) || !slices.Equal(got[:2], ff[:2]) {
			t.Fatalf("%s bad pose %v", kind, err)
		}
		for i, f := range got[2:] {
			before := ff[2+i]
			if f.ID != before.ID || f.Tone != before.Tone {
				t.Fatal("changed identity or material")
			}
			want := Vec{1.5 - .8*(before.A[1]-1.5), 1.5 + .6*(before.A[0]-1.5), before.A[2]}
			if d := subtract(f.A, want); dot(d, d) > 1e-16 {
				t.Fatalf("%s wrong pivot or turn %v want %v", kind, f.A, want)
			}
		}
	}
}

func TestPoseFurnitureLoungeAndFootrestHaveGroundSupportAndCorrectFacing(t *testing.T) {
	for _, a := range []struct{ kind, name, finish string }{
		{"chair", "lounge_chair", "chair_oak_linen"}, {"bench", "ottoman", "bench_oak_linen"},
	} {
		for side, back := range []string{"a", "b", "c", "d"} {
			spec := MaterialSpec{Components: map[int]Finish{1: {Kind: a.kind, FinishID: a.finish}}}
			original, _ := RefineFurniture(fixtureOnly(t, a.kind, back).Faces, spec)
			pose := FurniturePose{Index: 1, Asset: a.name, Degrees: 31, Width: .84, Depth: .73}
			got, err := PoseFurniture(original, spec, []FurniturePose{pose})
			if err != nil || len(got) < 120 || slices.Equal(got, original) {
				t.Fatal(a.name, err)
			}
			s, c := math.Sincos(pose.Degrees * math.Pi / 180)
			lo, hi := 1., 0.
			cloth, wood := 0, 0
			high := 0
			for _, f := range got {
				if f.ID != 1 || unit(cross(subtract(f.B, f.A), subtract(f.C, f.A))) == (Vec{}) {
					t.Fatalf("invalid %s triangle %v", a.name, f)
				}
				code, _ := studioFurnitureFinish(f, spec.Components[1], "")
				switch code {
				case linen:
					cloth++
				case oak:
					wood++
				}
				for _, q := range []Vec{f.A, f.B, f.C} {
					x, y := q[0]-1.5, q[1]-1.5
					u, v := (x*c+y*s)/pose.Width, (-x*s+y*c)/pose.Depth
					if !validPosition(q) || math.Max(math.Abs(u), math.Abs(v)) > .500001 {
						t.Fatalf("%s outside pose at %v %v", a.name, u, v)
					}
					lo = min(lo, q[2])
					hi = max(hi, q[2])
					if a.kind == "chair" && q[2] > .83 {
						high++
						if []float64{-v, u, v, -u}[side] < .15 {
							t.Fatalf("armchair back turned away from %s at %v %v", back, u, v)
						}
					}
				}
			}
			if math.Abs(lo) > 1e-8 || math.Abs(hi-furnitureBounds(original)[1][2]) > 1e-8 || wood == 0 || cloth == 0 || (a.kind == "chair" && high == 0) {
				t.Fatalf("%s support,height,materials %v %v / %d %d", a.name, lo, hi, wood, cloth)
			}
		}
	}
}

func TestPoseFurnitureRejectsInvalidOrOverBudget(t *testing.T) {
	spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "chair"}, 2: {Kind: "wall"}}}
	input := fixtureOnly(t, "chair", "d").Faces
	for _, bad := range [][]FurniturePose{
		{{Index: 2}}, {{Index: 3}}, {{Index: 1}, {Index: 1}}, {{Index: 1, Asset: "ottoman"}}, {{Index: 1, Asset: "unknown"}},
		{{Index: 1, Degrees: math.NaN()}}, {{Index: 1, Degrees: math.Inf(1)}}, {{Index: 1, Depth: .6}},
		{{Index: 1, Width: -1, Depth: .6}}, {{Index: 1, Width: math.NaN(), Depth: 1}},
	} {
		if _, err := PoseFurniture(input, spec, bad); err == nil {
			t.Fatal("invalid pose accepted", bad)
		}
	}
	large := make([]Face, 1<<17)
	copy(large, input)
	if _, err := PoseFurniture(large, spec, []FurniturePose{{Index: 1, Asset: "lounge_chair"}}); err == nil {
		t.Fatal("over budget")
	}
}

func TestPoseFurnitureKeepsSourceFinishesAndRejectsUncertainChairBack(t *testing.T) {
	spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "chair", FinishID: "chair_oak_linen"}}}
	ff, _ := RefineFurniture(fixtureOnly(t, "chair", "c").Faces, spec)
	for i := range ff {
		if ff[i].Tone == studioFinishTag+uint8(linen) {
			ff[i].Tone = studioFinishTag + uint8(blueLinen)
		}
		if ff[i].Tone == studioFinishTag+uint8(oak) {
			ff[i].Tone = studioFinishTag + uint8(charcoal)
		}
	}
	pose := []FurniturePose{{Index: 1, Asset: "lounge_chair"}}
	seat, err := PoseFurniture(ff, spec, pose)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range seat {
		code, _ := studioFurnitureFinish(f, spec.Components[1], "")
		if code != blueLinen && code != charcoal {
			t.Fatalf("lost custom finish on asset %d", code)
		}
	}
	if _, err := PoseFurniture(fixtureOnly(t, "bench", "m").Faces, spec, pose); err == nil {
		t.Fatal("chair with no back was given an invented orientation")
	}
}

func TestPoseFurnitureWholeTurnsDoNotChangeUnscaledMesh(t *testing.T) {
	spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "desk"}}}
	ff, _ := RefineFurniture(fixtureOnly(t, "desk", "b").Faces, spec)
	for _, angle := range []float64{0, 360, -720} {
		got, err := PoseFurniture(ff, spec, []FurniturePose{{Index: 1, Degrees: angle}})
		if err != nil || !slices.Equal(ff, got) {
			t.Fatal("no-op damaged the input", angle, err)
		}
	}
}
