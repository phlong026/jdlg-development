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
	ImageSHA256 string                `json:"image_sha256,omitempty"`
	RoomBinding string                `json:"room_binding,omitempty"`
	Visual      *RoomVisualAssessment `json:"visual,omitempty"`
	TargetID    string                `json:"target_id"`
	ArtifactID  string                `json:"artifact_id"`
	Verdict     string                `json:"verdict"`
	Issue       string                `json:"issue"`
	Evidence    string                `json:"evidence"`
	Unverified  []string              `json:"unverified,omitempty"`
	Conflicts   []string              `json:"conflicts,omitempty"`
	Confidence  float64               `json:"confidence"`
	Box         *analyzePlanBox       `json:"box,omitempty"`
	Correction  string                `json:"correction,omitempty"`
	AspectRatio string                `json:"aspect_ratio,omitempty"`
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
		review.fitStructureReceipt(target)
		return review.outcome()
	}
	style, valid := spatialStyle(g.StyleHash, state.Style)
	if !valid {
		return failClosed("风格卡与原出图批次不一致，请人工核对风格版本。")
	}
	ref := g.PageAssets[target.pageKey()]
	if model.ValidateAgentInternalObject(ref, run.UserID, run.ConversationID) != nil || !spatialSourceMatches(&g, state, target, ref) {
		return failClosed("原图页或空间位置无法核实，请确认图纸版本和定位。")
	}
	constraints := ""
	if brief := savedRoomBrief(state, target, ref); brief != nil {
		constraints = brief.guidance()
	} else if g.RoomChecks && target.Kind == "room_render" {
		return failClosed("房间与原图的布局依据已失效，请先核对图纸版本和房间范围。")
	}
	plan, err := in.Assets.GetOwned(ctx, run.UserID, run.ConversationID, ref)
	if err != nil || int64(len(plan)) != ref.Size || fmt.Sprintf("%x", sha256.Sum256(plan)) != ref.SHA256 {
		return failClosed("暂时无法读取原图，请稍后再核对。")
	}
	source, note := spatialImage(plan, ref.MIMEType, target.RoomBox)
	if note != "" {
		return failClosed("原图或选定区域不够清晰，请核对原图。")
	}
	result, err := t.read(ctx, run.UserID, run.ConversationID, target.ArtifactID)
	if err != nil {
		return failClosed("暂时无法读取已生成的图片，请稍后再核对。")
	}
	render, note := spatialImage(result, "", nil)
	if note != "" {
		return failClosed(note)
	}
	ratio := spatialAspectRatio(result)
	receiptTarget := target
	if g.Spatial != nil && g.Spatial.Status == "rechecking" {
		current, issue := g.spatialTarget()
		if issue == nil || current.ID != id || current.ArtifactID != target.ArtifactID {
			return failClosed("待核对的图片版本不一致，请人工核对。")
		}
		if issue.AspectRatio != "" && issue.AspectRatio != ratio {
			return failClosed("候选图比例与原图不一致，已保留原图，请人工核对。")
		}
		g.advanceCandidateVersion(&receiptTarget)
	}
	if target.Structure != nil {
		review.bindRoomImage(receiptTarget, bookHash(result))
	}
	meta, err := json.Marshal(map[string]any{"target_id": id, "kind": target.Kind, "page": target.Page, "label": target.Label, "room_box": target.RoomBox, "style_card": style, "room_constraints": constraints})
	if err != nil {
		return ToolOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return ToolOutcome{}, err
	}
	info := json.RawMessage(`{"type":"input_text","text":` + mustJSONString("以下是待核对的定位数据。"+string(meta)) + `}`)
	call := ModelJSONCall{Purpose: "review_spatial", SchemaName: "spatial_check", Schema: json.RawMessage(spatialVisionSchema), Instructions: spatialVisionInstructions, UserContent: []json.RawMessage{info, source, render}, MaxOutputTokens: 1400}
	if !prepareStructureReview(&call, target) {
		return failClosed("该镜头结构依据失效，请核对原图和出图版本。")
	}
	answer, err := in.Model.JSON(ctx, call)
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
	review.assessStructure(answer, target, style != nil)
	if review.Verdict == SpatialRepair {
		if ratio == "" {
			review.Verdict, review.Issue, review.Correction, review.Box = SpatialReviewNeeded, "uncertain", "", nil
			review.Evidence = "成图比例不受支持，无法安全重绘，请人工核对。" + review.Evidence
		} else {
			review.AspectRatio = ratio
		}
	}
	review.fitStructureReceipt(target)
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
	return spatialSourceDocumentMatches(g, s, t, ref, "")
}

