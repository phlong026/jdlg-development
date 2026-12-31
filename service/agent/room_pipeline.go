package agent

import (
	"context"
	"encoding/json"
	"errors"

	"service/model"
)

var errRoomPlanUnclear = errors.New("room has no reliable plan constraints")

// Only a server-bound target may consume a room brief. On recovery, an
// already charged extraction must have persisted its answer before drawing.
func bindRoomGuidance(ctx context.Context, in ToolInvocation, call *RunToolCall) error {
	t := in.DesignTarget
	if t == nil || t.Kind != "room_render" || in.CancelRequested {
		return nil
	}
	// A gated claim checked or stored its matching brief in the claim
	// transaction. Never ask a model for a second version of this layout.
	if t.roomGuidanceRequired {
		if call.RoomPhase != "review" {
			call.roomReady()
		}
		return nil
	}
	var b *roomBrief
	if (call.RoomPhase == "brief" && len(call.RoomReply) == 0) || call.RoomPhase == "ready" || call.RoomPhase == "review" || in.ChildTaskNo != "" {
		s, err := in.Tasks.Load(ctx, in.Claim.Run.UserID, in.Claim.Run.ConversationID)
		if err != nil {
			return err
		}
		b = savedRoomBrief(s, *t, t.Reference)
		if b == nil {
			if in.ChildTaskNo != "" || call.RoomPhase == "review" {
				return nil
			} // always reconcile an accepted child
			return unknownRoomOutcome()
		}
	} else {
		var err error
		b, err = ensureRoomBrief(ctx, in)
		if err != nil {
			return err
		}
	}
	if call.RoomPhase != "review" {
		call.roomReady()
	}
	t.roomGuidance = b.guidance()
	return nil
}

func unknownRoomOutcome() error {
	return &ResponsesError{Code: "provider_outcome_unknown", RequestStarted: true, OutcomeUnknown: true}
}

func (t DesignTarget) currentInspection() *SpatialReview {
	v := t.Inspection
	if v == nil || t.Kind != "room_render" || v.TargetID != t.ID || v.ArtifactID != t.ArtifactID || t.ArtifactID == "" {
		return nil
	}
	return v
}

// Reuse the existing budgeted repair flow. A successful drawing never grants
// an additional image purchase. Missing or stale results require a fresh check.
func (g *designGoal) collectRoomChecks() {
	if g.Spatial != nil || g.Intent.Workflow != "design_document" {
		return
	}
	total := 0
	for _, t := range g.Items {
		if t.Kind == "room_render" {
			if t.currentInspection() == nil {
				return
			}
			total++
		}
	}
	if total == 0 {
		return
	}
	g.Spatial = &spatialState{Status: "checking", Total: total}
	for _, t := range g.Items {
		if t.Kind == "room_render" && g.acceptSpatialReview(*t.Inspection) != nil {
			g.Spatial = nil
			return
		}
	}
}

