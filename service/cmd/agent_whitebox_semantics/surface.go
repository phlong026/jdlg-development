package main

import "service/agent/whitebox"

// Parts partition the centre rays, including ambiguous surfaces. Neighbors
// count shared horizontal/vertical pixel edges, not physical 3D contacts.
type surface struct {
	whitebox.SurfaceEvidence
	Neighbors map[string]int `json:"neighbors"`
}

func surfaceParts(c component, faces []whitebox.Face, scale float64) []string {
	return whitebox.SurfaceParts(whitebox.Part{Kind: c.Kind, Back: c.Back, A: c.A, B: c.B}, faces, scale)
}

func visibleSurfaces(frame whitebox.SurfaceFrame, parts []string, byIndex map[int]component) map[int]*surface {
	out := map[int]*surface{}
	for i, id := range frame.IDs {
		if id == 0 || byIndex[id].ID == "" {
			continue
		}
		if out[id] == nil {
			out[id] = &surface{SurfaceEvidence: whitebox.SurfaceEvidence{Parts: map[string]int{}}, Neighbors: map[string]int{}}
		}
		row := out[id]
		row.Parts[parts[frame.Triangles[i]]]++
		// Visit each grid edge once and credit both physical IDs.
		for _, delta := range [...]int{1, width} {
			if i < delta || (delta == 1 && i%width == 0) {
				continue
			}
			prev := frame.IDs[i-delta]
			if prev == id || out[prev] == nil {
				continue
			}
			row.Neighbors[byIndex[prev].ID]++
			out[prev].Neighbors[byIndex[id].ID]++
		}
	}
	return out
}
