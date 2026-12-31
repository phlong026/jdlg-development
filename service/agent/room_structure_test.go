package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"service/model"
)

func withStructureFixture(room, facts string) string {
	return strings.TrimSuffix(room, "}") + `,"structure":{"width":200,"height":200,"detail":` + facts + `,"survey2":` + facts + `}}`
}
func TestRoomStructureAddsServerControlOnlyWhenEnabled(t *testing.T) {
	room := withRoomCamera(strings.Replace(preflightExample, `"x":0,"y":0.2,"width":0.3,"height":0.4`, `"x":0,"y":0,"width":0.75,"height":0.75`, 1), strings.Replace(cameraExample, `"fov"`, `"blockers":[],"fov"`, 1))
	plain := runRoomPreflight(t, room)[0]
	enhanced := runRoomPreflight(t, withStructureFixture(room, "{}"))[0]
	if plain.Status != "ready" || enhanced.Status != "ready" || plain.Guidance != enhanced.Guidance ||
		strings.Contains(string(mustJSON(t, plain)), `"control"`) || !strings.Contains(string(mustJSON(t, enhanced)), `"mode":"single"`) {
		t.Fatal(plain, enhanced)
	}
	for _, bad := range []string{`{"partitions":[[[10,10],[100,10]]]}`, `{"verdict":"ready"}`, `{"enclosure":"invented"}`, `{"band":[0,10,1,201]}`, `{"clear_zones":[[50,10,49,61]]}`, `{"partitions":[[[0,5],[0,5]]]}`} {
		if rows, err := CheckRoomPreflight(context.Background(), []byte("["+withStructureFixture(room, bad)+"]")); err == nil || rows != nil {
			t.Fatal(bad)
		}
	}
}
func TestRoomStructureJointNeedsVerifiedFloor(t *testing.T) {
	r := preflightRoom{}
	if err := json.Unmarshal([]byte(preflightExample), &r); err != nil {
		t.Fatal(err)
	}
	r.Box = analyzePlanBox{Width: 0.8, Height: 0.8}
	r.Facing = "a"
	r.Plan = roomLayout{Walls: []string{"solid", "solid", "open", "solid"}, Anchors: []roomAnchor{{"toilet", "a", 1, "start"}, {"shower", "a", 1, "end"}}}
	r.Shot = roomLayout{Walls: r.Plan.Walls, Anchors: []roomAnchor{{"toilet", "front", 1, "start"}, {"shower", "front", 1, "end"}}}
	r.Camera = &roomCamera{Polygon: []cameraPoint{{10, 10}, {140, 10}, {140, 140}, {10, 140}}, Origins: []cameraPoint{{50, 120}}, Blockers: &[][2]cameraPoint{{{75, 10}, {75, 85}}, {{10, 90}, {140, 90}}}, FOV: 90, Targets: []roomCameraTarget{{"toilet", "a", cameraPoint{35, 25}, true}, {"shower", "a", cameraPoint{110, 25}, true}}}
	facts := `{"clear_zones":[[20,45,55,78],[85,46,125,80]],"partitions":[[[75,10],[75,85]],[[10,90],[140,90]]],"screen":"unknown"}`
	raw := withStructureFixture(string(mustJSON(t, r)), facts)
	for _, tc := range []struct{ from, to, mode string }{{"", "", "joint"}, {"75,85", "75,60", "hold"}, {"85,46,125,80", "85,95,125,112", "hold"}, {"20,45,55,78", "20,45,85,99", "hold"}, {`"screen":"unknown"`, `"screen":"unknown","band":[20,45,55,78]`, "hold"}} {
		v := runRoomPreflight(t, strings.Replace(raw, tc.from, tc.to, 1))[0]
		if v.Status != "review" || v.Guidance != "" || !strings.Contains(string(mustJSON(t, v)), `"mode":"`+tc.mode+`"`) {
			t.Fatal(tc, v)
		}
	}
}

