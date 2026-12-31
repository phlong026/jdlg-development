package model

import (
	"encoding/json"
	"testing"
)

func TestAgentPlanControlReplayRejectsDamagedGeometry(t *testing.T) {
	g := AIDrawAgentGuard{InternalReferences: []AgentInternalObject{{}}, RoomCrop: &AgentImageRegion{X: 25.5, Y: 24.75, Width: 50, Height: 50}}
	fields := map[string]json.RawMessage{}
	if err := g.freezeDesignGeometry(fields); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		"null",
		`{"width":101,"height":81,"origin":[36,45],"facing":"a","fov":90,"blockers":[],"visible":[[76,32]]}`,
		`{"width":101,"height":81,"origin":[36,45,20],"facing":"b","fov":90,"blockers":[],"visible":[]}`,
		`{"width":101,"height":81,"origin":[36,45],"facing":"a","facing":"b","fov":90,"blockers":[],"visible":[]}`,
	} {
		fields["agent_plan_control"] = json.RawMessage(raw)
		if err := g.checkDesignReplay(fields); err != ErrAIDrawConflict {
			t.Errorf("accepted malformed frozen control %s: %v", raw, err)
		}
	}
}

func planControlGuard() AIDrawAgentGuard {
	return AIDrawAgentGuard{
		InternalReferences: []AgentInternalObject{{}},
		RoomCrop:           &AgentImageRegion{X: 25.5, Y: 24.75, Width: 50, Height: 50},
		PlanControl: &AgentPlanControl{Width: 101, Height: 81, Origin: [2]int{36, 45}, Facing: "b", FOV: 90,
			Blockers: [][2][2]int{{{54, 0}, {54, 80}}}, Visible: [][2]int{{65, 32}}},
	}
}

func TestAgentPlanControlFreezesServerOnlyFirstDraw(t *testing.T) {
	g := planControlGuard()
	fields := map[string]json.RawMessage{"agent_plan_control": json.RawMessage(`{"fov":40}`)}
	if err := g.freezeDesignGeometry(fields); err != nil || g.checkDesignReplay(fields) != nil {
		t.Fatalf("could not replay original control: %v", err)
	}
	if got := string(fields["agent_plan_control"]); got != `{"width":101,"height":81,"origin":[36,45],"facing":"b","fov":90,"blockers":[[[54,0],[54,80]]],"visible":[[65,32]]}` {
		t.Fatalf("incorrect frozen geometry: %s", got)
	}
	g.PlanControl.Blockers[0][0][0]++
	if g.checkDesignReplay(fields) != ErrAIDrawConflict || g.checkDesignReplay(nil) != ErrAIDrawConflict {
		t.Fatal("changed or missing control matched a guard")
	}
	g.PlanControl = nil
	if g.checkDesignReplay(fields) != nil || g.checkDesignReplay(nil) != nil {
		t.Fatal("reconciliation without a current guard lost the original binding")
	}
	if err := g.freezeDesignGeometry(fields); err != nil || fields["agent_plan_control"] != nil {
		t.Fatal("accepted injected control on a request without a guard")
	}
	if err := json.Unmarshal([]byte(`{"PlanControl":{},"agent_plan_control":{}}`), &g); err != nil || g.PlanControl != nil {
		t.Fatal("caller supplied the guard")
	}
	for _, mutate := range []func(*AIDrawAgentGuard){
		func(g *AIDrawAgentGuard) { g.RoomCrop = nil },
		func(g *AIDrawAgentGuard) { g.SourceArtifactID = "existing" },
		func(g *AIDrawAgentGuard) { g.ManagedColorPlan = true; g.RoomCrop = nil },
		func(g *AIDrawAgentGuard) { g.AttachmentIDs = []string{"upload"} },
		func(g *AIDrawAgentGuard) { g.RepairBox = g.RoomCrop },
		func(g *AIDrawAgentGuard) { g.InternalReferences = nil },
	} {
		g := planControlGuard()
		mutate(&g)
		if g.freezeDesignGeometry(map[string]json.RawMessage{}) != ErrAIDrawInvalid {
			t.Fatalf("accepted invalid first-draw control: %+v", g)
		}
	}
}

func TestAgentPlanControlPixelAndCropLimits(t *testing.T) {
	g := planControlGuard()
	box := *g.RoomCrop
	for _, tc := range []struct {
		p      [2]int
		facing string
		ok     bool
	}{
		{[2]int{25, 60}, "a", true}, {[2]int{75, 80}, "a", true}, {[2]int{75, 80}, "c", false},
		{[2]int{24, 60}, "a", false}, {[2]int{76, 60}, "a", false}, {[2]int{25, 81}, "a", false},
		{[2]int{75, 45}, "b", false}, {[2]int{25, 20}, "a", false},
		{[2]int{0, 20}, "b", true}, {[2]int{76, 59}, "d", true}, {[2]int{75, 0}, "c", true},
	} {
		c := *g.PlanControl
		c.Origin, c.Facing = tc.p, tc.facing
		if c.Valid(box) != tc.ok {
			t.Errorf("origin %v facing %q, want %t", tc.p, tc.facing, tc.ok)
		}
	}
	for _, mutate := range []func(*AgentPlanControl){
		func(c *AgentPlanControl) { c.Width = 8193 }, func(c *AgentPlanControl) { c.Height = 0 },
		func(c *AgentPlanControl) { c.Width = 8000; c.Height = 5000 }, func(c *AgentPlanControl) { c.Facing = "上" },
		func(c *AgentPlanControl) { c.FOV = 0 }, func(c *AgentPlanControl) { c.FOV = 180 },
		func(c *AgentPlanControl) { c.Blockers = nil }, func(c *AgentPlanControl) { c.Visible = nil },
		func(c *AgentPlanControl) {
			c.Visible = make([][2]int, 33)
			for i := range c.Visible {
				c.Visible[i] = [2]int{70, 40}
			}
		},
		func(c *AgentPlanControl) { c.Blockers[0][1] = c.Blockers[0][0] },
		func(c *AgentPlanControl) { c.Blockers[0][1][1] = 81 },
		func(c *AgentPlanControl) { c.Visible[0][0] = 76 }, func(c *AgentPlanControl) { c.Visible[0][1] = 60 },
	} {
		g := planControlGuard()
		mutate(g.PlanControl)
		if g.PlanControl.Valid(box) || g.freezeDesignGeometry(map[string]json.RawMessage{}) != ErrAIDrawInvalid {
			t.Fatalf("accepted %+v", g.PlanControl)
		}
	}
}