func spatialSourceDocumentMatches(g *designGoal, s *model.AgentTaskState, t DesignTarget, ref model.AgentInternalObject, document string) bool {
	if strings.TrimSpace(t.Label) == "" || len(t.Label) > 1024 || t.Kind == "room_render" && validProposalRoomBox(t.RoomBox) == nil || t.Kind == "color_plan" && t.RoomBox != nil {
		return false
	}
	if len(s.Plan) == 0 {
		// Legacy goals could omit the parsed plan. Manual changes must
		// always be verified against the approved page and its digest.
		return document == "" && g.PlanRevision == 0
	}
	pages, note, err := g.designPages(s)
	if err != nil || note != "" {
		return false
	}
	for _, p := range pages {
		if p.key() == t.pageKey() {
			return (document == "" || document == p.documentSHA256) && g.matchesFrozenPage(p, t, ref)
		}
	}
	return false
}

func (g *designGoal) matchesFrozenPage(p designPage, t DesignTarget, ref model.AgentInternalObject) bool {
	if p.NotFloorPlan || p.Reference != ref || p.Source != t.Source || p.Page != t.Page || p.dimensionConflict {
		return false
	}
	if t.Kind == "color_plan" {
		return t.RoomBox == nil
	}
	if t.Kind != "room_render" || validProposalRoomBox(t.RoomBox) == nil {
		return false
	}
	if g.PlanRevision > 0 && t.Revision > 0 && t.InputHash == reviewedRoomHash(t, ref) {
		return true
	}
	room, ok := p.room(t.Room)
	return ok && room.BBox == *t.RoomBox
}

// Check the unfiltered task before the renderer projects it to its list of
// pictures. Missing measurements admit only a private review copy.
func (g *designGoal) bookletSourceReview(s *model.AgentTaskState) (bool, error) {
	if len(g.Items) == 0 || !floorComparison(g.Intent) && g.Intent.Workflow != "design_document" {
		return false, nil
	}
	if len(s.Plan) == 0 || len(g.Sources) == 0 {
		if g.PlanRevision != 0 {
			return true, ErrToolResultInvalid
		}
		return true, nil
	}
	pages, note, err := g.designPages(s)
	if err != nil || note != "" {
		return true, ErrToolResultInvalid
	}
	index := make(map[string]designPage, len(pages))
	for _, p := range pages {
		index[p.key()] = p
	}
	pending := false
	for _, item := range g.Items {
		page, ok := index[item.pageKey()]
		if !ok || !item.matchesSource(g.Sources) || !g.matchesFrozenPage(page, item, g.PageAssets[item.pageKey()]) {
			return true, ErrToolResultInvalid
		}
		pending = pending || page.dimensionChains == 0
	}
	return pending, nil
}

// Limit both decoded and transmitted size before involving a paid model.
func spatialImage(data []byte, mime string, box *analyzePlanBox) (json.RawMessage, string) {
	const invalid = "图片尺寸、格式或内容异常，请核对原文件。"
	if len(data) == 0 || int64(len(data)) > model.AgentArtifactMaxImageBytes {
		return nil, invalid
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" && format != "png" && format != "webp" || mime != "" && mime != "image/"+format ||
		min(cfg.Width, cfg.Height) < 96 || max(cfg.Width, cfg.Height) > 8192 || cfg.Width*cfg.Height > attachmentMaxPixels {
		return nil, invalid
	}
	var preview []byte
	if box != nil {
		// Crop from the original pixels, never from a downsampled page.
		preview = spatialRoomSheet(data, box)
		mime = "image/png"
	} else {
		result := mime == ""
		preview, mime, err = thumbnailAtEdge(data, "image/"+format, spatialImageEdge)
		if err != nil || len(preview) > attachmentImageLimit {
			return nil, invalid
		}
		im, _, err := image.Decode(bytes.NewReader(preview))
		if err != nil {
			return nil, invalid
		}
		if note := spatialImageQuality(im, im.Bounds(), result); note != "" {
			return nil, note
		}
	}
	if len(preview) == 0 || len(preview) > attachmentImageLimit {
		return nil, invalid
	}
	return json.RawMessage(`{"type":"input_image","detail":"auto","image_url":"data:` + mime + `;base64,` + base64.StdEncoding.EncodeToString(preview) + `"}`), ""
}

// Use only the card bound to the drawing quote. Free-form project notes,
// source references and the long description do not belong in a review.
func spatialStyle(expected string, raw json.RawMessage) (map[string]any, bool) {
	if expected == "" && len(raw) == 0 {
		return nil, true
	}
	hash := sha256.Sum256(raw)
	if fmt.Sprintf("%x", hash[:8]) != expected {
		return nil, false
	}
	if len(raw) == 0 {
		return nil, true
	}
	var card styleCard
	if !decodeDesignOutput(raw, createStyleSchema, &card) || strings.TrimSpace(card.Name) == "" {
		return nil, false
	}
	return map[string]any{"name": card.Name, "palette": card.Palette[:min(4, len(card.Palette))], "materials": card.Materials[:min(6, len(card.Materials))], "lighting": card.Lighting, "furniture_language": card.FurnitureLanguage}, true
}
