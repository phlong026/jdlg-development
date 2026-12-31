package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func withRoomReplan(t *testing.T, r preflightRoom, locate, confirm string) string {
	t.Helper()
	return strings.TrimSuffix(string(mustJSON(t, r)), "}") + `,"replan":{"locate":` + locate + `,"confirm":` + confirm + `}}`
}

func TestRoomReplanRechecksAfterRotation(t *testing.T) {
	r := reframeFixture(t)
	for _, mismatch := range []bool{false, true} {
		if mismatch {
			r.Shot.Anchors[0].Count++
		}
		enhanced := withRoomReplan(t, r, "{}", "{}")
		v := runRoomPreflight(t, enhanced)[0]
		if v.Camera.Facing != "b" || (v.Status == "ready") == mismatch || (v.Guidance == "") == !mismatch || !strings.Contains(string(mustJSON(t, v)), `"selected":true`) {
			t.Fatal(v)
		}
	}
}

func TestRoomReplanRequiresTwoReadsAndGeometry(t *testing.T) {
	var r preflightRoom
	if err := json.Unmarshal([]byte(withRoomCamera(preflightExample, cameraExample)), &r); err != nil {
		t.Fatal(err)
	}
	r.Camera.Blockers = &[][2]cameraPoint{}
	r.Plan.Walls[3] = "unknown"
	r.Shot.Walls[2] = "unknown"
	facts := `{"left":"mixed"}`
	for _, confirm := range []string{facts, `{"left":"solid"}`, "{}"} {
		v := runRoomPreflight(t, withRoomReplan(t, r, facts, confirm))[0]
		if (v.Status == "ready") != (confirm == facts) || confirm == facts && !strings.Contains(v.Guidance, "通道") {
			t.Fatal(v)
		}
	}
	for _, bad := range []string{`{"left":"ready"}`, `{"bath_door":[1]}`, `{"bath_door":[-1,2]}`, `{"status":"ready"}`, `{"sink":"front"}`} {
		if rows, err := CheckRoomPreflight(context.Background(), []byte("["+withRoomReplan(t, r, facts, bad)+"]")); err == nil || rows != nil {
			t.Fatal(bad)
		}
	}
}

