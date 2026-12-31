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
	// The child remains private until the terminal receipt and goal commit together.
	PendingDocument string         `json:"pending_document,omitempty"`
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
	if v.Visual != nil {
		visual := *v.Visual
		visual.Notes = append([]string(nil), v.Visual.Notes...)
		if v.Visual.Origin != nil {
			point := *v.Visual.Origin
			visual.Origin = &point
		}
		copy.Visual = &visual
	}
	copy.Unverified = append([]string(nil), v.Unverified...)
	copy.Conflicts = append([]string(nil), v.Conflicts...)
	if v.Box != nil {
		box := *v.Box
		copy.Box = &box
	}
	return &copy
}

func strongSpatialPass(v *SpatialReview, target, artifact string) bool {
	if v != nil && v.Visual != nil {
		a := v.Visual
		if a.Grade != "A" || a.Score < 90 || a.Score > 100 || a.Coverage < 80 || a.Coverage > 100 || !oneOf(a.Dimensions, "checked", "unverified") || !oneOf(a.Facing, "a", "b", "c", "d") || a.Framing != "match" || strings.Contains(a.Shared, "n") {
			return false
		}
	}
	return v != nil && v.TargetID == target && v.ArtifactID == artifact && v.Verdict == SpatialPass && v.Issue == "none" &&
		v.Confidence >= .8 && v.Confidence <= 1 && strings.TrimSpace(v.Evidence) != "" && len(v.Evidence) <= 1024 &&
		v.Box == nil && len(v.Unverified) == 0 && len(v.Conflicts) == 0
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

// Inspect stored issue terms as well as the image. An old receipt is not
// authority to charge for a different version or a changed correction.
func (g *designGoal) staleRoomRepair() bool {
	if g.Spatial == nil || g.Spatial.Status == "completed" {
		return false
	}
	controlled := g.RoomWorkflowRequired
	targets := make(map[string]DesignTarget, len(g.Items))
	for _, t := range g.Items {
		targets[t.ID] = t
		controlled = controlled || t.controlledRoom()
	}
	if controlled && g.Spatial.Status == "publishing" {
		items, blocked := g.projectSpatialCandidates()
		if items == nil || len(blocked) > 0 {
			return true
		}
	}
	copies := roomEvidenceCopies(g.Items)
	for _, issue := range g.Spatial.Issues {
		if issue.Status != "repair" && issue.Status != "repaired" {
			continue
		}
		t, ok := targets[issue.TargetID]
		if !ok {
			return true
		}
		if !t.controlledRoom() && !g.RoomWorkflowRequired {
			continue
		}
		if issue.Status == "repaired" {
			if !strongSpatialPass(issue.Inspection, t.ID, issue.Candidate) || !g.freshRoomCandidate(t, issue.Inspection) {
				return true
			}
			continue
		}
		v := t.currentInspection()
		if v == nil || !v.boundToRoom(t) || v.Verdict != SpatialRepair || v.Confidence < .9 || v.Confidence > 1 ||
			copies[v.ImageSHA256] != 1 || v.Correction == "" || v.Correction != issue.Correction || v.AspectRatio != issue.AspectRatio ||
			(v.Box == nil) != (issue.Box == nil) || v.Box != nil && *v.Box != *issue.Box {
			return true
		}
	}
	return false
}

func (g *designGoal) approveSpatial(prompt string, previous, run, unit int64) error {
	token, n, stones := parseSpatial(prompt)
	offer, total := g.spatialOffer()
	if token == "" || token != offer || previous != g.LastRun || run <= previous || n > total || unit < 0 || unit > 9007199254740991/spatialRepairMax || int64(n)*unit != stones {
		return errDesignNotAllowed
	}
	s := g.Spatial
	stale := g.staleRoomRepair()
	if n > 0 && (stale || s != nil && s.Status == "completed" && blockedJointReview(g.Items)) {
		return errDesignNotAllowed
	}
	// A new explicit budget may continue unattempted rooms. Never retry a
	// rejected candidate or spend twice on an interrupted request automatically.
	if s == nil || stale && s.Status != "rechecking" || s.Status == "completed" || s.Total != total || s.Status == "needs_review" && (n == 0 || s.pendingRepairs() == 0) {
		s = &spatialState{Total: total, Status: "checking"}
	}
	// A previously cancelled child belongs to that run, even when we can
	// reuse its checked images. A new run publishes its own document.
	s.PendingDocument = ""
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
		if !strongSpatialPass(&v, t.ID, t.ArtifactID) || t.Structure != nil && t.Structure.DimensionStatus != "" && (v.Visual == nil || v.Visual.Dimensions != t.Structure.DimensionStatus) {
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
		if v.Verdict == SpatialPass && !g.freshRoomCandidate(t, &v) {
			issue.Status, issue.Reason, issue.Inspection = "unresolved", "候选图片重复或版本无法核实，已保留原图。", nil
		} else if v.Verdict == SpatialPass {
			issue.Inspection = cloneSpatialReview(v)
			s.InspectionBound = true
			issue.Status = "repaired"
			s.Repaired++
		} else {
			issue.Status, issue.Reason, issue.Inspection = "unresolved", v.Evidence, nil
		}
	}
	if s.Status == "checking" && s.Checked == s.Total {
		g.addJointIssues()
	}
	s.advance()
	if issue != nil && s.Status == "publishing" {
		// Recompute the whole proposed delivery before queuing a PDF. The
		// public goal must retain every original image until publication.
		items, blocked := g.projectSpatialCandidates()
		if items == nil || len(blocked) > 0 {
			s.holdSpatialCandidates(items, blocked)
		}
	}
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

// A complete image list is not evidence of a completed spatial review.
func (g *designGoal) pendingSpatialReview() bool {
	rooms := 0
	for _, t := range g.Items {
		if t.Kind == "room_render" {
			rooms++
		}
	}
	s := g.Spatial
	return rooms > 0 && (s == nil || (s.Status != "completed" && s.Status != "publishing") || s.Total != rooms || s.Checked != rooms || len(s.Issues) != s.Repaired || blockedJointReview(g.Items))
}

// The candidate's inspection belongs to its post-publication revision.
// A manual crop is sealed by the approved source, not by the old render.
func (g *designGoal) advanceCandidateVersion(t *DesignTarget) {
	ref := g.PageAssets[t.pageKey()]
	if t.ViewCount == 0 && (g.PlanRevision == 0 || t.InputHash != reviewedRoomHash(*t, ref)) {
		t.InputHash = ""
	}
	t.Revision++
}

// Use the same projected list for rendering and committing the new receipt.
// The live goal and its previous PDF stay intact until publication succeeds.
func (g *designGoal) projectSpatialCandidates() ([]DesignTarget, map[string]bool) {
	s := g.Spatial
	if s == nil || s.Status != "publishing" || s.Total == 0 || s.Checked != s.Total || s.Repaired == 0 || s.Repaired != len(s.Issues) {
		return nil, nil
	}
	items := append([]DesignTarget(nil), g.Items...)
	rooms := map[string]int{}
	used := map[string]bool{}
	for j, t := range items {
		if used[t.ArtifactID] || !runArtifactID.MatchString(t.ArtifactID) {
			return nil, nil
		}
		used[t.ArtifactID] = true
		if t.Previous != "" {
			used[t.Previous] = true
		}
		if t.Kind == "room_render" {
			if _, ok := rooms[t.ID]; ok || t.ID == "" {
				return nil, nil
			}
			rooms[t.ID] = j
		}
	}
	if len(rooms) != s.Total {
		return nil, nil
	}
	executions := map[string]bool{}
	for _, i := range s.Issues {
		j, found := rooms[i.TargetID]
		if !found || i.Status != "repaired" || !runArtifactID.MatchString(i.Candidate) || used[i.Candidate] || i.RunID <= 0 || i.Execution == "" || executions[i.Execution] ||
			s.InspectionBound && !strongSpatialPass(i.Inspection, i.TargetID, i.Candidate) {
			return nil, nil
		}
		t := &items[j]
		if !g.freshRoomCandidate(*t, i.Inspection) {
			return nil, nil
		}
		g.advanceCandidateVersion(t)
		t.Previous, t.ArtifactID = t.ArtifactID, i.Candidate
		t.RunID, t.ExecutionID = i.RunID, i.Execution
		if i.Inspection != nil {
			t.Inspection = cloneSpatialReview(*i.Inspection)
		} else {
			// Old persisted checkpoints did not carry candidate inspections.
			// Never retain an inspection that is bound to the replaced artifact.
			t.Inspection = nil
		}
		delete(rooms, i.TargetID)
		used[i.Candidate] = true
		executions[i.Execution] = true
	}
	blocked := map[string]bool{}
	for room, result := range roomAcceptances(items) {
		if result.blocked() {
			blocked[room] = true
		}
	}
	return items, blocked
}

func (g *designGoal) applySpatialCandidates() error {
	items, blocked := g.projectSpatialCandidates()
	if items == nil || len(blocked) > 0 {
		return errDesignNotAllowed
	}
	g.Items = items
	return nil
}

// A failed room does not identify the most recently received candidate.
// Attribute single-frame failures only where its own evidence is deficient.
// Otherwise hold every candidate in that room, or the entire set when the
// proposed manifest itself is invalid and cannot be mapped to a room.
func (s *spatialState) holdSpatialCandidates(items []DesignTarget, blocked map[string]bool) {
	copies := roomEvidenceCopies(items)
	candidates := map[string]bool{}
	for _, candidate := range s.Issues {
		candidates[candidate.TargetID] = true
	}
	failed, localized := map[string]bool{}, map[string]bool{}
	for _, t := range items {
		if !candidates[t.ID] || !blocked[t.roomID()] {
			continue
		}
		// Verified counts only this shot. Its siblings' mandatory targets
		// are evaluated by the complete projected room above.
		var single RoomAcceptance
		if single.usableFrame(t, copies) {
			single.checkViews([]DesignTarget{t})
		}
		failed[t.ID] = single.Verified != 1
		localized[t.roomID()] = localized[t.roomID()] || failed[t.ID]
	}
	for i := range s.Issues {
		candidate := &s.Issues[i]
		room, _, _ := strings.Cut(candidate.TargetID, "V")
		bad, affected := failed[candidate.TargetID]
		if len(failed) > 0 && (!affected || localized[room] && !bad) {
			continue
		}
		reason := "修正后的整组镜头仍需联合核验，已保留原图。"
		if bad {
			reason = "本镜修正图未通过机位或构件核验，已保留原图。"
		}
		candidate.Status, candidate.Reason, candidate.Inspection = "unresolved", reason, nil
		s.Repaired--
	}
	s.advance()
}

type spatialPrice func(context.Context, string) (int64, error)

func (s *RunService) SetSpatialPrice(price spatialPrice)   { s.spatialPrice = price }
func (s *QueryService) SetSpatialPrice(price spatialPrice) { s.spatialPrice = price }