// The successful image was committed first. Reopening this step polls the
// same child, never a new draw. All reads remain scoped to its conversation.
func (x *runProcessorExecution) inspectRoom(ctx context.Context, in ToolInvocation, call *RunToolCall) error {
	s, g, err := x.currentDesign(ctx)
	if err != nil {
		return err
	}
	t := in.DesignTarget
	var target DesignTarget
	for _, item := range g.Items {
		if item.ID == t.ID && item.ExecutionID == in.ExecutionID && item.RunID == in.Claim.Run.ID {
			target = item
			break
		}
	}
	if target.ArtifactID == "" || g.PageAssets[target.pageKey()] != t.Reference {
		return ErrImageToolInvalid
	}
	// Settlement already retained this image. If a recovered claim no
	// longer has matching facts, leave it unverified rather than billing
	// a review against a different room layout.
	if t.roomGuidanceRequired {
		x.resolveWorkflow(ctx, &g)
		guide, required := x.p.RoomPreflight.guidance(in.Claim.Run, s, &g, target)
		if !required || guide == "" || savedRoomBrief(s, target, t.Reference) == nil {
			return nil
		}
	}
	if target.currentInspection() != nil {
		return nil
	}
	if call.RoomPhase == "review" && len(call.RoomReply) == 0 {
		return unknownRoomOutcome()
	}
	in.Call.Name = "review_space"
	in.Call.Arguments, _ = json.Marshal(map[string]string{"target_id": target.ID})
	in.ChildTaskNo, in.DesignTarget = "", nil
	result, err := x.p.tools.Advance(ctx, in)
	if err != nil {
		return err
	}
	var review SpatialReview
	if result.Status != "completed" || json.Unmarshal(result.Output, &review) != nil || review.TargetID != target.ID || review.ArtifactID != target.ArtifactID {
		if result.ErrorCode == "model_call_limit" {
			return ErrModelCallLimit
		}
		return ErrImageToolInvalid
	}
	return x.updateDesign(ctx, func(s *model.AgentTaskState, g *designGoal) error {
		for i := range g.Items {
			item := &g.Items[i]
			if item.ID != target.ID {
				continue
			}
			if item.ExecutionID != in.ExecutionID || item.ArtifactID != target.ArtifactID || g.PageAssets[item.pageKey()] != t.Reference || savedRoomBrief(s, *item, t.Reference) == nil {
				return ErrImageToolInvalid
			}
			item.Inspection = &review
			return nil
		}
		return ErrImageToolInvalid
	})
}

func roomModelFailure(err error) string {
	if errors.Is(err, errRoomPlanUnclear) {
		return "room_plan_unclear"
	}
	if errors.Is(err, ErrModelCallLimit) {
		return "model_call_limit"
	}
	if errors.Is(err, ErrModelCallInvalid) || errors.Is(err, ErrToolResultInvalid) || errors.Is(err, model.ErrAgentTaskInvalid) {
		return "tool_result_invalid"
	}
	var failure *ResponsesError
	if errors.As(err, &failure) {
		if failure.OutcomeUnknown {
			return "provider_outcome_unknown"
		}
		if failure.Retryable {
			return ""
		}
		return runResponseErrorCode(failure.Code)
	}
	return ""
}

// A document may be complete in length but still be a private review copy.
// The paged edition and the single-pass renderer must label it alike.
func (g *designGoal) editionReviewNote(unmeasured bool) string {
	for _, t := range g.Items {
		if t.Structure != nil && t.Structure.DimensionStatus == "unverified" {
			unmeasured = true
		}
	}
	rooms := g.Intent.Workflow == "design_document" && g.pendingSpatialReview()
	if rooms && blockedJointReview(g.Items) {
		if unmeasured {
			return "设计参考 · 原图尺寸与空间布局待核"
		}
		return "设计参考 · 空间布局及尺寸待核"
	}
	if rooms && g.RoomChecks {
		for _, t := range g.Items {
			if t.Kind != "room_render" {
				continue
			}
			v := t.currentInspection()
			if v == nil || v.Verdict != SpatialPass {
				if unmeasured {
					return "设计参考 · 原图尺寸与空间布局待核"
				}
				return "设计参考 · 空间布局及尺寸待核"
			}
		}
	}
	return bookReviewNote(unmeasured, rooms)
}

// Expose only enumerated facts for the section currently being written.
// A room name alone is not evidence of a furniture arrangement.
func (g *designGoal) roomWritingGuide(s *model.AgentTaskState, title string) string {
	if !g.RoomChecks {
		return ""
	}
	for _, t := range g.Items {
		if t.Kind != "room_render" || title != t.ID+" "+t.Label {
			continue
		}
		b := savedRoomBrief(s, t, g.PageAssets[t.pageKey()])
		if b == nil {
			return "该房间原图约束待核，不得按房名推断家具与设备。"
		}
		guide := b.guidance()
		if v := t.currentInspection(); v == nil || v.Verdict != SpatialPass || jointRoomReviews(g.Items)[t.roomID()].blocked() || roomAcceptances(g.Items)[t.roomID()].blocked() {
			return "仅按原图说明设计意图，布局与尺寸待核，不承诺图中已实现。" + guide
		}
		return guide
	}
	return ""
}
