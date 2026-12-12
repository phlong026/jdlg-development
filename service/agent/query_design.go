package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"service/model"
)

// QueryDesignProgress counts only image deliveries. A proposal PDF is a
// separate deliverable and an unavailable preview is not a failed drawing.
type QueryDesignProgress struct {
	BatchToken string            `json:"batch_token,omitempty"`
	UnitStones int64             `json:"unit_stones"`
	Items      []QueryDesignItem `json:"items"`
	Completed  int               `json:"completed"`
	Total      int               `json:"total"`
	Plans      map[string]string `json:"plans,omitempty"`
}

type QueryDesignItem struct {
	ID       string             `json:"id"`
	Kind     string             `json:"kind"`
	Label    string             `json:"label"`
	Floor    string             `json:"floor"`
	Room     string             `json:"room,omitempty"`
	Status   string             `json:"status"`
	PlanID   string             `json:"plan_id,omitempty"`
	Box      *analyzePlanBox    `json:"box,omitempty"`
	Artifact *QueryArtifactView `json:"artifact,omitempty"`
}

func designQueryItem(g *designGoal, t DesignTarget) (QueryDesignItem, bool) {
	item := QueryDesignItem{ID: t.ID, Label: t.Label, Kind: t.Kind, Status: "pending"}
	if t.Page < 1 || t.Page > 500 || !runAttachmentID.MatchString(t.Source) || !queryText(t.Label, 1024) || strings.TrimSpace(t.Label) == "" {
		return item, false
	}
	// Page numbers repeat across PDFs. The document ordinal must match the
	// sealed source list, and the selected page must match the target ID.
	var pageID string
	for i, id := range g.Sources {
		if id == t.Source {
			pageID = fmt.Sprintf("D%dP%d", i+1, t.Page)
			break
		}
	}
	if pageID == "" {
		return item, false
	}
	switch t.Kind {
	case "color_plan":
		item.Floor = strings.TrimSuffix(t.Label, "彩平")
		return item, t.Room == 0 && t.ID == pageID && item.Floor != ""
	case "room_render":
		item.Floor, item.Room, _ = strings.Cut(t.Label, "·")
		item.PlanID = pageID
		if b := validProposalRoomBox(t.RoomBox); b != nil {
			// Stored geometry is in percent. Clients use fractions of the
			// uncropped full page, from its top-left corner.
			item.Box = &analyzePlanBox{X: b.X / 100, Y: b.Y / 100, Width: b.Width / 100, Height: b.Height / 100}
		}
		return item, t.Room > 0 && t.ID == fmt.Sprintf("%sR%d", pageID, t.Room) && item.Floor != "" && item.Room != ""
	}
	return item, false
}

func (s *QueryService) designProgress(ctx context.Context, record *model.AgentRunSnapshotRecord, view *RunSnapshotView) *QueryDesignProgress {
	run := record.Run
	var g designGoal
	if !view.Intent.MayHaveDesignProgress() || len(record.DesignGoal) == 0 || len(record.DesignGoal) > model.AgentTaskSectionMaxBytes ||
		json.Unmarshal(record.DesignGoal, &g) != nil || g.Version < 1 || g.Version > run.ID || g.LastRun != run.ID || !designWorkflow(g.Intent.Workflow) ||
		g.SelectionPending || g.Intent.Domain == "general" || (view.Intent.Plan.Workflow != "image" && g.Intent.Workflow != view.Intent.Plan.Workflow) ||
		len(g.Sources) > ResponsesMaxAttachments || len(g.Items) == 0 || len(g.Items) > model.MaxAgentQueryDesignItems {
		return nil
	}
	p := &QueryDesignProgress{Total: len(g.Items), Items: make([]QueryDesignItem, len(g.Items))}
	seen, used := map[string]bool{}, map[string]bool{}
	for i, t := range g.Items {
		item, ok := designQueryItem(&g, t)
		if !ok || seen[t.ID] || t.ArtifactID != "" && (used[t.ArtifactID] || !runArtifactID.MatchString(t.ArtifactID)) {
			return nil
		}
		seen[t.ID], used[t.ArtifactID] = true, true
		p.Items[i] = item
	}
	if run.IsCurrent && model.AgentRunTerminal(run.Status) {
		p.BatchToken = g.batchToken()
		if p.BatchToken != "" {
			p.UnitStones = g.Quote.Unit
		}
	}
	current := map[string]*QueryArtifactView{}
	for i := range view.Artifacts {
		a := &view.Artifacts[i]
		current[a.ArtifactID] = a
	}
	if a := view.SourceArtifact; a != nil {
		current[a.ArtifactID] = a
	}
	prior := map[string]model.AgentQueryArtifact{}
	for _, a := range record.DesignArtifacts {
		if a.Record.Artifact.RunID < run.ID && a.TaskNo != run.TaskNo {
			prior[a.Record.Artifact.ArtifactNo] = a
		}
	}
	for i, t := range g.Items {
		item := &p.Items[i]
		if t.ArtifactID == "" {
			if (run.Status == model.AgentRunStatusWaitingChildTask || run.Status == model.AgentRunStatusExecutingTool) && !run.CancelRequested &&
				g.Quote.ApprovedRun > 0 && g.BatchRun == run.ID && t.RunID == run.ID && t.ExecutionID != "" && containsDesignID(g.BatchTargets, t.ID) {
				item.Status = "running"
			} else if model.AgentRunTerminal(run.Status) && t.ExecutionID != "" {
				item.Status = "unknown"
			} else if t.RunID > 0 && t.ExecutionID == "" {
				item.Status = "failed"
			}
			continue
		}
		item.Artifact = current[t.ArtifactID]
		if a, ok := prior[t.ArtifactID]; item.Artifact == nil && ok {
			if art, err := s.artifact(ctx, run.UserID, run.ConversationID, 0, a); err == nil {
				item.Artifact = &art
			}
		}
		if item.Artifact == nil {
			item.Status = "unavailable"
			continue
		}
		item.Status = "completed"
		p.Completed++
	}
	p.Plans = s.planPreviewURLs(ctx, record, &g, p)
	return p
}
