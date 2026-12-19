package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"service/model"
	"strconv"
	"strings"
)

const spatialPrefix = "空间核验 "
const spatialRepairMax = 3

type spatialState struct {
	Status        string         `json:"status"`
	Checked       int            `json:"checked"`
	Total         int            `json:"total"`
	Repaired      int            `json:"repaired"`
	Attempts      int            `json:"attempts"`
	Limit         int            `json:"limit"`
	Unit          int64          `json:"unit"`
	LastExecution string         `json:"last_execution,omitempty"`
	Issues        []spatialIssue `json:"issues,omitempty"`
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
}

func parseSpatial(prompt string) (string, int, int64) {
	rest, ok := strings.CutPrefix(prompt, spatialPrefix)
	parts := strings.Split(rest, " ")
	if !ok || len(parts) != 3 || len(parts[0]) != 32 || strings.Trim(parts[0], "0123456789abcdef") != "" {
		return "", 0, 0
	}
	count, err := strconv.Atoi(parts[1])
	stones, err2 := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || err2 != nil || count < 0 || count > spatialRepairMax || stones < 0 || stones > 9007199254740991 || strconv.Itoa(count) != parts[1] || strconv.FormatInt(stones, 10) != parts[2] || count == 0 && stones != 0 {
		return "", 0, 0
	}
	return parts[0], count, stones
}

// Bind the action to the exact published book, room list and prior inspection.
// Receipts omit storage handles. Their source bindings are checked on each read.
func (g designGoal) spatialOffer() (string, int) {
	if g.Version < 1 || g.LastRun < g.Version || g.SelectionPending || g.Intent.Domain == "general" || g.Intent.Workflow != "design_document" || !model.IsAgentDocumentNo(g.Document) || len(g.Items) > model.MaxAgentQueryDesignItems {
		return "", 0
	}
	seen := map[string]bool{}
	total := 0
	for _, t := range g.Items {
		if t.Editing || !t.matchesSource(g.Sources) || !runArtifactID.MatchString(t.ArtifactID) || seen[t.ID] || seen[t.ArtifactID] {
			return "", 0
		}
		seen[t.ID], seen[t.ArtifactID] = true, true
		if t.Kind == "room_render" {
			if validProposalRoomBox(t.RoomBox) == nil {
				return "", 0
			}
			total++
		}
	}
	if total == 0 {
		return "", 0
	}
	g.PageAssets = nil
	g.FullBatchExpired = false
	raw, err := json.Marshal(g)
	if err != nil {
		return "", 0
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:16]), total
}

func (g *designGoal) approveSpatial(prompt string, previous, run, unit int64) error {
	token, n, stones := parseSpatial(prompt)
	offer, total := g.spatialOffer()
	if token == "" || token != offer || previous != g.LastRun || run <= previous || n > total || unit < 0 || unit > 9007199254740991/spatialRepairMax || int64(n)*unit != stones {
		return errDesignNotAllowed
	}
	s := g.Spatial
	// A new explicit budget may continue unattempted rooms. Never retry a
	// rejected candidate or spend twice on an interrupted request automatically.
	if s == nil || s.Status == "completed" || s.Total != total || s.Status == "needs_review" && (n == 0 || s.pendingRepairs() == 0) {
		s = &spatialState{Total: total, Status: "checking"}
	}
	s.Limit, s.Attempts, s.Unit, s.LastExecution = n, 0, unit, ""
	s.advance()
	g.Spatial = s
	g.LastRun, g.BatchRun, g.Quote.ApprovedRun = run, run, run
	g.FullBatch, g.BatchTargets, g.OrderedBatch, g.Attempts = nil, nil, false, 0
	return nil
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
		if v.Confidence < .8 || v.Issue != "none" || v.Box != nil {
			return errDesignNotAllowed
		}
	case SpatialRepair:
		if v.Confidence < .9 || v.Correction == "" {
			return errDesignNotAllowed
		}
		switch v.Issue {
		case "whole_floor", "wrong_room", "wrong_view":
			if v.Box != nil {
				return errDesignNotAllowed
			}
		case "proportions", "openings", "layout":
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
			issue.Status = "repaired"
			s.Repaired++
		} else {
			issue.Status, issue.Reason = "unresolved", v.Evidence
		}
	}
	s.advance()
	return nil
}

func (g *designGoal) acceptSpatialImage(id, execution string) error {
	s := g.Spatial
	t, issue := g.spatialTarget()
	if s.Status != "repairing" || issue == nil || t.ID == "" || s.Attempts >= s.Limit || !runArtifactID.MatchString(id) || execution == "" {
		return errDesignNotAllowed
	}
	for _, other := range g.Items {
		if other.ArtifactID == id {
			return errDesignNotAllowed
		}
	}
	for _, other := range s.Issues {
		if other.Candidate == id {
			return errDesignNotAllowed
		}
	}
	issue.Candidate, issue.RunID, issue.Execution, issue.Status = id, g.LastRun, execution, "repairing"
	s.Attempts++
	s.Status = "rechecking"
	return nil
}

// Use the same projected list for rendering and committing the new receipt.
// The live goal and its previous PDF stay intact until publication succeeds.
func (g *designGoal) applySpatialCandidates() error {
	s := g.Spatial
	if s == nil || s.Status != "publishing" || s.Total == 0 || s.Checked != s.Total || s.Repaired == 0 || s.Repaired != len(s.Issues) {
		return errDesignNotAllowed
	}
	items := append([]DesignTarget(nil), g.Items...)
	for _, i := range s.Issues {
		if i.Status != "repaired" || !runArtifactID.MatchString(i.Candidate) || i.RunID <= 0 || i.Execution == "" {
			return errDesignNotAllowed
		}
		found := false
		for j := range items {
			t := &items[j]
			if t.ID == i.TargetID && t.Kind == "room_render" && t.ArtifactID != i.Candidate {
				t.Previous, t.ArtifactID, t.Revision = t.ArtifactID, i.Candidate, t.Revision+1
				t.RunID, t.ExecutionID, t.InputHash = i.RunID, i.Execution, ""
				found = true
			}
		}
		if !found {
			return errDesignNotAllowed
		}
	}
	g.Items = items
	return nil
}

type spatialPrice func(context.Context, string) (int64, error)

func (s *RunService) SetSpatialPrice(price spatialPrice)   { s.spatialPrice = price }
func (s *QueryService) SetSpatialPrice(price spatialPrice) { s.spatialPrice = price }
