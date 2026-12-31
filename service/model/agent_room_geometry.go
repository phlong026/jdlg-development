package model

import "encoding/json"

// AgentImageRegion uses percentages from the top left. The plan and the
// rendered image are different coordinate spaces and must never share a box.
type AgentImageRegion struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func (b AgentImageRegion) Valid() bool {
	return b.X >= 0 && b.Y >= 0 && b.Width > 0 && b.Height > 0 && b.X+b.Width <= 100 && b.Y+b.Height <= 100
}

// A revision always sends the existing image before the plan.
func (g *AIDrawAgentGuard) designReferenceIndex() (int, error) {
	if len(g.InternalReferences) != 1 || len(g.AttachmentIDs) != 0 {
		return 0, ErrAIDrawInvalid
	}
	if g.ManagedColorPlan {
		if g.RoomCrop != nil {
			return 0, ErrAIDrawInvalid
		}
	} else if g.RoomCrop == nil || !g.RoomCrop.Valid() {
		return 0, ErrAIDrawInvalid
	}
	if g.SourceArtifactID != "" {
		return 1, nil
	}
	return 0, nil
}

// Restore only typed, server-owned geometry after stripping agent_* payload fields.
func (g *AIDrawAgentGuard) freezeDesignGeometry(fields map[string]json.RawMessage) error {
	delete(fields, "agent_plan_control")
	if g.PlanControl != nil && !g.acceptsPlanControl(*g.PlanControl) {
		return ErrAIDrawInvalid
	}
	if g.RepairBox != nil && (g.ManagedColorPlan || g.RoomCrop == nil || g.SourceArtifactID == "" || !g.RepairBox.Valid() || g.RepairBox.Width*g.RepairBox.Height > 5000) {
		return ErrAIDrawInvalid
	}
	if !g.ManagedColorPlan && g.RoomCrop == nil {
		return nil
	}
	index, err := g.designReferenceIndex()
	if err != nil {
		return err
	}
	fields["agent_target_reference_index"], _ = json.Marshal(index)
	if g.ManagedColorPlan {
		// The runtime matched the target and its reference to the approved
		// task. Never forward caller-provided purpose, index or crop fields.
		fields["agent_target_kind"] = json.RawMessage(`"color_plan"`)
		fields["agent_purpose"] = json.RawMessage(`"color_plan"`)
	} else {
		crop, err := json.Marshal(g.RoomCrop)
		if err != nil {
			return ErrAIDrawInvalid
		}
		fields["agent_crop_box"] = crop
		if g.PlanControl != nil {
			fields["agent_plan_control"], err = json.Marshal(g.PlanControl)
			if err != nil {
				return ErrAIDrawInvalid
			}
		}
		if g.RepairBox != nil {
			fields["agent_repair_box"], err = json.Marshal(g.RepairBox)
			if err != nil {
				return ErrAIDrawInvalid
			}
		}
	}
	return nil
}

// A child created before design geometry was persisted still needs settlement.
// Its request digest and all input references are checked by aiDrawReplay.
func (g *AIDrawAgentGuard) checkDesignReplay(fields map[string]json.RawMessage) error {
	patch, hasPatch := fields["agent_repair_box"]
	if hasPatch != (g.RepairBox != nil) {
		return ErrAIDrawConflict
	}
	if hasPatch {
		var actual AgentImageRegion
		if g.ManagedColorPlan || g.SourceArtifactID == "" || !g.RepairBox.Valid() || g.RepairBox.Width*g.RepairBox.Height > 5000 ||
			json.Unmarshal(patch, &actual) != nil || actual != *g.RepairBox {
			return ErrAIDrawConflict
		}
	}
	crop, hasCrop := fields["agent_crop_box"]
	ref, indexed := fields["agent_target_reference_index"]
	kind, hasKind := fields["agent_target_kind"]
	purpose, hasPurpose := fields["agent_purpose"]
	control, hasControl := fields["agent_plan_control"]
	if g.checkPlanControlReplay(control, hasControl) != nil || hasControl && !hasCrop {
		return ErrAIDrawConflict
	}
	if !hasCrop && !indexed && !hasKind && !hasPurpose && !hasPatch {
		return nil
	}
	want, err := g.designReferenceIndex()
	var index *int
	if err != nil || json.Unmarshal(ref, &index) != nil || index == nil || *index != want {
		return ErrAIDrawConflict
	}
	if g.ManagedColorPlan {
		var k, p string
		if hasCrop || json.Unmarshal(kind, &k) != nil || k != "color_plan" ||
			json.Unmarshal(purpose, &p) != nil || p != "color_plan" {
			return ErrAIDrawConflict
		}
	} else {
		var actual AgentImageRegion
		if hasKind || hasPurpose || json.Unmarshal(crop, &actual) != nil || actual != *g.RoomCrop {
			return ErrAIDrawConflict
		}
	}
	return nil
}
