package agent

import (
	"bytes"
	"context"
	"fmt"
	"service/agent/whitebox"
	"slices"
)

type landingReading struct {
	ID       string           `json:"id"`
	PageHash string           `json:"page_sha256"`
	Survey   []whitebox.Point `json:"survey"`
	Check    []whitebox.Point `json:"check"`
}

type FloorWhiteModel struct {
	*whitebox.Scene
	Studio   *StudioReport    `json:"studio,omitempty"`
	ID       string           `json:"id"`
	Overview []byte           `json:"overview"`
	OBJ      []byte           `json:"obj"`
	Views    []RoomWhiteModel `json:"views"`
	Parts    []whitebox.Part  `json:"parts"`
}

// ReviewFloorWhiteboxes reuses the bound delivery and the room measurements.
// Each page is rendered in isolation, even when two drawings look identical.
func ReviewFloorWhiteboxes(ctx context.Context, input []byte, emit func(FloorWhiteModel) error) error {
	return reviewFloor(ctx, input, emit, false, false)
}

func ReviewRoomStudio(ctx context.Context, input []byte, emit func(FloorWhiteModel) error) error {
	return reviewFloor(ctx, input, emit, true, false)
}

func ReviewRoomJoint(ctx context.Context, input []byte, emit func(FloorWhiteModel) error) error {
	return reviewFloor(ctx, input, emit, true, true)
}

func reviewFloor(ctx context.Context, input []byte, emit func(FloorWhiteModel) error, studio, joint bool) error {
	if emit == nil {
		return ErrToolResultInvalid
	}
	var landings []landingReading
	var edits *[]whitebox.Change
	if studio {
		edits = new([]whitebox.Change)
	}
	plans, readings, err := verifiedReadings(ctx, input, &landings, edits, joint)
	if err != nil {
		return err
	}
	groups := map[string][]int{}
	var pages []string
	for i, row := range plans {
		r := row.Room
		if r.Control == nil || r.Control.Mode == "hold" {
			return fmt.Errorf("%s: incomplete floor survey", r.ID)
		}
		if len(groups[r.PlanID]) == 0 {
			pages = append(pages, r.PlanID)
		}
		groups[r.PlanID] = append(groups[r.PlanID], i)
	}
	if len(landings) > 0 && len(landings) != len(pages) {
		return ErrToolResultInvalid
	}
	for pageIndex, page := range pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		var spaces []whitebox.Space
		group := groups[page]
		base := plans[group[0]].Room
		for _, i := range group {
			r := plans[i].Room
			p, e := modelPlan(r, readings[i])
			if e != nil {
				return e
			}
			ref := r.Control.Views[0].Reference
			origin := base.Control.Views[0].Reference
			if r.PageSHA256 != base.PageSHA256 || ref.Width != origin.Width || ref.Height != origin.Height {
				return ErrToolResultInvalid
			}
			spaces = append(spaces, whitebox.Space{ID: r.ID, Plan: p})
		}
		var scene *whitebox.Scene
		var e error
		var report *StudioReport
		if studio {
			report = &StudioReport{Photos: map[string][]StudioView{}, Outlines: map[string][]whitebox.Point{}}
			if joint {
				report.Joint = map[string][]whitebox.JointPlan{}
			}
			var changes []whitebox.Change
			for _, c := range *edits {
				if slices.ContainsFunc(spaces, func(sp whitebox.Space) bool { return sp.ID == c.Room }) {
					changes = append(changes, c)
				}
			}
			scene, spaces, report.Decisions, e = whitebox.Repair(ctx, page, spaces, changes)
			for _, sp := range spaces {
				report.Outlines[sp.ID] = sp.Plan.Outline
			}
		} else {
			scene, e = whitebox.Assemble(page, spaces)
		}
		if e != nil {
			return fmt.Errorf("%s: %w", page, e)
		}
		if len(landings) > 0 {
			x := landings[pageIndex]
			if x.ID != page || x.PageHash != base.PageSHA256 || x.Survey == nil || x.Check == nil {
				return ErrToolResultInvalid
			}
			ref := base.Control.Views[0].Reference
			for _, poly := range [][]whitebox.Point{x.Survey, x.Check} {
				for _, p := range poly {
					if p[0] < 0 || p[0] >= ref.Width || p[1] < 0 || p[1] >= ref.Height {
						return ErrToolResultInvalid
					}
				}
			}
			if err = scene.AddLanding(spaces, x.Survey, x.Check); err != nil {
				return err
			}
		}
		m := scene.Mesh
		overview, e := renderModel(ctx, m, overviewCamera(m))
		if e != nil {
			return e
		}
		var buf bytes.Buffer
		if e = m.OBJ(&buf); e != nil {
			return e
		}
		out := FloorWhiteModel{Scene: scene, Studio: report, ID: page, Parts: m.Parts, Overview: overview.PNG, OBJ: buf.Bytes()}
		for _, i := range group {
			r := plans[i]
			local := make([]whitebox.Part, len(m.Parts))
			for _, c := range scene.Components {
				if c.Index > 0 && slices.Contains(c.Rooms, r.Room.ID) {
					local[c.Index-1] = c.Part
				}
			}
			views, e := renderRoomViews(ctx, r, readings[i].Scale, m, local, RoomWhiteModel{ID: r.Room.ID, Key: r.ReviewKey})
			if e != nil {
				return e
			}
			if studio {
				if err := report.plan(ctx, scene, readings[i].Scale, r, views); err != nil {
					return fmt.Errorf("%s: %w", r.Room.ID, err)
				}
			}
			if joint {
				if err := report.sequence(ctx, scene, readings[i], r, views); err != nil {
					return fmt.Errorf("%s: %w", r.Room.ID, err)
				}
			}
			out.Views = append(out.Views, views)
		}
		if err := emit(out); err != nil {
			return err
		}
	}
	return nil
}
