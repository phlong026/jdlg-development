package model

import (
	"context"
	"encoding/json"
	"math"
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

func TestAgentRoomCropReplayIsBoundToTheOriginalReference(t *testing.T) {
	g := AIDrawAgentGuard{InternalReferences: []AgentInternalObject{{}},
		RoomCrop: &AgentImageRegion{X: 10, Y: 12, Width: 40, Height: 16}}
	if err := g.checkDesignReplay(nil); err != nil {
		t.Fatalf("a pre-crop receipt must stay reconcilable: %v", err)
	}
	frozen := make(map[string]json.RawMessage)
	if err := g.freezeDesignGeometry(frozen); err != nil {
		t.Fatal(err)
	}
	if err := g.checkDesignReplay(frozen); err != nil {
		t.Fatalf("original binding: %v", err)
	}
	for _, test := range []struct{ key, value string }{
		{"agent_target_reference_index", "1"},
		{"agent_target_reference_index", "null"},
		{"agent_crop_box", `{"x":10,"y":12,"width":41,"height":16}`},
		{"agent_repair_box", `{"x":1,"y":2,"width":1,"height":1}`},
	} {
		old := frozen[test.key]
		frozen[test.key] = json.RawMessage(test.value)
		if err := g.checkDesignReplay(frozen); err != ErrAIDrawConflict {
			t.Errorf("accepted changed %s=%s: %v", test.key, test.value, err)
		}
		frozen[test.key] = old
	}
}

func TestAgentColorPlanDispatchPreservesOnlyOwnedBindings(t *testing.T) {
	g := AIDrawAgentGuard{ManagedColorPlan: true, InternalReferences: []AgentInternalObject{{}}, SourceArtifactID: "previous"}
	fields := map[string]json.RawMessage{}
	if err := g.freezeDesignGeometry(fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["agent_target_reference_index"]) != "1" || g.checkDesignReplay(fields) != nil {
		t.Fatal("revision must use the plan after the existing image")
	}
	for _, test := range []struct{ key, value string }{
		{"agent_target_reference_index", "0"},
		{"agent_target_reference_index", "null"},
		{"agent_purpose", `"room_render"`},
		{"agent_target_kind", `"free"`},
		{"agent_target_kind", `null`},
		{"agent_crop_box", `{}`},
		{"agent_repair_box", `{}`},
	} {
		changed := map[string]json.RawMessage{}
		for key, value := range fields {
			changed[key] = value
		}
		changed[test.key] = json.RawMessage(test.value)
		if g.checkDesignReplay(changed) != ErrAIDrawConflict {
			t.Errorf("accepted invalid plan field %s", test.key)
		}
		delete(changed, test.key)
		if _, required := fields[test.key]; required && g.checkDesignReplay(changed) != ErrAIDrawConflict {
			t.Errorf("accepted an incomplete plan without %s", test.key)
		}
	}
	if g.checkDesignReplay(nil) != nil {
		t.Fatal("missing all geometry is valid for legacy receipts")
	}
	g.RoomCrop = &AgentImageRegion{Width: 10, Height: 20}
	if g.freezeDesignGeometry(fields) != ErrAIDrawInvalid {
		t.Fatal("a managed color plan cannot also be a room crop")
	}
}

func TestAgentRoomCropRejectsNonFiniteGeometry(t *testing.T) {
	for _, bad := range []float64{math.NaN(), math.Inf(-1), math.Inf(1)} {
		for _, box := range []AgentImageRegion{{bad, 0, 1, 1}, {0, bad, 1, 1}, {0, 0, bad, 1}, {0, 0, 1, bad}} {
			g := AIDrawAgentGuard{RoomCrop: &box, InternalReferences: []AgentInternalObject{{}}}
			if box.Valid() || g.freezeDesignGeometry(map[string]json.RawMessage{}) != ErrAIDrawInvalid {
				t.Fatalf("accepted invalid crop: %+v", box)
			}
		}
	}
}

func TestAgentColorPlanMySQLRejectsUntrustedDispatchGeometry(t *testing.T) {
	db := agentDrawTestDB(t, true)
	g := agentDrawFixtureGuard(t, db, 1)
	hash := strings.Repeat("7", 64)
	g.InternalReferences = []AgentInternalObject{{ObjectKey: AgentInternalObjectKey(1, g.ConversationID, hash, "image/png"), MIMEType: "image/png", SHA256: hash, Size: 512}}
	g.ManagedColorPlan = true
	store := NewAIDrawStore(db)
	calls := 0
	freeze := func(AIPricing) (AIDrawFrozen, error) {
		calls++
		return AIDrawFrozen{PayloadJSON: `{"prompt":"plan","agent_purpose":"room_render","agent_target_kind":"free","agent_target_reference_index":5,"agent_crop_box":{"x":1},"agent_repair_box":{"height":100}}`, GenerateCount: 1}, nil
	}
	first, err := store.Create(t.Context(), agentDrawFixtureInput(g), freeze)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := aiDrawJSONMap(first.RequestPayload)
	if err != nil || string(fields["agent_purpose"]) != `"color_plan"` || string(fields["agent_target_kind"]) != `"color_plan"` ||
		string(fields["agent_target_reference_index"]) != "0" || fields["agent_crop_box"] != nil || fields["agent_repair_box"] != nil {
		t.Fatal("stored untrusted geometry or lost the owned reference")
	}
	repeated, err := store.Create(t.Context(), agentDrawFixtureInput(g), freeze)
	if err != nil || repeated.ID != first.ID || calls != 1 {
		t.Fatalf("same plan was not replayed: %v, freezes=%d", err, calls)
	}
	g.ManagedColorPlan = false
	if _, err = store.Create(t.Context(), agentDrawFixtureInput(g), freeze); err != ErrAIDrawConflict || calls != 1 {
		t.Fatalf("replayed a managed plan without its binding: %v, freezes=%d", err, calls)
	}
}

func TestAgentRepairBoxBoundToOriginalRendering(t *testing.T) {
	g := AIDrawAgentGuard{
		InternalReferences: []AgentInternalObject{{}}, SourceArtifactID: "art_existing",
		RoomCrop:  &AgentImageRegion{X: 20, Y: 15, Width: 25, Height: 15},
		RepairBox: &AgentImageRegion{X: 10, Y: 12, Width: 40, Height: 16},
	}
	frozen := make(map[string]json.RawMessage)
	if err := g.freezeDesignGeometry(frozen); err != nil || len(frozen["agent_repair_box"]) == 0 {
		t.Fatalf("missing repair bounds: %v", err)
	}
	if err := g.checkDesignReplay(frozen); err != nil {
		t.Fatal(err)
	}
	g.RepairBox.X++
	if g.checkDesignReplay(frozen) != ErrAIDrawConflict || g.checkDesignReplay(nil) != ErrAIDrawConflict {
		t.Fatal("a different or unrecorded repair must not reuse this receipt")
	}
	g.RepairBox.X--
	g.SourceArtifactID = ""
	if g.freezeDesignGeometry(frozen) != ErrAIDrawInvalid {
		t.Fatal("a patch requires an existing rendering")
	}
	g.SourceArtifactID = "art_existing"
	g.RoomCrop, g.ManagedColorPlan = nil, true
	if g.freezeDesignGeometry(frozen) != ErrAIDrawInvalid {
		t.Fatal("a room patch cannot be used for a color plan")
	}
}
