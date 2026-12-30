package agent

import (
	"bytes"
	"encoding/json"
	"image/png"
	"service/agent/whitebox"
	"strings"
	"testing"
)

func TestRoomWhiteboxBoundProjection(t *testing.T) {
	room := withStructureFixture(withRoomCamera(strings.Replace(preflightExample, `"x":0,"y":0.2,"width":0.3,"height":0.4`, `"x":0,"y":0,"width":0.75,"height":0.75`, 1), strings.Replace(cameraExample, `"fov"`, `"blockers":[],"fov"`, 1)), "{}")
	d := mustJSON(t, roomDeliveryRequest{UserID: 33, ConversationID: 34, DesignVersion: 77, Sources: []string{"att_" + strings.Repeat("e", 32)}, Payload: json.RawMessage("[" + room + "]")})
	plans, err := ReviewRoomDelivery(t.Context(), d)
	if err != nil || len(plans) != 1 {
		t.Fatal(err)
	}
	row := plans[0]
	raw := mustJSON(t, map[string]any{"delivery": json.RawMessage(d), "rooms": []any{map[string]any{
		"id": row.Room.ID, "review_key": row.ReviewKey, "scale": 0.035,
		"cuts":      json.RawMessage(`[{"kind":"window","a":[65,0],"b":[95,0]},{"kind":"open","a":[0,0],"b":[0,100]}]`),
		"furniture": json.RawMessage(`[{"kind":"bed","a":[65,30],"b":[120,80],"back":"b"}]`)}}})
	var got []RoomWhiteModel
	keep := func(x RoomWhiteModel) error { got = append(got, x); return nil }
	if err := ReviewRoomWhiteboxes(t.Context(), raw, keep); err != nil || len(got) != 1 {
		t.Fatal(err)
	}
	m := got[0]
	if len(m.Frames) != 1 || len(m.OBJ) == 0 || len(m.Frames[0].Pixels) != len(m.Parts)+1 || m.Frames[0].EyeBlocked {
		t.Fatal("missing geometry")
	}
	for _, b := range [][]byte{m.Overview, m.Frames[0].PNG} {
		cfg, e := png.DecodeConfig(bytes.NewReader(b))
		if e != nil || cfg.Width != 960 || cfg.Height != 720 {
			t.Fatal(cfg, e)
		}
	}
	for _, bad := range []string{
		strings.Replace(string(raw), `"kind":"open"`, `"kind":"door"`, 1),
		strings.Replace(string(raw), `"kind":"bed","a":[65`, `"kind":"chair","a":[65`, 1),
		strings.Replace(string(raw), row.ReviewKey, "stale", 1), strings.Replace(string(raw), `"scale":`, `"scale":0.03,"scale":`, 1), strings.Replace(string(raw), "[65,0]", "[65,1]", 1), strings.Replace(string(raw), "[65,0]", "[65,0,2]", 1)} {
		if e := ReviewRoomWhiteboxes(t.Context(), []byte(bad), keep); e == nil || len(got) != 1 {
			t.Fatal("unbound geometry")
		}
	}
}

func TestRoomWhiteboxProposesDownwardViewForLowTarget(t *testing.T) {
	parts := []whitebox.Part{{Kind: "floor"}, {Kind: "washer"}, {Kind: "dryer"}}
	cam := roomCameraResult{Targets: []cameraObservation{{roomCameraTarget: roomCameraTarget{Kind: "washer"}, Visibility: "visible"}}}
	if !needsTilt(cam, parts, []int{0, 10, 0, 50}) || needsTilt(cam, parts, []int{0, 10, 15000, 50}) {
		t.Fatal("tilt must follow the planned fixture")
	}
	cam.Targets[0].Visibility = "behind"
	if needsTilt(cam, parts, []int{0, 10, 0, 50}) {
		t.Fatal("unplanned")
	}
}

