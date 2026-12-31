package whitebox

import (
	"context"
	"reflect"
	"slices"
	"testing"
)

func TestRepairSoftEdgeIsTransactional(t *testing.T) {
	a := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 0}, {300, 0}, {300, 350}, {0, 350}},
		Cuts: []Part{{Kind: "open", A: Point{300, 350}, B: Point{0, 350}}, {Kind: "window", A: Point{250, 0}, B: Point{80, 0}}}}
	before := slices.Clone(a.Outline)
	from := a.Cuts[0]
	op := Change{Room: "north", Action: "zone", From: from, To: Part{Kind: "open", A: Point{300, 300}, B: Point{0, 300}}}
	got, next, log, err := Repair(context.Background(), "L", []Space{{"north", a}}, []Change{op})
	if err != nil || !log[0].Accepted || next[0].Plan.Outline[2][1] != 300 || !reflect.DeepEqual(a.Outline, before) || got.Mesh.WallAt(Vec{1, 3.0, 1.1}) {
		t.Fatal(err, log)
	}
	// Expansion into a second room must not steal its area.
	op.To.A[1] = 420
	op.To.B[1] = 420
	b := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 380}, {290, 380}, {290, 600}, {0, 600}}}
	_, next, log, err = Repair(context.Background(), "L", []Space{{"north", a}, {"south", b}}, []Change{op})
	if err != nil || log[0].Accepted || !reflect.DeepEqual(next[0].Plan, a) {
		t.Fatal("overlap not rolled back", err, log)
	}
}

func TestRepairProjectPartialRecessAndConserveLink(t *testing.T) {
	r := suite()
	p := r[0].Plan.Cuts[1]
	q := p
	q.A[0] = 310
	q.B[0] = 310
	sc, _, log, err := Repair(context.Background(), "K", r, []Change{{Room: "X", Action: "reveal", From: p, To: q}})
	if err != nil || !log[0].Accepted || len(sc.Links) != 2 || sc.Mesh.WallAt(Vec{3.04, 2.7, .40}) || !sc.Mesh.WallAt(Vec{3.15, 2.7, .40}) {
		t.Fatal(err, log)
	}
	q.A[0] = q.B[0] + 1
	_, _, log, err = Repair(context.Background(), "K", r, []Change{{Room: "X", Action: "reveal", From: p, To: q}})
	if err != nil || log[0].Accepted {
		t.Fatal("invalid slot", err, log)
	}
}

func TestRepairDoorNeedsTwoInteriorJambs(t *testing.T) {
	a := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 0}, {300, 0}, {300, 350}, {0, 350}},
		Furniture: []Part{{Kind: "partition", A: Point{0, 91}, B: Point{70, 101}, Back: "d"}, {Kind: "partition", A: Point{160, 91}, B: Point{300, 101}, Back: "b"}}}
	op := Change{Room: "suite", Action: "internal", To: Part{Kind: "door", A: Point{70, 96}, B: Point{160, 96}}}
	sc, _, log, err := Repair(context.Background(), "K", []Space{{"suite", a}}, []Change{op, op})
	if err != nil || len(log) != 2 || !log[0].Accepted || log[1].Accepted || !sc.Mesh.WallAt(Vec{1.1, .95, 2.55}) || sc.Mesh.WallAt(Vec{1.1, .95, 1.5}) || len(sc.Links) != 0 {
		t.Fatal(err, log)
	}
	a.Furniture = a.Furniture[:1]
	_, _, log, err = Repair(context.Background(), "K", []Space{{"suite", a}}, []Change{op})
	if err != nil || log[0].Accepted {
		t.Fatal("invented jamb", err, log)
	}
}

func TestRepairNeverSubstituteUnknownType(t *testing.T) {
	r := suite()
	p := r[0].Plan.Cuts[0]
	q := p
	q.Kind = "window"
	_, _, log, err := Repair(context.Background(), "V", r, []Change{{Room: "X", Action: "glazing", From: p, To: q}})
	if err != nil || log[0].Accepted {
		t.Fatal("a door was replaced by a window")
	}
}

func TestRepairDoorRequiresClearInterior(t *testing.T) {
	base := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 0}, {300, 0}, {300, 350}, {0, 350}},
		Furniture: []Part{{Kind: "partition", A: Point{0, 91}, B: Point{70, 101}, Back: "d"}, {Kind: "partition", A: Point{160, 91}, B: Point{300, 101}, Back: "b"}}}
	change := Change{Room: "X", Action: "internal", To: Part{Kind: "door", A: Point{160, 96}, B: Point{70, 96}}}
	for name, alter := range map[string]func(*Plan){
		"wall":          func(p *Plan) { p.Blockers = [][2]Point{{{70, 96}, {160, 96}}} },
		"thin diagonal": func(p *Plan) { p.Blockers = [][2]Point{{{76, 94}, {78, 99}}} },
		"furniture": func(p *Plan) {
			p.Furniture = append(p.Furniture, Part{Kind: "chair", A: Point{105, 70}, B: Point{145, 115}, Back: "a"})
		},
		"notch": func(p *Plan) {
			p.Outline = []Point{{0, 0}, {82, 0}, {82, 110}, {90, 110}, {90, 0}, {300, 0}, {300, 350}, {0, 350}}
		},
		"outside": func(p *Plan) { p.Outline = []Point{{0, 110}, {300, 110}, {300, 350}, {0, 350}} },
	} {
		t.Run(name, func(t *testing.T) {
			p := base
			alter(&p)
			_, next, log, err := Repair(t.Context(), "L", []Space{{"X", p}}, []Change{change})
			if err != nil || log[0].Accepted || len(next[0].Plan.interior) > 0 {
				t.Fatal(err, log)
			}
		})
	}
}

