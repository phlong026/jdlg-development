package main

import (
	"context"
	"errors"
	"image"
	"image/color"
	"math"
	"service/agent/whitebox"
)

type studioSummary struct {
	SourceTriangles       int `json:"source_triangles"`
	Triangles             int `json:"triangles"`
	RefinedObjects        int `json:"refined_objects"`
	MovedSilhouettePixels int `json:"changed_instance_pixels"`
	DepthPixels           int `json:"changed_depth_pixels"`
}

// Keep the schematic and detailed passes separate. A rounded corner can expose
// the next object. That is a change in the render, never a new plan measurement.
func renderStudio(ctx context.Context, faces []whitebox.Face, camera whitebox.Camera, spec whitebox.MaterialSpec, original whitebox.MaterialFrame, source, refined int) ([]imagePass, *studioSummary, error) {
	measured, err := whitebox.RenderSurfaces(ctx, faces, camera, width, height)
	if err != nil {
		return nil, nil, err
	}
	meta := &studioSummary{SourceTriangles: source, Triangles: len(faces), RefinedObjects: refined}
	rect := image.Rect(0, 0, width, height)
	ids, depth := image.NewGray16(rect), image.NewGray16(rect)
	for i, id := range measured.IDs {
		mm := math.Round(measured.Depth[i] * 1000)
		if id < 0 || id > 65535 || !(mm >= 0 && mm <= 65535) || (id > 0 && mm == 0) {
			return nil, nil, errors.New("invalid studio sample")
		}
		x, y := i%width, i/width
		ids.SetGray16(x, y, color.Gray16{Y: uint16(id)})
		depth.SetGray16(x, y, color.Gray16{Y: uint16(mm)})
		if original.Instance.Gray16At(x, y).Y != uint16(id) {
			meta.MovedSilhouettePixels++
		}
		if original.Depth.Gray16At(x, y).Y != uint16(mm) {
			meta.DepthPixels++
		}
	}
	beauty, err := whitebox.StudioLight(ctx, faces, camera, width, height, spec)
	if err != nil {
		return nil, nil, err
	}
	if beauty == nil || beauty.Bounds() != rect {
		return nil, nil, errors.New("inconsistent light pass")
	}
	return []imagePass{{"studio", beauty}, {"studio_instance", ids}, {"studio_depth", depth}}, meta, nil
}