func TestRoomStructureCounterIsNotAnEnclosure(t *testing.T) {
	var r preflightRoom
	if err := json.Unmarshal([]byte(preflightExample), &r); err != nil {
		t.Fatal(err)
	}
	r.Box = analyzePlanBox{Width: 0.8, Height: 0.8}
	r.Facing = "a"
	r.Plan = roomLayout{Walls: []string{"railing", "solid", "open", "solid"}, Anchors: []roomAnchor{{"washer", "a", 1, "start"}, {"dryer", "a", 1, "start"}, {"sink", "a", 1, "end"}}}
	r.Shot = roomLayout{Walls: r.Plan.Walls, Anchors: []roomAnchor{{"washer", "front", 1, "start"}, {"dryer", "front", 1, "start"}, {"sink", "front", 1, "end"}}}
	order := [][]string{{"washer", "dryer"}, {"sink"}}
	r.Orders = []roomWallOrder{{Wall: "a", Layout: order, Verify: order}}
	r.Camera = &roomCamera{Polygon: []cameraPoint{{10, 10}, {140, 10}, {140, 140}, {10, 140}}, Origins: []cameraPoint{{75, 120}}, Blockers: &[][2]cameraPoint{}, FOV: 90, Targets: []roomCameraTarget{{"washer", "a", cameraPoint{40, 25}, true}, {"dryer", "a", cameraPoint{40, 25}, false}, {"sink", "a", cameraPoint{110, 25}, true}}}
	const facts = `{"band":[10,10,140,45],"split_x":70,"pair":"shared","sink_side":"right","enclosure":"unknown"}`
	for _, tc := range []struct {
		from, to, mode string
		count          int
	}{
		{"", "", "detail", 1},
		{`"enclosure":"unknown"`, `"enclosure":"railing","support":"floor"`, "single", 2},
		{`"enclosure":"unknown"`, `"enclosure":"railing","support":"floor"`, "detail", 1},
		{`"enclosure":"unknown"`, `"enclosure":"railing","support":"wall"`, "hold", 2},
		{`"enclosure":"unknown"`, `"enclosure":"solid"`, "hold", 2},
		{`"split_x":70`, `"split_x":30`, "hold", 2},
		{`"sink_side":"right"`, `"sink_side":"left"`, "hold", 2},
		{`"pair":"shared"`, `"pair":"separate"`, "hold", 1},
		{"140,45", "140,120", "hold", 2},
		{`"enclosure":"unknown"`, `"clear_zones":[[15,15,100,35]],"enclosure":"railing","support":"floor"`, "hold", 2},
		{`"enclosure":"unknown"`, `"partitions":[[[15,80],[135,80]]],"enclosure":"railing","support":"floor"`, "hold", 2},
	} {
		raw := strings.Replace(withStructureFixture(string(mustJSON(t, r)), facts), tc.from, tc.to, tc.count)
		v := runRoomPreflight(t, raw)[0]
		if v.Control.Mode != tc.mode || (v.Guidance != "") != (tc.mode == "single") || (v.Status == "ready") != (tc.mode == "single") {
			t.Errorf("%+v: %+v", tc, v)
		}
		if tc.mode == "detail" && strings.Contains(v.Control.Views[0].Guidance, "室外护栏") {
			t.Error("unproven enclosure")
		}
	}
	// The worktop crosses the return even though neither appliance is in it.
	r.Camera.Polygon = []cameraPoint{{10, 10}, {140, 10}, {140, 140}, {22, 140}, {22, 20}, {18, 20}, {18, 140}, {10, 140}}
	annotated := strings.Replace(facts, `"enclosure":"unknown"`, `"enclosure":"railing","support":"floor"`, 1)
	if v := runRoomPreflight(t, withStructureFixture(string(mustJSON(t, r)), annotated))[0]; v.Control.Mode != "hold" || v.Status == "ready" {
		t.Fatal("worktop crosses recess", v)
	}

}

