package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRoomCropSurvivesAgentBilling(t *testing.T) {
	db := agentDrawTestDB(t, true)
	g := agentDrawFixtureGuard(t, db, 1)
	hash := strings.Repeat("8", 64)
	g.InternalReferences = []AgentInternalObject{{ObjectKey: AgentInternalObjectKey(1, g.ConversationID, hash, "image/png"), MIMEType: "image/png", SHA256: hash, Size: 512}}
	g.RoomCrop = &AgentImageRegion{X: 39.1, Y: 18.5, Width: 9.6, Height: 18.6}
	m := NewAIDrawStore(db)
	freeze := func(AIPricing) (AIDrawFrozen, error) {
		return AIDrawFrozen{PayloadJSON: `{"prompt":"室内","agent_crop_box":{"x":0,"width":100},"agent_repair_box":{"height":100},"agent_target_reference_index":5}`, GenerateCount: 1}, nil
	}
	a, err := m.Create(context.Background(), agentDrawFixtureInput(g), freeze)
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Box   AgentImageRegion  `json:"agent_crop_box"`
		Index *int              `json:"agent_target_reference_index"`
		Patch *AgentImageRegion `json:"agent_repair_box"`
	}
	if json.Unmarshal([]byte(a.RequestPayload), &r) != nil || r.Index == nil || *r.Index != 0 || r.Box != *g.RoomCrop || r.Patch != nil {
		t.Fatalf("lost owned room geometry or accepted arbitrary geometry: %+v", r)
	}
	g.RoomCrop.Width = 100
	if _, err = m.Create(context.Background(), agentDrawFixtureInput(g), freeze); err == nil {
		t.Error("accepted out of bounds room crop")
	}
}
