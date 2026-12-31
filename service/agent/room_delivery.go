package agent

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"service/model"
)

// Room selection uses the original plan ID. Only an explicit quote can
// introduce view IDs, each independently approved, billed and reconciled.
func deliveryID(id string) bool {
	root, frame, multi := strings.Cut(id, "V")
	return designSelectionID(root) && (!multi || strings.Contains(root, "R") && oneOf(frame, "1", "2", "3"))
}

func (r RoomPreflightReport) targetID(index int) string {
	if r.Control.Mode == "joint" {
		return r.ID + "V" + strconv.Itoa(index+1)
	}
	return r.ID
}

func (t DesignTarget) roomID() string {
	root, _, _ := strings.Cut(t.ID, "V")
	return root
}
func (t DesignTarget) viewLabel() string {
	return fmt.Sprintf("（镜头 %d/%d）", t.ViewIndex, t.ViewCount)
}
func (t DesignTarget) baseLabel() string {
	if t.ViewCount == 0 {
		return t.Label
	}
	return strings.TrimSuffix(t.Label, t.viewLabel())
}
func (t DesignTarget) validView() bool {
	if t.ViewCount == 0 {
		return t.ViewIndex == 0 && !strings.Contains(t.ID, "V")
	}
	return t.Kind == "room_render" && t.ViewCount >= 2 && t.ViewCount <= 3 && t.ViewIndex >= 1 && t.ViewIndex <= t.ViewCount &&
		t.ID == t.roomID()+"V"+strconv.Itoa(t.ViewIndex) && strings.HasSuffix(t.Label, t.viewLabel()) &&
		t.Structure != nil && t.ViewKey != "" && t.Question == ""
}

// Never publish a truncated, reordered or duplicated set as a whole room.
func (g *designGoal) validViews() bool {
	for i := 0; i < len(g.Items); {
		first := g.Items[i]
		if !first.validView() {
			return false
		}
		if first.ViewCount == 0 {
			i++
			continue
		}
		if first.ViewIndex != 1 || i+first.ViewCount > len(g.Items) || first.RoomBox == nil {
			return false
		}
		for j := 1; j < first.ViewCount; j++ {
			t := g.Items[i+j]
			if !t.validView() || t.ViewIndex != j+1 || t.ViewCount != first.ViewCount || t.roomID() != first.roomID() || t.baseLabel() != first.baseLabel() ||
				t.ViewKey != first.ViewKey || t.Source != first.Source || t.RoomBox == nil || *t.RoomBox != *first.RoomBox || t.InputHash != first.InputHash {
				return false
			}
		}
		i += first.ViewCount
	}
	return true
}

func (gate *RoomPreflightGate) viewKey(r RoomPreflightReport) string {
	binding := []any{r.ID, r.LabelSHA256, r.PlanID, r.PageSHA256, r.Box, r.Control}
	if gate.scene != nil {
		binding = append(binding, gate.scene.Digest, gate.scene.PayloadHash, gate.holds[r.ID])
		if gate.scene.Documents != nil {
			binding = append(binding, gate.scene.Documents)
		}
	}
	for _, record := range gate.evidence {
		if record.ID == r.ID {
			binding = append(binding, record)
		}
	}
	raw, _ := json.Marshal(binding)
	return bookHash(raw)
}

func (v structureView) snapshot() *structureView {
	v.Guidance = "" // The prompt is recomputed from the trusted snapshot on claim.
	v.Camera.Targets = slices.Clone(v.Camera.Targets)
	v.Polygon = slices.Clone(v.Polygon)
	v.Origins = slices.Clone(v.Origins)
	v.Shared = slices.Clone(v.Shared)
	v.MustShow = slices.Clone(v.MustShow)
	v.Reference.Visible = slices.Clone(v.Reference.Visible)
	v.Reference.Blockers = slices.Clone(v.Reference.Blockers)
	return &v
}

