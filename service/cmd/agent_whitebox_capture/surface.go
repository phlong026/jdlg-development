package main

import (
	"errors"

	"service/agent/whitebox"
)

// Classify the complete target once per search. Keep global face indices so
// all candidate views use the nearest visible triangle of the entire floor.
type targetGeometry struct {
	faces []whitebox.Face
	parts []string
}

func prepareTarget(scene *whitebox.Scene, scale float64, target subject) (targetGeometry, error) {
	var part whitebox.Part
	for _, c := range scene.Components {
		if c.Index != target.Index {
			continue
		}
		if c.ID != target.ID || part.Kind != "" {
			return targetGeometry{}, errors.New("ambiguous target identity")
		}
		part = c.Part
	}
	faces := facesByID(scene.Mesh.Faces, target.Index)
	if part.Kind == "" || len(faces) == 0 {
		return targetGeometry{}, errors.New("target missing from scene")
	}
	labels := whitebox.SurfaceParts(part, faces, scale)
	g := targetGeometry{faces: faces, parts: make([]string, len(scene.Mesh.Faces))}
	n := 0
	for i, f := range scene.Mesh.Faces {
		if f.ID == target.Index {
			g.parts[i] = labels[n]
			n++
		}
	}
	return g, nil
}

func (g targetGeometry) measure(frame whitebox.SurfaceFrame, camera whitebox.Camera, width, height int) *whitebox.SurfaceEvidence {
	evidence := &whitebox.SurfaceEvidence{Parts: map[string]int{}}
	evidence.InFrame, evidence.NearClipped = whitebox.ProjectedFraming(camera, width, height, g.faces)
	for _, i := range frame.Triangles {
		if i >= 0 && g.parts[i] != "" {
			evidence.Parts[g.parts[i]]++
		}
	}
	return evidence
}

func meetsSurface(e *whitebox.SurfaceEvidence, required string) bool {
	if required == "" {
		return true
	}
	if e == nil || e.NearClipped {
		return false
	}
	switch required {
	case "front":
		return e.Parts["front"] >= 2
	case "opening":
		a, b := e.Parts["jamb_a"] >= 2, e.Parts["jamb_b"] >= 2
		return a && b || (a || b) && (e.Parts["header"] >= 2 || e.Parts["bottom"] >= 2)
	default:
		return false
	}
}

// For an opening request prefer a view showing both uprights and a cross
// member over one that establishes only a corner or a pair of uprights.
func completeFrame(e *whitebox.SurfaceEvidence) bool {
	return e.Parts["jamb_a"] >= 2 && e.Parts["jamb_b"] >= 2 && (e.Parts["header"] >= 2 || e.Parts["bottom"] >= 2)
}
