package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"slices"
	"strings"

	"service/model"
)

// QueryDesignProgress counts only image deliveries. A proposal PDF is a
// separate deliverable and an unavailable preview is not a failed drawing.
type QueryDesignProgress struct {
	RoomWorkflow       string                     `json:"room_workflow,omitempty"`
	RoomWorkflowNote   string                     `json:"room_workflow_note,omitempty"`
	PageBookStatus     string                     `json:"page_book_status,omitempty"`
	SamplePending      bool                       `json:"sample_pending,omitempty"`
	CanReviewPlan      bool                       `json:"can_review_plan,omitempty"`
	PlanConfirmed      bool                       `json:"plan_confirmed,omitempty"`
	Estimate           *model.AgentDesignEstimate `json:"estimate,omitempty"`
	SpatialReview      *QuerySpatialReview        `json:"spatial_review,omitempty"`
	BatchToken         string                     `json:"batch_token,omitempty"`
	FullBatchToken     string                     `json:"full_batch_token,omitempty"`
	FullBatchCount     int                        `json:"full_batch_count,omitempty"`
	FullBatchMaxStones int64                      `json:"full_batch_max_stones"`
	FullBatchActive    bool                       `json:"full_batch_active,omitempty"`
	FullBatchPaused    bool                       `json:"full_batch_paused,omitempty"`
	PDFState           string                     `json:"pdf_state,omitempty"`
	UnitStones         int64                      `json:"unit_stones"`
	Items              []QueryDesignItem          `json:"items"`
	Completed          int                        `json:"completed"`
	Total              int                        `json:"total"`
	Plans              map[string]string          `json:"plans,omitempty"`
}

type QueryDesignItem struct {
	RoomAcceptance          *RoomAcceptance    `json:"room_acceptance,omitempty"`
	RoomVisual              *QueryRoomVisual   `json:"room_visual,omitempty"`
	RequiresStructureReview bool               `json:"requires_structure_review,omitempty"`
	ViewIndex               int                `json:"view_index,omitempty"`
	ViewCount               int                `json:"view_count,omitempty"`
	Question                string             `json:"question,omitempty"`
	RoomCheck               string             `json:"room_check,omitempty"`
	RoomNotes               []string           `json:"room_notes,omitempty"`
	ID                      string             `json:"id"`
	Kind                    string             `json:"kind"`
	Label                   string             `json:"label"`
	Floor                   string             `json:"floor"`
	Room                    string             `json:"room,omitempty"`
	Status                  string             `json:"status"`
	PlanID                  string             `json:"plan_id,omitempty"`
	Box                     *analyzePlanBox    `json:"box,omitempty"`
	Artifact                *QueryArtifactView `json:"artifact,omitempty"`
}

func designQueryItem(g *designGoal, t DesignTarget) (QueryDesignItem, bool) {
	item := QueryDesignItem{RequiresStructureReview: t.Structure != nil, ViewIndex: t.ViewIndex, ViewCount: t.ViewCount, Question: t.Question, ID: t.ID, Label: t.Label, Kind: t.Kind, Status: "pending"}
	if !t.matchesSource(g.Sources) || !queryText(t.Label, 1024) || strings.TrimSpace(t.Label) == "" {
		return item, false
	}
	switch t.Kind {
	case "color_plan":
		item.Floor = strings.TrimSuffix(t.Label, "彩平")
		return item, item.Floor != ""
	case "room_render":
		if t.Question != "" {
			item.Status = "unavailable"
		}
		item.Floor, item.Room, _ = strings.Cut(t.Label, "·")
		item.PlanID = t.pageKey()
		if v := t.currentInspection(); v != nil {
			item.RoomCheck = v.Verdict
			item.RoomNotes = append(append([]string{}, v.Conflicts...), v.Unverified...)
		}
		if b := validProposalRoomBox(t.RoomBox); b != nil {
			// Stored geometry is in percent. Clients use fractions of the
			// uncropped full page, from its top-left corner.
			item.Box = &analyzePlanBox{X: b.X / 100, Y: b.Y / 100, Width: b.Width / 100, Height: b.Height / 100}
		}
		return item, item.Floor != "" && item.Room != ""
	}
	return item, false
}

