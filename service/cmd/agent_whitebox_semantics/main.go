// Command agent_whitebox_semantics projects frozen whitebox cameras onto the
// same physical component identities used by the floor review report.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"service/agent/whitebox"
)

const (
	maxInput = 64 << 20
	width    = 960
	height   = 720
	wallTop  = 2.15
)

type component struct {
	Back  string   `json:"back,omitempty"`
	ID    string   `json:"id"`
	Kind  string   `json:"kind"`
	Rooms []string `json:"rooms"`
	Index int      `json:"index"`
	A     [2]int   `json:"a"`
	B     [2]int   `json:"b"`
}

type shot struct {
	ID     string          `json:"id"`
	Camera whitebox.Camera `json:"camera"`
}

type request struct {
	OBJ        string      `json:"obj"`
	Scale      float64     `json:"scale"`
	Components []component `json:"components"`
	Shots      []shot      `json:"shots"`
}

type visible struct {
	Surface          surface    `json:"surface"`
	ID               string     `json:"id"`
	Index            int        `json:"index"`
	Kind             string     `json:"kind"`
	Pixels           int        `json:"pixels"`
	Fraction         float64    `json:"fraction"`
	Box              [4]float64 `json:"box"`
	IsolatedPixels   int        `json:"isolated_pixels"`
	OccludedFraction float64    `json:"occluded_fraction"`
	TouchesFrame     bool       `json:"touches_frame"`
}

type boundary struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Rooms     []string   `json:"rooms"`
	Projected bool       `json:"projected"`
	Box       [4]float64 `json:"box"`
}

type result struct {
	ID         string     `json:"id"`
	Visible    []visible  `json:"visible"`
	Boundaries []boundary `json:"boundaries"`
	Background float64    `json:"background_fraction"`
}

func parseOBJ(raw []byte) ([]whitebox.Face, error) {
	faces, _, err := whitebox.ParseOBJ(raw)
	return faces, err
}

func boxOf(points [][2]float64) [4]float64 {
	box := [4]float64{width, height, 0, 0}
	for _, p := range points {
		box[0] = min(box[0], p[0])
		box[1] = min(box[1], p[1])
		box[2] = max(box[2], p[0]+1)
		box[3] = max(box[3], p[1]+1)
	}
	return [4]float64{100 * box[0] / width, 100 * box[1] / height, 100 * box[2] / width, 100 * box[3] / height}
}

func projectBoundary(c component, scale float64, camera whitebox.Camera) (boundary, bool) {
	out := boundary{ID: c.ID, Kind: c.Kind, Rooms: c.Rooms}
	if len(c.Rooms) == 0 || scale < .0001 || scale > 1 {
		return out, false
	}
	var points [][2]float64
	for _, z := range []float64{0, wallTop} {
		for _, t := range []float64{0, .25, .5, .75, 1} {
			x := float64(c.A[0])*(1-t) + float64(c.B[0])*t
			y := float64(c.A[1])*(1-t) + float64(c.B[1])*t
			q := whitebox.Vec{x * scale, y * scale, z}
			x, y, _, ok := whitebox.Project(camera, width, height, q)
			if ok {
				points = append(points, [2]float64{x, y})
			}
		}
	}
	if len(points) < 2 {
		return out, false
	}
	out.Projected, out.Box = true, boxOf(points)
	return out, true
}

