package whitebox

import (
	"bytes"
	"math"
	"testing"
)

func demoPlan() Plan {
	return Plan{Outline: []Point{{0, 0}, {500, 0}, {500, 240}, {260, 240}, {260, 460}, {0, 460}}, Scale: .01,
		Cuts:      []Part{{Kind: "door", A: Point{0, 100}, B: Point{0, 180}}, {Kind: "window", A: Point{100, 0}, B: Point{260, 0}}},
		Furniture: []Part{{Kind: "bed", A: Point{150, 40}, B: Point{370, 190}, Back: "b"}}, Height: 2.9}
}
func TestMeshConcaveRoomAndRealCuts(t *testing.T) {
	m, err := Build(demoPlan())
	if err != nil {
		t.Fatal(err)
	}
	area := 0.0
	for _, f := range m.Faces {
		if f.ID < 1 || f.ID > len(m.Parts) {
			t.Fatal("lost identity")
		}
		if f.ID == 1 && f.A[2] == 0 && f.B[2] == 0 && f.C[2] == 0 {
			area += math.Abs((f.B[0]-f.A[0])*(f.C[1]-f.A[1])-(f.B[1]-f.A[1])*(f.C[0]-f.A[0])) / 2
		}
	}
	if math.Abs(area-17.72) > 1e-7 {
		t.Fatal("floor fills notch", area)
	}
	for _, tc := range []struct {
		x, y, z float64
		solid   bool
	}{{0, 1.4, 1, false}, {0, 1.4, 2.6, true}, {1.6, 0, .42, true}, {1.6, 0, 1.4, false}, {1.6, 0, 2.7, true}, {.3, 0, 1, true}} {
		if m.WallAt(Vec{tc.x, tc.y, tc.z}) != tc.solid {
			t.Fatal("opening", tc)
		}
	}
	if len(m.Faces) < 100 {
		t.Fatal("missing furniture")
	}
	var buf bytes.Buffer
	if err := m.OBJ(&buf); err != nil || !bytes.Contains(buf.Bytes(), []byte("g bed_")) {
		t.Fatal(err)
	}
}
func TestMeshRejectsBadEvidence(t *testing.T) {
	for _, change := range []func(*Plan){
		func(p *Plan) { p.Outline[1] = Point{0, 460} }, func(p *Plan) { p.Scale = 0 }, func(p *Plan) { p.Cuts[0].A[0] = 30 },
		func(p *Plan) { p.Cuts = append(p.Cuts, p.Cuts[1]) }, func(p *Plan) { p.Furniture[0].Kind = "unclassified" },
		func(p *Plan) { p.Furniture[0].B = p.Furniture[0].A }, func(p *Plan) { p.Height = math.NaN() },
	} {
		p := demoPlan()
		change(&p)
		if _, err := Build(p); err == nil {
			t.Fatal("invalid geometry accepted")
		}
	}
}

func TestMeshRejectsUnrelatedObjectInNotch(t *testing.T) {
	p := demoPlan()
	p.Furniture[0].A, p.Furniture[0].B = Point{280, 275}, Point{440, 400}
	if _, err := Build(p); err == nil {
		t.Fatal("bed in another space")
	}
	p.Furniture = []Part{{Kind: "cabinet", A: Point{261, 275}, B: Point{298, 400}, Back: "b"}}
	if _, err := Build(p); err != nil {
		t.Fatal("fitted cabinet", err)
	}
}
func TestMeshDoesNotDoubleCountBarrier(t *testing.T) {
	p := demoPlan()
	p.Blockers = [][2]Point{{{260, 8}, {260, 225}}}
	p.Furniture = []Part{{Kind: "partition", A: Point{254, 0}, B: Point{266, 235}, Back: "b"}}
	m, err := Build(p)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, v := range m.Parts {
		if v.Kind == "partition" {
			count++
		}
	}
	if count != 1 {
		t.Fatal("overlapping partition", count)
	}
}
