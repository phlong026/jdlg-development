package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// Scheduled repairs have no user-selected source image. Only the next authorized
// room in the current booklet can supply one, and its two rectangles are distinct.
func TestSpatialReferenceBindsNextRoomAndBothCoordinateSystems(t *testing.T) {
	const crop = `{"x":12,"y":10,"width":33,"height":41}`
	const patch = `{"x":61,"y":29,"width":15,"height":30}`
	const goal = `{"last_run":7,"document_no":"doc_00000000000000000000000000000001",
       "page_assets":{"D1P4":{"object_key":"original-page"}},
       "items":[{"id":"D1P4R2","kind":"room_render","artifact_id":"art_00000000000000000000000000000002","room_box":` + crop + `}],
       "spatial_review":{"status":"repairing","attempts":1,"limit":2,"checked":3,"total":3,
         "issues":[{"target_id":"D1P4R1","status":"unresolved"},{"target_id":"D1P4R2","status":"repair","box":` + patch + `}]}}`
	p := AgentDrawReferencePlan{RunID: 7, SourceArtifactID: "art_00000000000000000000000000000002", InternalReferences: []AgentInternalObject{{ObjectKey: "original-page"}}}
	fields := map[string]json.RawMessage{"agent_target_reference_index": []byte("1"), "agent_crop_box": []byte(crop), "agent_repair_box": []byte(patch)}
	if !p.matchesSpatialGoal([]byte(goal), fields) {
		t.Fatal("next approved correction was rejected")
	}
	for _, c := range []struct{ name, before, after string }{
		{"wrong run", `"last_run":7`, `"last_run":8`},
		{"no booklet", "doc_", "old_"},
		{"another floor", "original-page", "another-page"},
		{"another rendering", "art_0", "art_f"},
		{"not a room", "room_render", "color_plan"},
		{"out of order", "unresolved", "repair"},
		{"not fully checked", `"checked":3`, `"checked":2`},
		{"already rechecking", "repairing", "rechecking"},
		{"spent budget", `"attempts":1`, `"attempts":2`},
		{"too many", `"limit":2`, `"limit":4`},
		{"wrong crop", crop, patch},
		{"wrong mask", patch, crop},
	} {
		if p.matchesSpatialGoal([]byte(strings.Replace(goal, c.before, c.after, 1)), fields) {
			t.Errorf("accepted %s", c.name)
		}
	}
	delete(fields, "agent_repair_box")
	if p.matchesSpatialGoal([]byte(goal), fields) {
		t.Fatal("accepted local edit as a full-room image")
	}
	wholeRoom := strings.Replace(goal, `,"box":`+patch, "", 1)
	if !p.matchesSpatialGoal([]byte(wholeRoom), fields) {
		t.Fatal("rejected approved perspective correction")
	}
	fields["agent_target_reference_index"] = []byte("0")
	if p.matchesSpatialGoal([]byte(wholeRoom), fields) {
		t.Fatal("accepted reversed references")
	}
}