func measure(raw []byte, req request) ([]result, error) {
	if len(req.Shots) == 0 || len(req.Shots) > 64 || !(req.Scale >= .0001 && req.Scale <= 1) || len(req.Components) > 8192 {
		return nil, errors.New("invalid semantic request")
	}
	faces, err := parseOBJ(raw)
	if err != nil {
		return nil, err
	}
	byIndex := map[int]component{}
	seen := map[string]bool{}
	facesById := map[int][]whitebox.Face{}
	for _, c := range req.Components {
		if c.ID == "" || c.Kind == "" || c.Index < 0 {
			return nil, errors.New("invalid component identity")
		}
		if c.Index == 0 {
			continue
		}
		if byIndex[c.Index].ID != "" || seen[c.ID] {
			return nil, errors.New("repeated component identity")
		}
		seen[c.ID] = true
		byIndex[c.Index] = c
	}
	indices := map[int][]int{}
	for i, face := range faces {
		facesById[face.ID] = append(facesById[face.ID], face)
		indices[face.ID] = append(indices[face.ID], i)
	}
	parts := make([]string, len(faces))
	for id, group := range facesById {
		for j, part := range surfaceParts(byIndex[id], group, req.Scale) {
			parts[indices[id][j]] = part
		}
	}
	out := make([]result, 0, len(req.Shots))
	ctx := context.Background()
	for _, s := range req.Shots {
		if s.ID == "" || s.Camera.Eye == s.Camera.Look {
			return nil, errors.New("invalid semantic camera")
		}
		frame, err := whitebox.RenderSurfaces(ctx, faces, s.Camera, width, height)
		if err != nil {
			return nil, err
		}
		surfaces := visibleSurfaces(frame, parts, byIndex)
		counts := map[int]int{}
		points := map[int][][2]float64{}
		background := 0
		for i, id := range frame.IDs {
			if id == 0 {
				background++
				continue
			}
			counts[id]++
			points[id] = append(points[id], [2]float64{float64(i % width), float64(i / width)})
		}
		row := result{ID: s.ID, Visible: []visible{}, Boundaries: []boundary{}, Background: float64(background) / float64(width*height)}
		ids := make([]int, 0, len(counts))
		for id := range counts {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			n := counts[id]
			c, ok := byIndex[id]
			if !ok || c.Index == 0 {
				continue
			}
			alone, err := whitebox.RenderSurfaces(ctx, facesById[id], s.Camera, width, height)
			if err != nil {
				return nil, err
			}
			isolatedPixels := 0
			touchesFrame := false
			for i, isolatedId := range alone.IDs {
				if isolatedId != id {
					continue
				}
				isolatedPixels++
				x, y := i%width, i/width
				if x == 0 || x == width-1 || y == 0 || y == height-1 {
					touchesFrame = true
				}
			}
			occluded := isolatedPixels - n
			if occluded < 0 {
				occluded = 0
			}
			occludedFraction := 0.0
			if isolatedPixels > 0 {
				occludedFraction = float64(occluded) / float64(isolatedPixels)
			}
			surface := surfaces[id]
			surface.InFrame, surface.NearClipped = whitebox.ProjectedFraming(s.Camera, width, height, facesById[id])
			row.Visible = append(row.Visible, visible{
				Surface: *surface, ID: c.ID, Index: id, Kind: c.Kind, Pixels: n,
				Fraction: float64(n) / float64(width*height), Box: boxOf(points[id]),
				IsolatedPixels: isolatedPixels, OccludedFraction: occludedFraction, TouchesFrame: touchesFrame,
			})
		}
		for _, c := range req.Components {
			if c.Index != 0 || c.Kind != "virtual" && c.Kind != "open_boundary" {
				continue
			}
			if b, ok := projectBoundary(c, req.Scale, s.Camera); ok {
				row.Boundaries = append(row.Boundaries, b)
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func run(in io.Reader, out io.Writer, maskDir string) error {
	raw, err := io.ReadAll(io.LimitReader(in, 4<<20+1))
	if err != nil || len(raw) > 4<<20 {
		return errors.New("semantic request too large")
	}
	var req request
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&req); err != nil {
		return fmt.Errorf("invalid semantic request: %w", err)
	}
	info, err := os.Lstat(req.OBJ)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxInput || filepath.Ext(req.OBJ) != ".obj" {
		return errors.New("missing, linked or oversized OBJ")
	}
	obj, err := os.ReadFile(req.OBJ)
	if err != nil {
		return err
	}
	rows, err := measure(obj, req)
	if err != nil {
		return err
	}
	if maskDir != "" {
		if err := writeMasks(maskDir, obj, req); err != nil {
			return err
		}
	}
	return json.NewEncoder(out).Encode(rows)
}

func main() {
	maskDir := flag.String("mask-dir", "", "optional directory for exact component visibility masks")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(os.Stdin, os.Stdout, *maskDir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