func TestRepairPreserveMeasuredFootprint(t *testing.T) {
	p := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 0}, {300, 0}, {300, 350}, {0, 350}},
		Furniture: []Part{{Kind: "bed", A: Point{50, 110}, B: Point{250, 310}, Back: "a"}}}
	for _, action := range []string{"zone", "reveal"} {
		old := Part{Kind: "open", A: Point{300, 350}, B: Point{0, 350}}
		y := 300
		if action == "reveal" {
			old = Part{Kind: "window", A: Point{150, 350}, B: Point{50, 350}}
			y = 320
			p.Furniture[0].B[1] = 330
		}
		p.Cuts = []Part{old}
		to := old
		to.A[1], to.B[1] = y, y
		_, _, log, e := Repair(t.Context(), "L", []Space{{"X", p}}, []Change{{Room: "X", Action: action, From: old, To: to}})
		if e != nil || log[0].Accepted {
			t.Error(action, e, log)
		}
	}
}

func TestRepairTrimmedWindowNormalShift(t *testing.T) {
	for _, i := range []int{0, 1} {
		r := suite()
		r[0].Plan.Cuts[1].A[1]++
		old := r[i].Plan.Cuts[1]
		old.A, old.B = old.B, old.A
		r[i].Plan.Cuts[1] = old
		to := old
		to.A[0], to.B[0] = 310, 310
		s, _, log, e := Repair(t.Context(), "L", r, []Change{{Room: r[i].ID, Action: "reveal", From: old, To: to}})
		if e != nil || !log[0].Accepted || len(s.Links) != 2 || len(s.Warnings) != 2 {
			t.Error(i, e, log, s.Warnings)
		}
	}
}

func TestRepairRechecksExistingInternalDoor(t *testing.T) {
	cut := Part{Kind: "open", A: Point{90, 60}, B: Point{120, 60}}
	p := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 0}, {90, 0}, {90, 60}, {120, 60}, {120, 0}, {300, 0}, {300, 350}, {0, 350}},
		Cuts: []Part{cut}, Furniture: []Part{{Kind: "partition", A: Point{0, 91}, B: Point{70, 101}, Back: "d"}, {Kind: "partition", A: Point{160, 91}, B: Point{300, 101}, Back: "b"}}}
	door := Change{Room: "X", Action: "internal", To: Part{Kind: "door", A: Point{70, 96}, B: Point{160, 96}}}
	zone := Change{Room: "X", Action: "zone", From: cut, To: Part{Kind: "open", A: Point{90, 110}, B: Point{120, 110}}}
	_, next, log, e := Repair(t.Context(), "L", []Space{{"X", p}}, []Change{door, zone})
	if e != nil || !log[0].Accepted || log[1].Accepted || len(next[0].Plan.interior) != 1 || !slices.Equal(next[0].Plan.Outline, p.Outline) {
		t.Fatal(e, log)
	}
}

func TestRepairNeverSuppressesNewTrimOrConflict(t *testing.T) {
	op := Change{Room: "X", Action: "reveal", From: Part{Kind: "window", A: Point{300, 231}, B: Point{300, 350}}, To: Part{Kind: "window", A: Point{310, 231}, B: Point{310, 350}}}
	before := &Scene{Warnings: []string{"X window [300 231]-[300 350] / Y [320 350]-[320 230]: trimmed to shared interval 231..350"}}
	line := "X window [310 231]-[310 350] / Y [320 350]-[320 230]: "
	for _, warnings := range [][]string{
		{line + "trimmed to shared interval 240..350"},
		{line + "conflicting or too narrow shared opening"},
		{line + "trimmed to shared interval 231..350", line + "trimmed to shared interval 231..350"},
	} {
		if preservesScene(before, &Scene{Warnings: warnings}, op) {
			t.Error(warnings)
		}
	}
}

func TestRepairZoneKeepsUnallocatedFloorWithoutGrantingCameraSpace(t *testing.T) {
	p := Plan{Scale: .01, Height: 3, Outline: []Point{{0, 0}, {400, 0}, {400, 400}, {0, 400}},
		Cuts: []Part{{Kind: "open", A: Point{400, 400}, B: Point{0, 400}}}}
	edit := Change{Room: "unit", Action: "zone", From: p.Cuts[0], To: Part{Kind: "open", A: Point{400, 340}, B: Point{0, 340}}}
	sc, spaces, decisions, err := Repair(t.Context(), "any", []Space{{"unit", p}}, []Change{edit})
	if err != nil || !decisions[0].Accepted || len(sc.Retained) != 1 || sc.Retained[0][0] != (Point{0, 340}) || sc.Retained[0][2] != (Point{400, 400}) || photoStanding(sc, 0, .01, Vec{1.5, 3.7, 1.5}) {
		t.Fatal("lost ground or borrowed unassigned area", err, decisions)
	}
	common := []Point{{0, 350}, {400, 350}, {400, 500}, {0, 500}}
	if err = sc.AddLanding(spaces, common, common); err != nil || len(sc.Landing) != 1 || sc.Landing[0][0] != (Point{0, 400}) {
		t.Fatal("duplicate ground", err, sc.Landing)
	}
}
