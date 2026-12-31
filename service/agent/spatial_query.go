package agent

import (
	"bytes"
	"context"
	"encoding/json"

	"service/model"
)

type QuerySpatialReview struct {
	Status      string              `json:"status"`
	Checked     int                 `json:"checked"`
	Total       int                 `json:"total"`
	Repaired    int                 `json:"repaired"`
	Attempts    int                 `json:"attempts"`
	Issues      []QuerySpatialIssue `json:"issues"`
	ReviewToken string              `json:"review_token,omitempty"`
	RepairCount int                 `json:"repair_count"`
	UnitStones  int64               `json:"unit_stones"`
	MaxStones   int64               `json:"max_stones"`
}
type QuerySpatialIssue struct {
	TargetID string `json:"target_id"`
	Label    string `json:"label"`
	Reason   string `json:"reason"`
	Status   string `json:"status"`
}

func (s *QueryService) spatialView(ctx context.Context, record *model.AgentRunSnapshotRecord, g *designGoal, p *QueryDesignProgress) *QuerySpatialReview {
	if p.Completed != p.Total || g.Spatial == nil && s.spatialPrice == nil {
		return nil
	}
	token, total := g.spatialOffer()
	if token == "" {
		return nil
	}
	run := record.Run
	v := &QuerySpatialReview{Status: "ready", Total: total, Issues: []QuerySpatialIssue{}}
	limit := min(spatialRepairMax, total)
	if r := g.Spatial; r != nil {
		v.Status, v.Checked, v.Repaired, v.Attempts = r.Status, r.Checked, r.Repaired, r.Attempts
		for _, i := range r.Issues {
			v.Issues = append(v.Issues, QuerySpatialIssue{i.TargetID, i.Label, i.Reason, i.Status})
		}
		if r.Status != "completed" && r.Status != "needs_review" {
			if model.AgentRunTerminal(run.Status) || run.CancelRequested {
				v.Status = "stopped"
			} else if run.IsCurrent {
				p.FullBatchActive = true
			}
		}
		if g.staleRoomRepair() || r.Status == "completed" && blockedJointReview(g.Items) {
			// Old measurements and budgets grant no rights on this version.
			v.Issues, limit = []QuerySpatialIssue{}, 0
			v.Status, v.Checked, v.Repaired, v.Attempts = "needs_review", 0, 0, 0
		} else if r.Status == "completed" {
			return v
		}
		if r.Checked == total {
			limit = min(limit, r.pendingRepairs())
		}
	}
	if !run.IsCurrent || !model.AgentRunTerminal(run.Status) || run.UsageUnknown || run.ErrorCode == "provider_outcome_unknown" || s.spatialPrice == nil {
		return v
	}
	v.ReviewToken = token
	if limit > 0 {
		if unit, err := s.spatialPrice(ctx, "ai_draw_multi"); err == nil && unit >= 0 && unit <= 9007199254740991/spatialRepairMax {
			v.RepairCount, v.UnitStones, v.MaxStones = limit, unit, int64(limit)*unit
		}
	}
	return v
}

// A child succeeds before its image is reviewed. Only the item selected by
// the published receipt may leave the private candidate set. Key by artifact
// and generating run because publication may occur in the following batch.
type spatialArtifacts map[string]int64

func spatialArtifactVisibility(raw []byte, runID int64) spatialArtifacts {
	var g designGoal
	if len(raw) == 0 || len(raw) > model.AgentTaskSectionMaxBytes || !bytes.Contains(raw, []byte(`"spatial_review"`)) ||
		json.Unmarshal(raw, &g) != nil || g.Spatial == nil || g.Version < 1 || g.LastRun < g.Version ||
		runID > 0 && g.LastRun != runID || len(g.Items) > model.MaxAgentQueryDesignItems || len(g.Spatial.Issues) > model.MaxAgentQueryDesignItems {
		return nil
	}
	visible := spatialArtifacts{}
	for _, issue := range g.Spatial.Issues {
		if issue.Candidate != "" {
			visible[issue.Candidate] = 0
		}
	}
	if !model.IsAgentDocumentNo(g.Document) || g.Intent.Workflow != "design_document" || g.Intent.Domain == "general" {
		return visible
	}
	for _, target := range g.Items {
		if target.Kind != "room_render" || target.RunID < 1 || target.RunID > g.LastRun || !target.matchesSource(g.Sources) {
			continue
		}
		if _, candidate := visible[target.ArtifactID]; candidate && g.Spatial.Status != "completed" {
			continue
		}
		visible[target.ArtifactID] = target.RunID
	}
	return visible
}

func (v spatialArtifacts) permits(a model.AgentQueryArtifact, manual bool) bool {
	if id, known := v[a.Record.Artifact.ArtifactNo]; known {
		return id > 0 && id == a.Record.Artifact.RunID
	}
	token, _, _ := parseSpatial(a.SpatialCommand)
	return !manual && !a.SpatialContinuation && token == ""
}