func TestRoomStructureFilterCropsBeforeCoverage(t *testing.T) {
	var r preflightRoom
	if err := json.Unmarshal([]byte(preflightExample), &r); err != nil {
		t.Fatal(err)
	}
	r.Facing = "a"
	r.Box = analyzePlanBox{X: .2, Width: .5, Height: .7}
	r.Plan = roomLayout{Walls: []string{"solid", "solid", "open", "solid"}, Anchors: []roomAnchor{{"bed", "a", 1, ""}}}
	r.Shot = roomLayout{Walls: r.Plan.Walls, Anchors: []roomAnchor{{"bed", "front", 1, ""}}}
	r.Camera = &roomCamera{Polygon: []cameraPoint{{0, 0}, {130, 0}, {130, 130}, {0, 130}}, Origins: []cameraPoint{{80, 120}}, Blockers: &[][2]cameraPoint{{{0, 100}, {130, 100}}}, FOV: 90, Targets: []roomCameraTarget{{"bed", "a", cameraPoint{60, 10}, true}}}
	for _, zones := range []string{"[[10,75,30,95],[50,75,70,95]]", "[[50,75,70,95],[10,75,30,95]]"} {
		facts := `{"clear_zones":` + zones + `,"partitions":[[[0,100],[130,100]]],"screen":"unknown"}`
		v := runRoomPreflight(t, withStructureFixture(string(mustJSON(t, r)), facts))[0]
		if v.Status != "ready" || v.Camera.Origin != (cameraPoint{60, 85}) {
			t.Error(v.Status, v.Camera)
		}
	}
}

func TestRoomStructureControlledTask(t *testing.T) {
	for _, mode := range []string{"valid", "no_preservation", "cropped_out", "existing_child"} {
		t.Run(mode, func(t *testing.T) {
			ref := imageToolInternalRef(7, 3, 41)
			var args map[string]any
			if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
				t.Fatal(err)
			}
			args["generation_mode"], args["purpose"], args["step_name"], args["internal_references"] = "image_to_image", "room_render", "D1P1R1", []any{ref}
			in := imageToolTestInvocation()
			in.Assets = ownedAssetsFake{}
			c := &model.AgentPlanControl{Width: 400, Height: 360, Origin: [2]int{180, 180}, FOV: 90, Facing: "a", Blockers: [][2][2]int{}, Visible: [][2]int{{150, 80}}}
			in.DesignTarget = &DesignTarget{ID: "D1P1R1", Kind: "room_render", Label: "卧室", Reference: ref, UnitStones: 9, Box: analyzePlanBox{Width: 100, Height: 100}, roomGuidanceRequired: true, roomGuidance: "锁定平面布局", planControl: c}
			draw := &imageToolDrawFake{}
			runtime := NewImageToolRuntime(draw, &imageToolArtifactFake{})
			if mode == "no_preservation" {
				args["design_brief"].(map[string]any)["preserve_structure"] = false
			}
			if mode == "cropped_out" {
				in.DesignTarget.Box.Width = 25
			}
			in.Call.Arguments = mustJSON(t, args)
			out, err := runtime.Advance(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "cropped_out" || mode == "no_preservation" {
				if draw.newTasks != 0 || out.ErrorCode != "room_plan_unclear" {
					t.Fatal(draw.newTasks, out)
				}
				return
			}
			if draw.newTasks != 1 || draw.last.Agent.PlanControl == nil || !strings.Contains(draw.last.Payload["prompt"].(string), planMarkerGuide) {
				t.Fatal("missing structure control")
			}
			if mode == "existing_child" {
				in.DesignTarget.roomGuidance = ""
				in.DesignTarget.planControl = nil
				if _, err := runtime.Advance(context.Background(), in); err != nil || draw.newTasks != 1 {
					t.Fatal(err, draw.newTasks)
				}
			}
		})
	}
}

func TestRoomStructureDoNotSeeThroughReaderLines(t *testing.T) {
	frozen := [][2]cameraPoint{{{59, 20}, {59, 60}}}
	shifted := [][2]cameraPoint{{{60, 20}, {60, 60}}}
	extension := [][2]cameraPoint{{{59, 20}, {59, 62}}}
	if corroborates(shifted, frozen) || !corroborates(extension, frozen) {
		t.Fatal("only collinear endpoint clipping can match")
	}
	r := preflightRoom{Box: analyzePlanBox{Width: 1, Height: 1}, Camera: &roomCamera{Blockers: &frozen}, Structure: &structureInput{Width: 120, Height: 120, Detail: structureReading{Partitions: extension}, Survey: structureReading{Partitions: frozen}}}
	v := roomCameraResult{Origin: cameraPoint{20, 61}, Facing: "b", FOV: 90, Targets: []cameraObservation{{roomCameraTarget: roomCameraTarget{Kind: "bed", Wall: "b", Point: cameraPoint{100, 61}}, Visibility: "visible"}}}
	if _, ok := r.reference(v); ok {
		t.Fatal("ray crossed extended blocker")
	}
}
