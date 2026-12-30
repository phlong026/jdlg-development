package agent

import (
	"context"
	"service/agent/whitebox"
	"slices"
)

type apronReading struct {
	First  []whitebox.Point `json:"first"`
	Second []whitebox.Point `json:"second"`
}

// Each supplemental image needs a common visible reference on the same mesh.
// Floor and background have no component ID. Allow a chain of landmarks.
func linkedViews(shots []whitebox.JointShot) bool {
	if len(shots) == 0 {
		return false
	}
	seen := map[int]bool{0: true}
	for range shots {
		for i, a := range shots {
			if !seen[i] {
				continue
			}
			for j, b := range shots {
				if slices.ContainsFunc(a.Landmarks, func(id int) bool { return slices.Contains(b.Landmarks, id) }) {
					seen[j] = true
				}
			}
		}
	}
	return len(seen) == len(shots)
}

func (s *StudioReport) sequence(ctx context.Context, scene *whitebox.Scene, reading modelReading, r RoomDeliveryPlan, views RoomWhiteModel) error {
	var common [][]whitebox.Point
	if a := reading.Apron; a != nil {
		var err error
		common, err = whitebox.ConfirmedGround(a.First, a.Second, reading.Scale)
		if err != nil {
			return err
		}
	}
	rid := r.Room.ID
	for i, v := range r.Room.Control.Views {
		ids := studioTargets(scene, rid, reading.Scale, v.Camera)
		local := s.Photos[rid][i]
		plan, err := whitebox.PlanJoint(ctx, scene, rid, reading.Scale, views.Frames[i].Camera, ids, local.PhotoPlan, common, r.Room.Control.Mode == "detail")
		if err != nil {
			return err
		}
		for j := range plan.Shots {
			shot := &plan.Shots[j]
			frame, err := renderModel(ctx, scene.Mesh, shot.Camera)
			if err != nil {
				return err
			}
			if frame.EyeBlocked || !shot.Quality.Pass || !shot.Quality.Standing {
				return ErrToolResultInvalid
			}
			for _, t := range shot.Quality.Targets {
				if !slices.Contains(ids, t.Index) || frame.Pixels[t.Index] != t.Pixels || !t.Pass {
					return ErrToolResultInvalid
				}
			}
			shot.PNG = frame.PNG
			for _, c := range scene.Components {
				if c.Index > 0 && slices.Contains(c.Rooms, rid) && frame.Pixels[c.Index]*200 >= 960*720 {
					shot.Landmarks = append(shot.Landmarks, c.Index)
				}
			}
		}
		if plan.Pass && !linkedViews(plan.Shots) {
			if plan.Reason == "detail_pair" {
				plan.Shots = plan.Shots[:1]
				plan.Reason = "preserved"
			} else {
				plan.Pass = false
				plan.Reason = "disconnected"
			}
		}
		s.Joint[rid] = append(s.Joint[rid], plan)
	}
	var all []whitebox.JointShot
	for _, plan := range s.Joint[rid] {
		if !plan.Pass {
			return nil
		}
		all = append(all, plan.Shots...)
	}
	if !linkedViews(all) {
		for i := range s.Joint[rid] {
			s.Joint[rid][i].Pass = false
			s.Joint[rid][i].Reason = "disconnected"
		}
	}
	return nil
}
