package main

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"service/agent/whitebox"
)

func TestParseOBJKeepsPhysicalIDsAndRestoresSheetCoordinates(t *testing.T) {
	obj := []byte("# test\ng wall_2\nv 1 -2 0\nv 2 -2 0\nv 1 -3 0\nf 1 2 3\ng window_7\nv 0 -1 1\nv 1 -1 1\nv 0 -2 1\nf 4 5 6\n")
	faces, err := parseOBJ(obj)
	if err != nil || len(faces) != 2 {
		t.Fatalf("parseOBJ: %v %d", err, len(faces))
	}
	if faces[0].ID != 2 || faces[1].ID != 7 || faces[0].A != (whitebox.Vec{1, 2, 0}) || faces[1].C != (whitebox.Vec{0, 2, 1}) {
		t.Fatalf("unexpected faces: %#v", faces)
	}
	for _, bad := range []string{"g wall\nv 0 0 0\nf 1 1 1\n", "g wall_2\nv 0 0 0\nv 1 0 0\nf 1 2 1\n"} {
		if _, err := parseOBJ([]byte(bad)); err == nil {
			t.Fatalf("accepted invalid OBJ %q", bad)
		}
	}
}

func TestMeasureSeparatesSolidComponentsFromVirtualBoundary(t *testing.T) {
	obj := []byte("g wall_2\nv -1 -1 0\nv 1 -1 0\nv 1 1 0\nf 1 2 3\ng wall_2\nv -1 -1 0\nv 1 1 0\nv -1 1 0\nf 4 5 6\ng wall_3\nv -1.5 -1 0\nv -.5 -1 0\nv -.5 1 0\nf 7 8 9\ng wall_3\nv -1.5 -1 0\nv -.5 1 0\nv -1.5 1 0\nf 10 11 12\n")
	req := request{OBJ: "fixture.obj", Scale: 1, Components: []component{
		{ID: "F-1", Kind: "wall", Index: 2, Rooms: []string{"R1"}},
		{ID: "F-2", Kind: "wall", Index: 3, Rooms: []string{"R1"}},
		{ID: "V-1", Kind: "virtual", Index: 0, Rooms: []string{"R1", "R2"}, A: [2]int{-1, 0}, B: [2]int{1, 0}},
	}, Shots: []shot{{ID: "S1", Camera: whitebox.Camera{Eye: whitebox.Vec{0, -3, 1}, Look: whitebox.Vec{0, 0, 0}, FOV: 80}}}}
	rows, err := measure(obj, req)
	if err != nil || len(rows) != 1 {
		t.Fatalf("measure: %v %#v", err, rows)
	}
	if len(rows[0].Visible) != 2 || rows[0].Visible[0].ID != "F-1" || rows[0].Visible[1].ID != "F-2" ||
		rows[0].Visible[0].Pixels == 0 {
		t.Fatalf("solid component not measured: %#v", rows[0].Visible)
	}
	if len(rows[0].Boundaries) != 1 || rows[0].Boundaries[0].ID != "V-1" || !rows[0].Boundaries[0].Projected {
		t.Fatalf("virtual boundary not projected: %#v", rows[0].Boundaries)
	}
}

func TestMeasureSeparatesOcclusionAndFrameClipping(t *testing.T) {
	obj := []byte("g cabinet_10\n" +
		"v -2 0 0\nv 0 0 0\nv 0 0 3\nv -2 0 3\n" +
		"f 1 2 3\nf 1 3 4\n" +
		"g fridge_11\n" +
		"v -5 -1 0\nv 5 -1 0\nv 5 -1 2\nv -5 -1 2\n" +
		"f 5 6 7\nf 5 7 8\n")
	req := request{OBJ: "fixture.obj", Scale: 1, Components: []component{
		{ID: "F-10", Kind: "cabinet", Index: 10},
		{ID: "F-11", Kind: "fridge", Index: 11},
	}, Shots: []shot{{ID: "S1", Camera: whitebox.Camera{
		Eye: whitebox.Vec{0, -3, 1.5}, Look: whitebox.Vec{0, 1, 1.5}, FOV: 80,
	}}}}
	rows, err := measure(obj, req)
	if err != nil || len(rows) != 1 || len(rows[0].Visible) != 2 {
		t.Fatalf("measure: %v %#v", err, rows)
	}
	byID := map[string]visible{}
	for _, row := range rows[0].Visible {
		byID[row.ID] = row
	}
	far := byID["F-11"]
	if far.IsolatedPixels <= far.Pixels || far.OccludedFraction < .2 || far.OccludedFraction > .9 {
		t.Fatalf("occlusion not measured: %#v", far)
	}
	if !far.TouchesFrame {
		t.Fatalf("frame clipping not detected: %#v", far)
	}
}

func TestWriteMasksMatchesMeasuredComponentPixels(t *testing.T) {
	obj := []byte("g wall_2\nv -1 -1 0\nv 1 -1 0\nv 1 1 0\nf 1 2 3\ng wall_2\nv -1 -1 0\nv 1 1 0\nv -1 1 0\nf 4 5 6\ng wall_3\nv -1.5 -1 0\nv -.5 -1 0\nv -.5 1 0\nf 7 8 9\ng wall_3\nv -1.5 -1 0\nv -.5 1 0\nv -1.5 1 0\nf 10 11 12\n")
	req := request{OBJ: "fixture.obj", Scale: 1, Components: []component{
		{ID: "F-1", Kind: "wall", Index: 2},
		{ID: "F-2", Kind: "wall", Index: 3},
	}, Shots: []shot{{ID: "S1", Camera: whitebox.Camera{Eye: whitebox.Vec{0, -3, 1}, Look: whitebox.Vec{0, 0, 0}, FOV: 80}}}}
	rows, err := measure(obj, req)
	if err != nil || len(rows[0].Visible) != 2 {
		t.Fatalf("measure: %v %#v", err, rows)
	}
	dir := t.TempDir()
	if err := writeMasks(dir, obj, req); err != nil {
		t.Fatalf("writeMasks: %v", err)
	}
	stream, err := os.Open(filepath.Join(dir, "S1__F-1.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	mask, err := png.Decode(stream)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			r, _, _, _ := mask.At(x, y).RGBA()
			if r > 0 {
				count++
			}
		}
	}
	if count != rows[0].Visible[0].Pixels {
		t.Fatalf("mask pixels %d != measured %d", count, rows[0].Visible[0].Pixels)
	}
}
