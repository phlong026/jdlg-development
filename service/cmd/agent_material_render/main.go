// Command agent_material_render shades the frozen floor mesh and exports
// co-registered engineering passes. It does not invoke any image model.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"service/agent/whitebox"
)

const (
	width  = 960
	height = 720
)

type request struct {
	Studio     bool          `json:"studio"`
	Scene      *sceneOptions `json:"scene"`
	OBJ        string        `json:"obj"`
	Scale      float64       `json:"scale"`
	Components []struct {
		Index int            `json:"index"`
		Back  string         `json:"back"`
		A     whitebox.Point `json:"a"`
		B     whitebox.Point `json:"b"`
		whitebox.Finish
	} `json:"components"`
	FloorRegions []whitebox.FloorRegion `json:"floor_regions"`
	Shots        []struct {
		ID          string          `json:"id"`
		Camera      whitebox.Camera `json:"camera"`
		FloorFinish string          `json:"floor_finish"`
		Subjects    []int           `json:"subjects"`
	} `json:"shots"`
}

type result struct {
	ID          string            `json:"id"`
	Width       int               `json:"width"`
	Height      int               `json:"height"`
	DepthUnit   string            `json:"depth_unit"`
	NormalSpace string            `json:"normal_space"`
	Materials   map[uint16]string `json:"materials"`
	Background  int               `json:"background_pixels"`
	Studio      *studioSummary    `json:"studio,omitempty"`
	Scene       *sceneSummary     `json:"scene,omitempty"`
}

type imagePass struct {
	name string
	img  image.Image
}

func (req *request) load() ([]whitebox.Face, whitebox.MaterialSpec, error) {
	spec := whitebox.MaterialSpec{Scale: req.Scale, FloorRegions: req.FloorRegions, Components: make(map[int]whitebox.Finish)}
	if len(req.Shots) < 1 || len(req.Shots) > 64 || len(req.Components) > 8192 || req.Scale < .0001 || req.Scale > 1 {
		return nil, spec, errors.New("invalid request scale or size")
	}
	seen := map[string]bool{}
	for _, s := range req.Shots {
		key := strings.ToLower(s.ID)
		if len(s.ID) < 1 || len(s.ID) > 128 || seen[key] {
			return nil, spec, errors.New("missing, oversized or duplicate shot ID")
		}
		for _, c := range s.ID {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return nil, spec, errors.New("unsafe shot ID")
			}
		}
		seen[key] = true
	}
	info, err := os.Lstat(req.OBJ)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<20 || filepath.Ext(req.OBJ) != ".obj" {
		return nil, spec, errors.New("missing, linked or oversized floor OBJ")
	}
	raw, err := os.ReadFile(req.OBJ)
	if err != nil {
		return nil, spec, err
	}
	faces, _, err := whitebox.ParseOBJ(raw)
	if err != nil {
		return nil, spec, err
	}
	// The shared parser validates group suffixes. Preserve group kinds too:
	// slabs, reveals and retained areas may have no semantic component entry.
	for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != 'g' {
			continue
		}
		parts := bytes.Fields(line)
		if len(parts) != 2 || string(parts[0]) != "g" {
			continue
		}
		name := string(parts[1])
		cut := strings.LastIndexByte(name, '_')
		if cut <= 0 {
			return nil, spec, errors.New("missing OBJ group kind")
		}
		index, err := strconv.Atoi(name[cut+1:])
		if err != nil {
			return nil, spec, err
		}
		if old := spec.Components[index].Kind; old != "" && old != name[:cut] {
			return nil, spec, errors.New("conflicting OBJ group kinds")
		}
		spec.Components[index] = whitebox.Finish{Kind: name[:cut]}
	}
	applied := map[int]bool{}
	for _, c := range req.Components {
		if c.Index == 0 {
			continue
		} // Virtual boundaries have no surface.
		if applied[c.Index] || c.Kind == "" || spec.Components[c.Index].Kind != c.Kind {
			return nil, spec, fmt.Errorf("duplicate or mismatched OBJ identity %d", c.Index)
		}
		applied[c.Index] = true
		spec.Components[c.Index] = c.Finish
	}
	return faces, spec, nil
}

