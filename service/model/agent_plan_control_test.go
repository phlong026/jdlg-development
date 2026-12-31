package model

import (
	"bytes"
	"encoding/json"
	"image"
	"math"
	"testing"
)

func TestAgentPlanControlYawClipsOriginalRay(t *testing.T) {
	box := AgentImageRegion{X: 25, Y: 25, Width: 50, Height: 50}
	c := AgentPlanControl{Width: 100, Height: 100, FOV: 90, Blockers: [][2][2]int{}, Visible: [][2]int{}}
	for _, tc := range []struct {
		facing  string
		yaw     int
		origin  [2]int
		entry   image.Point
		bearing float64 // clockwise degrees relative to the positive page x axis
	}{
		{"a", 45000, [2]int{10, 90}, image.Pt(26, 74), -45},
		{"a", -45000, [2]int{90, 90}, image.Pt(74, 74), -135},
		{"b", 26565, [2]int{9, 32}, image.Pt(25, 40), 26.565},
		{"b", -26565, [2]int{9, 48}, image.Pt(25, 40), -26.565},
		{"c", 30000, [2]int{66, 5}, image.Pt(54, 25), 120},
		{"d", 30000, [2]int{90, 60}, image.Pt(74, 51), -150},
		{"b", 1, [2]int{50, 50}, image.Pt(50, 50), .001},
	} {
		c.Origin, c.Facing, c.YawMilli = tc.origin, tc.facing, tc.yaw
		bounds, start, d, ok := c.Project(box)
		bearing := math.Atan2(float64(d.Y), float64(d.X)) * 180 / math.Pi
		if !ok || bounds != image.Rect(25, 25, 75, 75) || start != tc.entry || math.Abs(bearing-tc.bearing) > .0001 {
			t.Errorf("%s %d from %v got %v %v %f° ok=%t", tc.facing, tc.yaw, tc.origin, bounds, start, bearing, ok)
		}
	}
	c.Facing = "b"
	for _, tc := range []struct {
		origin [2]int
		yaw    int
	}{
		{[2]int{5, 54}, 45000},   // only the last corner pixel
		{[2]int{5, 55}, 45000},   // misses the crop despite entering along x
		{[2]int{75, 40}, -45000}, // crossing behind the camera
		{[2]int{50, 50}, 45001}, {[2]int{50, 50}, -45001},
	} {
		c.Origin, c.YawMilli = tc.origin, tc.yaw
		if c.Valid(box) {
			t.Errorf("accepted invalid oblique ray %+v", tc)
		}
	}
}

func TestAgentPlanControlYawFrozenAndReplayBound(t *testing.T) {
	g := planControlGuard()
	g.PlanControl.YawMilli = -12500
	fields := map[string]json.RawMessage{}
	if err := g.freezeDesignGeometry(fields); err != nil || !bytes.Contains(fields["agent_plan_control"], []byte(`"yaw_milli":-12500`)) || g.checkDesignReplay(fields) != nil {
		t.Fatalf("lost camera yaw on replay: %v", err)
	}
	g.PlanControl.YawMilli++
	if g.checkDesignReplay(fields) != ErrAIDrawConflict {
		t.Fatal("changed camera yaw replayed")
	}
	raw := bytes.Replace(fields["agent_plan_control"], []byte("-12500"), []byte("0"), 1)
	var c AgentPlanControl
	if err := json.Unmarshal(raw, &c); err != nil || c.YawMilli != 0 || !c.Valid(*g.RoomCrop) {
		t.Fatalf("explicit zero yaw differs from old control: %v", err)
	}
	for _, value := range []string{"-45001", "45001", "null", "1.5"} {
		invalid := bytes.Replace(fields["agent_plan_control"], []byte("-12500"), []byte(value), 1)
		if json.Unmarshal(invalid, &c) == nil {
			t.Errorf("decoded invalid yaw %s", value)
		}
	}
}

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
