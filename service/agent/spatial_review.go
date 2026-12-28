package agent

import "strings"

type spatialState struct {
	Status          string         `json:"status"`
	InspectionBound bool           `json:"inspection_bound,omitempty"`
	Checked         int            `json:"checked"`
	Total           int            `json:"total"`
	Repaired        int            `json:"repaired"`
	Attempts        int            `json:"attempts"`
	Limit           int            `json:"limit"`
	Unit            int64          `json:"unit"`
	LastExecution   string         `json:"last_execution,omitempty"`
	Issues          []spatialIssue `json:"issues,omitempty"`
}

type spatialIssue struct {
	TargetID    string          `json:"target_id"`
	Label       string          `json:"label"`
	Reason      string          `json:"reason"`
	Status      string          `json:"status"`
	Correction  string          `json:"correction,omitempty"`
	AspectRatio string          `json:"aspect_ratio,omitempty"`
	Box         *analyzePlanBox `json:"box,omitempty"`
	Candidate   string          `json:"candidate,omitempty"`
	RunID       int64           `json:"run_id,omitempty"`
	Execution   string          `json:"execution,omitempty"`
	Inspection  *SpatialReview  `json:"inspection,omitempty"`
}

func cloneSpatialReview(v SpatialReview) *SpatialReview {
	copy := v
	copy.Unverified = append([]string(nil), v.Unverified...)
	copy.Conflicts = append([]string(nil), v.Conflicts...)
	if v.Box != nil {
		box := *v.Box
		copy.Box = &box
	}
	return &copy
}

func strongSpatialPass(v *SpatialReview, target, artifact string) bool {
	return v != nil && v.TargetID == target && v.ArtifactID == artifact && v.Verdict == SpatialPass && v.Issue == "none" &&
		v.Confidence >= .8 && v.Confidence <= 1 && strings.TrimSpace(v.Evidence) != "" && len(v.Evidence) <= 1024 &&
		v.Box == nil && len(v.Unverified) == 0 && len(v.Conflicts) == 0
}

func (s *spatialState) pendingRepairs() int {
	n := 0
	for _, i := range s.Issues {
		if i.Status == "repair" {
			n++
		}
	}
	return n
}

func (s *spatialState) advance() {
	switch {
	case s.Checked < s.Total:
		s.Status = "checking"
	case s.Status == "rechecking":
		return
	case s.pendingRepairs() > 0 && s.Attempts < s.Limit:
		s.Status = "repairing"
	case len(s.Issues) != s.Repaired:
		s.Status = "needs_review"
	case s.Repaired > 0:
		s.Status = "publishing"
	default:
		s.Status = "completed"
	}
}

func (g *designGoal) spatialTarget() (DesignTarget, *spatialIssue) {
	s := g.Spatial
	if s.Status == "checking" {
		n := 0
		for _, t := range g.Items {
			if t.Kind == "room_render" {
				if n == s.Checked {
					return t, nil
				}
				n++
			}
		}
	} else {
		for i := range s.Issues {
			issue := &s.Issues[i]
			if s.Status == "repairing" && issue.Status == "repair" || s.Status == "rechecking" && issue.Status == "repairing" {
				for _, t := range g.Items {
					if t.ID == issue.TargetID {
						if s.Status == "rechecking" {
							t.ArtifactID = issue.Candidate
						}
						return t, issue
					}
				}
			}
		}
	}
	return DesignTarget{}, nil
}

func (g *designGoal) acceptSpatialReview(v SpatialReview) error {
	s := g.Spatial
	t, issue := g.spatialTarget()
	if (s.Status != "checking" && s.Status != "rechecking") || t.ID == "" || v.TargetID != t.ID || v.ArtifactID != t.ArtifactID || strings.TrimSpace(v.Evidence) == "" || len(v.Evidence) > 1024 || v.Confidence < 0 || v.Confidence > 1 {
		return errDesignNotAllowed
	}
	switch v.Verdict {
	case SpatialPass:
		if !strongSpatialPass(&v, t.ID, t.ArtifactID) {
			return errDesignNotAllowed
		}
	case SpatialRepair:
		if v.Confidence < .9 || v.Correction == "" {
			return errDesignNotAllowed
		}
		switch v.Issue {
		case "whole_floor", "wrong_room", "wrong_view", "orientation":
			if v.Box != nil {
				return errDesignNotAllowed
			}
		case "proportions", "dimensions", "openings", "layout", "circulation", "fixed_features", "furniture_layout":
			if validProposalRoomBox(v.Box) == nil || min(v.Box.Width, v.Box.Height) <= 1 || v.Box.Width*v.Box.Height > 5000 || t.RoomBox != nil && *t.RoomBox == *v.Box {
				return errDesignNotAllowed
			}
		default:
			return errDesignNotAllowed
		}
	case SpatialReviewNeeded:
	default:
		return errDesignNotAllowed
	}
	if s.Status == "checking" {
		stored := false
		for i := range g.Items {
			if g.Items[i].ID == t.ID && g.Items[i].ArtifactID == t.ArtifactID {
				g.Items[i].Inspection = cloneSpatialReview(v)
				stored = true
				break
			}
		}
		if !stored {
			return errDesignNotAllowed
		}
		s.InspectionBound = true
		s.Checked++
		if v.Verdict != SpatialPass {
			finding := spatialIssue{TargetID: t.ID, Label: t.Label, Reason: v.Evidence, Status: "uncertain"}
			if v.Verdict == SpatialRepair {
				finding.Status, finding.Correction, finding.Box, finding.AspectRatio = "repair", v.Correction, v.Box, v.AspectRatio
			}
			// A missing room (a whole floor or a different room) takes
			// priority over a bounded correction when the budget is tight.
			if finding.Status == "repair" && finding.Box == nil {
				pos := 0
				for pos < len(s.Issues) && s.Issues[pos].Status == "repair" && s.Issues[pos].Box == nil {
					pos++
				}
				s.Issues = append(s.Issues, spatialIssue{})
				copy(s.Issues[pos+1:], s.Issues[pos:])
				s.Issues[pos] = finding
			} else {
				s.Issues = append(s.Issues, finding)
			}
		}
	} else {
		s.Status = "checked"
		if v.Verdict == SpatialPass {
			issue.Inspection = cloneSpatialReview(v)
			s.InspectionBound = true
			issue.Status = "repaired"
			s.Repaired++
		} else {
			issue.Status, issue.Reason, issue.Inspection = "unresolved", v.Evidence, nil
		}
	}
	s.advance()
	return nil
}

func (g *designGoal) pendingSpatialReview() bool {
	rooms := 0
	for _, t := range g.Items {
		if t.Kind == "room_render" {
			rooms++
		}
	}
	s := g.Spatial
	return rooms > 0 && (s == nil || (s.Status != "completed" && s.Status != "publishing") || s.Total != rooms || s.Checked != rooms || len(s.Issues) != s.Repaired)
}