func (s *QueryService) designProgress(ctx context.Context, record *model.AgentRunSnapshotRecord, view *RunSnapshotView) *QueryDesignProgress {
	run := record.Run
	if !view.Intent.MayHaveDesignProgress() || len(record.DesignGoal) == 0 || len(record.DesignGoal) > model.AgentTaskSectionMaxBytes {
		return nil
	}
	// Only an allocation hint. Escaped or nested keys may make it inexact.
	// Always decode and validate the entire record, including every target.
	hint := min(bytes.Count(record.DesignGoal, []byte(`"id":`)), model.MaxAgentQueryDesignItems)
	g := designGoal{Items: make([]DesignTarget, 0, hint)}
	if json.Unmarshal(record.DesignGoal, &g) != nil || !g.validViews() || g.Version < 1 || g.Version > run.ID || g.LastRun != run.ID || !designWorkflow(g.Intent.Workflow) ||
		g.SelectionPending || g.Intent.Domain == "general" || (view.Intent.Plan.Workflow != "image" && g.Intent.Workflow != view.Intent.Plan.Workflow) ||
		len(g.Sources) > ResponsesMaxAttachments || len(g.Items) == 0 || len(g.Items) > model.MaxAgentQueryDesignItems {
		return nil
	}
	p := &QueryDesignProgress{Total: len(g.Items), Items: make([]QueryDesignItem, len(g.Items))}
	seen, used := make(map[string]bool, len(g.Items)), map[string]bool{}
	for i, t := range g.Items {
		item, ok := designQueryItem(&g, t)
		if !ok || seen[t.ID] || t.ArtifactID != "" && (used[t.ArtifactID] || !runArtifactID.MatchString(t.ArtifactID)) {
			return nil
		}
		seen[t.ID], used[t.ArtifactID] = true, true
		p.Items[i] = item
	}
	p.attachRoomVisuals(g.Items)
	if g.RoomWorkflowRequired && len(g.roomPages()) > 0 {
		p.RoomWorkflow = "controlled"
		for _, t := range g.Items {
			if t.Kind == "room_render" && (t.Question != "" || t.Structure == nil || strings.HasPrefix(g.Note, "房间结构")) {
				p.RoomWorkflow = "awaiting_evidence"
				if strings.HasPrefix(g.Note, "房间结构") {
					p.RoomWorkflowNote = g.Note
				} else {
					p.RoomWorkflowNote = "部分房间需核实构造或镜头，详见清单。"
				}
				break
			}
		}
	}
	if run.IsCurrent && !run.CancelRequested && !model.AgentRunTerminal(run.Status) {
		p.FullBatchActive = g.validFullBatch(run.ID)
	}
	if run.IsCurrent && model.AgentRunTerminal(run.Status) {
		p.FullBatchPaused = run.Status == model.AgentRunStatusCompleted && (g.FullBatch != nil || g.FullBatchExpired) &&
			g.Document == "" && (!g.imagesReady() || designPDF(g.Intent))
		p.PlanConfirmed = g.PlanRevision > 0
		if g.PlanEditedRun == run.ID && p.PlanConfirmed {
			view.AssistantMessage.ContentText = g.statusText()
			if g.imagesReady() && designPDF(g.Intent) && g.Document == "" {
				view.AssistantMessage.ContentText += " 回复「更新方案册」可以按保留的图片成册。"
			}
		}
		// All three offers describe this immutable snapshot. Serialize the goal once.
		p.BatchToken = g.batchToken()
		if p.BatchToken != "" {
			p.UnitStones = g.Quote.Unit
			if !run.UsageUnknown && run.ErrorCode != "provider_outcome_unknown" {
				p.CanReviewPlan = s.PlanReviewEnabled && run.Status == model.AgentRunStatusCompleted && g.canReviewPlanForRevision(p.BatchToken)
				p.SamplePending = p.CanReviewPlan && g.samplePending()
				if repo, ok := s.repo.(interface {
					DesignEstimate(context.Context, int64, int) (*model.AgentDesignEstimate, error)
				}); ok && (p.PlanConfirmed || p.CanReviewPlan && !p.SamplePending) {
					_, limit := runAdmissionLimits()
					estimate, err := repo.DesignEstimate(ctx, run.UserID, limit)
					if err != nil {
						log.Printf("[甲第助手] 暂无绘图额度估算 type=%T", err)
					} else {
						p.Estimate = estimate
					}
				}
				token, ids, cap := g.fullBatchOfferForRevision(p.BatchToken)
				p.FullBatchToken, p.FullBatchCount, p.FullBatchMaxStones = token, len(ids), cap
			}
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
		if t.Question != "" {
			continue
		}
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
			p.CanReviewPlan, p.SamplePending = false, false
			p.FullBatchToken, p.FullBatchCount, p.FullBatchMaxStones = "", 0, 0
			continue
		}
		item.Status = "completed"
		p.Completed++
	}
	if designPDF(g.Intent) && p.Completed == p.Total {
		p.PDFState = "pending"
		p.PageBookStatus = s.PageBooks.statusFor(ctx, run)
		if g.Document != "" {
			p.PDFState = "generated"
		}
	}
	p.SpatialReview = s.spatialView(ctx, record, &g, p)
	p.Plans = s.planPreviewURLs(ctx, record, &g, p)
	return p
}

// A projection does not expose individual internal anchor masks or source
// coordinates. Keep the per-frame grade separate from the group verdict.
type QueryRoomVisual struct {
	Grade      string   `json:"grade"`
	Score      int      `json:"score"`
	Coverage   int      `json:"coverage"`
	Facing     string   `json:"facing"`
	Framing    string   `json:"framing"`
	Dimensions string   `json:"dimensions"`
	Joint      string   `json:"joint,omitempty"`
	Notes      []string `json:"notes,omitempty"`
}

func (p *QueryDesignProgress) attachRoomVisuals(items []DesignTarget) {
	joint := jointRoomReviews(items)
	accepted := roomAcceptances(items)
	for i, t := range items {
		row := &p.Items[i]
		if a, ok := accepted[t.roomID()]; ok {
			row.RoomAcceptance = &a
			if a.blocked() && row.RoomCheck == SpatialPass {
				row.RoomCheck = SpatialReviewNeeded
			}
		}
		r := t.currentInspection()
		if r != nil && t.controlledRoom() && !r.boundToRoom(t) {
			row.RoomVisual, row.RoomCheck, row.RoomNotes = nil, SpatialReviewNeeded, nil
			continue
		}
		if r == nil || r.Visual == nil {
			continue
		}
		a := r.Visual
		result := joint[t.roomID()]
		row.RoomVisual = &QueryRoomVisual{Grade: a.Grade, Score: a.Score, Coverage: a.Coverage, Facing: a.Facing, Framing: a.Framing, Dimensions: a.Dimensions, Joint: result.Status, Notes: append(slices.Clone(result.Notes), a.Notes...)}
		if row.RoomCheck == SpatialPass && (result.blocked() || !strongSpatialPass(r, t.ID, t.ArtifactID)) {
			row.RoomCheck = SpatialReviewNeeded
		}
	}
}
