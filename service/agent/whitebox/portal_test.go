package whitebox

import (
	"math"
	"testing"
)

func portalRoom(t *testing.T, kind string) *Scene {
	t.Helper()
	p := Plan{Outline: []Point{{0, 0}, {300, 0}, {300, 300}, {0, 300}}, Height: 2.9, Scale: .01,
		Cuts: []Part{{Kind: kind, A: Point{80, 300}, B: Point{270, 300}}}}
	sc, e := Assemble("T", []Space{{"target", p}})
	if e != nil {
		t.Fatal(e)
	}
	return sc
}

func TestPortalThroughBothDoorFaces(t *testing.T) {
	scene, err := Assemble("T", suite())
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct {
		target, src  string
		eye, subject Vec
	}{
		{"Y", "X", Vec{2., 1.45, 1.4}, Vec{4., 1.45, 1.3}},
		{"X", "Y", Vec{4., 1.45, 1.4}, Vec{2., 1.45, 1.3}},
	} {
		portals := photoPortals(scene, pair.target, .01, nil)
		if len(portals) != 1 || portals[0].Source != pair.src || portals[0].ID != "T-D01" || !portals[0].allows(pair.eye, pair.subject) {
			t.Fatalf("missing valid door: %+v", portals)
		}
		p := portals[0]
		if p.allows(pair.subject, pair.eye) || p.allows(pair.eye, Vec{pair.subject[0], 3.3, 1.1}) || p.allows(pair.eye, Vec{math.NaN(), 1, 1}) {
			t.Fatal("borrowed window or wrong direction")
		}
	}
	p := photoPortals(scene, "X", .01, nil)[0]
	// At x=3.2 the ray crosses y=1.9 (jamb), at x=3.0 it is inside.
	if p.allows(Vec{4, 2.7, 1.4}, Vec{2.5, 1.2, 1.4}) {
		t.Fatal("only checked one side of door")
	}
	for i := range scene.Links {
		scene.Links[i].Passage = false
	}
	if len(photoPortals(scene, "X", .01, nil)) != 0 {
		t.Fatal("ignored blocked link")
	}
}

func TestPortalLandingRequiresConnectedOpenSide(t *testing.T) {
	for _, x := range []struct {
		kind string
		gap  int
		want bool
	}{{"open", 3, true}, {"open", 5, false}, {"window", 0, false}, {"unknown", 0, false}} {
		s := portalRoom(t, x.kind)
		s.Landing = [][]Point{{{75, 300 + x.gap}, {290, 300 + x.gap}, {290, 395}, {75, 395}}, {{85, 440}, {270, 440}, {270, 590}, {85, 590}}}
		list := photoPortals(s, "target", .01, nil)
		if (len(list) > 0) != x.want {
			t.Fatalf("unexpected portal for %+v: %d", x, len(list))
		}
		if !x.want {
			continue
		}
		p := list[0]
		if p.Source != "landing" || !p.allows(Vec{1.65, 3.6, 1.45}, Vec{1.65, 1, 1}) || p.allows(Vec{1.65, 5.1, 1.4}, Vec{1.65, 1, 1}) {
			t.Fatal("crossed an unmeasured gap or missed a surveyed landing")
		}
		if len(s.Rooms) != 1 || len(s.Cells) != 1 {
			t.Fatal("mutated source scene")
		}
	}
}

func TestPortalRetainedFloorNeedsIndependentAgreement(t *testing.T) {
	s := portalRoom(t, "open")
	s.Retained = [][]Point{{{0, 300}, {300, 300}, {300, 400}, {0, 400}}}
	if len(photoPortals(s, "target", .01, nil)) > 0 {
		t.Fatal("borrowed unresolved floor")
	}
	confirmed := [][]Point{{{145, 298}, {350, 298}, {350, 390}, {145, 390}}}
	list := photoPortals(s, "target", .01, confirmed)
	if len(list) != 1 || list[0].Source != "retained" {
		t.Fatal("no retained area", list)
	}
	p := list[0]
	if !p.allows(Vec{1.88, 3.5, 1.45}, Vec{1.65, 1, 1}) || p.allows(Vec{1., 3.5, 1.45}, Vec{1.65, 1, 1}) || p.allows(Vec{3.2, 3.5, 1.45}, Vec{1.65, 1, 1}) {
		t.Fatal("incorrect confirmed intersection")
	}
}

