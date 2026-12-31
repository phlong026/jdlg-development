package agent

import (
	"context"
	"math"
	"service/agent/whitebox"
	"slices"
)

type StudioReport struct {
	Joint     map[string][]whitebox.JointPlan `json:"joint,omitempty"`
	Decisions []whitebox.Decision             `json:"decisions"`
	Photos    map[string][]StudioView         `json:"photos"`
	Outlines  map[string][]whitebox.Point     `json:"outlines"`
}
type StudioView struct {
	whitebox.PhotoPlan
	PNG []byte `json:"png"`
}

// Match the same physical instance as the independent host before looking at
// any pixels. Reserve the other targets too, even if they face away this time.
func studioTargets(scene *whitebox.Scene, room string, scale float64, camera roomCameraResult) []int {
	used := map[int]bool{}
	var ids []int
	for _, t := range camera.Targets {
		best, gap, dist, tie := 0, math.Inf(1), math.Inf(1), false
		for _, c := range scene.Components {
			if c.Index <= 0 || used[c.Index] || !slices.Contains(c.Rooms, room) {
				continue
			}
			p := c.Part
			if c.Rooms[0] != room && c.Opposite != nil {
				p = *c.Opposite
			}
			if p.Kind != t.Kind {
				continue
			}
			var g, d whitebox.Vec
			for j, x := range t.Point {
				a, b := p.A[j], p.B[j]
				g[j] = float64(max(0, min(a, b)-x, x-max(a, b)))
				d[j] = float64(2*x - a - b)
			}
			outside, center := math.Hypot(g[0], g[1])*scale, math.Hypot(d[0], d[1])/2
			if outside < gap || outside == gap && center < dist {
				best, gap, dist, tie = c.Index, outside, center, false
			} else if outside == gap && center == dist {
				tie = true
			}
		}
		if best == 0 || gap > .25 || tie {
			if t.Visibility == "visible" {
				return nil
			}
			continue
		}
		used[best] = true
		if t.Visibility == "visible" {
			ids = append(ids, best)
		}
	}
	return ids
}

func (s *StudioReport) plan(ctx context.Context, scene *whitebox.Scene, scale float64, r RoomDeliveryPlan, views RoomWhiteModel) error {
	room := r.Room.ID
	for i, v := range r.Room.Control.Views {
		ids := studioTargets(scene, room, scale, v.Camera)
		if len(ids) == 0 {
			// A missing instance invalidates only this frame. Preserve the
			// original raster for diagnosis without scoring a partial set.
			old := views.Frames[i]
			q := whitebox.PhotoQuality{Reasons: []string{"unbound"}, Targets: []whitebox.PhotoTarget{}}
			s.Photos[room] = append(s.Photos[room], StudioView{whitebox.PhotoPlan{Camera: old.Camera, Original: q, Selected: q}, old.PNG})
			continue
		}
		plan, e := whitebox.PlanPhoto(ctx, scene, room, scale, views.Frames[i].Camera, ids)
		if e != nil {
			return e
		}
		frame, e := renderModel(ctx, scene.Mesh, plan.Camera)
		if e != nil {
			return e
		}
		for j, id := range ids {
			if frame.Pixels[id] != plan.Selected.Targets[j].Pixels || views.Frames[i].Pixels[id] != plan.Original.Targets[j].Pixels {
				return ErrToolResultInvalid
			}
		}
		s.Photos[room] = append(s.Photos[room], StudioView{plan, frame.PNG})
	}
	return nil
}
