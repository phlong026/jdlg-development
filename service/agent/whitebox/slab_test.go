package whitebox

import (
	"math"
	"slices"
	"testing"
)

func slabRect(x, y, u, v int) Plan {
	return Plan{Outline: []Point{{x, y}, {u, y}, {u, v}, {x, v}}, Scale: .01, Height: 2.9}
}

func checkSlabArea(t *testing.T, m Mesh, want float64) {
	t.Helper()
	if len(m.Parts) != 1 || m.Parts[0].Kind != "floor" {
		t.Fatal("expected a single shared floor", m.Parts)
	}
	area := 0.
	for _, f := range m.Faces {
		if f.ID != 1 || f.A[2] != 0 || f.B[2] != 0 || f.C[2] != 0 {
			t.Fatal("misbound slab", f)
		}
		a := cross(subtract(f.B, f.A), subtract(f.C, f.A))[2] / 2
		if a <= 0 {
			t.Fatal("inverted floor", f)
		}
		area += a
	}
	if math.Abs(want-area) > 1e-8 {
		t.Fatalf("mesh area %.8f, want %.8f", area, want)
	}
}

func TestMeshSlabSharesOverlapOnce(t *testing.T) {
	a, b := slabRect(0, 0, 100, 100), slabRect(60, 0, 160, 100)
	slices.Reverse(b.Outline)
	m := Mesh{}
	cells, err := m.floorSlab([]Plan{a, b})
	if err != nil || len(cells) != 3 {
		t.Fatal(cells, err)
	}
	for i, want := range [][]int{{0}, {0, 1}, {1}} {
		if !slices.Equal(cells[i].Rooms, want) || len(cells[i].Fitted) != 0 {
			t.Fatal("lost room attribution", cells[i])
		}
	}
	checkSlabArea(t, m, 1.6)
}

func TestMeshSlabFittedContactAndRealGaps(t *testing.T) {
	a, b := slabRect(100, 100, 200, 200), slabRect(210, 100, 300, 200)
	a.Furniture = []Part{
		{Kind: "wardrobe", A: Point{70, 100}, B: Point{97, 200}, Back: "d"},
		{Kind: "cabinet", A: Point{200, 110}, B: Point{240, 170}, Back: "b"},
		{Kind: "cabinet", A: Point{200, 120}, B: Point{240, 170}, Back: "b"},
		{Kind: "counter", A: Point{110, 110}, B: Point{120, 120}, Back: "a"},
		{Kind: "counter", A: Point{100, 204}, B: Point{150, 230}, Back: "c"},
		{Kind: "bed", A: Point{110, 80}, B: Point{170, 130}, Back: "a"},
	}
	m := Mesh{}
	cells, err := m.floorSlab([]Plan{a, b})
	if err != nil {
		t.Fatal(err)
	}
	checkSlabArea(t, m, 1+.9+.27+.06)
	// Only actual cabinet footprints extend the floor. A gap does not
	// become a corridor, and a cabinet never steals another room's index.
	for _, test := range []struct {
		x, y          int
		rooms, fitted []int
	}{
		{75, 151, nil, []int{0}}, {99, 151, nil, nil}, {115, 115, []int{0}, []int{0}},
		{230, 130, []int{1}, []int{0}}, {205, 130, nil, []int{0}}, {205, 180, nil, nil},
		{135, 90, nil, nil}, {135, 210, nil, nil},
	} {
		hits := 0
		for _, c := range cells {
			if c.Rooms == nil || c.Fitted == nil {
				t.Fatal("ownership must serialize as arrays", c)
			}
			lo, hi := c.Polygon[0], c.Polygon[2]
			if test.x >= lo[0] && test.x < hi[0] && test.y >= lo[1] && test.y < hi[1] {
				hits++
				if !slices.Equal(c.Rooms, test.rooms) || !slices.Equal(c.Fitted, test.fitted) {
					t.Fatal("incorrect ownership", test, c)
				}
			}
		}
		if hits > 1 || (hits == 0) != (len(test.rooms)+len(test.fitted) == 0) {
			t.Fatal("unexpected coverage", test, hits)
		}
	}
}

func TestMeshSlabConcavityAndBandMerging(t *testing.T) {
	r := demoPlan()
	// Unrelated coordinates in the left room should not subdivide the right one.
	plans := []Plan{r, slabRect(550, 10, 650, 490)}
	m := Mesh{}
	cells, err := m.floorSlab(plans)
	if err != nil || len(cells) != 3 {
		t.Fatal("unexpected subdivisions", cells, err)
	}
	checkSlabArea(t, m, 17.72+4.8)
}

func TestMeshSlabAngledAndMismatchedInputs(t *testing.T) {
	d := Plan{Outline: []Point{{0, 0}, {0, 100}, {200, 0}}, Scale: .01, Height: 2.9}
	r := slabRect(0, 0, 100, 100)
	m := Mesh{}
	cells, err := m.floorSlab([]Plan{d})
	if err != nil || len(cells) != 1 || !slices.Equal(cells[0].Rooms, []int{0}) {
		t.Fatal(cells, err)
	}
	checkSlabArea(t, m, 1)
	other := r
	other.Scale = .009
	for _, plans := range [][]Plan{nil, {r, other}, {d, r}, {r, d}} {
		m = Mesh{}
		if _, err := m.floorSlab(plans); err == nil || len(m.Faces) != 0 || len(m.Parts) != 0 {
			t.Fatal("accepted invalid or unsupported batch", plans)
		}
	}
}

