package agent

import (
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"service/component"
	"service/model"
)

// This adapter never sends a drawing HTTP request. The existing durable drawing
// queue owns dispatch; the stable child identity owns charging and reconciliation.
type ImageDrawService interface {
	GetOwned(context.Context, int64, string) (*model.AIDrawTask, error)
	Create(context.Context, component.AIDrawCreateInput) (*model.AIDrawTask, error)
	CancelUnsent(context.Context, int64, string, *model.AIDrawAgentGuard) (*model.AIDrawTask, error)
}

type ImageArtifactWriter interface {
	EnsureFromChild(context.Context, model.AgentArtifactEnsureInput) ([]model.AgentArtifactRecord, error)
}

type ImageToolRuntime struct {
	draw      ImageDrawService
	artifacts ImageArtifactWriter
}

func NewImageToolRuntime(draw ImageDrawService, artifacts ImageArtifactWriter) *ImageToolRuntime {
	return &ImageToolRuntime{draw: draw, artifacts: artifacts}
}

// ImageToolSpec is how the image tool registers: its progress label and the
// fact that it executes through a billed child task.
func ImageToolSpec() ToolSpec {
	return ToolSpec{Label: "生成效果图", ChildTasks: true}
}

func (*ImageToolRuntime) Definitions() []ToolDefinition {
	return []ToolDefinition{ImageToolDefinition()}
}

