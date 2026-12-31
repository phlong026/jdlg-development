package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRoomVisualReplayRotatedOtherDocument(t *testing.T) {
	// A second document with an arbitrary page, room number and identity.
	room := strings.NewReplacer("D1P1R1", "D2P31R18", "D1P1", "D2P31", `"x":0,"y":0.2,"width":0.3,"height":0.4`, `"x":0,"y":0,"width":0.75,"height":0.75`).Replace(preflightExample)
	room = withStructureFixture(withRoomCamera(room, strings.Replace(cameraExample, `"fov"`, `"blockers":[],"fov"`, 1)), "{}")
	d := mustJSON(t, roomDeliveryRequest{UserID: 91, ConversationID: 79, DesignVersion: 22, Sources: []string{"att_" + strings.Repeat("1", 32), "att_" + strings.Repeat("2", 32)}, Payload: json.RawMessage("[" + room + "]")})
	plans, err := ReviewRoomDelivery(t.Context(), d)
	if err != nil || len(plans) != 1 {
		t.Fatal(err)
	}
	k := plans[0].Room.ID
	digest := strings.Repeat("8", 64)
	frame := bookHash([]byte(plans[0].ReviewKey + "/" + k + "/" + digest))[:16]
	spatial := strings.NewReplacer("D1P1R1", k, `"dimensions":"match"`, `"dimensions":"not_visible"`).Replace(spatialTestAnswer)
	ans := json.RawMessage(`{"spatial":` + spatial + `,"frame":"` + frame + `","facing":"b","partition":"none","observations":[{"no":1,"visibility":"visible","wall":"front","side":"center","evidence":"床头在正面墙中部"},{"no":2,"visibility":"visible","wall":"left","side":"left","evidence":"侧窗位于画面左侧"}]}`)
	raw := mustJSON(t, map[string]any{"delivery": json.RawMessage(d), "frames": []any{map[string]any{"id": k, "image_sha256": digest, "answer": ans}}})
	result, err := ReviewRoomVisuals(t.Context(), raw)
	if err != nil || len(result) != 1 || result[0].Grade != "A" || !result[0].MatchesPlan || result[0].ID != k {
		t.Fatal(result, err)
	}
	for _, weak := range []string{
		strings.Replace(string(raw), `"confidence":0.96`, `"confidence":0.72`, 1),
		strings.Replace(string(raw), `"clear"`, `"blurred"`, 1),
		strings.Replace(string(raw), `"view":"room"`, `"view":"other"`, 1),
	} {
		out, e := ReviewRoomVisuals(t.Context(), []byte(weak))
		if e != nil || len(out) != 1 || out[0].Grade != "C" || out[0].MatchesPlan || len(out[0].Frames) != 1 ||
			out[0].Frames[0].Verdict != SpatialReviewNeeded || out[0].Frames[0].Visual != nil {
			t.Fatal("weak but bound observation", out, e)
		}
	}
	for _, bad := range []string{
		strings.Replace(string(raw), `"target_id":"`+k+`"`, `"target_id":"D1P1R8"`, 1),
		strings.Replace(string(raw), `"confidence":0.96`, `"confidence":-0.5`, 1),
		strings.Replace(string(raw), digest, strings.Repeat("9", 64), 1),
		strings.Replace(string(raw), frame, "stale", 1),
		strings.Replace(string(raw), `"frames":`, `"frames":[],"frames":`, 1),
		strings.Replace(string(raw), `"frames":`, `"approval":true,"frames":`, 1),
	} {
		if out, e := ReviewRoomVisuals(t.Context(), []byte(bad)); e == nil || out != nil {
			t.Fatal("invalid replay", out, e)
		}
	}
}
