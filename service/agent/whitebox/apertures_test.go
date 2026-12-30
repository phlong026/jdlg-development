package whitebox

import (
	"slices"
	"strings"
	"testing"
)

func TestApertureDriftClipsToSharedInterval(t *testing.T) {
	for _, kind := range []string{"door", "window"} {
		spaces := suite()
		spaces[0].Plan.Cuts[0].Kind = kind
		q := &spaces[1].Plan.Cuts[0]
		q.Kind = kind
		q.A[1], q.B[1] = 198, 108
		src := append(edgesOf(spaces[0].Plan, 0), edgesOf(spaces[1].Plan, 1)...)
		before := slices.Clone(src)
		got, notes := reconcileApertures(src, []string{"X", "Y"}, .01)
		if !slices.Equal(before, src) || len(notes) == 0 || !strings.Contains(notes[0], "198") {
			t.Fatal("lost source measurements", notes)
		}
		// Sweep the full wall on both sides. No pixel of the surveyed wall may be lost or counted twice.
		for room := 0; room < 2; room++ {
			for i := 0; i < 400; i++ {
				n := 0
				want := "wall"
				if i >= 108 && i < 190 {
					want = kind
				}
				if i >= 230 && i < 350 {
					want = "window"
				}
				for _, e := range got {
					if e.room == room && e.axis == 1 && e.at == 300+20*room && e.low <= i && i < e.high {
						if e.Kind != want || segment(e.Part, e.room) != e {
							t.Fatalf("room %d at %d got %+v want %s", room, i, e, want)
						}
						n++
					}
				}
				if n != 1 {
					t.Fatalf("room %d at %d multiplicity %d", room, i, n)
				}
			}
		}
		// Check the physical mesh rather than merely comparing report endpoints.
		parts, e := fragments(got, nil, .01)
		if e != nil {
			t.Fatal(e)
		}
		b := builder{Scene: &Scene{Mesh: &Mesh{}, Rooms: []string{"X", "Y"}}, page: "L", seq: map[string]int{}}
		if err := b.buildEdges(parts, spaces[0].Plan); err != nil {
			t.Fatal(err)
		}
		if len(b.Links) != 2 {
			t.Fatal("shared instance lost", b.Links)
		}
		for _, x := range []float64{3.01, 3.10, 3.19} {
			for _, y := range []float64{1.04, 1.2, 1.94} {
				if b.Mesh.WallAt(Vec{x, y, 1.5}) != (y < 1.08 || y > 1.9) {
					t.Fatalf("unexpected solid at %.2f,%.2f", x, y)
				}
			}
		}
	}
}

func TestApertureMismatchWarnsWithoutJoining(t *testing.T) {
	for _, other := range []string{"window", "wall", "door", "ambiguous", "blocked", "narrow"} {
		a := segment(Part{Kind: "door", A: Point{100, 300}, B: Point{10, 300}}, 0)
		b := segment(Part{Kind: other, A: Point{10, 320}, B: Point{100, 320}}, 1)
		edges := []edge{a, b}
		switch other {
		case "door":
			edges[1] = b.interval(19, 109)
		case "ambiguous":
			edges[1].Kind = "door"
			extra := edges[1]
			extra.room = 2
			edges = append(edges, extra)
		case "blocked":
			edges[1].Kind = "door"
			edges = append(edges, segment(Part{Kind: "wall", A: Point{30, 310}, B: Point{95, 310}}, 2))
		case "narrow":
			edges[1].Kind = "door"
			edges[0] = a.interval(10, 20)
			edges[1] = edges[1].interval(17, 27)
		}
		got, warnings := reconcileApertures(edges, []string{"A", "B", "C"}, .01)
		if len(warnings) == 0 || len(got) != len(edges) {
			t.Fatal("unmarked conflicting opening", other, warnings)
		}
		for i, j := range candidates(got, .01) {
			if j >= 0 || got[i].Part != edges[i].Part {
				t.Fatal("conflict silently joined or moved", other, got)
			}
		}
	}
}

func TestApertureIsolatedOrMatchingLeavesReadingsAlone(t *testing.T) {
	a := segment(Part{Kind: "door", A: Point{100, 300}, B: Point{10, 300}}, 0)
	for _, e := range []edge{
		segment(Part{Kind: "door", A: Point{10, 320}, B: Point{100, 320}}, 1),
		segment(Part{Kind: "wall", A: Point{10, 340}, B: Point{100, 340}}, 1),
		segment(Part{Kind: "wall", A: Point{10, 290}, B: Point{100, 290}}, 1),
		segment(Part{Kind: "wall", A: Point{100, 320}, B: Point{110, 320}}, 1),
	} {
		src := []edge{a, e}
		got, warnings := reconcileApertures(src, []string{"X", "Y"}, .01)
		if len(warnings) > 0 || !slices.Equal(src, got) {
			t.Fatal(src, got, warnings)
		}
	}
}
