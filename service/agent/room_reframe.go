package agent

import (
	"slices"
	"strings"
)

type viewTrial struct {
	Facing   string               `json:"facing"`
	Origin   cameraPoint          `json:"origin"`
	Visible  int                  `json:"visible"`
	Issues   []RoomPreflightIssue `json:"issues"`
	Selected bool                 `json:"selected"`
}

// Convert from the old shot frame to the page, then into the new frame.
// Rotate the second reading itself: replacing it with Plan would erase
// disagreements. Clockwise order, positions and dimension chains are invariant.
func reframeShot(shot roomLayout, from, to int) roomLayout {
	rotate := func(i int) int { return (i + from + 4 - to) % 4 }
	side := func(w string) string {
		if i := slices.Index(shotSides, w); i >= 0 {
			return shotSides[rotate(i)]
		}
		return w // center or unknown
	}
	out := shot
	out.Walls = make([]string, len(shot.Walls))
	for i, wall := range shot.Walls {
		out.Walls[rotate(i)] = wall
	}
	out.Anchors = slices.Clone(shot.Anchors)
	for i, a := range shot.Anchors {
		out.Anchors[i].Wall = side(a.Wall)
	}
	out.Neighbors = slices.Clone(shot.Neighbors)
	for i, n := range shot.Neighbors {
		out.Neighbors[i].Wall = side(n.Wall)
	}
	return out
}

// Use the same layout and target checks as CheckRoomPreflight on a copy.
// The caller rechecks the whole batch, including unrelated topology issues.
func fixedViewIssues(r preflightRoom, rotation int) []RoomPreflightIssue {
	var v RoomPreflightReport
	confirmed := r.applyOrders(&v, rotation)
	v.checkLayout(r, rotation, confirmed)
	v.checkCameraTargets(r)
	return slices.DeleteFunc(v.Issues, func(i RoomPreflightIssue) bool {
		return !strings.HasPrefix(i.Code, "camera_")
	})
}

// A selected trial resolves the camera checks only. Preserve every origin
// for deterministic replay by checkCamera. Omitted blockers do not establish
// that a different line of sight is clear.
func reframeRoom(r preflightRoom, before RoomPreflightReport) (preflightRoom, []viewTrial) {
	from := slices.Index(paperSides, r.Facing)
	c := r.Camera
	if before.Status == "ready" || from < 0 || c == nil || c.Blockers == nil || len(c.Origins) == 0 || len(c.Targets) == 0 ||
		!slices.ContainsFunc(before.Issues, func(i RoomPreflightIssue) bool {
			return oneOf(i.Code, "camera_away", "camera_missing", "camera_required", "camera_must_show", "camera_wall", "camera_empty", "camera_fixture")
		}) {
		return r, nil
	}

	trials := make([]viewTrial, 0, len(paperSides)*len(c.Origins))
	best := -1
	originalFeasible := false
	chosen := r
	for to, facing := range paperSides {
		candidate := r
		candidate.Facing = facing
		candidate.Shot = reframeShot(r.Shot, from, to)
		fixed := fixedViewIssues(candidate, to)
		for _, origin := range c.Origins {
			v := RoomPreflightReport{Issues: append([]RoomPreflightIssue{}, fixed...)}
			visible := v.assessCamera(candidate, origin, to)
			trials = append(trials, viewTrial{Facing: facing, Origin: origin, Visible: visible, Issues: v.Issues})
			if len(v.Issues) != 0 {
				continue
			}
			if from == to {
				originalFeasible = true
			}
			// Stable ties follow page order, then the original origin order.
			if best < 0 || visible > trials[best].Visible {
				best = len(trials) - 1
				chosen = candidate
			}
		}
	}
	if best < 0 || originalFeasible {
		return r, trials
	}
	trials[best].Selected = true
	return chosen, trials
}
