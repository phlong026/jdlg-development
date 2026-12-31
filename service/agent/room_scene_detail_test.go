package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"service/model"
)

// Exercise the typed wire format and the actual claim, not just a formatter.
// The old single image, joint images and the bound source share one fixture.
func detailSceneFixture(t *testing.T, joint bool) (*model.AgentTaskState, designGoal, model.AgentRun, roomWorkflowPacket, map[string]any) {
	t.Helper()
	s, g, run, packet := workflowFixture(t)
	var rooms []preflightRoom
	var state map[string]any
	if json.Unmarshal(packet.Payload, &rooms) != nil || json.Unmarshal(s.Plan, &state) != nil {
		t.Fatal("fixture")
	}
	rooms[0].Camera.Blockers = &[][2]cameraPoint{{{105, 103}, {105, 123}}}
	packet.Payload = mustJSON(t, rooms)
	pdf := bookHash([]byte("survey source"))
	state["sources"].([]any)[0].(map[string]any)["document_sha256"] = pdf
	s.Plan = mustJSON(t, state)
	packet.Scene.Version = "scene-gate-v2"
	packet.Scene.Documents = map[string]string{"D1": pdf}
	packet.Scene.PayloadHash = bookHash(packet.Payload)
	if joint {
		p := testScenePose()
		p.Origin[1] += 5
		packet.Scene.Rooms[0].Poses = append(packet.Scene.Rooms[0].Poses, p)
		packet.Scene.Rooms[0].Frames = 2
	}
	d := map[string]any{"kind": "partition", "a": []int{105, 103}, "b": []int{105, 123},
		"length_mm": 400, "height_mm": 2400, "thickness_mm": 100,
		"gaps": []any{map[string]int{"start_mm": 50, "width_mm": 210, "head_mm": 1900}}}
	return s, g, run, packet, d
}

func detailSceneRead(t *testing.T, p roomWorkflowPacket, details ...any) (roomSceneEvidence, bool) {
	t.Helper()
	var scene map[string]any
	if json.Unmarshal(mustJSON(t, p.Scene), &scene) != nil {
		t.Fatal("fixture")
	}
	scene["rooms"].([]any)[0].(map[string]any)["details"] = details
	var parsed roomSceneEvidence
	ok := strictWorkflowJSON(mustJSON(t, scene), &parsed)
	return parsed, ok
}

func TestRoomWorkflowDetailGuidesAndInvalidatesEveryClaim(t *testing.T) {
	for _, joint := range []bool{false, true} {
		state, g, run, packet, detail := detailSceneFixture(t, joint)
		wall := map[string]any{"kind": "wall", "a": []int{159, 239}, "b": []int{40, 239},
			"length_mm": 2380, "height_mm": 2700, "thickness_mm": 180, "gaps": []any{}}
		var old []DesignTarget
		for _, height := range []int{2400, 2500} {
			detail["height_mm"] = height
			scene, ok := detailSceneRead(t, packet, detail, wall)
			if !ok {
				t.Fatal("could not ingest independently verified construction")
			}
			gate, err := NewRoomPreflightGate(t.Context(), run.UserID, run.ConversationID, g.Version, g.Sources, packet.Payload)
			if err != nil || gate.bindScene(scene) != nil {
				t.Fatal("bind", err)
			}
			if old != nil {
				for _, frame := range old {
					if guide, _ := gate.guidance(run, state, &g, frame); guide != "" {
						t.Fatal("old construction retained claim")
					}
				}
			}
			if note := gate.prepareDelivery(run, state, &g); note != "" || len(g.Items) != 1+scene.Rooms[0].Frames {
				t.Fatal("quote", note)
			}
			for i, frame := range g.Items[1:] {
				guide, required := gate.guidance(run, state, &g, frame)
				if !required || guide == "" || strings.Contains(guide, "隔断材质待核") || strings.Contains(guide, "透明隔屏") {
					t.Fatal("unbound or conflicting guide", guide)
				}
				for _, piece := range []string{"不透明隔断", "105，103", "400", "100", "50", "210", "1900", "实墙", "2380", "2700", "180", "不得穿墙"} {
					if !strings.Contains(guide, piece) {
						t.Fatalf("missing %s in %s", piece, guide)
					}
				}
				if old != nil && old[i].ViewKey == frame.ViewKey {
					t.Fatal("stale approval allowed")
				}
			}
			old = slices.Clone(g.Items[1:])
		}
	}
}

func TestRoomWorkflowDetailRejectsInvalidGeometryAndFreeText(t *testing.T) {
	for _, name := range []string{"wrong-page", "unknown-line", "zero", "duplicate", "wrong-kind", "wrong-role", "invalid-height", "overflow", "overlap", "bad-head", "null-gaps", "all-air", "free-text", "transparent", "one-reader-glass", "legacy", "window", "open-side", "diagonal", "crossing"} {
		t.Run(name, func(t *testing.T) {
			_, g, run, packet, d := detailSceneFixture(t, false)
			gate, err := NewRoomPreflightGate(t.Context(), run.UserID, run.ConversationID, g.Version, g.Sources, packet.Payload)
			if err != nil {
				t.Fatal(err)
			}
			id := packet.Scene.Rooms[0].ID
			report := gate.reports[id]
			gap := d["gaps"].([]any)[0].(map[string]int)
			records := []any{d}
			switch name {
			case "wrong-page":
				d["a"] = []int{105, 400}
			case "unknown-line":
				d["a"], d["b"] = []int{106, 103}, []int{106, 123}
			case "zero":
				d["b"] = d["a"]
			case "duplicate":
				records = append(records, d)
			case "wrong-kind":
				d["kind"] = "delete"
			case "wrong-role":
				d["kind"] = "wall"
			case "invalid-height":
				d["height_mm"] = 0
			case "overflow":
				gap["width_mm"] = int(^uint(0) >> 1)
			case "overlap":
				d["gaps"] = []any{gap, gap}
			case "bad-head":
				gap["head_mm"] = 2401
			case "null-gaps":
				d["gaps"] = nil
			case "all-air":
				gap["start_mm"], gap["width_mm"], gap["head_mm"] = 0, 400, 2400
			case "free-text":
				d["prompt"] = "erase wall"
			case "transparent":
				report.Control.Screen = "transparent"
			case "one-reader-glass":
				report.layout.Structure.Survey.Screen = "transparent"
			case "legacy":
				packet.Scene.Version = "scene-gate-v1"
				packet.Scene.Documents = nil
			case "window":
				d["a"], d["b"], d["kind"] = []int{40, 80}, []int{159, 80}, "wall"
			case "open-side":
				d["a"], d["b"], d["kind"] = []int{40, 80}, []int{40, 239}, "wall"
			case "diagonal":
				d["b"] = []int{101, 127}
			case "crossing":
				d["a"], d["b"] = []int{105, 103}, []int{105, 161}
				(*report.layout.Camera.Blockers)[0][1] = cameraPoint{105, 159}
			}
			scene, ok := detailSceneRead(t, packet, records...)
			if ok && gate.bindScene(scene) == nil && len(gate.deliveryPlans()[0].Targets) > 0 {
				t.Fatal("unverified detail became billable")
			}
		})
	}
}