func TestRoomFloorboxUsesVerifiedDelivery(t *testing.T) {
	room := withStructureFixture(withRoomCamera(strings.Replace(preflightExample, `"x":0,"y":0.2,"width":0.3,"height":0.4`, `"x":0,"y":0,"width":0.75,"height":0.75`, 1), strings.Replace(cameraExample, `"fov"`, `"blockers":[],"fov"`, 1)), "{}")
	d := mustJSON(t, roomDeliveryRequest{UserID: 77, ConversationID: 55, DesignVersion: 2, Sources: []string{"att_" + strings.Repeat("e", 32)}, Payload: json.RawMessage("[" + room + "]")})
	plans, e := ReviewRoomDelivery(t.Context(), d)
	if e != nil {
		t.Fatal(e)
	}
	row := plans[0]
	raw := mustJSON(t, map[string]any{"delivery": json.RawMessage(d), "rooms": []any{modelReading{
		ID: row.Room.ID, ReviewKey: row.ReviewKey, Scale: .035,
		Cuts:      []whitebox.Part{{Kind: "window", A: whitebox.Point{65, 0}, B: whitebox.Point{95, 0}}, {Kind: "open", A: whitebox.Point{0, 0}, B: whitebox.Point{0, 100}}},
		Furniture: []whitebox.Part{{Kind: "bed", A: whitebox.Point{65, 30}, B: whitebox.Point{120, 80}, Back: "b"}},
	}}})
	var result []FloorWhiteModel
	emit := func(r FloorWhiteModel) error { result = append(result, r); return nil }
	if e := ReviewFloorWhiteboxes(t.Context(), raw, emit); e != nil || len(result) != 1 {
		t.Fatal(e)
	}
	first := result[0]
	if e := ReviewRoomStudio(t.Context(), raw, emit); e != nil || len(result) != 2 {
		t.Fatalf("studio: %v", e)
	}
	photos := result[1].Studio.Photos[row.Room.ID]
	if first.Studio != nil || len(photos) != 1 || len(photos[0].PNG) == 0 || len(photos[0].Original.Targets) == 0 || !bytes.Equal(first.Views[0].Frames[0].PNG, result[1].Views[0].Frames[0].PNG) {
		t.Fatal("missing control or planned view")
	}
	wrong := append([]byte(`{"changes":[{"room":"foreign","action":"internal","from":{"kind":"","a":[0,0],"b":[0,0]},"to":{"kind":"door","a":[0,0],"b":[200,0]}}],`), raw[1:]...)
	if ReviewRoomStudio(t.Context(), wrong, emit) == nil || ReviewFloorWhiteboxes(t.Context(), wrong, emit) == nil {
		t.Fatal("unbound edit accepted")
	}
	var missing map[string]any
	if err := json.Unmarshal(raw, &missing); err != nil {
		t.Fatal(err)
	}
	missing["rooms"].([]any)[0].(map[string]any)["furniture"] = []whitebox.Part{{Kind: "bed", A: whitebox.Point{10, 30}, B: whitebox.Point{65, 80}, Back: "b"}}
	if e := ReviewRoomStudio(t.Context(), mustJSON(t, missing), emit); e != nil || len(result) != 3 {
		t.Fatal("missing instance must not discard floor", e)
	}
	q := result[2].Studio.Photos[row.Room.ID][0]
	if q.Selected.Pass || q.Tried != 0 || len(q.Selected.Reasons) != 1 || q.Selected.Reasons[0] != "unbound" {
		t.Fatal("silently dropped subject")
	}
	if e := ReviewRoomJoint(t.Context(), raw, emit); e != nil || len(result) != 4 || len(result[3].Studio.Joint[row.Room.ID]) != 1 || result[1].Studio.Joint != nil {
		t.Fatal("joint path", e)
	}
	if e := ReviewRoomJoint(t.Context(), mustJSON(t, missing), emit); e != nil || len(result) != 5 || result[4].Studio.Joint[row.Room.ID][0].Pass {
		t.Fatal("unbound passed", e)
	}
	missing["rooms"].([]any)[0].(map[string]any)["apron"] = map[string]any{"first": [][]int{{10, 10}, {60, 10}, {60, 60}, {10, 60}}, "second": [][]int{{10, 10}, {20, 10}, {20, 20000}, {10, 20}}}
	if ReviewRoomJoint(t.Context(), mustJSON(t, missing), emit) == nil || ReviewRoomStudio(t.Context(), mustJSON(t, missing), emit) == nil {
		t.Fatal("accepted invalid evidence")
	}
	result = result[:1]
	if first.ID != row.Room.PlanID || len(first.Views) != 1 || len(first.Views[0].Frames) != 1 || first.Views[0].Key != row.ReviewKey || len(first.OBJ) == 0 || len(first.Components) == 0 || len(first.Cells) == 0 {
		t.Fatal("incomplete floor")
	}
	if e := ReviewFloorWhiteboxes(t.Context(), bytes.Replace(raw, []byte(row.ReviewKey), []byte("bad"), 1), emit); e == nil || len(result) > 1 {
		t.Fatal("stale plan")
	}
}
