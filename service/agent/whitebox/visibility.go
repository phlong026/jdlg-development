package whitebox

import (
	"context"
	"errors"
	"math"
)

// SightSurvey counts geometric intersections along the camera's centre rays.
// It stores no image, ID map or depth buffer. Each measured physical subject
// has a separate tree so self-occlusion never counts as an obstruction.
type SightSurvey struct {
	all     *studioBVH
	faces   []Face
	labels  []string
	panels  []int
	targets map[int]sightTarget
}
type sightTarget struct {
	tree  *studioBVH
	faces []Face
}

type SightEvidence struct {
	SurfaceEvidence
	Isolated int         `json:"isolated_pixels"`
	Blockers map[int]int `json:"blockers"`
}
type SightResult struct {
	Hits     map[int]int            `json:"hits"`
	Front    map[int]int            `json:"front,omitempty"`
	Overlap  map[int]int            `json:"overlap,omitempty"`
	Subjects map[int]*SightEvidence `json:"surfaces"`
	Samples  int                    `json:"samples"`
}

// NewSightSurvey takes the existing scene geometry, never an image surrogate.
func NewSightSurvey(ctx context.Context, faces []Face, components []Component, scale float64, subjects []int) (*SightSurvey, error) {
	if len(faces) == 0 || len(faces) > 1<<17 || len(components) > 8192 || len(subjects) == 0 || len(subjects) > 16 || !(scale >= .0001 && scale <= 1) {
		return nil, errors.New("invalid sight survey limits")
	}
	parts := map[int]Part{}
	for _, c := range components {
		if c.Index == 0 {
			continue
		}
		if _, dup := parts[c.Index]; dup || c.Index < 0 || c.Index > 65535 || c.Kind == "" {
			return nil, errors.New("ambiguous sight component")
		}
		parts[c.Index] = c.Part
	}
	indices := map[int][]int{}
	for i, f := range faces {
		if f.ID < 1 || f.ID > 65535 || !validPosition(f.A) || !validPosition(f.B) || !validPosition(f.C) {
			return nil, errors.New("invalid sight mesh")
		}
		indices[f.ID] = append(indices[f.ID], i)
	}
	survey := &SightSurvey{faces: faces, labels: make([]string, len(faces)), targets: make(map[int]sightTarget)}
	classify := func(id int) []Face {
		group := make([]Face, len(indices[id]))
		for j, i := range indices[id] {
			group[j] = faces[i]
		}
		panel := false
		for j, name := range SurfaceParts(parts[id], group, scale) {
			survey.labels[indices[id][j]] = name
			panel = panel || name == "front"
		}
		if panel {
			survey.panels = append(survey.panels, id)
		}
		return group
	}
	for _, id := range subjects {
		if _, dup := survey.targets[id]; dup || parts[id].Kind == "" || len(indices[id]) == 0 {
			return nil, errors.New("unbound sight target")
		}
		group := classify(id)
		tree, err := makeStudioBVH(ctx, group)
		if err != nil {
			return nil, err
		}
		survey.targets[id] = sightTarget{tree, group}
	}
	// A reframe can expose a panel outside the target list. Classify
	// its complete mesh once, without constructing another isolated tree.
	for id, p := range parts {
		if _, ok := survey.targets[id]; ok || len(indices[id]) == 0 {
			continue
		}
		switch p.Kind {
		case "cabinet", "wardrobe", "fridge", "appliance":
			classify(id)
		}
	}
	tree, err := makeStudioBVH(ctx, faces)
	if err != nil {
		return nil, err
	}
	survey.all = tree
	return survey, nil
}

// Measure uses a 4:3 perspective and no colour or lighting pipeline. Width
// controls angular sampling only. Callers must repeat shortlisted probes at
// delivery resolution before considering a composition.
func (s *SightSurvey) Measure(ctx context.Context, c Camera, width int) (SightResult, error) {
	return s.MeasureAgainst(ctx, c, width, nil)
}

// MeasureAgainst counts common target rays across the two versions. The
// same total count at a different location is not an overlap.
func (s *SightSurvey) MeasureAgainst(ctx context.Context, c Camera, width int, reference *SightSurvey) (SightResult, error) {
	var out SightResult
	if width < 16 || width > 960 || width%4 != 0 || c.OrthoWidth != 0 || c.FOV < 56 || c.FOV > 96 {
		return out, errInput
	}
	height := width * 3 / 4
	p, ok := newProjection(c, width, height)
	if !ok {
		return out, errInput
	}
	out = SightResult{Hits: map[int]int{}, Subjects: map[int]*SightEvidence{}, Samples: width * height}
	out.Front = make(map[int]int, len(s.panels))
	for _, id := range s.panels {
		out.Front[id] = 0
	}
	if reference != nil {
		out.Overlap = map[int]int{}
	}
	for id, t := range s.targets {
		e := &SightEvidence{Blockers: map[int]int{}}
		e.Parts = map[string]int{}
		e.InFrame, e.NearClipped = ProjectedFraming(c, width, height, t.faces)
		out.Subjects[id] = e
	}
	for y := range height {
		if err := ctx.Err(); err != nil {
			return SightResult{}, err
		}
		row := studioPoint(p.forward, p.down, (float64(y)+.5-float64(height)*.5)/p.focal)
		for x := range width {
			d := studioPoint(row, p.right, (float64(x)+.5-float64(width)*.5)/p.focal)
			// The BVH itself ignores hits in the first 20 micrometres.
			origin := studioPoint(p.eye, d, nearPlane-.00002)
			k, _ := s.all.trace(origin, d, math.Inf(1), false)
			id := 0
			if k >= 0 {
				id = s.faces[k].ID
				if s.labels[k] == "front" {
					out.Front[id]++
				}
			}
			out.Hits[id]++
			if id == 0 {
				continue
			}
			if reference != nil && out.Subjects[id] != nil {
				if i, _ := reference.all.trace(origin, d, math.Inf(1), false); i >= 0 && reference.faces[i].ID == id {
					out.Overlap[id]++
				}
			}
			for j, t := range s.targets {
				e := out.Subjects[j]
				if j == id {
					e.Parts[s.labels[k]]++
					e.Isolated++
				} else if i, _ := t.tree.trace(origin, d, math.Inf(1), true); i >= 0 {
					e.Isolated++
					e.Blockers[id]++
				}
			}
		}
	}
	return out, nil
}
