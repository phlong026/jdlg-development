package agent

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func reframeFixture(t *testing.T) preflightRoom {
	t.Helper()
	var r preflightRoom
	if err := json.Unmarshal([]byte(withRoomCamera(preflightExample, cameraExample)), &r); err != nil {
		t.Fatal(err)
	}
	r.Camera.Blockers = &[][2]cameraPoint{}
	r.MustShow = []string{"bed"}
	r.Facing = "d"
	r.Shot.Walls = []string{"open", "solid", "solid", "solid"}
	r.Shot.Anchors[0].Wall, r.Shot.Anchors[1].Wall = "back", "right"
	return r
}

func reframeReport(t *testing.T, r preflightRoom) RoomPreflightReport {
	t.Helper()
	return runRoomPreflight(t, string(mustJSON(t, r)))[0]
}

func TestReframeRoomChoosesCompleteViewAndReplays(t *testing.T) {
	r := reframeFixture(t)
	before := reframeReport(t, r)
	if !slices.ContainsFunc(before.Issues, func(i RoomPreflightIssue) bool { return i.Code == "camera_away" }) {
		t.Fatalf("expected a fixture on the rear wall: %+v", before)
	}
	frozen := string(mustJSON(t, r))
	got, trials := reframeRoom(r, before)
	if len(trials) != 12 || got.Facing != "b" || string(mustJSON(t, r)) != frozen {
		t.Fatalf("facing %s, trials %+v, original %+v", got.Facing, trials, r)
	}
	after := reframeReport(t, got)
	if after.Status != "ready" || after.Camera.Origin != (cameraPoint{20, 50}) || after.Camera.FOV != 90 ||
		!after.Camera.visible("bed") || !after.Camera.visible("window") {
		t.Fatalf("replay did not choose the first maximum-coverage origin: %+v", after)
	}
	for i, trial := range trials {
		if trial.Facing != paperSides[i/3] || trial.Origin != r.Camera.Origins[i%3] || trial.Selected != (i == 4) ||
			trial.Selected && (len(trial.Issues) != 0 || trial.Visible != 2) {
			t.Fatalf("trial %d: %+v", i, trial)
		}
	}
	if !slices.ContainsFunc(trials[9].Issues, func(i RoomPreflightIssue) bool { return i.Code == "camera_away" }) {
		t.Fatalf("lost layout-level rear wall issue: %+v", trials[9])
	}
	got.Facing, got.Shot = r.Facing, r.Shot
	if string(mustJSON(t, got)) != frozen {
		t.Fatal("reframing changed the frozen camera or constraints")
	}
}

func TestReframeRoomRotatesIndependentReadings(t *testing.T) {
	r := reframeFixture(t)
	r.Facing = "c"
	r.Shot.Walls = []string{"void", "open", "solid", "railing"}
	r.Plan.Anchors[1].Position = "start"
	r.Shot.Anchors = []roomAnchor{
		{"bed", "left", 2, "end"}, {"window", "right", 1, ""},
		{"chair", "center", 1, ""}, {"table", "unknown", 1, "unknown"},
	}
	r.Plan.Neighbors = []roomNeighbor{{"D1P1R2", "d"}}
	r.Shot.Neighbors = []roomNeighbor{{"D1P1R2", "front"}}
	r.Shot.Chain = &pageDimensionChain{Total: 3000, Parts: []int{1200, 1800}}
	frozen := string(mustJSON(t, r))
	got, _ := reframeRoom(r, reframeReport(t, r))
	want := roomLayout{
		Walls: []string{"railing", "void", "open", "solid"},
		Anchors: []roomAnchor{
			{"bed", "front", 2, "end"}, {"window", "back", 1, ""},
			{"chair", "center", 1, ""}, {"table", "unknown", 1, "unknown"},
		},
		Neighbors: []roomNeighbor{{"D1P1R2", "right"}},
		Chain:     r.Shot.Chain,
	}
	if got.Facing != "b" || !reflect.DeepEqual(got.Shot, want) || string(mustJSON(t, r)) != frozen {
		t.Fatalf("independent observations changed: %+v, expected %+v", got, want)
	}
	after := reframeReport(t, got)
	for _, code := range []string{"wall_type", "anchor_count", "anchor_side", "anchor_position", "anchor_extra", "neighbor_side", "dimension_disagreement"} {
		if !slices.ContainsFunc(after.Issues, func(i RoomPreflightIssue) bool { return i.Code == code }) {
			t.Fatalf("lost %s in %+v", code, after)
		}
	}
	if after.Status != "conflict" || after.Guidance != "" || !after.Camera.visible("bed") {
		t.Fatalf("a selected camera cannot approve a room: %+v", after)
	}
}

