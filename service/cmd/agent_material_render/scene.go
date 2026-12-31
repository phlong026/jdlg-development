package main

import (
	"context"
	"errors"
	"image"
	"image/color"
	"slices"

	"service/agent/whitebox"
)

type sceneOptions struct {
	Palette   string                    `json:"palette,omitempty"`
	Assets    []whitebox.CatalogBinding `json:"assets,omitempty"`
	ProbeOnly bool                      `json:"probe_only"`
	Poses     []whitebox.FurniturePose  `json:"poses"`
	Decorate  bool                      `json:"decorate"`
}

type sceneSummary struct {
	Colors      map[string]string     `json:"colors,omitempty"`
	Background  int                   `json:"background_pixels"`
	Decorations []whitebox.Decoration `json:"decorations"`
	Surfaces    map[int]*sceneSurface `json:"surfaces"`
}

type sceneSurface struct {
	whitebox.SurfaceEvidence
	Isolated int         `json:"isolated_pixels,omitempty"`
	Blockers map[int]int `json:"blockers,omitempty"`
}

type furnishedFloor struct {
	faces, support, clay []whitebox.Face
	spec                 whitebox.MaterialSpec
	info                 sceneSummary
}

// Build once per floor. All cameras see the same physical accessories and
// use the same refined, posed mesh for the geometry and light references.
func prepareScene(detailed []whitebox.Face, spec whitebox.MaterialSpec, opts *sceneOptions) (*furnishedFloor, error) {
	if !whitebox.StudioPaletteValid(opts.Palette) {
		return nil, errors.New("unsupported studio palette")
	}
	spec.StudioPalette = opts.Palette
	posed, err := whitebox.PoseFurniture(detailed, spec, opts.Poses)
	if err != nil {
		return nil, err
	}
	posed, err = whitebox.ApplyCatalog(posed, spec, opts.Assets)
	if err != nil {
		return nil, err
	}
	scene := &furnishedFloor{faces: posed, support: posed, spec: spec}
	scene.info.Colors = whitebox.StudioPaletteColors(opts.Palette)
	if opts.Decorate {
		scene.faces, scene.spec, scene.info.Decorations, err = whitebox.FurnishScene(posed, spec)
		if err != nil {
			return nil, err
		}
	}
	scene.clay = slices.Clone(scene.faces)
	for i, f := range scene.clay {
		// Studio material tags do not represent grayscale intensities.
		tone := uint8(211)
		switch scene.spec.Components[f.ID].Kind {
		case "window":
			if whitebox.IsWindowPane(f, scene.spec.Components[f.ID]) {
				tone = 254
			}
		case "wall", "column", "partition":
			tone = 226
		case "floor":
			tone = 190
		}
		scene.clay[i].Tone = tone
	}
	return scene, nil
}

// Use the very same final rays as studio_instance. The unoccluded denominator
// is the isolated silhouette of the detailed asset, not its old bounding box.
func (s *furnishedFloor) measure(req *request, view whitebox.SurfaceFrame, camera whitebox.Camera, subjects []int) (*sceneSummary, error) {
	if len(subjects) > 64 {
		return nil, errors.New("too many scene subjects")
	}
	out := sceneSummary{Colors: s.info.Colors, Decorations: s.info.Decorations, Surfaces: make(map[int]*sceneSurface)}
	group := map[int][]whitebox.Face{}
	indices := map[int][]int{}
	for t, f := range s.faces {
		group[f.ID] = append(group[f.ID], f)
		indices[f.ID] = append(indices[f.ID], t)
	}
	labels := make([]string, len(s.faces))
	for _, c := range req.Components {
		if c.Index <= 0 || len(group[c.Index]) == 0 {
			continue
		}
		faces := group[c.Index]
		part := whitebox.Part{Kind: c.Kind, A: c.A, B: c.B, Back: c.Back}
		for j, label := range whitebox.SurfaceParts(part, faces, s.spec.Scale) {
			labels[indices[c.Index][j]] = label
		}
		row := &sceneSurface{}
		row.Parts = map[string]int{}
		row.InFrame, row.NearClipped = whitebox.ProjectedFraming(camera, width, height, faces)
		out.Surfaces[c.Index] = row
	}
	for p, id := range view.IDs {
		if id == 0 {
			out.Background++
		}
		if row := out.Surfaces[id]; row != nil {
			row.Parts[labels[view.Triangles[p]]]++
		}
	}
	seen := map[int]bool{}
	for _, id := range subjects {
		row := out.Surfaces[id]
		if seen[id] || row == nil {
			return nil, errors.New("duplicate or absent scene subject")
		}
		seen[id] = true
		alone, err := whitebox.RenderSurfaces(context.Background(), group[id], camera, width, height)
		if err != nil {
			return nil, err
		}
		row.Blockers = make(map[int]int)
		for p, hit := range alone.IDs {
			if hit == id {
				row.Isolated++
				if front := view.IDs[p]; front != id {
					if front == 0 {
						return nil, errors.New("isolated silhouette absent in full scene")
					}
					row.Blockers[front]++
				}
			}
		}
	}
	for i, e := range out.Surfaces {
		if len(e.Parts) == 0 && !seen[i] {
			delete(out.Surfaces, i)
		}
	}
	return &out, nil
}

func (s *furnishedFloor) controls(cam whitebox.Camera) ([]imagePass, error) {
	frame, err := whitebox.Render(context.Background(), s.clay, cam, width, height)
	if err != nil {
		return nil, err
	}
	ids := frame.IDs
	if len(s.info.Decorations) > 0 {
		pre, err := whitebox.RenderSurfaces(context.Background(), s.support, cam, width, height)
		if err != nil {
			return nil, err
		}
		ids = pre.IDs
	}
	support := image.NewGray16(frame.Image.Bounds())
	for i, id := range ids {
		if id < 0 || id > 65535 {
			return nil, errors.New("scene support ID outside 16-bit channel")
		}
		support.SetGray16(i%width, i/width, color.Gray16{Y: uint16(id)})
	}
	return []imagePass{{"scene_clay", frame.Image}, {"scene_support", support}}, nil
}
