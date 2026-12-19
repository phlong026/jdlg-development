package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"

	"service/model"
)

const (
	SpatialPass         = "pass"
	SpatialRepair       = "repair"
	SpatialReviewNeeded = "review"
)

// SpatialReview is an observation of one immutable result. Box, when present,
// is a percentage of the result image, never of the original drawing.
type SpatialReview struct {
	TargetID   string          `json:"target_id"`
	ArtifactID string          `json:"artifact_id"`
	Verdict    string          `json:"verdict"`
	Issue      string          `json:"issue"`
	Evidence   string          `json:"evidence"`
	Confidence float64         `json:"confidence"`
	Box        *analyzePlanBox `json:"box,omitempty"`
	Correction string          `json:"correction,omitempty"`
}

// SpatialReviewTool compares a rendered source PDF page to an owned image.
// Only the worker schedules reviews. The model cannot select either file.
type SpatialReviewTool struct {
	read func(context.Context, int64, int64, string) ([]byte, error)
}

func NewSpatialReviewTool(read func(context.Context, int64, int64, string) ([]byte, error)) *SpatialReviewTool {
	return &SpatialReviewTool{read: read}
}

func SpatialReviewToolSpec() ToolSpec {
	return ToolSpec{Label: "核对空间", Timeout: 2 * time.Minute}
}

func (*SpatialReviewTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: "review_space", Description: "按已确认的图纸版本和空间位置核对当前成果。", Parameters: json.RawMessage(`{"type":"object","properties":{"target_id":{"type":"string"}},"required":["target_id"],"additionalProperties":false}`)}}
}

func (t *SpatialReviewTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if t == nil || t.read == nil || ctx == nil || in.Tasks == nil || in.Assets == nil || in.Model == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, SpatialReviewToolSpec().Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return ToolOutcome{}, err
	}
	if in.CancelRequested {
		return ToolOutcome{}, context.Canceled
	}
	run := in.Claim.Run
	params, err := responsesJSONObject(in.Call.Arguments, 512)
	id, _ := params["target_id"].(string)
	if err != nil || run.UserID <= 0 || run.ConversationID <= 0 || in.Call.Name != "review_space" || len(params) != 1 || id == "" {
		return analyzePlanFailure("image_arguments_invalid"), nil
	}
	state, err := in.Tasks.Load(ctx, run.UserID, run.ConversationID)
	if err != nil {
		return ToolOutcome{}, err
	}
	g, err := loadDesignGoal(state)
	if err != nil || g.Version <= 0 || g.SelectionPending {
		return analyzePlanFailure("image_arguments_invalid"), nil
	}
	var target DesignTarget
	for _, item := range g.Items {
		if item.ID == id {
			if target.ID != "" {
				return analyzePlanFailure("image_arguments_invalid"), nil
			}
			target = item
		}
	}
	if !target.matchesSource(g.Sources) || !runArtifactID.MatchString(target.ArtifactID) {
		return analyzePlanFailure("image_arguments_invalid"), nil
	}
	// A just-redrawn candidate has not replaced the previous version yet.
	// This override is server-only. Never take an artifact from tool arguments.
	if candidate := in.DesignTarget; candidate != nil {
		if candidate.ID != id || !runArtifactID.MatchString(candidate.ArtifactID) {
			return analyzePlanFailure("image_arguments_invalid"), nil
		}
		target.ArtifactID = candidate.ArtifactID
	}
	review := SpatialReview{TargetID: id, ArtifactID: target.ArtifactID, Verdict: SpatialReviewNeeded, Issue: "uncertain"}
	failClosed := func(note string) (ToolOutcome, error) {
		if ctx.Err() != nil {
			return ToolOutcome{}, ctx.Err()
		}
		review.Evidence = note
		return review.outcome()
	}
	ref := g.PageAssets[target.pageKey()]
	if model.ValidateAgentInternalObject(ref, run.UserID, run.ConversationID) != nil || !spatialSourceMatches(&g, state, target, ref) {
		return failClosed("原图页或空间位置无法核实，请确认图纸版本和定位。")
	}
	plan, err := in.Assets.GetOwned(ctx, run.UserID, run.ConversationID, ref)
	if err != nil || int64(len(plan)) != ref.Size || fmt.Sprintf("%x", sha256.Sum256(plan)) != ref.SHA256 {
		return failClosed("暂时无法读取原图，请稍后再核对。")
	}
	source, ok := spatialImage(plan, ref.MIMEType, target.RoomBox)
	if !ok {
		return failClosed("原图或选定区域不够清晰，请核对原图。")
	}
	result, err := t.read(ctx, run.UserID, run.ConversationID, target.ArtifactID)
	if err != nil {
		return failClosed("暂时无法读取已生成的图片，请稍后再核对。")
	}
	render, ok := spatialImage(result, "", nil)
	if !ok {
		return failClosed("生成的图片缺少可辨识的细节，请人工核对。")
	}
	meta, err := json.Marshal(map[string]any{"target_id": id, "kind": target.Kind, "page": target.Page, "label": target.Label, "room_box": target.RoomBox})
	if err != nil {
		return ToolOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return ToolOutcome{}, err
	}
	info := json.RawMessage(`{"type":"input_text","text":` + mustJSONString("以下是待核对的定位数据。"+string(meta)) + `}`)
	answer, err := in.Model.JSON(ctx, ModelJSONCall{Purpose: "review_spatial", SchemaName: "spatial_check", Schema: json.RawMessage(spatialVisionSchema), Instructions: spatialVisionInstructions, UserContent: []json.RawMessage{info, source, render}, MaxOutputTokens: 1400})
	if errors.Is(err, ErrModelCallLimit) {
		return analyzePlanFailure("model_call_limit"), nil
	}
	if errors.Is(err, ErrModelCallInvalid) {
		return failClosed("无法获得可靠的空间核对结果，请人工核对。")
	}
	if err != nil {
		return ToolOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return ToolOutcome{}, err
	}
	review.assess(answer, target)
	return review.outcome()
}