func run(in io.Reader, out io.Writer, dir string) (err error) {
	raw, err := io.ReadAll(io.LimitReader(in, 4<<20+1))
	if err != nil || len(raw) > 4<<20 {
		return errors.New("cannot read bounded material request")
	}
	var req request
	if err = json.Unmarshal(raw, &req); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("output directory missing or linked")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		return errors.New("need an empty output directory")
	}
	faces, spec, err := req.load()
	if err != nil {
		return err
	}
	var created []string
	defer func() {
		if err != nil {
			for _, path := range created {
				err = errors.Join(err, os.Remove(path))
			}
		}
	}()
	var results []result
	var detailed []whitebox.Face
	var scene *furnishedFloor
	refined := 0
	if req.Scene != nil && !req.Studio {
		return errors.New("scene requires studio rendering")
	}
	if req.Studio {
		detailed, refined = whitebox.RefineFurniture(faces, spec)
		if req.Scene != nil {
			// Reuse the approved orientation, never a second asset transform.
			backs := make(map[int]string)
			for _, part := range req.Components {
				backs[part.Index] = part.Back
			}
			poses := make(map[int]whitebox.FurniturePose)
			for _, pose := range req.Scene.Poses {
				poses[pose.Index] = pose
			}
			for i := range req.Scene.Assets {
				a := &req.Scene.Assets[i]
				pose := poses[a.Index]
				if _, ok := backs[a.Index]; !ok || (pose.Asset != "" && a.Profile != pose.Asset) ||
					(pose.Asset == "" && (a.Profile == "lounge_chair" || a.Profile == "ottoman")) {
					return errors.New("catalog item must match a declared fixture and pose")
				}
				a.Back, a.Degrees = backs[a.Index], pose.Degrees
			}
			scene, err = prepareScene(detailed, spec, req.Scene)
			if err != nil {
				return err
			}
			detailed = scene.faces
		}
	}
	for _, s := range req.Shots {
		spec.FloorFinish = s.FloorFinish
		// Evaluate camera candidates against the final mesh without emitting
		// reference images or spending time on secondary lighting rays.
		if scene != nil && req.Scene.ProbeOnly {
			measured, err := whitebox.RenderSurfaces(context.Background(), detailed, s.Camera, width, height)
			if err != nil {
				return fmt.Errorf("probe %s: %w", s.ID, err)
			}
			stats, err := scene.measure(&req, measured, s.Camera, s.Subjects)
			if err != nil {
				return fmt.Errorf("probe surfaces %s: %w", s.ID, err)
			}
			results = append(results, result{ID: s.ID, Width: width, Height: height, Background: stats.Background, Scene: stats})
			continue
		}
		frame, err := whitebox.RenderMaterials(context.Background(), faces, s.Camera, width, height, spec)
		if err != nil {
			return fmt.Errorf("shot %s: %w", s.ID, err)
		}
		passes := []imagePass{
			{"base", frame.Base}, {"depth", frame.Depth}, {"normal", frame.Normal},
			{"material", frame.Material}, {"instance", frame.Instance},
		}
		meta := result{ID: s.ID, Width: width, Height: height, DepthUnit: "mm", NormalSpace: "world_xyz_viewer_facing", Materials: frame.Materials, Background: frame.Background}
		if req.Studio {
			studioSpec := spec
			measured, err := whitebox.RenderSurfaces(context.Background(), detailed, s.Camera, width, height)
			if err != nil {
				return fmt.Errorf("measure %s: %w", s.ID, err)
			}
			if scene != nil {
				studioSpec = scene.spec
				studioSpec.FloorFinish = s.FloorFinish
				geometry, err := scene.controls(s.Camera)
				if err != nil {
					return fmt.Errorf("scene %s: %w", s.ID, err)
				}
				passes = append(passes, geometry...)
				meta.Scene, err = scene.measure(&req, measured, s.Camera, s.Subjects)
				if err != nil {
					return fmt.Errorf("surface evidence %s: %w", s.ID, err)
				}
			}
			additional, studio, err := renderStudio(context.Background(), detailed, s.Camera, studioSpec, frame, measured, len(faces), refined)
			if err != nil {
				return fmt.Errorf("studio %s: %w", s.ID, err)
			}
			passes = append(passes, additional...)
			meta.Studio = studio
		}
		for _, pass := range passes {
			path := filepath.Join(dir, s.ID+"__"+pass.name+".png")
			file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			created = append(created, path)
			if err = errors.Join(png.Encode(file, pass.img), file.Close()); err != nil {
				return err
			}
		}
		results = append(results, meta)
	}
	return json.NewEncoder(out).Encode(results)
}

func main() {
	dir := flag.String("out-dir", "", "existing empty directory for aligned PNG channels")
	flag.Parse()
	if flag.NArg() != 0 || *dir == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(os.Stdin, os.Stdout, *dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