// Two independent, scaled rooms, unrelated to the field pages. Both sides
// see the same opening, on a return that does not share the window line.
func returnPair(t *testing.T) (preflightRoom, preflightRoom) {
	t.Helper()
	var r preflightRoom
	if err := json.Unmarshal([]byte(preflightExample), &r); err != nil {
		t.Fatal(err)
	}
	r.Facing = "a"
	r.Plan = roomLayout{Walls: []string{"solid", "solid", "solid", "solid"}, Anchors: []roomAnchor{{"window", "c", 1, "middle"}, {"door", "c", 1, "end"}, {"bed", "d", 1, ""}}, Neighbors: []roomNeighbor{{"D1P1R2", "c"}}}
	r.Shot = roomLayout{Walls: r.Plan.Walls, Anchors: []roomAnchor{{"window", "back", 1, "middle"}, {"door", "back", 1, "start"}, {"bed", "left", 1, ""}}, Neighbors: []roomNeighbor{{"D1P1R2", "back"}}}
	r.Camera = &roomCamera{Polygon: []cameraPoint{{0, 0}, {200, 0}, {200, 100}, {100, 100}, {100, 210}, {0, 210}}, Blockers: &[][2]cameraPoint{}, FOV: 90, Origins: []cameraPoint{{60, 70}}, Targets: []roomCameraTarget{{"window", "c", cameraPoint{45, 210}, false}, {"bed", "d", cameraPoint{40, 20}, true}}}
	b := r
	b.ID = "D1P1R2"
	b.Plan = roomLayout{Walls: r.Plan.Walls, Anchors: []roomAnchor{{"door", "a", 1, ""}, {"toilet", "b", 1, ""}}, Neighbors: []roomNeighbor{{r.ID, "a"}}}
	b.Shot = roomLayout{Walls: r.Plan.Walls, Anchors: []roomAnchor{{"door", "front", 1, ""}, {"toilet", "right", 1, ""}}, Neighbors: []roomNeighbor{{r.ID, "front"}}}
	b.Camera = &roomCamera{Polygon: []cameraPoint{{105, 108}, {200, 108}, {200, 210}, {105, 210}}, Blockers: &[][2]cameraPoint{}, FOV: 90, Origins: []cameraPoint{{150, 190}}, Targets: []roomCameraTarget{{"toilet", "b", cameraPoint{165, 150}, true}}}
	return r, b
}
func TestRoomReplanRequiresWholeSharedDoor(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(*preflightRoom, *preflightRoom)
		replace string
		ok      bool
	}{
		{"offset", nil, "", true},
		{"jamb crosses corner", nil, "90", false},
		{"flat wall", func(r, b *preflightRoom) { r.Camera.Polygon = []cameraPoint{{0, 0}, {200, 0}, {200, 210}, {0, 210}} }, "", false},
		{"window far from wall", func(r, b *preflightRoom) { r.Camera.Targets[0].Point = cameraPoint{45, 101} }, "", false},
		{"slightly inset window", func(r, b *preflightRoom) { r.Camera.Targets[0].Point = cameraPoint{45, 208} }, "", true},
		{"wrong segment", func(r, b *preflightRoom) { r.Camera.Targets[0].Point = cameraPoint{138, 100} }, "", false},
		{"different reverse reading", func(r, b *preflightRoom) { b.Shot.Neighbors[0].Wall = "right" }, "", false},
		{"door count", func(r, b *preflightRoom) { b.Plan.Anchors[0].Count++ }, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, b := returnPair(t)
			if tc.mutate != nil {
				tc.mutate(&r, &b)
			}
			points := `"bath_door":[150,104],"bath_jamb_start":[122,104],"bath_jamb_end":[178,104]`
			if tc.replace != "" {
				points = strings.Replace(points, "122", tc.replace, 1)
			}
			a := `{"bath_side":"right","bath_segment":"offset",` + points + "}"
			c := "{" + points + "}"
			for _, reverse := range []bool{false, true} {
				pair := []string{withRoomReplan(t, r, a, a), withRoomReplan(t, b, c, c)}
				if reverse {
					pair[0], pair[1] = pair[1], pair[0]
				}
				for _, v := range runRoomPreflight(t, pair...) {
					if (v.Status == "ready") != tc.ok {
						t.Fatal(v.ID, v.Status, v.Issues)
					}
					if tc.ok && v.ID == r.ID && !strings.Contains(v.Guidance, "内退") {
						t.Fatal(v.Guidance)
					}
				}
			}
		})
	}
}
func TestRoomReplanRejectsContradictoryWetTarget(t *testing.T) {
	r := preflightRoom{Camera: &roomCamera{Polygon: []cameraPoint{{0, 0}, {100, 0}, {100, 100}, {0, 100}}, Blockers: &[][2]cameraPoint{{{0, 50}, {20, 50}}, {{80, 50}, {100, 50}}}, Targets: []roomCameraTarget{{"toilet", "b", cameraPoint{85, 20}, true}, {"basin", "b", cameraPoint{85, 80}, false}, {"door", "c", cameraPoint{50, 100}, true}}}}
	if r.wetGap(cameraPoint{50, 50}) {
		t.Fatal("mistook an exterior target for the partition")
	}
	r.Camera.Targets = r.Camera.Targets[:2]
	if !r.wetGap(cameraPoint{50, 50}) || r.wetGap(cameraPoint{45, 50}) {
		t.Fatal("gap not localized")
	}
}

func TestRoomReplanEmptyRoomCannotOverrideFixtures(t *testing.T) {
	for _, v := range []constraintRead{
		{Fixture: "empty", Sink: "center"},
		{Fixture: "empty", CabinetPoint: &cameraPoint{10, 20}},
		{Fixture: "empty", Wardrobe: "left"},
		{Fixture: "empty", Laundry: "shared_left"},
	} {
		if v.valid() {
			t.Fatalf("contradictory reading %+v", v)
		}
	}
}

