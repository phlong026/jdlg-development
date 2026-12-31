package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"

	"service/model"
)

// A paid operation is derived only from a locked user approval and a bounded
// verdict. Neither document text nor the planning model can schedule it.
func (g *designGoal) spatialCall() (string, json.RawMessage, error) {
	s := g.Spatial
	if s.Status == "publishing" {
		args := map[string]any{"title": "住宅设计方案册", "subtitle": "空间复核版", "date": nil}
		if h := g.BookHeader; h != nil && h.Document == g.Document && h.Title != "" {
			args["title"], args["subtitle"], args["date"] = h.Title, h.Subtitle, h.Date
		}
		raw, err := json.Marshal(args)
		return "build_document", raw, err
	}
	t, i := g.spatialTarget()
	if t.ID == "" || t.Kind != "room_render" || validProposalRoomBox(t.RoomBox) == nil {
		return "", nil, errDesignNotAllowed
	}
	switch s.Status {
	case "checking", "rechecking":
		b, err := json.Marshal(map[string]string{"target_id": t.ID})
		return "review_space", b, err
	case "repairing":
		if i == nil || i.Correction == "" || s.Attempts >= s.Limit || s.Limit > spatialRepairMax || s.Unit < 0 {
			return "", nil, errDesignNotAllowed
		}
		prompt := "仅修正" + t.Label + "。第一张为原效果图，第二张为该房间的原始平面局部。以原始平面为准，保持材质、色调与设计风格。" + i.Correction
		if b := i.Box; b != nil {
			prompt += fmt.Sprintf("请返回与第一张完全同机位、同比例的完整画面。修正区域按画面左上角起算，左 %.2f%%，上 %.2f%%，宽 %.2f%%，高 %.2f%%。", b.X, b.Y, b.Width, b.Height)
		}
		ratio := i.AspectRatio
		if ratio == "" {
			// Historical checkpoints are replayed byte-for-byte.
			ratio = "4:3"
		}
		args := ImageToolArguments{DesignBrief: ImageDesignBrief{BuildingType: "interior", PreserveStructure: true}, ReferenceAttachmentIDs: []string{}, SourceArtifactID: t.ArtifactID,
			GenerationMode: "image_to_image", AspectRatio: ratio, GenerateCount: 1, UserInstructions: prompt, Purpose: t.Kind, StepName: t.ID, InternalReferences: []model.AgentInternalObject{g.PageAssets[t.pageKey()]}}
		b, err := json.Marshal(args)
		return "generate_image", b, err
	}
	return "", nil, errDesignNotAllowed
}

// Interrupt publication before any PDF build or commit. Keep candidate
// identities private for reconciliation, and leave the active book intact.
func (g *designGoal) holdStalePublication() bool {
	s := g.Spatial
	if s == nil || s.Status != "publishing" || !g.staleRoomRepair() {
		return false
	}
	s.Status, s.PendingDocument, s.Limit = "needs_review", "", 0
	return true
}