func TestPortalChecksClearWidthAndObstacles(t *testing.T) {
	for _, n := range []int{0, 1, 2} {
		rooms := suite()
		switch n {
		case 0:
			rooms[0].Plan.Cuts[0].B[1] = 156
			rooms[1].Plan.Cuts[0].A[1] = 156
		case 1:
			rooms[0].Plan.Furniture = []Part{{Kind: "cabinet", A: Point{245, 100}, B: Point{300, 148}, Back: "b"}}
		case 2:
			rooms[0].Plan.Blockers = [][2]Point{{{285, 85}, {285, 200}}}
		}
		s, e := Assemble("T", rooms)
		if e != nil {
			t.Fatal(e)
		}
		if got := photoPortals(s, "Y", .01, nil); len(got) > 0 {
			t.Fatal("unsafe passage", n, got)
		}
	}
}

func TestPortalConfirmedVirtualLinkAndDisputedSlab(t *testing.T) {
	a := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 0}, {400, 0}, {400, 300}, {0, 300}}, Cuts: []Part{{Kind: "open", A: Point{400, 300}, B: Point{0, 300}}}}
	b := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 300}, {400, 300}, {400, 540}, {0, 540}}, Cuts: []Part{{Kind: "open", A: Point{0, 300}, B: Point{400, 300}}}}
	sc, e := Assemble("T", []Space{{"south", b}, {"north", a}})
	if e != nil {
		t.Fatal(e)
	}
	list := photoPortals(sc, "north", .01, nil)
	if len(list) != 1 || !list[0].allows(Vec{1.5, 4, 1.4}, Vec{1.5, 1, 1.4}) {
		t.Fatal("missed adjacent room")
	}
	for j := range sc.Owners {
		sc.Owners[j] = -1
	}
	if len(photoPortals(sc, "north", .01, nil)) > 0 {
		t.Fatal("borrowed disputed floor")
	}
}

func TestPortalNoRayThroughMiddleOfThickReveal(t *testing.T) {
	r := suite()
	for i := range r {
		r[i].Plan.Cuts[0].A[1], r[i].Plan.Cuts[0].B[1] = 25, 215
	}
	s, err := Assemble("T", r)
	if err != nil {
		t.Fatal(err)
	}
	s.Mesh.part(Part{Kind: "column"})
	s.Mesh.strip(Vec{3.08, 1, 0}, Vec{3.08, 1.4, 0}, -.035, .035, 0, 2.7, 235)
	plans := photoPortals(s, "X", .01, nil)
	if len(plans) != 1 {
		t.Fatal("remaining clear gap should allow other shots")
	}
	if plans[0].allows(Vec{4, 1.2, 1.45}, Vec{1, 1.2, 1.2}) || !plans[0].allows(Vec{4, .6, 1.45}, Vec{1, .6, 1.2}) {
		t.Fatal("failed to distinguish middle obstruction from open reveal")
	}
}

func TestPortalRetainedTransitionKeepsFeetOnConfirmedGround(t *testing.T) {
	s := portalRoom(t, "open")
	s.Retained = [][]Point{{{65, 300}, {275, 300}, {275, 340}, {65, 340}}, {{65, 340}, {275, 340}, {275, 380}, {65, 380}}}
	confirmed := [][]Point{{{65, 330}, {275, 330}, {275, 380}, {65, 380}}}
	list := photoPortals(s, "target", .01, confirmed)
	if len(list) != 1 {
		t.Fatal("a continuous measured transition should reach the confirmed strip", list)
	}
	p := list[0]
	if !p.allows(Vec{1.65, 3.56, 1.4}, Vec{1.65, 1, 1.1}) || p.allows(Vec{1.65, 3.16, 1.4}, Vec{1.65, 1, 1.1}) ||
		photoStanding(p.Scene, p.Owner, .01, Vec{1.65, 3.16, 1.4}) {
		t.Fatal("standing authorization leaked into transit")
	}
	s.Retained[1][0][1] = 341
	s.Retained[1][1][1] = 341
	if len(photoPortals(s, "target", .01, confirmed)) != 0 {
		t.Fatal("one centimetre interior void silently bridged")
	}
}

func TestPortalRetainedTransitionMustBeClearToConfirmedGround(t *testing.T) {
	for _, n := range []int{0, 1, 2} {
		s := portalRoom(t, "open")
		s.Retained = [][]Point{{{65, 300}, {275, 300}, {275, 410}, {65, 410}}}
		confirmed := [][]Point{{{65, 355}, {275, 355}, {275, 410}, {65, 410}}}
		switch n {
		case 0:
			s.Mesh.part(Part{Kind: "cabinet"})
			s.Mesh.strip(Vec{.65, 3.33, 0}, Vec{2.4, 3.33, 0}, 0, .06, 0, .75, 211)
		case 1:
			s.Retained = [][]Point{{{65, 300}, {275, 300}, {275, 332}, {65, 332}}, {{65, 332}, {116, 332}, {116, 352}, {65, 352}}, {{65, 352}, {275, 352}, {275, 410}, {65, 410}}}
		case 2:
			s.Retained[0][0][1] = 305
			s.Retained[0][1][1] = 305
		}
		if got := photoPortals(s, "target", .01, confirmed); len(got) > 0 {
			t.Fatalf("unsafe approach %d granted", n)
		}
	}
}