func (t *ImageToolRuntime) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	run := in.Claim.Run
	if t == nil || t.draw == nil || t.artifacts == nil || ctx == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	if in.FrozenExecution && in.FrozenTarget == nil {
		return ToolOutcome{}, model.ErrAgentIntentInvalid
	}
	if run.ID <= 0 || run.UserID <= 0 || run.ConversationID <= 0 || run.LeaseOwner == "" ||
		in.Call.Name != "generate_image" || !responsesSafeID(in.Call.CallID) ||
		in.ExecutionID != runToolExecutionID(run.ID, in.Call.CallID) {
		return ToolOutcome{}, ErrImageToolInvalid
	}
	if err := ctx.Err(); err != nil {
		return ToolOutcome{}, err
	}
	childNo := model.AgentDrawTaskNo(in.ExecutionID)
	if in.ChildTaskNo != "" && in.ChildTaskNo != childNo {
		return ToolOutcome{}, model.ErrAIDrawConflict
	}
	// Reconcile before validating mutable inputs. An error after Create may mean
	// the transaction committed and its response was lost.
	child, err := t.draw.GetOwned(ctx, run.UserID, childNo)
	exists := err == nil && child != nil
	if err != nil && !errors.Is(err, model.ErrAIDrawNotFound) {
		return ToolOutcome{}, err
	}
	if !exists && (err == nil || in.ChildTaskNo != "") {
		return ToolOutcome{}, model.ErrAIDrawConflict
	}
	if exists && !imageChildMatches(child, in, childNo) {
		return ToolOutcome{}, model.ErrAIDrawConflict
	}
	if !exists && in.CancelRequested {
		return ToolOutcome{Status: "cancelled"}, nil
	}
	// A missing or stale brief cannot authorize a new repair. A child may
	// already exist after a lost response and must still be reconciled.
	if target := in.DesignTarget; !exists && target != nil && target.roomGuidanceRequired && target.roomGuidance == "" {
		return imageToolFailure("room_plan_unclear"), nil
	}
	parseInvocation := in
	if exists {
		// A durable child already proves the request was accepted with this
		// digest. Do not require a transient page/crop object to still exist
		// merely to reconcile its terminal result.
		parseInvocation.SkipInternalReferenceLookup = true
	}
	args, err := parseImageToolArgumentsContext(ctx, in.Call.Arguments, parseInvocation)
	if err != nil {
		if exists {
			return ToolOutcome{}, err
		}
		return imageToolFailure("image_arguments_invalid"), nil
	}
	if in.DesignTarget != nil {
		if !imageArgumentsMatchDesignTarget(args, in.DesignTarget) {
			// A durable child may already have charged the frozen target. Treat a
			// later malformed/replayed call as a reconciliation conflict, never as
			// a business rejection that could release that accounted child.
			if exists {
				return ToolOutcome{}, model.ErrAIDrawConflict
			}
			return imageToolFailure("image_arguments_invalid"), nil
		}
	}
	if in.FrozenExecution && !args.matchesFrozenTarget(in.FrozenTarget, frozenReferenceSubset(in.FrozenTarget, in.AttachmentIDs)) {
		if exists {
			return ToolOutcome{}, model.ErrAIDrawConflict
		}
		return imageToolFailure("image_arguments_invalid"), nil
	}
	guard := model.AIDrawAgentGuard{RunID: run.ID, ConversationID: run.ConversationID,
		LeaseOwner: run.LeaseOwner, ExecutionID: in.ExecutionID, RequestDigest: args.digest(),
		AttachmentIDs: args.ReferenceAttachmentIDs, SourceArtifactID: args.SourceArtifactID,
		InternalReferences: args.InternalReferences}
	if in.DesignTarget != nil {
		unit := in.DesignTarget.UnitStones
		guard.ExpectedUnitStones = &unit
		guard.ManagedColorPlan = in.DesignTarget.Kind == "color_plan"
	}
	scene := "ai_draw_single"
	// The provider takes at most five images: uploads, the chosen source and
	// stored files together. This is the same count the billing layer enforces.
	referenceCount := len(args.ReferenceAttachmentIDs) + len(args.InternalReferences)
	if args.SourceArtifactID != "" {
		referenceCount++
	}
	// Match the existing mini-program: zero or one reference uses single;
	// two or more references use multi, independently of output image count.
	if referenceCount > 1 {
		scene = "ai_draw_multi"
	}
	// Create also verifies an existing child's immutable digest, before checking
	// current prices or attachment availability. It never duplicates a charge.
	general := isGeneralImagePlan(in.FrozenTarget)
	var prompt string
	title := "设计效果图"
	if general {
		prompt = args.generalPrompt()
		title = args.StepName
		if title == "" {
			title = "生成图片"
		}
	} else {
		prompt = args.prompt()
	}
	resultLabel := args.StepName
	payload := map[string]interface{}{
		"prompt": prompt, "generate_count": args.GenerateCount,
		"aspect_ratio": args.AspectRatio, "generation_mode": args.GenerationMode,
		"agent_purpose": args.Purpose, "agent_step_name": resultLabel,
	}
	if in.DesignTarget != nil {
		if !exists && in.DesignTarget.planControl != nil {
			t := in.DesignTarget
			if !t.roomGuidanceRequired || t.roomGuidance == "" || t.Kind != "room_render" || !args.DesignBrief.PreserveStructure ||
				!t.planControl.Valid(model.AgentImageRegion(t.Box)) {
				return imageToolFailure("room_plan_unclear"), nil
			}
			guard.PlanControl = t.planControl
		}
		prompt = args.promptWithStyle(in.DesignTarget.Style)
		if guard.PlanControl != nil {
			prompt += "\n" + planMarkerGuide
		}
		if guide := in.DesignTarget.roomGuidance; guide != "" && in.DesignTarget.Kind == "room_render" {
			prompt += "\n" + guide
		}
		payload["prompt"] = prompt
		resultLabel = in.DesignTarget.Label
		payload["agent_step_name"] = resultLabel
		payload["agent_target_id"] = in.DesignTarget.ID
		payload["agent_target_kind"] = in.DesignTarget.Kind
		targetIndex := 0
		if args.SourceArtifactID != "" {
			targetIndex++
		}
		payload["agent_target_reference_index"] = targetIndex
		if in.DesignTarget.Kind == "room_render" {
			box := model.AgentImageRegion(in.DesignTarget.Box)
			guard.RoomCrop = &box
			guard.RepairBox = in.DesignTarget.RepairBox
		}
	}
	child, err = t.draw.Create(ctx, component.AIDrawCreateInput{UserID: run.UserID, TaskNo: childNo,
		Scene: scene, Agent: &guard, PreparedPrompt: true, Payload: payload})
	if err != nil {
		if exists {
			return ToolOutcome{}, err
		}
		switch {
		case errors.Is(err, model.ErrAIDrawCancelled):
			return ToolOutcome{Status: "cancelled"}, nil
		case errors.Is(err, model.ErrAgentImageConfirmation):
			return imageToolFailure("image_confirmation_expired"), nil
		case errors.Is(err, model.ErrInsufficientStones):
			return imageToolFailure("insufficient_stones"), nil
		case errors.Is(err, model.ErrAIDrawQuota):
			return imageToolFailure("image_limit_exceeded"), nil
		case errors.Is(err, model.ErrAIDrawNotFound):
			return imageToolFailure("image_reference_unavailable"), nil
		case errors.Is(err, model.ErrAIDrawInvalid):
			return imageToolFailure("image_arguments_invalid"), nil
		case errors.Is(err, model.ErrAIDrawUnavailable):
			return imageToolFailure("drawing_unavailable"), nil
		case errors.Is(err, model.ErrAIDrawPriceChanged):
			return imageToolFailure("drawing_price_changed"), nil
		default:
			// Commit/network/lease errors do not prove that no child exists.
			return ToolOutcome{}, err
		}
	}
	if !imageChildMatches(child, in, childNo) {
		return ToolOutcome{}, model.ErrAIDrawConflict
	}
	if in.CancelRequested && child.Status != "success" && child.Status != "failed" && child.Status != "cancelled" {
		child, err = t.draw.CancelUnsent(ctx, run.UserID, childNo, &guard)
		if err != nil {
			return ToolOutcome{}, err
		}
		if !imageChildMatches(child, in, childNo) {
			return ToolOutcome{}, model.ErrAIDrawConflict
		}
	}
	out := ToolOutcome{Status: "pending", ChildTaskNo: childNo}
	switch child.Status {
	case "success":
		artifacts, err := t.artifacts.EnsureFromChild(ctx, model.AgentArtifactEnsureInput{UserID: run.UserID,
			Guard: guard, ChildTaskNo: childNo, SourceArtifactID: args.SourceArtifactID,
			Title: title, Description: imageArtifactDescription(prompt)})
		if err != nil {
			return ToolOutcome{}, err
		}
		if len(artifacts) < 1 || len(artifacts) > 3 {
			return ToolOutcome{}, model.ErrAgentArtifactInvalid
		}
		summaries := make([]model.AgentArtifactSummary, 0, len(artifacts))
		for _, artifact := range artifacts {
			summaries = append(summaries, artifact.Summary())
		}
		// Remember the produced images in task progress so build_document can
		// assemble them later. The legacy single-image run has no Tasks.
		if in.Tasks != nil && in.DesignTarget == nil && !general {
			if err := recordImageResults(ctx, in, summaries, args.Purpose, resultLabel); err != nil {
				return ToolOutcome{}, err
			}
		}
		out.Status = "completed"
		out.Output, err = json.Marshal(struct {
			Status         string                       `json:"status"`
			Images         []model.AgentArtifactSummary `json:"images"`
			ChargedStones  int64                        `json:"charged_stones"`
			RefundedStones int64                        `json:"refunded_stones"`
		}{"completed", summaries, child.ChargedStones, child.RefundedStones})
		return out, err
	case "failed":
		out.Status, out.ErrorCode = "failed", "image_generation_failed"
		out.ErrorMessage = runProcessorMessage(out.ErrorCode)
	case "cancelled":
		out.Status = "cancelled"
	case "pending", "processing", "running":
		// An uncertain repair is awaiting accounting reconciliation. Retain
		// the billed child and the old booklet without polling or redrawing.
		if in.SpatialParent != "" && child.DispatchState == "uncertain" {
			out.Status, out.ErrorCode = "failed", "provider_outcome_unknown"
			out.ErrorMessage = runProcessorMessage(out.ErrorCode)
		}
	default:
		return ToolOutcome{}, model.ErrAIDrawConflict
	}
	return out, nil
}

