package model

import (
	"context"
	"encoding/json"
	"strings"
)

// A spatial review begins from the published booklet, not a user-selected
// image. Rebind the one pending correction under this account and run.
func (m *AgentDrawReferenceModel) spatialReference(ctx context.Context, p *AgentDrawReferencePlan, server map[string]json.RawMessage) bool {
	if !agentArtifactNoPattern.MatchString(p.SourceArtifactID) || len(p.AttachmentIDs) > 0 || len(p.InternalReferences) != 1 {
		return false
	}
	var raw []byte
	err := m.DB.QueryRowContext(ctx, "SELECT goal_json FROM agent_tasks WHERE user_id=? AND conversation_id=? AND OCTET_LENGTH(goal_json) BETWEEN 1 AND ?", p.UserID, p.ConversationID, AgentTaskSectionMaxBytes).Scan(&raw)
	if err != nil {
		return false
	}
	return p.matchesSpatialGoal(raw, server)
}

func (p *AgentDrawReferencePlan) matchesSpatialGoal(raw []byte, server map[string]json.RawMessage) bool {
	var g struct {
		Last     int64                          `json:"last_run"`
		Document string                         `json:"document_no"`
		Pages    map[string]AgentInternalObject `json:"page_assets"`
		Items    []struct {
			ID, Kind string
			Image    string           `json:"artifact_id"`
			Box      AgentImageRegion `json:"room_box"`
		} `json:"items"`
		Review struct {
			Status                          string
			Attempts, Limit, Total, Checked int
			Issues                          []struct {
				ID     string `json:"target_id"`
				Status string
				Box    *AgentImageRegion
			}
		} `json:"spatial_review"`
	}
	var crop AgentImageRegion
	var patch *AgentImageRegion
	var index int
	if json.Unmarshal(raw, &g) != nil || g.Last != p.RunID || !IsAgentDocumentNo(g.Document) || len(p.InternalReferences) != 1 ||
		json.Unmarshal(server["agent_target_reference_index"], &index) != nil || index != 1 || json.Unmarshal(server["agent_crop_box"], &crop) != nil || !crop.Valid() {
		return false
	}
	if v, ok := server["agent_repair_box"]; ok && (json.Unmarshal(v, &patch) != nil || patch == nil || !patch.Valid() || patch.Width*patch.Height > 5000) {
		return false
	}
	s := g.Review
	if s.Status != "repairing" || s.Checked != s.Total || s.Total <= 0 || s.Attempts < 0 || s.Attempts >= s.Limit || s.Limit > 3 {
		return false
	}
	for _, i := range s.Issues {
		if i.Status != "repair" {
			continue
		}
		if (i.Box == nil) != (patch == nil) || patch != nil && *patch != *i.Box {
			return false
		}
		page, _, room := strings.Cut(i.ID, "R")
		if !room || g.Pages[page] != p.InternalReferences[0] {
			return false
		}
		for _, t := range g.Items {
			if t.ID == i.ID {
				return t.Kind == "room_render" && t.Image == p.SourceArtifactID && t.Box == crop
			}
		}
		return false
	}
	return false
}