func (x *runProcessorExecution) planSpatial() (bool, error) {
	ctx, cancel := x.lease.operation(true, runTaskStateTimeout)
	defer cancel()
	state, g, err := x.currentDesign(ctx)
	if err != nil {
		return true, x.park("task_state_unavailable", runTaskStateTimeout, false)
	}
	s := g.Spatial
	if s == nil || g.LastRun != x.lease.claim.Run.ID || !model.IsAgentDocumentNo(g.Document) || x.state.Intent == nil || !x.state.Selection.Supports("image_input") {
		return true, x.finish(model.AgentRunStatusFailed, "design_incomplete", nil)
	}
	if s.Status == "publishing" && g.staleRoomRepair() {
		err = x.updateDesign(ctx, func(saved *model.AgentTaskState, current *designGoal) error {
			if saved.Version != state.Version || current.LastRun != g.LastRun || !current.holdStalePublication() {
				return model.ErrAgentTaskConflict
			}
			g = *current
			return nil
		})
		if err != nil {
			return true, x.park("task_state_unavailable", runTaskStateTimeout, false)
		}
		return true, x.finishSpatial(g, nil, state.Version)
	}
	if s.PendingDocument != "" || s.Status == "completed" || s.Status == "needs_review" {
		return true, x.finishSpatial(g, nil, state.Version)
	}
	if int(x.state.ToolCount) >= x.budget.toolCalls || (s.Status == "checking" || s.Status == "rechecking") && int(x.state.RequestSeq) >= x.budget.modelRequests {
		prompt := "继续核验空间"
		if s.Status == "publishing" {
			prompt = "重新编排方案册"
		}
		next, err := x.continueBatch(g, state.Goal, prompt, 0, 0)
		if err != nil {
			return true, err
		}
		return true, x.finishSpatial(g, next, state.Version)
	}
	if x.state.ToolCount == 0 {
		if !x.sameBatchModel(ctx) {
			return true, x.finish(model.AgentRunStatusFailed, "model_unavailable", nil)
		}
		if err := x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusUnderstanding, Stage: "understand_requirements", Step: runStandardStep("understand_requirements", "completed")}, false); err != nil {
			return true, err
		}
	}
	name, args, err := g.spatialCall()
	if err != nil {
		return true, x.finish(model.AgentRunStatusFailed, "design_incomplete", nil)
	}
	x.state.ToolCount++
	id := fmt.Sprintf("spatial_%d", x.state.ToolCount)
	// The envelope is a checkpoint for the tool, not a provider request.
	// Only runModelCaller journals actual vision requests and usage.
	p := &RunResponseCheckpoint{Status: "completed", ToolCalls: []RunToolCall{{CallID: id, OutputItemID: "fc_" + id, Name: name, Arguments: args}}}
	p.UsageRecord = x.usageRecordFor(p)
	x.state.Pending, x.state.Phase, x.state.ToolIndex = p, RunPhaseToolPending, 0
	step := x.toolStep("pending")
	return false, x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusWaitingTool, Stage: step.StepCode, Step: step}, true)
}

func (x *runProcessorExecution) finishSpatial(g designGoal, next *model.AgentNextBatch, version uint64) error {
	s := g.Spatial
	var publication *model.AgentSpatialPublication
	if doc := s.PendingDocument; doc != "" {
		if next != nil || !model.IsAgentDocumentNo(doc) || g.Document == doc || s.LastExecution == "" || g.applySpatialCandidates() != nil {
			return errDesignNotAllowed
		}
		if g.BookHeader != nil && g.BookHeader.Document == g.Document {
			header := *g.BookHeader
			header.Document = doc
			g.BookHeader = &header
		}
		g.activatePlans(g.LastRun, doc)
		g.Document, g.DocumentCall, s.Status, s.PendingDocument = doc, s.LastExecution, "completed", ""
		goal, err := json.Marshal(g)
		if err != nil {
			return err
		}
		publication = &model.AgentSpatialPublication{TaskVersion: version, Goal: goal}
	}
	text := fmt.Sprintf("已核对 %d/%d 个空间。", s.Checked, s.Total)
	switch {
	case next != nil:
		text += "本批进度已保存。"
	case s.Status == "needs_review" && g.staleRoomRepair():
		text = "已有修正记录与本版空间证据不一致，已保留原版 PDF。请重新发起空间核验。"
	case s.Status == "needs_review":
		text += fmt.Sprintf("复核通过 %d 处修正，仍有 %d 处待处理，已保留原版 PDF。", s.Repaired, len(s.Issues)-s.Repaired)
	case s.Repaired > 0:
		text += fmt.Sprintf("已修正并复核 %d 个空间，完整方案册已重新排版。", s.Repaired)
	default:
		text += "未发现明确的空间冲突，保留原版 PDF。"
	}
	if x.lease.claim.Run.Status != model.AgentRunStatusFinalizing {
		if err := x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusFinalizing, Stage: "finalize_result", Step: runStandardStep("finalize_result", "running")}, false); err != nil {
			return err
		}
	}
	receipt, err := g.archivedReceipt()
	if err != nil {
		return err
	}
	return x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusCompleted, Stage: "finalize_result", MessageDelta: text, DesignReceipt: receipt, SpatialPublication: publication, NextBatch: next, Step: runStandardStep("finalize_result", "completed")}, false)
}