func TestMeshSlabZoneEvidenceOnly(t *testing.T) {
	a, b := slabRect(100, 100, 300, 260), slabRect(70, 200, 300, 400)
	a.Cuts = []Part{{Kind: "open", A: Point{300, 260}, B: Point{100, 260}}}
	b.Cuts = []Part{{Kind: "open", A: Point{70, 200}, B: Point{300, 200}}}
	c := SlabCell{Polygon: slabRect(100, 200, 300, 260).Outline, Rooms: []int{0, 1}}
	check := func(want int, spaces ...Plan) {
		t.Helper()
		got := ZoneOwners([]SlabCell{c}, spaces)
		if !slices.Equal(got, []int{want}) {
			t.Fatalf("got %v, want owner %d", got, want)
		}
	}
	check(-1, a, b)
	b.Furniture = []Part{{Kind: "cabinet", A: Point{70, 200}, B: Point{97, 310}, Back: "d"}}
	check(1, a, b)
	check(0, b, a)
	check(-1, a, Plan{Scale: b.Scale, Outline: b.Outline, Furniture: b.Furniture, Cuts: []Part{{Kind: "unknown", A: Point{70, 200}, B: Point{300, 200}}}})
	b.Furniture[0].B[0] = 96
	check(-1, a, b)
	b.Furniture[0].B[0] = 100
	b.Furniture[0].Kind = "desk"
	check(-1, a, b)
	b.Furniture[0].Kind = "cabinet"
	a.Furniture = []Part{{Kind: "counter", A: Point{300, 190}, B: Point{340, 260}, Back: "b"}}
	check(-1, a, b)
	a.Furniture = nil
	a.Cuts = nil
	check(-1, a, b)
	c.Fitted = []int{1}
	check(1, a, b)
	c.Fitted = []int{0, 1}
	check(-1, a, b)
	c.Fitted = nil
	c.Rooms = []int{0}
	check(0, a, b)
	c.Rooms = []int{0, 1, 2}
	check(-1, a, b, b)
}

func TestMeshSlabZoneRotated(t *testing.T) {
	a, b := slabRect(100, 100, 300, 260), slabRect(200, 100, 400, 260)
	a.Cuts = []Part{{Kind: "open", A: Point{300, 100}, B: Point{300, 260}}}
	b.Cuts = []Part{{Kind: "open", A: Point{200, 260}, B: Point{200, 100}}}
	a.Furniture = []Part{{Kind: "wardrobe", A: Point{230, 260}, B: Point{300, 305}, Back: "c"}}
	m := Mesh{}
	cells, err := m.floorSlab([]Plan{a, b})
	if err != nil {
		t.Fatal(err)
	}
	got := ZoneOwners(cells, []Plan{a, b})
	if !slices.Equal(got, []int{0, 0, 1, 0}) {
		t.Fatal(cells, got)
	}
}

func TestMeshSlabCabinetCannotClaimAnotherRoom(t *testing.T) {
	a, b := slabRect(0, 0, 300, 300), slabRect(320, 0, 600, 300)
	a.Furniture = []Part{{Kind: "cabinet", A: Point{270, 50}, B: Point{360, 240}, Back: "b"}}
	for _, plans := range [][]Plan{{a, b}, {b, a}} {
		cells, err := slabCells(plans)
		if err != nil {
			t.Fatal(err)
		}
		owners := ZoneOwners(cells, plans)
		found := false
		for i, c := range cells {
			if len(c.Fitted) == 0 || len(c.Rooms) == 0 || c.Rooms[0] == c.Fitted[0] {
				continue
			}
			found = true
			if owners[i] != -1 {
				t.Fatalf("foreign cabinet claimed a neighbour's floor: cell=%+v owner=%d", c, owners[i])
			}
		}
		if !found {
			t.Fatal("test needs a fitted crossing")
		}
	}
}

func TestMeshSlabCrossedWallNeedsBothFaces(t *testing.T) {
	a, b := slabRect(0, 0, 300, 300), slabRect(320, 0, 600, 300)
	cab := Part{Kind: "wardrobe", A: Point{270, 50}, B: Point{360, 240}, Back: "b"}
	a.Furniture = []Part{cab}
	scene, err := Assemble("page", []Space{{ID: "left", Plan: a}, {ID: "right", Plan: b}})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range scene.Components {
		if FittedCrossesWall(cab, c) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want exactly one pierced wall, got %d", n)
	}

	near := Part{Kind: "wall", A: Point{120, 210}, B: Point{330, 210}}
	far := Part{Kind: "wall", A: Point{330, 225}, B: Point{120, 225}}
	wall := Component{Part: far, Opposite: &near}
	if !FittedCrossesWall(cab, wall) {
		t.Fatal("reversed horizontal wall missed")
	}
	for _, edit := range []func(*Part, *Component){
		func(f *Part, w *Component) { f.B[1] = 225 },
		func(f *Part, w *Component) { f.A[1] = 210 },
		func(f *Part, w *Component) { f.A[0] = 330 },
		func(f *Part, w *Component) { f.Kind = "chair" },
		func(f *Part, w *Component) { w.Kind = "window" },
		func(f *Part, w *Component) { w.Kind = "virtual" },
		func(f *Part, w *Component) { w.Opposite = nil },
	} {
		f, w := cab, wall
		edit(&f, &w)
		if FittedCrossesWall(f, w) {
			t.Fatal("false penetration", f, w)
		}
	}
}
