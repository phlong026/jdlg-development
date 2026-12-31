package agent

import (
	"context"
	"encoding/json"
	"testing"
)

func sightReview(t *testing.T, topic string, first, second []string, p, r string) RoomGeometryReport {
	t.Helper()
	room := sampleReview()
	fact := map[string]any{"key": "边界", "kind": "structure", "plan": p, "survey": p, "render": r, "review": r, "facing": "", "sight": map[string]any{"topic": topic, "inspect": first, "verify": second}}
	data := mustJSON(t, []map[string]any{{"id": room.ID, "plan_id": room.PlanID, "box": room.Box, "facts": []any{fact}}})
	got, err := ReviewRoomGeometry(context.Background(), data)
	if err != nil || len(got) != 1 {
		t.Fatal(err)
	}
	return got[0]
}

func TestRoomGeometrySightRequiresPositiveEvidence(t *testing.T) {
	for _, tc := range []struct {
		topic string
		all   []string
	}{
		{"entrance", []string{"frame", "return", "threshold"}},
		{"depth", []string{"foot", "reference", "depth"}},
		{"passage", []string{"floor", "destination"}},
		{"span", []string{"start", "end", "surface"}},
		{"identity", []string{"body", "identifier"}},
		{"adjacency", []string{"near", "beyond"}},
		{"divider", []string{"floor", "junction"}},
	} {
		for i := range tc.all {
			partial := append([]string{}, tc.all[:i]...)
			partial = append(partial, tc.all[i+1:]...)
			for _, obs := range []string{"有", "无"} {
				v := sightReview(t, tc.topic, tc.all, partial, "有", obs)
				if v.Verdict != "unknown" || v.Checks[0].Reason != "incomplete_"+tc.topic {
					t.Errorf("%s %s %+v", tc.topic, obs, v)
				}
			}
		}
		if v := sightReview(t, tc.topic, tc.all, tc.all, "有", "无"); v.Verdict != "conflict" {
			t.Error(v)
		}
		if v := sightReview(t, tc.topic, tc.all, tc.all, "有", "X"); v.Verdict != "unknown" {
			t.Error(v)
		}
	}
}

func TestRoomGeometrySightStrict(t *testing.T) {
	room := sampleReview()
	for _, bad := range []string{`{"topic":"entrance","inspect":["frame","frame"],"verify":[]}`, `{"topic":"depth","inspect":["floor"],"verify":[]}`, `{"topic":"entrance","inspect":[]}`, `{"topic":"x","inspect":[],"verify":[]}`, `{"topic":"passage","inspect":null,"verify":[]}`} {
		var row map[string]any
		if err := json.Unmarshal(mustJSON(t, room), &row); err != nil {
			t.Fatal(err)
		}
		row["facts"].([]any)[0].(map[string]any)["sight"] = json.RawMessage(bad)
		if _, err := ReviewRoomGeometry(context.Background(), mustJSON(t, []any{row})); err == nil {
			t.Error("accepted", bad)
		}
	}
}

func TestRoomGeometrySightOpeningAndAdjacency(t *testing.T) {
	// A directly observed window is positive evidence of its existence. The
	// extent of the wall matters for absence or how far the window extends.
	f := sampleObservation("墙窗", "有窗", "有窗")
	f.Edge = &geometryEdge{Kind: "span", Wall: "window", Edge: "window"}
	f.Sight = &geometrySight{Topic: "span", Inspect: []string{"surface"}, Verify: []string{"surface", "start"}}
	if v := compareGeometry(f); v.Status != "match" {
		t.Error(v)
	}
	f.Render, f.Review, f.Edge.Edge = "无窗", "无窗", "solid"
	if v := compareGeometry(f); v.Status != "unknown" {
		t.Error(v)
	}
	f = sampleObservation("紧邻空间", "室内", "X")
	f.Edge = &geometryEdge{Kind: "boundary", Wall: "open", Edge: "window"}
	f.Sight = &geometrySight{Topic: "adjacency", Inspect: []string{"near"}, Verify: []string{"near"}}
	if v := compareGeometry(f); v.Status != "conflict" {
		t.Error(v)
	}
	f.Sight.Verify = []string{}
	if v := compareGeometry(f); v.Status != "unknown" {
		t.Error(v)
	}
}

func TestRoomGeometryCannotDiscardNewEvidence(t *testing.T) {
	for _, field := range []string{`"sight":null`, `"shared_id":null`, `"shared_id":""`, `"Sight":{"topic":"entrance","inspect":[],"verify":[]}`, `"sight":{"topic":"entrance","inspect":[],"verify":[]},"SIGHT":null`} {
		input := `[{"id":"D1P1R1","plan_id":"D1P1","box":{"x":0,"y":0,"width":0.5,"height":0.5},"facts":[{"key":"x","kind":"structure","plan":"有","survey":"有","render":"有","review":"有",` + field + `}]}]`
		if _, err := ReviewRoomGeometry(context.Background(), []byte(input)); err == nil {
			t.Error("accepted", field)
		}
	}
}