func (v SpatialReview) outcome() (ToolOutcome, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return ToolOutcome{}, err
	}
	return ToolOutcome{Status: "completed", Output: raw}, nil
}

// Page numbers may repeat across files. Do not use a newly analyzed room to
// judge a render whose approved bounding box refers to the earlier plan.
func spatialSourceMatches(g *designGoal, s *model.AgentTaskState, t DesignTarget, ref model.AgentInternalObject) bool {
	if strings.TrimSpace(t.Label) == "" || len(t.Label) > 1024 || t.Kind == "room_render" && validProposalRoomBox(t.RoomBox) == nil || t.Kind == "color_plan" && t.RoomBox != nil {
		return false
	}
	if len(s.Plan) == 0 {
		return true
	}
	pages, note, err := g.designPages(s)
	if err != nil || note != "" {
		return false
	}
	for _, p := range pages {
		if p.key() != t.pageKey() || p.NotFloorPlan || p.Reference != ref {
			continue
		}
		if t.Kind == "color_plan" {
			return true
		}
		room, ok := p.room(t.Room)
		return ok && room.BBox == *t.RoomBox
	}
	return false
}

// Limit both decoded and transmitted size before involving a paid model.
// Check contrast inside the room, so a page border cannot hide a blank room.
func spatialImage(data []byte, mime string, box *analyzePlanBox) (json.RawMessage, bool) {
	if len(data) == 0 || int64(len(data)) > model.AgentArtifactMaxImageBytes {
		return nil, false
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" && format != "png" && format != "webp" || mime != "" && mime != "image/"+format ||
		min(cfg.Width, cfg.Height) < 96 || max(cfg.Width, cfg.Height) > 8192 || cfg.Width*cfg.Height > attachmentMaxPixels {
		return nil, false
	}
	preview, mime, err := thumbnailAtEdge(data, "image/"+format, 1280)
	if err != nil || len(preview) > attachmentImageLimit {
		return nil, false
	}
	im, _, err := image.Decode(bytes.NewReader(preview))
	if err != nil {
		return nil, false
	}
	bounds := im.Bounds()
	if box != nil {
		w, h := float64(bounds.Dx())/100, float64(bounds.Dy())/100
		bounds = image.Rect(int(box.X*w), int(box.Y*h), int((box.X+box.Width)*w), int((box.Y+box.Height)*h))
		if min(bounds.Dx(), bounds.Dy()) < 12 {
			return nil, false
		}
	}
	lo, hi := uint32(65535), uint32(0)
	for y := bounds.Min.Y; y < bounds.Max.Y; y += max(1, bounds.Dy()/96) {
		for x := bounds.Min.X; x < bounds.Max.X; x += max(1, bounds.Dx()/96) {
			r, g, b, a := im.At(x, y).RGBA()
			luma := (r+2*g+b)/4 + (65535 - a)
			lo, hi = min(lo, luma), max(hi, luma)
		}
	}
	if hi-lo < 12*257 {
		return nil, false
	}
	return json.RawMessage(`{"type":"input_image","detail":"auto","image_url":"data:` + mime + `;base64,` + base64.StdEncoding.EncodeToString(preview) + `"}`), true
}
