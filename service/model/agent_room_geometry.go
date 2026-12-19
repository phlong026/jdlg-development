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

// Restore only typed, server-owned geometry after stripping agent_* payload
// fields. A revision always sends the existing image before the plan.
func (g *AIDrawAgentGuard) freezeRoomGeometry(fields map[string]json.RawMessage) error {
	if g.RoomCrop == nil && g.RepairBox == nil {
		return nil
	}
	if g.RoomCrop == nil || !g.RoomCrop.Valid() || len(g.InternalReferences) != 1 || len(g.AttachmentIDs) != 0 {
		return ErrAIDrawInvalid
	}
	index := 0
	if g.SourceArtifactID != "" {
		index = 1
	}
	fields["agent_target_reference_index"], _ = json.Marshal(index)
	fields["agent_crop_box"], _ = json.Marshal(g.RoomCrop)
	if g.RepairBox != nil {
		if index != 1 || !g.RepairBox.Valid() || g.RepairBox.Width*g.RepairBox.Height > 5000 {
			return ErrAIDrawInvalid
		}
		fields["agent_repair_box"], _ = json.Marshal(g.RepairBox)
	}
	return nil
}

// Old rows may predate room cropping. Keep them reconcilable, but a saved
// geometry can never be replayed as a different target.
func (g *AIDrawAgentGuard) checkRoomReplay(fields map[string]json.RawMessage) error {
	expected := make(map[string]json.RawMessage)
	if err := g.freezeRoomGeometry(expected); err != nil {
		return err
	}
	for _, name := range []string{"agent_crop_box", "agent_repair_box"} {
		raw := fields[name]
		if len(raw) == 0 && name == "agent_crop_box" && g.RepairBox == nil {
			continue
		}
		if len(raw) == 0 && len(expected[name]) == 0 {
			continue
		}
		var actual, want AgentImageRegion
		if json.Unmarshal(raw, &actual) != nil || json.Unmarshal(expected[name], &want) != nil || actual != want {
			return ErrAIDrawConflict
		}
	}
	return nil
}