func (gate *RoomPreflightGate) sourceReport(run model.AgentRun, s *model.AgentTaskState, g *designGoal, t DesignTarget) (RoomPreflightReport, bool) {
	r, ok := gate.reports[t.roomID()]
	document := ""
	if gate.scene != nil && gate.scene.Documents != nil {
		key, _, _ := strings.Cut(r.PlanID, "P")
		document = gate.scene.Documents[key]
		if !evidenceDigest(document) {
			return r, false
		}
	}
	ref := g.PageAssets[t.pageKey()]
	item, valid := designQueryItem(g, t)
	return r, ok && run.UserID == gate.userID && run.ConversationID == gate.conversationID && r.PlanRevision == g.PlanRevision &&
		r.LabelSHA256 == bookHash([]byte(t.baseLabel())) && g.Version == gate.designVersion && slices.Equal(g.Sources, gate.sources) &&
		valid && item.Box != nil && r.PlanID == item.PlanID && r.PageSHA256 == ref.SHA256 && samePreflightBox(r.Box, *item.Box) &&
		model.ValidateAgentInternalObject(ref, run.UserID, run.ConversationID) == nil && s != nil && len(s.Plan) > 0 && spatialSourceDocumentMatches(g, s, t, ref, document)
}

// A legacy single-image grant must never expand into two paid requests.
// Already claimed items retain their exact evidence, even on a later turn.
func (gate *RoomPreflightGate) prepareDelivery(run model.AgentRun, s *model.AgentTaskState, g *designGoal) string {
	if !g.usesRoomGate() || g.Document != "" || g.BatchRun == run.ID && g.Quote.ApprovedRun != 0 {
		return ""
	}
	if !g.validViews() {
		return "分镜清单不完整，请重新核对房间与图纸版本。"
	}
	const outdated = "房间结构资料与当前方案不一致，请重新核对图纸版本和房间范围。"
	if g.RoomWorkflowRequired {
		if len(g.roomPages()) == 0 {
			return ""
		}
		if gate == nil {
			return missingRoomWorkflow
		}
		if gate.scene == nil || gate.conversationID != run.ConversationID {
			return outdated
		}
	}
	if gate == nil || gate.conversationID != run.ConversationID {
		for _, t := range g.Items {
			if t.ViewKey != "" && t.ExecutionID == "" && t.ArtifactID == "" {
				return outdated
			}
		}
		return ""
	}
	if len(gate.reports) == 0 {
		return outdated
	}
	if !g.RoomChecks || !g.Intent.PreserveStructure {
		for _, r := range gate.reports {
			if r.Control != nil {
				return "房间结构复核需要保留原结构，并使用支持读图的模型和空间核验工具。"
			}
		}
		return ""
	}
	var items []DesignTarget
	changed := false
	next := 0
	for i, t := range g.Items {
		if i < next {
			continue
		}
		if t.Kind != "room_render" || t.ExecutionID != "" || t.ArtifactID != "" {
			items = append(items, t)
			continue
		}
		r, ok := gate.sourceReport(run, s, g, t)
		if !ok {
			if g.RoomWorkflowRequired || t.ViewKey != "" || r.Control != nil {
				return outdated
			}
			for _, known := range gate.reports {
				if known.Control != nil {
					return outdated
				}
			}
		}
		if t.ViewCount != 0 && (r.Control == nil || gate.viewKey(r) != t.ViewKey) {
			// A new packet can re-plan only a completely untouched set. The
			// physical room, its label and original crop remain the selection.
			if !g.RoomWorkflowRequired || r.Control == nil || t.ViewIndex != 1 ||
				slices.ContainsFunc(g.Items[i:i+t.ViewCount], func(v DesignTarget) bool {
					return v.ExecutionID != "" || v.ArtifactID != "" || v.RunID != 0 || v.Revision != 0
				}) {
				return outdated
			}
			next = i + t.ViewCount
			t.ID, t.Label = t.roomID(), t.baseLabel()
			t.ViewCount, t.ViewIndex = 0, 0
		}
		if r.Control == nil {
			items = append(items, t)
			continue
		}
		key := gate.viewKey(r)
		if key == t.ViewKey && (t.Structure != nil || t.Question != "") {
			items = append(items, t)
			continue
		}
		changed = true
		t.ViewKey, t.Structure, t.Question = key, nil, ""
		if q, asked := gate.clarification(r.ID); asked {
			t.Question = q.Question
			items = append(items, t)
			continue
		}
		for j, v := range r.Control.Views {
			frame := t
			frame.Structure = v.snapshot()
			if r.Control.Mode == "joint" {
				frame.ViewIndex, frame.ViewCount = j+1, len(r.Control.Views)
				frame.ID = r.targetID(j)
				frame.Label += frame.viewLabel()
			}
			items = append(items, frame)
		}
	}
	if limit := g.Intent.ExpectedCount; g.RoomWorkflowRequired && !designPDF(g.Intent) && limit != nil {
		var billable int64
		for _, item := range items {
			if item.Question == "" {
				billable++
			}
		}
		if billable > *limit {
			return fmt.Sprintf("房间结构需要分镜，核实后共需 %d 张，超出本次指定的 %d 张。请调整镜头范围并重新确认。", billable, *limit)
		}
	}
	if !changed {
		return ""
	}
	if note := g.capacityNote(items); note != "" {
		return note
	}
	g.Items = items
	return ""
}

