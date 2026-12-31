package whitebox

import (
	"slices"
	"testing"
)

func TestJointIndependentSubsetsNeedCompleteDistinctCoverage(t *testing.T) {
	mk := func(x float64, ids ...int) JointShot {
		q := PhotoQuality{Pass: true, Standing: true, Score: 90}
		for _, id := range ids {
			q.Targets = append(q.Targets, PhotoTarget{Index: id, Pass: true, Visible: true})
		}
		return JointShot{Camera: Camera{Eye: Vec{x, 0, 1.4}, Look: Vec{x, 1, 1.4}, FOV: 75}, Quality: q}
	}
	a, b, c := mk(1, 1, 2), mk(2, 2, 3), mk(3, 4)
	if got := chooseCover([]int{1, 2, 3, 4}, []JointShot{a, b, c}); len(got) != 3 {
		t.Fatal(got)
	}
	if got := chooseCover([]int{1, 2, 3}, []JointShot{a, mk(1, 3)}); len(got) != 0 {
		t.Fatal("counted a duplicate pose")
	}
	if got := chooseCover([]int{1, 2, 3}, []JointShot{a, mk(2, 4)}); len(got) != 0 {
		t.Fatal("borrowed another instance")
	}
	b.Quality.Pass = false
	if got := chooseCover([]int{1, 2, 3}, []JointShot{a, b}); len(got) != 0 {
		t.Fatal("failed composition was counted")
	}
}

func TestJointCrossRoomRequiresMatchingPortal(t *testing.T) {
	for _, cut := range []string{"open", "window", "unknown"} {
		unit := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 0}, {350, 0}, {350, 140}, {0, 140}}, Cuts: []Part{{Kind: cut, A: Point{45, 140}, B: Point{305, 140}}},
			Furniture: []Part{{Kind: "desk", A: Point{0, 0}, B: Point{350, 95}, Back: "a"}}}
		other := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 140}, {350, 140}, {350, 520}, {0, 520}}, Cuts: []Part{{Kind: cut, A: Point{45, 140}, B: Point{305, 140}}}}
		s, e := Assemble("Q", []Space{{"target", unit}, {"source", other}})
		if e != nil {
			t.Fatal(e)
		}
		at := s.Components[slices.IndexFunc(s.Components, func(c Component) bool { return c.Kind == "desk" })].Index
		cam := Camera{Eye: Vec{1.7, 1.15, 1.5}, Look: Vec{1.7, .15, 1.5}, FOV: 80}
		base, e := PlanPhoto(t.Context(), s, "target", .01, cam, []int{at})
		if e != nil || base.Selected.Pass {
			t.Fatal(e, base)
		}
		result, e := PlanJoint(t.Context(), s, "target", .01, cam, []int{at}, base, nil, false)
		if e != nil {
			t.Fatal(e)
		}
		if cut == "open" {
			if !result.Pass || len(result.Shots) != 1 || result.Shots[0].Source != "source" || result.Shots[0].Portal == "" || result.Shots[0].Camera.Eye[1] <= 1.4 {
				t.Fatal("no verified cross-shot", result)
			}
		} else if result.Pass || len(result.Shots) != 0 {
			t.Fatal("shot through non-passage", cut, result)
		}
	}
}

func TestJointDetailSeeksIndependentAngleWithoutReplacingThePrimary(t *testing.T) {
	unit := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 0}, {350, 0}, {350, 300}, {0, 300}}, Cuts: []Part{{Kind: "open", A: Point{10, 300}, B: Point{340, 300}}},
		Furniture: []Part{{Kind: "desk", A: Point{65, 0}, B: Point{270, 75}, Back: "a"}}}
	other := Plan{Scale: .01, Height: 2.9, Outline: []Point{{0, 300}, {350, 300}, {350, 520}, {0, 520}}, Cuts: []Part{{Kind: "open", A: Point{10, 300}, B: Point{340, 300}}}}
	s, e := Assemble("Q", []Space{{"target", unit}, {"source", other}})
	if e != nil {
		t.Fatal(e)
	}
	id := s.Components[slices.IndexFunc(s.Components, func(c Component) bool { return c.Kind == "desk" })].Index
	cam := Camera{Eye: Vec{1.7, 2.5, 1.3}, Look: Vec{1.7, 1.5, 1.1}, FOV: 80}
	base, err := PlanPhoto(t.Context(), s, "target", .01, cam, []int{id})
	if err != nil || !base.Selected.Pass {
		t.Fatal(err, base)
	}
	result, err := PlanJoint(t.Context(), s, "target", .01, cam, []int{id}, base, nil, true)
	if err != nil || len(result.Shots) != 2 || result.Shots[0].Camera != base.Camera || result.Shots[1].Source != "source" || result.Reason != "detail_pair" {
		t.Fatal(err, result)
	}
}

func TestPhotoTripodCannotStraddleNarrowGap(t *testing.T) {
	s := portalRoom(t, "open")
	s.Landing = [][]Point{{{75, 300}, {169, 300}, {169, 440}, {75, 440}}, {{172, 300}, {290, 300}, {290, 440}, {172, 440}}}
	test := portalDomain(s, "landing", s.Landing)
	if photoStanding(test, len(s.Rooms), .01, Vec{1.65, 3.6, 1.4}) {
		t.Fatal("three-centimeter missing strip under tripod")
	}
}