func (x *runProcessorExecution) bindSpatial(ctx context.Context, in *ToolInvocation) (bool, error) {
	state, g, err := x.currentDesign(ctx)
	if err != nil {
		return false, err
	}
	s := g.Spatial
	if s == nil || g.LastRun != in.Claim.Run.ID {
		return false, errDesignNotAllowed
	}
	if s.LastExecution == in.ExecutionID {
		return true, nil
	}
	name, raw, err := g.spatialCall()
	if err != nil || name != in.Call.Name || !bytes.Equal(raw, in.Call.Arguments) {
		return false, errDesignNotAllowed
	}
	if name == "build_document" {
		in.SpatialParent = g.Document
		return false, nil
	}
	t, issue := g.spatialTarget()
	if name == "generate_image" {
		if _, valid := spatialStyle(g.StyleHash, state.Style); !valid {
			return false, errDesignNotAllowed
		}
		in.SpatialParent = g.Document
		t.Reference, t.Box, t.Previous, t.UnitStones, t.Style = g.PageAssets[t.pageKey()], *t.RoomBox, t.ArtifactID, s.Unit, state.Style
		t.roomGuidanceRequired = g.RoomChecks
		if g.staleRoomRepair() {
			t.roomGuidanceRequired = true
			t.roomGuidance = ""
		} else if g.RoomWorkflowRequired {
			// Empty required guidance blocks a new charge in the image tool.
			// Lookup of a child with an unknown outcome must still happen first.
			x.resolveWorkflow(ctx, &g)
			t.roomGuidanceRequired = true
			t.roomGuidance, _ = x.p.RoomPreflight.guidance(in.Claim.Run, state, &g, t)
		} else if brief := savedRoomBrief(state, t, t.Reference); brief != nil {
			t.roomGuidance = brief.guidance()
		}
		if issue.Box != nil {
			b := model.AgentImageRegion(*issue.Box)
			t.RepairBox = &b
		}
		frozen := *x.state.Intent
		frozen.Plan.SourceArtifactID, frozen.Plan.PreserveStructure = t.ArtifactID, true
		in.FrozenTarget, in.SourceArtifactID = &frozen, t.ArtifactID
	}
	in.DesignTarget = &t
	return false, nil
}

func (x *runProcessorExecution) settleSpatial(ctx context.Context, in ToolInvocation, out ToolOutcome) error {
	if out.Status != "completed" {
		return nil
	}
	return x.updateDesign(ctx, func(_ *model.AgentTaskState, g *designGoal) error {
		s := g.Spatial
		if s == nil || g.LastRun != in.Claim.Run.ID {
			return errDesignNotAllowed
		}
		if s.LastExecution == in.ExecutionID {
			return nil
		}
		switch in.Call.Name {
		case "review_space":
			var v SpatialReview
			if json.Unmarshal(out.Output, &v) != nil || g.acceptSpatialReview(v) != nil {
				return errDesignNotAllowed
			}
		case "generate_image":
			var v struct {
				Images []model.AgentArtifactSummary `json:"images"`
			}
			if json.Unmarshal(out.Output, &v) != nil || len(v.Images) != 1 || g.acceptSpatialImage(v.Images[0].ArtifactID, in.ExecutionID) != nil {
				return errDesignNotAllowed
			}
		case "build_document":
			var doc struct {
				ID string `json:"document_no"`
			}
			if json.Unmarshal(out.Output, &doc) != nil || !model.IsAgentDocumentNo(doc.ID) || doc.ID == g.Document || g.Document != in.SpatialParent || s.Status != "publishing" || s.PendingDocument != "" {
				return errDesignNotAllowed
			}
			s.PendingDocument = doc.ID
		default:
			return errDesignNotAllowed
		}
		s.LastExecution = in.ExecutionID
		return nil
	})
}

// Match the image tool's presets against the owned pixels, never against
// model text. Allow at most the same 2% alignment slack as the patch renderer.
func spatialAspectRatio(data []byte) string {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return ""
	}
	for _, p := range [][2]int{{1, 1}, {16, 9}, {9, 16}, {4, 3}, {3, 4}, {21, 9}, {3, 2}, {2, 3}, {5, 4}, {4, 5}} {
		x, y := int64(cfg.Width)*int64(p[1]), int64(cfg.Height)*int64(p[0])
		if 100*max(x, y) <= 102*min(x, y) {
			return fmt.Sprintf("%d:%d", p[0], p[1])
		}
	}
	return ""
}
