package main

import (
	"bytes"
	"slices"
	"testing"

	"service/agent/whitebox"
)

func TestOpeningPartsFollowGeometryAndEndpoints(t *testing.T) {
	for _, kind := range []string{"door", "window"} {
		c := component{Kind: kind, A: [2]int{300, 50}, B: [2]int{300, 190}}
		m, err := whitebox.Build(whitebox.Plan{
			Outline: []whitebox.Point{{0, 0}, {300, 0}, {300, 300}, {0, 300}},
			Scale:   .01, Height: 2.85,
			Cuts: []whitebox.Part{{Kind: kind, A: c.A, B: c.B}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := m.OBJ(&buf); err != nil {
			t.Fatal(err)
		}
		parsed, err := parseOBJ(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		var faces []whitebox.Face
		for _, f := range parsed {
			if m.Parts[f.ID-1].Kind == kind {
				faces = append(faces, f)
			}
		}
		slices.Reverse(faces)
		parts := surfaceParts(c, faces, .01)
		counts := map[string]int{}
		for i, part := range parts {
			counts[part]++
			y := faces[i].A[1]
			if part == "jamb_a" && y > 1 || part == "jamb_b" && y < 1 {
				t.Fatal("wrong jamb", part, y)
			}
		}
		if counts["jamb_a"] != 12 || counts["jamb_b"] != 12 || counts["header"] != 12 {
			t.Fatal(kind, counts)
		}
		if kind == "window" && (counts["bottom"] != 12 || counts["other"] != 12) {
			t.Fatal(kind, counts)
		}
		c.A, c.B = c.B, c.A
		for i, part := range surfaceParts(c, faces, .01) {
			if parts[i] == "jamb_a" && part != "jamb_b" || parts[i] == "jamb_b" && part != "jamb_a" {
				t.Fatal("endpoint reversal lost")
			}
		}
		c.A = c.B
		for _, part := range surfaceParts(c, faces, .01) {
			if part != "other" {
				t.Fatal("no axis available", part)
			}
		}
	}
}

func TestCabinetOnlyOuterPanelCountsAsFront(t *testing.T) {
	for _, tc := range []struct {
		back string
		axis int
		at   float64
	}{{"a", 1, 2}, {"b", 0, 1}, {"c", 1, 1}, {"d", 0, 2}} {
		c := component{Kind: "cabinet", Back: tc.back}
		m, err := whitebox.Build(whitebox.Plan{
			Outline: []whitebox.Point{{0, 0}, {300, 0}, {300, 300}, {0, 300}}, Scale: .01, Height: 2.8,
			Furniture: []whitebox.Part{{Kind: c.Kind, A: whitebox.Point{100, 100}, B: whitebox.Point{200, 200}, Back: c.Back}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var faces []whitebox.Face
		for _, f := range m.Faces {
			if m.Parts[f.ID-1].Kind == c.Kind {
				faces = append(faces, f)
			}
		}
		var fronts, sides int
		for i, part := range surfaceParts(c, faces, .01) {
			f := faces[i]
			isFront := f.A[tc.axis] == tc.at && f.B[tc.axis] == tc.at && f.C[tc.axis] == tc.at
			if (part == "front") != isFront {
				t.Fatal("inset or missed panel", tc, part, f)
			}
			if part == "front" {
				fronts++
			}
			if part == "side" {
				sides++
			}
		}
		if fronts == 0 || sides == 0 {
			t.Fatal(tc, fronts, sides)
		}
		c.Back = "m"
		for _, part := range surfaceParts(c, faces, .01) {
			if part != "other" {
				t.Fatal("no orientation", part)
			}
		}
	}
}

func TestMeasureSurfaceCountsRealNeighborsAndNearClipping(t *testing.T) {
	// Orthographic camera looking straight down. The two panels share
	// exactly two metres (480 grid edges). A third is separated by a gap.
	obj := []byte("g wall_1\nv -1 -1 0\nv 0 -1 0\nv 0 1 0\nv -1 1 0\nf 1 2 3\nf 1 3 4\n" +
		"g wall_2\nv 0 -1 0\nv .5 -1 0\nv .5 1 0\nv 0 1 0\nf 5 6 7\nf 5 7 8\n" +
		"g wall_3\nv 1 -1 0\nv 1.5 -1 0\nv 1.5 1 4\nv 1 1 4\nf 9 10 11\nf 9 11 12\n")
	req := request{Scale: 1, Components: []component{{ID: "left", Kind: "wall", Index: 1}, {ID: "next", Kind: "wall", Index: 2}, {ID: "separate", Kind: "wall", Index: 3}},
		Shots: []shot{{ID: "A", Camera: whitebox.Camera{Eye: whitebox.Vec{0, 0, 2}, Look: whitebox.Vec{0, 0, 0}, OrthoWidth: 4}}}}
	rows, err := measure(obj, req)
	if err != nil || len(rows) != 1 || len(rows[0].Visible) != 3 {
		t.Fatal(err, rows)
	}
	a, b, c := rows[0].Visible[0], rows[0].Visible[1], rows[0].Visible[2]
	if a.Surface.Neighbors["next"] != 480 || b.Surface.Neighbors["left"] != 480 || len(c.Surface.Neighbors) != 0 {
		t.Fatal(rows)
	}
	if a.Surface.NearClipped || !c.Surface.NearClipped || c.Surface.InFrame <= 0 {
		t.Fatal("clip state lost", rows)
	}
	for _, r := range rows[0].Visible {
		if r.Surface.Parts["other"] != r.Pixels || len(r.Surface.Parts) != 1 {
			t.Fatal("ambiguous pixels", r)
		}
	}
}

func TestMeasureRejectsDuplicatePhysicalIDForNeighbors(t *testing.T) {
	obj := []byte("g wall_1\nv 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n")
	req := request{Scale: 1, Components: []component{{ID: "wall", Index: 1, Kind: "wall"}, {ID: "wall", Index: 2, Kind: "wall"}},
		Shots: []shot{{ID: "A", Camera: whitebox.Camera{Eye: whitebox.Vec{0, 0, 2}, Look: whitebox.Vec{0, 0, 0}, OrthoWidth: 4}}}}
	if _, err := measure(obj, req); err == nil {
		t.Fatal("ambiguous neighbor identity")
	}
}
