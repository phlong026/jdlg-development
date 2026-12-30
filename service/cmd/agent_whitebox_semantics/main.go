// Command agent_whitebox_semantics projects frozen whitebox cameras onto the
// same physical component identities used by the floor review report.
package main

import (
	"bufio"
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
	"strconv"
	"strings"

	"service/agent/whitebox"
)

const (
	maxInput = 64 << 20
	width    = 960
	height   = 720
	wallTop  = 2.15
)

type component struct {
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
	if len(raw) == 0 || len(raw) > maxInput {
		return nil, errors.New("missing or oversized OBJ")
	}
	var vertices []whitebox.Vec
	var faces []whitebox.Face
	current := 0
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "g":
			if len(fields) != 2 {
				return nil, errors.New("invalid OBJ group")
			}
			at := strings.LastIndex(fields[1], "_")
			if at < 0 || at == len(fields[1])-1 {
				return nil, errors.New("OBJ group has no physical identity")
			}
			id, err := strconv.Atoi(fields[1][at+1:])
			if err != nil || id <= 0 {
				return nil, errors.New("invalid OBJ group identity")
			}
			current = id
		case "v":
			if len(fields) != 4 {
				return nil, errors.New("invalid OBJ vertex")
			}
			var p [3]float64
			for i := range p {
				v, err := strconv.ParseFloat(fields[i+1], 64)
				if err != nil {
					return nil, errors.New("invalid OBJ coordinate")
				}
				p[i] = v
			}
			// Mesh.OBJ negates sheet Y for its external format.
			vertices = append(vertices, whitebox.Vec{p[0], -p[1], p[2]})
		case "f":
			if len(fields) != 4 || current == 0 {
				return nil, errors.New("invalid OBJ face")
			}
			var ids [3]int
			for i := range ids {
				id, err := strconv.Atoi(fields[i+1])
				if err != nil || id <= 0 || id > len(vertices) {
					return nil, errors.New("invalid OBJ face index")
				}
				ids[i] = id - 1
			}
			if ids[0] == ids[1] || ids[1] == ids[2] || ids[0] == ids[2] {
				return nil, errors.New("repeated OBJ face vertex")
			}
			faces = append(faces, whitebox.Face{A: vertices[ids[0]], B: vertices[ids[1]], C: vertices[ids[2]], ID: current, Tone: 200})
			if len(faces) > 1<<17 || len(vertices) > 1<<20 {
				return nil, errors.New("OBJ exceeds whitebox limits")
			}
		}
	}
	if err := scanner.Err(); err != nil || len(faces) == 0 {
		return nil, errors.New("cannot read OBJ faces")
	}
	return faces, nil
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
	facesById := map[int][]whitebox.Face{}
	for _, c := range req.Components {
		if c.ID == "" || c.Kind == "" || c.Index < 0 {
			return nil, errors.New("invalid component identity")
		}
		if c.Index == 0 {
			continue
		}
		if byIndex[c.Index].ID != "" {
			return nil, errors.New("repeated component identity")
		}
		byIndex[c.Index] = c
	}
	for _, face := range faces {
		facesById[face.ID] = append(facesById[face.ID], face)
	}
	out := make([]result, 0, len(req.Shots))
	ctx := context.Background()
	for _, s := range req.Shots {
		if s.ID == "" || s.Camera.Eye == s.Camera.Look {
			return nil, errors.New("invalid semantic camera")
		}
		frame, err := whitebox.Render(ctx, faces, s.Camera, width, height)
		if err != nil {
			return nil, err
		}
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
			alone, err := whitebox.Render(ctx, facesById[id], s.Camera, width, height)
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
			row.Visible = append(row.Visible, visible{
				ID: c.ID, Index: id, Kind: c.Kind, Pixels: n,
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
