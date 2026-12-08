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
	args, err := parseImageToolArguments(in.Call.Arguments, in)
	if err != nil {
		if exists {
			return ToolOutcome{}, err
		}
		return imageToolFailure("image_arguments_invalid"), nil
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
	child, err = t.draw.Create(ctx, component.AIDrawCreateInput{UserID: run.UserID, TaskNo: childNo,
		Scene: scene, Agent: &guard, PreparedPrompt: true, Payload: map[string]interface{}{
			"prompt": args.prompt(), "generate_count": args.GenerateCount,
			"aspect_ratio": args.AspectRatio, "generation_mode": args.GenerationMode,
		}})
	if err != nil {
		if exists {
			return ToolOutcome{}, err
		}
		switch {
		case errors.Is(err, model.ErrAIDrawCancelled):
			return ToolOutcome{Status: "cancelled"}, nil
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
			Title: "设计效果图", Description: imageArtifactDescription(args.prompt())})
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
		if in.Tasks != nil {
			if err := recordImageResults(ctx, in, summaries, args.Purpose, args.StepName); err != nil {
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
	default:
		return ToolOutcome{}, model.ErrAIDrawConflict
	}
	return out, nil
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