func TestPortalSubjectCanTouchVirtualEdge(t *testing.T) {
	s := portalRoom(t, "open")
	s.Landing = [][]Point{{{75, 300}, {290, 300}, {290, 440}, {75, 440}}}
	s.Mesh.part(Part{Kind: "island"})
	s.Mesh.strip(Vec{1.9, 2., 0}, Vec{2.52, 2., 0}, 0, 1, 0, .89, 221)
	list := photoPortals(s, "target", .01, nil)
	if len(list) != 1 || !list[0].allows(Vec{2.2, 3.6, 1.22}, Vec{2.2, 2.5, .44}) {
		t.Fatal("a flush target is not a structural wall")
	}
}

func TestPortalFullSightLineRejectsInteriorDivider(t *testing.T) {
	s := portalRoom(t, "open")
	s.Landing = [][]Point{{{75, 300}, {290, 300}, {290, 440}, {75, 440}}}
	s.Mesh.part(Part{Kind: "partition"})
	s.Mesh.strip(Vec{.75, 2., 0}, Vec{2.02, 2., 0}, 0, .04, 0, 2.10, 221)
	s.Mesh.part(Part{Kind: "wall"})
	s.Mesh.strip(Vec{2.02, 2., 0}, Vec{2.8, 2., 0}, 0, .04, 0, .85, 221)
	list := photoPortals(s, "target", .01, nil)
	if len(list) != 1 || list[0].allows(Vec{1.45, 3.6, 1.4}, Vec{1.4, 1, 1.1}) || !list[0].allows(Vec{2.4, 3.6, 1.4}, Vec{2.4, 1, 1.1}) {
		t.Fatal("did not distinguish full-height screen from low sill")
	}
}

func TestPortalRejectsIsolatedTripodBeyondSeparateWideLane(t *testing.T) {
	for _, domain := range []string{"landing", "neighbor", "retained"} {
		t.Run(domain, func(t *testing.T) {
			s := portalRoom(t, "open")
			a := []Point{{60, 300}, {158, 300}, {158, 420}, {60, 420}}
			b := []Point{{208, 300}, {248, 300}, {248, 420}, {208, 420}}
			patches := [][]Point{a, b}
			if domain == "neighbor" {
				s.Rooms = append(s.Rooms, "next")
				for _, q := range patches {
					s.Cells = append(s.Cells, SlabCell{Polygon: q, Rooms: []int{1}})
					s.Owners = append(s.Owners, 1)
				}
				for i, c := range s.Components {
					if c.Kind == "virtual" {
						c.Rooms = append(c.Rooms, "next")
						c.Opposite = &Part{Kind: c.Kind, A: c.B, B: c.A}
						s.Components[i] = c
						s.Links = append(s.Links, Link{ID: c.ID, Kind: c.Kind, Rooms: c.Rooms, Passage: true})
					}
				}
			} else if domain == "retained" {
				s.Retained = patches
			} else {
				s.Landing = patches
			}
			ps := photoPortals(s, "target", .01, patches)
			if len(ps) != 1 || !ps[0].allows(Vec{1.2, 3.8, 1.4}, Vec{1.2, 1., 1.}) {
				t.Fatal("wide lane was lost")
			}
			if ps[0].allows(Vec{2.28, 3.8, 1.4}, Vec{2.28, 1., 1.}) {
				t.Fatal("borrowed disconnected lane clearance")
			}
		})
	}
}

func TestPortalTripodCanDetourButNotWalkThroughLowFurniture(t *testing.T) {
	for _, end := range []float64{2.3, 3.0} {
		s := portalRoom(t, "open")
		s.Landing = [][]Point{{{55, 300}, {300, 300}, {300, 520}, {55, 520}}}
		// The low fixture is below the sightline. Only the shorter one leaves space to walk around it.
		s.Mesh.part(Part{Kind: "bench"})
		s.Mesh.strip(Vec{.55, 3.8, 0}, Vec{end, 3.8, 0}, 0, .18, 0, .52, 200)
		ps := photoPortals(s, "target", .01, nil)
		if len(ps) != 1 {
			t.Fatal("lost clear approach")
		}
		if got := ps[0].allows(Vec{1.3, 4.55, 1.45}, Vec{1.3, 1.2, 1.}); got != (end < 3) {
			t.Fatalf("walk path end=%f allowed=%v", end, got)
		}
	}
}
