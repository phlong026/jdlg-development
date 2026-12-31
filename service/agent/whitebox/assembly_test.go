package whitebox

import (
	"context"
	"reflect"
	"testing"
)

func suite() []Space {
	a := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 0}, {300, 0}, {300, 400}, {0, 400}},
		Cuts: []Part{{Kind: "door", A: Point{300, 100}, B: Point{300, 190}}, {Kind: "window", A: Point{300, 230}, B: Point{300, 350}}}}
	b := Plan{Scale: .01, Height: 2.9, Outline: []Point{{320, 0}, {320, 400}, {610, 400}, {610, 0}},
		Cuts:      []Part{{Kind: "door", A: Point{320, 191}, B: Point{320, 101}}, {Kind: "window", A: Point{320, 350}, B: Point{320, 230}}},
		Furniture: []Part{{Kind: "wardrobe", A: Point{550, 20}, B: Point{610, 250}, Back: "b"}}}
	return []Space{{"X", a}, {"Y", b}}
}

func TestFloorPhysicalInstancesAndNeighbours(t *testing.T) {
	rooms := suite()
	scene, e := Assemble("F", rooms)
	if e != nil {
		t.Fatal(e)
	}
	counts := map[string]int{}
	for _, c := range scene.Components {
		if len(c.Rooms) == 2 {
			counts[c.Kind]++
		}
	}
	if len(scene.Links) != 2 || counts["door"] != 1 || counts["window"] != 1 || counts["wall"] < 2 {
		t.Fatal(scene.Links, counts)
	}
	for _, l := range scene.Links {
		if l.Passage != (l.Kind == "door") {
			t.Fatal(l)
		}
	}
	if scene.Mesh.WallAt(Vec{3.1, 1.5, 1.5}) || !scene.Mesh.WallAt(Vec{3.1, .5, 1.5}) || !scene.Mesh.WallAt(Vec{3.1, 2.6, .5}) {
		t.Fatal("shared wall depth or cut")
	}
	swapped, e := Assemble("F", []Space{rooms[1], rooms[0]})
	if e != nil || !reflect.DeepEqual(scene.Components, swapped.Components) || !reflect.DeepEqual(scene.Links, swapped.Links) {
		t.Fatal("order-dependent identity", e)
	}
	// The camera in X sees the cabinet in Y only through the actual shared door.
	f, e := Render(context.Background(), scene.Mesh.Faces, Camera{Eye: Vec{1.5, 1.45, 1.5}, Look: Vec{2.5, 1.45, 1.5}, FOV: 65}, 240, 180)
	if e != nil || f.IDs[90*240+120] == 0 || scene.Mesh.Parts[f.IDs[90*240+120]-1].Kind != "wardrobe" {
		t.Fatal("missing cross-room perspective", e)
	}
}

func TestFloorCabinetAndUnknownAreNotPassages(t *testing.T) {
	rooms := suite()
	rooms[0].Plan.Cuts = []Part{{Kind: "open", A: Point{300, 0}, B: Point{300, 400}}}
	rooms[1].Plan.Cuts = []Part{{Kind: "open", A: Point{320, 0}, B: Point{320, 400}}}
	rooms[0].Plan.Furniture = []Part{{Kind: "cabinet", A: Point{300, 0}, B: Point{320, 180}, Back: "b"}}
	got, err := Assemble("test", rooms)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for _, c := range got.Components {
		kinds[c.Kind] = true
		if c.Kind == "cabinet_edge" && c.Index != 0 {
			t.Fatal("extruded cabinet face")
		}
	}
	if !kinds["cabinet_edge"] || !kinds["virtual"] || got.Mesh.WallAt(Vec{3, 1.5, 1.5}) {
		t.Fatal(kinds)
	}
	rooms[1].Plan.Cuts[0].Kind = "unknown"
	got, err = Assemble("test", rooms)
	if err != nil || len(got.Links) > 0 {
		t.Fatal(err, got)
	}
}

