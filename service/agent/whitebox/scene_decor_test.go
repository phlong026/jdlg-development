package whitebox

import (
	"math"
	"reflect"
	"slices"
	"testing"
)

func TestDecorIsStableAcrossViewsAndRespectsBasinRim(t *testing.T) {
	for _, back := range []string{"a", "b", "c", "d"} {
		m := fixtureOnly(t, "basin", back)
		spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "basin", FinishID: "basin_vessel_oak"}, 80: {Kind: "wall"}}}
		ff, _ := RefineFurniture(m.Faces, spec)
		saved := slices.Clone(ff)
		got, updated, items, err := FurnishScene(ff, spec)
		if err != nil || len(items) != 2 || items[0].Kind != "diffuser" || items[1].Kind != "soap" {
			t.Fatalf("%s: %#v %v", back, items, err)
		}
		if len(spec.Components) != 2 || !slices.Equal(ff, saved) || !slices.Equal(got[:len(ff)], ff) || updated.validate() != nil {
			t.Fatal("changed host")
		}
		if len(updated.Components) != 4 || items[0].Index <= 80 || items[0].Index == items[1].Index {
			t.Fatal("invalid instance identity")
		}
		for _, item := range items {
			if item.Host != 1 || math.Abs(item.Center[2]-.5*item.Size[2]-.97) > 1e-6 {
				t.Fatalf("unsupported %v", item)
			}
			for k := range 2 {
				if item.Center[k]-.5*item.Size[k] < 1 || item.Center[k]+.5*item.Size[k] > 2 {
					t.Fatal("off support")
				}
			}
			switch back {
			case "a":
				if item.Center[1] > 1.21 {
					t.Fatal("wrong rim")
				}
			case "b":
				if item.Center[0] < 1.79 {
					t.Fatal("wrong rim")
				}
			case "c":
				if item.Center[1] < 1.79 {
					t.Fatal("wrong rim")
				}
			case "d":
				if item.Center[0] > 1.21 {
					t.Fatal("wrong rim")
				}
			}
		}
		again, _, other, err := FurnishScene(ff, spec)
		if err != nil || !slices.Equal(got, again) || !reflect.DeepEqual(other, items) {
			t.Fatal("unstable decor")
		}
		for _, f := range got[len(ff):] {
			material, _ := studioFurnitureFinish(f, updated.Components[f.ID], "")
			if material == neutral || material == glazing || unit(cross(subtract(f.B, f.A), subtract(f.C, f.A))) == (Vec{}) {
				t.Fatalf("bad surface %#v", f)
			}
		}
		for _, eye := range []Vec{{1.6, .1, 1.7}, {.4, .2, 1.9}} {
			view, err := RenderSurfaces(t.Context(), got, Camera{Eye: eye, Look: Vec{1.5, 1.5, .95}, FOV: 70}, 400, 300)
			if err != nil || !slices.Contains(view.IDs, items[0].Index) {
				t.Fatalf("not projected %s %v", back, err)
			}
		}
	}
}

func TestDecorPlacementNeedsSupportAndClearance(t *testing.T) {
	for _, kind := range []string{"table", "desk"} {
		m := fixtureOnly(t, kind, "a")
		spec := MaterialSpec{Components: map[int]Finish{1: {Kind: kind}}}
		detailed, _ := RefineFurniture(m.Faces, spec)
		_, _, items, err := FurnishScene(detailed, spec)
		if err != nil || len(items) != 2 || items[0].Host != 1 || items[1].Host != 1 {
			t.Fatalf("%s: %v %v", kind, items, err)
		}
		// Cover the whole desktop with an unknown solid, including an empty
		// volume inside its faces. Leave the original host untouched.
		block := furnitureMesh{id: 77, tone: 200}
		block.rounded(furnitureBlock{lo: Vec{1, 1, .76}, hi: Vec{2, 2, 1.4}}, .02, .003, 1)
		_, _, items, err = FurnishScene(append(detailed, block.faces...), spec)
		if err != nil || len(items) != 0 {
			t.Fatalf("object inside solid: %v %v", items, err)
		}
		// A missing surface cannot bear a physical accessory.
		var open []Face
		for _, f := range detailed {
			if f.A[2] != tableTop || f.B[2] != tableTop || f.C[2] != tableTop {
				open = append(open, f)
			}
		}
		_, _, items, err = FurnishScene(open, spec)
		if err != nil || len(items) != 0 {
			t.Fatalf("floating decor: %v %v", items, err)
		}
	}
}

func TestDecorLampRequiresAdjacentHeadboardAndBelongsToOneCabinet(t *testing.T) {
	m := &Mesh{}
	spec := MaterialSpec{Components: map[int]Finish{}}
	for i, f := range []Part{
		{Kind: "bed", Back: "a", A: Point{100, 100}, B: Point{270, 310}},
		{Kind: "cabinet", Back: "a", A: Point{40, 100}, B: Point{100, 150}},
		{Kind: "cabinet", Back: "a", A: Point{40, 260}, B: Point{100, 310}},
	} {
		m.part(f)
		if !m.fixture(f, Plan{Scale: .01, Height: 3}) {
			t.Fatal(f.Kind)
		}
		spec.Components[i+1] = Finish{Kind: f.Kind}
	}
	ff, _ := RefineFurniture(m.Faces, spec)
	_, _, items, err := FurnishScene(ff, spec)
	if err != nil || len(items) != 1 || items[0].Host != 2 || items[0].Kind != "lamp" {
		t.Fatalf("lamp on unrelated cabinet %v %v", items, err)
	}
}

func TestDecorNoOrphanedObjectsAtCapacity(t *testing.T) {
	ff := fixtureOnly(t, "desk", "d").Faces
	spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "desk"}, 65535: {Kind: "floor"}}}
	got, _, items, err := FurnishScene(ff, spec)
	if err != nil || len(items) > 0 || !slices.Equal(got, ff) {
		t.Fatal("overflowed instance channel")
	}
	delete(spec.Components, 65535)
	large := make([]Face, 1<<17)
	for i := range large {
		large[i] = Face{A: Vec{0, 0, 0}, B: Vec{1, 0, 0}, C: Vec{0, 1, 0}, ID: 33, Tone: 200}
	}
	copy(large, ff)
	got, _, items, err = FurnishScene(large, spec)
	if err != nil || len(items) > 0 || !slices.Equal(got, large) {
		t.Fatal("overflowed mesh budget")
	}
}