func TestRoomReplanMixedDoorRetainsPassageChecks(t *testing.T) {
	a, b := returnPair(t)
	b.resolved.mixed[0] = true
	b.resolved.portal = "a"
	b.Plan.Walls = []string{"unknown", "solid", "solid", "solid"}
	b.Shot.Walls = b.Plan.Walls
	if !b.confirmsPassage("a") {
		t.Fatal("missing verified doorway")
	}
	b.Plan.Anchors[0].Position = "start"
	b.Shot.Anchors[0].Position = "end"
	if b.confirmsPassage("a") {
		t.Fatal("reversed same-segment door passed")
	}
	b.Shot.Anchors[0].Position = "start"
	b.Shot.Neighbors = append(b.Shot.Neighbors, roomNeighbor{"D1P1R3", "front"})
	if b.confirmsPassage("a") {
		t.Fatalf("extra neighbor passed from %s", a.ID)
	}
}
func TestRoomReplanStaleBriefOnRecessedWall(t *testing.T) {
	a, _ := returnPair(t)
	a.Plan.Anchors[1].Position = "unknown"
	v := RoomPreflightReport{plan: a.Plan, Replan: &roomReplanReport{Door: &resolvedDoor{Wall: "c", Offset: true}}}
	high := roomBriefGroupEvidence{Visibility: "clear", Confidence: "high"}
	b := roomBrief{Evidence: roomBriefEvidence{Openings: high, FixedFeatures: high, Relations: high},
		Openings:      []roomBriefOpening{{"window", "c", "middle", 1}, {"door", "c", "unknown", 1}},
		FixedFeatures: []roomBriefFeature{{"bed", "d", "unknown", 1}},
		Relations:     []roomBriefRelation{{Kind: "same_wall", First: "door", Second: "window"}}}
	if v.matchesBrief(b) {
		t.Fatal("old same-wall instruction restored")
	}
	b.Relations[0].Kind = "different_wall"
	if !v.matchesBrief(b) {
		t.Fatal("separate wall segments incorrectly merged")
	}
	b.Openings[1].Position = "end"
	if v.matchesBrief(b) {
		t.Fatal("stale third restored")
	}
}

func TestRoomReplanDeskPassageNeedsClearPath(t *testing.T) {
	r := preflightRoom{Facing: "a",
		Plan:   roomLayout{Walls: []string{"open", "solid", "open", "unknown"}, Anchors: []roomAnchor{{"door", "d", 1, ""}, {"desk", "center", 1, ""}}},
		Shot:   roomLayout{Walls: []string{"open", "solid", "open", "solid"}, Anchors: []roomAnchor{{"door", "left", 1, ""}, {"desk", "center", 1, ""}}},
		Camera: &roomCamera{Polygon: []cameraPoint{{10, 10}, {210, 10}, {210, 170}, {10, 170}}, Blockers: &[][2]cameraPoint{{{90, 11}, {90, 110}}}, Targets: []roomCameraTarget{{"door", "d", cameraPoint{12, 60}, false}, {"desk", "center", cameraPoint{145, 70}, true}}}}
	a := constraintRead{Left: "mixed", Door: "corridor", EntryZone: "around_end", SuiteDoor: &cameraPoint{5, 60}, ScreenStart: &cameraPoint{90, 10}, ScreenEnd: &cameraPoint{90, 110}}
	r.Replan = &roomReplanInput{Locate: a, Confirm: a}
	r.Replan.Confirm.Left = "solid"
	if !r.studyEntry() {
		t.Fatal("clear passage was not found")
	}
	r.Camera.Blockers = &[][2]cameraPoint{{{90, 11}, {90, 110}}, {{90, 110}, {90, 170}}}
	if r.studyEntry() {
		t.Fatal("second blocker closes the passage")
	}
	r.Camera.Blockers = &[][2]cameraPoint{}
	if r.studyEntry() {
		t.Fatal("unverified screen")
	}
}