func TestFloorNoJoinThroughConflictingOrDistantEdge(t *testing.T) {
	for _, edit := range []func([]Space){
		func(r []Space) { r[1].Plan.Cuts[0].Kind = "window" },
		func(r []Space) { r[1].Plan.Cuts[0].A[1] = 206 },
		func(r []Space) { r[1].Plan.Cuts = nil },
		func(r []Space) {
			r[1].Plan.Outline[0][0] = 360
			r[1].Plan.Outline[1][0] = 360
			for i := range r[1].Plan.Cuts {
				r[1].Plan.Cuts[i].A[0] = 360
				r[1].Plan.Cuts[i].B[0] = 360
			}
		},
	} {
		r := suite()
		edit(r)
		scene, e := Assemble("L", r)
		if e != nil {
			t.Fatal(e)
		}
		for _, l := range scene.Links {
			if l.Passage {
				t.Fatal(l)
			}
		}
	}
	for _, edit := range []func([]Space){func(r []Space) { r[1].ID = r[0].ID }, func(r []Space) { r[0].Plan.Scale = .02 }, func(r []Space) { r[0].Plan.Cuts[0].B[0]++ }} {
		r := suite()
		edit(r)
		if _, err := Assemble("L", r); err == nil {
			t.Fatal("bad evidence")
		}
	}
}

func TestFloorSharedVirtualFollowsSupportedZone(t *testing.T) {
	p := Plan{Scale: .01, Height: 2.8, Outline: []Point{{0, 0}, {350, 0}, {350, 310}, {0, 310}},
		Cuts: []Part{{Kind: "open", A: Point{350, 310}, B: Point{0, 310}}}}
	q := Plan{Scale: .01, Height: 2.8, Outline: []Point{{0, 250}, {410, 250}, {410, 550}, {0, 550}},
		Cuts:      []Part{{Kind: "open", A: Point{0, 250}, B: Point{410, 250}}},
		Furniture: []Part{{Kind: "cabinet", A: Point{350, 250}, B: Point{410, 460}, Back: "b"}}}
	v, err := Assemble("L", []Space{{"A", p}, {"B", q}})
	if err != nil || len(v.Links) != 1 || v.Links[0].Kind != "virtual" {
		t.Fatal(err, v.Links)
	}
	q.Furniture = nil
	v, err = Assemble("L", []Space{{"A", p}, {"B", q}})
	if err != nil || len(v.Links) != 0 {
		t.Fatal("unresolved overlap cannot establish a connection")
	}
}

func TestFloorRejectObstructedPassage(t *testing.T) {
	for _, k := range []string{"door", "open"} {
		rooms := suite()
		for j := range rooms {
			rooms[j].Plan.Cuts[0].Kind = k
		}
		if k == "open" {
			rooms[1].Plan.Outline[0][0] = 300
			rooms[1].Plan.Outline[1][0] = 300
			for i := range rooms[1].Plan.Cuts {
				rooms[1].Plan.Cuts[i].A[0] = 300
				rooms[1].Plan.Cuts[i].B[0] = 300
			}
		}
		rooms[0].Plan.Blockers = [][2]Point{{{300, 90}, {300, 200}}}
		sc, err := Assemble("P", rooms)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range sc.Links {
			if l.Passage {
				t.Fatal("full-height divider", l)
			}
		}
		if len(sc.Warnings) == 0 {
			t.Fatal("missing conflict warning")
		}
	}
}

func TestFloorLandingOnlyAddsAgreedUnoccupiedGround(t *testing.T) {
	r := suite()
	m, err := Assemble("P", r)
	if err != nil {
		t.Fatal(err)
	}
	p := []Point{{0, 350}, {300, 350}, {300, 600}, {0, 600}}
	q := []Point{{100, 380}, {300, 380}, {300, 510}, {100, 510}}
	if err = m.AddLanding(r, p, q); err != nil {
		t.Fatal(err)
	}
	if len(m.Landing) != 1 || m.Landing[0][0] != (Point{100, 400}) || m.Landing[0][2] != (Point{300, 510}) {
		t.Fatal(m.Landing)
	}
}

func TestFloorFarParallelLineCannotFragmentLocalInterface(t *testing.T) {
	a := segment(Part{Kind: "virtual", A: Point{0, 100}, B: Point{200, 100}}, 0)
	b := segment(Part{Kind: "virtual", A: Point{200, 100}, B: Point{0, 100}}, 1)
	distant := segment(Part{Kind: "virtual", A: Point{96, 600}, B: Point{37, 600}}, 1)
	got, err := fragments([]edge{a, b, distant}, nil, .01)
	if err != nil || len(got) != 3 || candidates(got, .01)[0] != 1 {
		t.Fatal("irrelevant edges must not split a common interface", err, got)
	}
}
