package whitebox

import (
	"math"
	"testing"
)

func fixtureOnly(t *testing.T, kind, back string, supports ...Part) *Mesh {
	t.Helper()
	f := Part{Kind: kind, Back: back, A: Point{100, 100}, B: Point{200, 200}}
	m := &Mesh{}
	m.part(f)
	if !m.fixture(f, Plan{Furniture: append([]Part{f}, supports...), Scale: .01, Height: 2.9}) {
		t.Fatal("unknown fixture", kind)
	}
	return m
}

func TestFixtureSinkSupportAndRecess(t *testing.T) {
	table := Part{Kind: "table", A: Point{80, 80}, B: Point{210, 210}}
	counter := Part{Kind: "counter", A: Point{90, 90}, B: Point{260, 260}}
	desk, island := table, counter
	desk.Kind = "desk"
	island.Kind = "island"
	touch := counter
	touch.A[0] = 200
	for _, tc := range []struct {
		name  string
		parts []Part
		z     float64
	}{
		{"table", []Part{table}, .78},
		{"desk", []Part{desk}, .78},
		{"counter", []Part{counter}, .89},
		{"island", []Part{island}, .89},
		{"raised counter", []Part{table, counter}, .89},
		{"raised reversed", []Part{counter, table}, .89},
		{"stand", nil, .89},
		{"touching", []Part{touch}, .89},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fixtureOnly(t, "sink", "a", tc.parts...)
			supported := tc.name != "stand" && tc.name != "touching"
			floor := false
			for _, s := range m.solids {
				if s.z0 == 0 {
					floor = true
				}
			}
			if floor == supported || !m.Intersects(Vec{1.42, 1.45, tc.z + .005}) {
				t.Fatal("floating sink or spurious stand")
			}
			if m.Intersects(Vec{1.42, 1.45, tc.z + .054}) || !m.Intersects(Vec{1.09, 1.45, tc.z + .054}) {
				t.Fatal("missing physical recess")
			}
			if !m.Intersects(Vec{1.5, 1.07, tc.z + .15}) {
				t.Fatal("missing tap")
			}
		})
	}
	basin := fixtureOnly(t, "basin", "a", counter)
	if basin.Intersects(Vec{1.5, 1.5, .56}) || basin.Intersects(Vec{1.42, 1.45, .95}) || !basin.Intersects(Vec{1.09, 1.45, .95}) {
		t.Fatal("nested vanity or filled bowl")
	}
}

func TestFixtureDrumFacesOutwards(t *testing.T) {
	for back, dir := range map[string]Vec{"a": {0, 1, 0}, "b": {-1, 0, 0}, "c": {0, -1, 0}, "d": {1, 0, 0}} {
		for _, kind := range []string{"washer", "dryer"} {
			m := fixtureOnly(t, kind, back)
			end := dot(Vec{1.5, 1.5, 0}, dir) + .5
			n := 0
			for _, f := range m.Faces {
				if math.Abs(dot(f.A, dir)-end) < 1e-7 && math.Abs(dot(f.B, dir)-end) < 1e-7 && math.Abs(dot(f.C, dir)-end) < 1e-7 {
					n++
					if dot(cross(subtract(f.B, f.A), subtract(f.C, f.A)), dir) <= 0 {
						t.Fatal("inward door", back, kind)
					}
				}
			}
			if n == 0 {
				t.Fatal("missing front cover")
			}
		}
	}
}

func TestFixtureGymEquipmentHasDistinctPhysicalProfiles(t *testing.T) {
	elliptical := fixtureOnly(t, "elliptical", "a")
	treadmill := fixtureOnly(t, "treadmill", "a")
	if elliptical.Intersects(Vec{1.33, 1.86, .15}) || !treadmill.Intersects(Vec{1.33, 1.86, .15}) {
		t.Fatal("elliptical incorrectly has a running belt")
	}
	for _, kind := range []string{"sink", "basin", "treadmill", "elliptical", "washer", "dryer", "wardrobe", "cabinet", "chair"} {
		for _, back := range []string{"a", "b", "c", "d", "m"} {
			m := fixtureOnly(t, kind, back)
			for _, f := range m.Faces {
				for _, v := range []Vec{f.A, f.B, f.C} {
					if v[0] < 1-1e-8 || v[0] > 2+1e-8 || v[1] < 1-1e-8 || v[1] > 2+1e-8 || v[2] < 0 || v[2] > 2.9 || f.ID != 1 {
						t.Fatal("altered plan or identity", kind, back, v)
					}
				}
			}
		}
	}
}