func TestReframeRoomRejectsIncompleteViews(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*preflightRoom)
	}{
		{"all-rays-blocked", func(r *preflightRoom) {
			r.Camera.Blockers = &[][2]cameraPoint{{{60, 0}, {60, 100}}}
		}},
		{"partial-target-count", func(r *preflightRoom) {
			r.Plan.Anchors[1].Count, r.Shot.Anchors[0].Count = 2, 2
		}},
		{"required-window", func(r *preflightRoom) { r.Camera.Targets[1].Required = true }},
		{"must-show-window", func(r *preflightRoom) { r.MustShow = append(r.MustShow, "window") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := reframeFixture(t)
			r.Facing = "a"
			r.Shot.Walls = []string{"solid", "solid", "solid", "open"}
			r.Shot.Anchors[0].Wall, r.Shot.Anchors[1].Wall = "right", "front"
			r.Camera.Targets[1].Point = cameraPoint{20, 0}
			tc.edit(&r)
			before := reframeReport(t, r)
			if !before.Camera.visible("window") || before.Camera.visible("bed") {
				t.Fatalf("bad starting view: %+v", before.Camera)
			}
			frozen := string(mustJSON(t, r))
			got, trials := reframeRoom(r, before)
			if len(trials) != 12 || string(mustJSON(t, got)) != frozen || string(mustJSON(t, r)) != frozen {
				t.Fatalf("no complete view: %+v, trials %+v", got, trials)
			}
			for _, trial := range trials {
				if trial.Selected || len(trial.Issues) == 0 {
					t.Fatalf("accepted incomplete view: %+v", trial)
				}
			}
		})
	}
}

func TestReframeRoomSkipsIneligibleInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*preflightRoom)
	}{
		{"no-camera", func(r *preflightRoom) { r.Camera = nil }},
		{"unknown-facing", func(r *preflightRoom) { r.Facing = "unknown" }},
		{"unverified-blockers", func(r *preflightRoom) { r.Camera.Blockers = nil }},
		{"no-targets", func(r *preflightRoom) { r.Camera.Targets = []roomCameraTarget{} }},
		{"no-origins", func(r *preflightRoom) { r.Camera.Origins = []cameraPoint{} }},
		{"ready", func(r *preflightRoom) {
			r.Facing = "b"
			r.Shot.Walls = []string{"solid", "solid", "open", "solid"}
			r.Shot.Anchors[0].Wall, r.Shot.Anchors[1].Wall = "front", "left"
		}},
		{"unrelated-conflict", func(r *preflightRoom) {
			r.Facing = "b"
			r.Shot.Walls = []string{"void", "solid", "open", "solid"}
			r.Shot.Anchors[0].Wall, r.Shot.Anchors[1].Wall = "front", "left"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := reframeFixture(t)
			tc.edit(&r)
			frozen := string(mustJSON(t, r))
			got, trials := reframeRoom(r, reframeReport(t, r))
			if len(trials) != 0 || string(mustJSON(t, got)) != frozen || string(mustJSON(t, r)) != frozen {
				t.Fatalf("unexpected reframing: %+v, trials %+v", got, trials)
			}
		})
	}
}

func TestReframeRoomKeepsOrderReadingsAndAvoidsBlockedOrigins(t *testing.T) {
	r := orderFixture(t)
	var order roomWallOrder
	if err := json.Unmarshal([]byte(windowOrder), &order); err != nil {
		t.Fatal(err)
	}
	r.Orders = []roomWallOrder{order}
	r.Camera = reframeFixture(t).Camera
	r.Camera.Targets = []roomCameraTarget{
		{"cooktop", "b", cameraPoint{100, 70}, true},
		{"window", "b", cameraPoint{100, 25}, true},
	}
	// The second origin grazes the endpoint. Only the third clears the screen.
	r.Camera.Blockers = &[][2]cameraPoint{{{60, 60}, {60, 80}}}
	want := string(mustJSON(t, r))
	r.Facing = "d"
	r.Shot.Walls = []string{"open", "solid", "solid", "solid"}
	r.Shot.Anchors[0].Wall, r.Shot.Anchors[1].Wall = "back", "back"
	frozen := string(mustJSON(t, r))
	got, trials := reframeRoom(r, reframeReport(t, r))
	if string(mustJSON(t, got)) != want || string(mustJSON(t, r)) != frozen || len(trials) != 12 || !trials[5].Selected {
		t.Fatalf("lost raw clockwise readings or selected a blocked origin: %+v, trials %+v", got, trials)
	}
	for _, trial := range trials[3:5] {
		if !slices.ContainsFunc(trial.Issues, func(i RoomPreflightIssue) bool {
			return i.Code == "camera_required" && i.Subject == "cooktop" && i.Proposed == "occluded"
		}) {
			t.Fatalf("unexplained occlusion: %+v", trial)
		}
	}
	after := reframeReport(t, got)
	if after.Status != "ready" || after.Camera.Origin != (cameraPoint{25, 50}) {
		t.Fatalf("unexpected replay: %+v", after)
	}
}

func TestReframeRoomKeepsFeasibleFacingAfterCorrection(t *testing.T) {
	r := reframeFixture(t)
	r.Facing = "b"
	r.Shot.Walls = []string{"solid", "solid", "open", "solid"}
	r.Shot.Anchors[0].Wall, r.Shot.Anchors[1].Wall = "front", "left"
	r.Camera.Blockers = &[][2]cameraPoint{{{60, 0}, {60, 100}}}
	before := reframeReport(t, r)
	r.Camera.Blockers = &[][2]cameraPoint{}
	frozen := string(mustJSON(t, r))
	got, trials := reframeRoom(r, before)
	if string(mustJSON(t, got)) != frozen || slices.ContainsFunc(trials, func(v viewTrial) bool { return v.Selected }) {
		t.Fatalf("an older report caused an unnecessary change: %+v, trials %+v", got, trials)
	}
}