func imageArgumentsMatchDesignTarget(args ImageToolArguments, target *DesignTarget) bool {
	if target == nil || (target.Kind != "color_plan" && target.Kind != "room_render") || target.ID == "" || target.Label == "" ||
		target.UnitStones < 0 || target.Reference.ObjectKey == "" {
		return false
	}
	// step_name is the durable target ID, never a model-authored display label.
	// References beyond the target would change scope and can switch billing to
	// the multi-reference price scene, so the design runner refuses them.
	return args.Purpose == target.Kind && args.StepName == target.ID && args.GenerateCount == 1 &&
		len(args.ReferenceAttachmentIDs) == 0 && args.SourceArtifactID == target.Previous &&
		len(args.InternalReferences) == 1 && args.InternalReferences[0] == target.Reference
}

func imageChildMatches(child *model.AIDrawTask, in ToolInvocation, no string) bool {
	return child != nil && child.TaskNo == no && child.UserID == in.Claim.Run.UserID && child.AgentRunID != nil &&
		*child.AgentRunID == in.Claim.Run.ID && child.ConversationID == in.Claim.Run.ConversationID && child.ExecutionID == in.ExecutionID
}

func imageToolFailure(code string) ToolOutcome {
	return ToolOutcome{Status: "failed", ErrorCode: code, ErrorMessage: runProcessorMessage(code)}
}

// A short visible description is independent of the complete private prompt.
func imageArtifactDescription(value string) string {
	if len(value) <= 2048 {
		return value
	}
	end := 2045
	for !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end] + "…"
}