// Resolve the approved view again under the same task lock as the child
// claim. The full room report still says review for a multi-frame plan.
func (gate *RoomPreflightGate) forTarget(r RoomPreflightReport, t DesignTarget) (RoomPreflightReport, bool) {
	// New controls require a new quote, even if the original room still
	// needs only one picture. Old accepted children retain their receipt.
	if gate.holds[r.ID] != "" || r.Control != nil && (t.ViewKey == "" || t.Structure == nil) {
		return r, false
	}
	if !t.validView() || t.Question != "" || t.ViewKey != "" && t.ViewKey != gate.viewKey(r) {
		return r, false
	}
	if t.ViewCount != 0 {
		if r.Control == nil || r.Control.Mode != "joint" || t.ViewCount != len(r.Control.Views) {
			return r, false
		}
		v := r.Control.Views[t.ViewIndex-1]
		if !reflect.DeepEqual(t.Structure, v.snapshot()) {
			return r, false
		}
		r.Status, r.Guidance, r.Camera, r.facing = "ready", v.Guidance, &v.Camera, v.Camera.Facing
	} else if t.ViewKey != "" || t.Structure != nil {
		if r.Control == nil || r.Control.Mode != "single" || len(r.Control.Views) != 1 || !reflect.DeepEqual(t.Structure, r.Control.Views[0].snapshot()) {
			return r, false
		}
	}
	return r, r.Status == "ready" && strings.TrimSpace(r.Guidance) != ""
}

func (g *designGoal) deliveryNotes() string {
	joint := jointRoomReviews(g.Items)
	var notes []string
	for _, t := range g.Items {
		if t.Question != "" {
			notes = append(notes, t.Label+" "+t.Question)
		}
		if status := joint[t.roomID()]; t.ViewIndex <= 1 && status.blocked() && t.ArtifactID != "" {
			notes = append(notes, t.baseLabel()+" 联合待核。"+status.Notes[0])
		}
		if t.ViewIndex == 1 {
			complete, checked := 0, 0
			for _, v := range g.Items {
				if v.roomID() == t.roomID() && v.ArtifactID != "" {
					complete++
					if r := v.currentInspection(); r != nil && r.Verdict == SpatialPass {
						checked++
					}
				}
			}
			notes = append(notes, fmt.Sprintf("%s 多镜头按张计价，已出图 %d/%d，单镜复核通过 %d/%d。", t.baseLabel(), complete, t.ViewCount, checked, t.ViewCount))
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return "\n" + strings.Join(notes, "\n")
}

// Scope changes select physical rooms. Reattach the complete existing set
// before comparing versions so a second selection cannot lose a paid view.
func (g *designGoal) keepViews(selected []DesignTarget) []DesignTarget {
	prior := map[string][]DesignTarget{}
	for _, t := range g.Items {
		if t.ViewCount > 0 {
			prior[t.roomID()] = append(prior[t.roomID()], t)
		}
	}
	if len(prior) == 0 {
		return selected
	}
	var result []DesignTarget
	for _, t := range selected {
		old := prior[t.ID]
		if len(old) > 0 && old[0].InputHash == t.InputHash {
			result = append(result, old...)
		} else {
			result = append(result, t)
		}
	}
	return result
}

func (g *designGoal) requiresStructureReview() bool {
	for _, t := range g.Items {
		if t.Structure != nil && t.ArtifactID == "" && t.ExecutionID == "" && (containsDesignID(g.BatchTargets, t.ID) || g.FullBatch != nil && containsDesignID(g.FullBatch.Targets, t.ID)) {
			return true
		}
	}
	return false
}

func (x *runProcessorExecution) canInspectStructure() bool {
	if !x.state.RoomChecks || !x.state.Selection.Supports("image_input") || x.p.tools == nil {
		return false
	}
	return slices.ContainsFunc(x.p.tools.Definitions(), func(t ToolDefinition) bool { return t.Name == "review_space" })
}
