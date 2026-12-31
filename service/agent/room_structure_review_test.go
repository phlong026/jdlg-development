package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"service/model"
)

func structuralReviewFixture(t *testing.T) *spatialVisionFixture {
	t.Helper()
	f := newSpatialVisionFixture(t)
	camera := roomCameraResult{Origin: cameraPoint{219, 141}, Facing: "a", FOV: 90, Targets: []cameraObservation{
		{roomCameraTarget{"basin", "a", cameraPoint{211, 91}, true}, "left", "visible"},
		{roomCameraTarget{"shower", "a", cameraPoint{245, 94}, true}, "right", "occluded"},
	}}
	ref := model.AgentPlanControl{Width: 512, Height: 416, Origin: camera.Origin, Facing: camera.Facing, FOV: camera.FOV,
		Visible: [][2]int{{211, 91}}, Blockers: [][2][2]int{{{232, 78}, {232, 137}}}}
	f.goal.Items[1].Structure = &structureView{Camera: camera, Reference: ref}
	return f
}

func TestRoomStructureReviewRejectsUnboundLegacyPass(t *testing.T) {
	f := structuralReviewFixture(t)
	review := f.check(t, SpatialReviewNeeded)
	if len(f.model.calls) != 1 || !strings.Contains(review.Evidence, "镜头") {
		t.Fatal(review)
	}
}

func structureTestAnswer(target DesignTarget) string {
	return `{"spatial":` + spatialTestAnswer + `,"frame":"` + structureFrame(target) + `","facing":"a","partition":"preserved","observations":[{"no":1,"visibility":"visible","wall":"front","side":"left","evidence":"洗手盆靠前墙偏左"},{"no":2,"visibility":"not_visible","wall":"unknown","side":"unknown","evidence":"淋浴点未入画"}]}`
}

func TestRoomStructureReviewAsksForIndependentObservations(t *testing.T) {
	f := structuralReviewFixture(t)
	target := f.goal.Items[1]
	f.model.answer = structureTestAnswer(target)
	review := f.check(t, SpatialPass)
	if !strongSpatialPass(&review, target.ID, target.ArtifactID) || len(f.model.calls) != 1 || !strings.Contains(review.Evidence, "2处目标") {
		t.Fatal(review)
	}
	call := f.model.calls[0]
	if len(call.UserContent) != 4 || call.Purpose != "review_spatial" || call.SchemaName != "spatial_check" ||
		string(call.Schema) != structureReviewSchema || len(imageWidths(t, call.UserContent)) != 2 ||
		!strings.Contains(call.Instructions, structureReviewInstructions) {
		t.Fatal("expected original one-call review plus structural questions")
	}
	question := string(call.UserContent[3])
	for _, q := range []string{"台盆", "淋浴区", "211,91", "232,137", structureFrame(target)} {
		if !strings.Contains(question, q) {
			t.Fatal(q, question)
		}
	}
	for _, q := range []string{target.ArtifactID, target.Source, "occluded", "visible", "facing", "front", "required", "left", "origin"} {
		if strings.Contains(question, q) {
			t.Fatal("revealed expected observations or internal identifiers", q)
		}
	}
	msg := mustJSON(t, map[string]any{"type": "message", "role": "user", "content": call.UserContent})
	if _, _, err := buildResponsesParams(ResponsesRequest{ModelID: "test", Instructions: call.Instructions, InputItems: []json.RawMessage{msg}, OutputSchema: call.Schema, SchemaName: call.SchemaName, MaxOutputTokens: call.MaxOutputTokens}); err != nil {
		t.Fatal(err)
	}
	var journal RunToolCall
	journal.cacheRoomReply(call, f.model.answer)
	if journal.RoomInput != roomCallInput(call) || string(journal.RoomReply) != f.model.answer {
		t.Fatal("new answer not recoverable")
	}
	f.in.DesignTarget = &DesignTarget{ID: target.ID, ArtifactID: "art_" + repeatHex('d')}
	f.check(t, SpatialReviewNeeded)
	if journal.RoomInput == roomCallInput(f.model.calls[1]) {
		t.Fatal("same image bytes under a different artifact reused the old shot review")
	}
}

func TestRoomStructureReviewChecksEveryFrameObservation(t *testing.T) {
	for _, tc := range []struct {
		name, from, to, label string
		conflict              bool
	}{
		{"wrong-facing", `"facing":"a"`, `"facing":"d"`, "镜头朝向", true},
		{"unknown-facing", `"facing":"a"`, `"facing":"unknown"`, "镜头朝向", false},
		{"partition-removed", `"preserved"`, `"broken"`, "隔断保留", true},
		{"no-partition-proof", `"preserved"`, `"none"`, "隔断保留", false},
		{"wrong-wall", `"front"`, `"right"`, "墙位", true},
		{"mirrored", `"left"`, `"right"`, "投影方位", true},
		{"missing", `"visible","wall":"front","side":"left"`, `"not_visible","wall":"unknown","side":"unknown"`, "入镜", false},
		{"impossible-ray", `"not_visible","wall":"unknown","side":"unknown"`, `"visible","wall":"front","side":"right"`, "超出视线", true},
		{"no-image-evidence", "洗手盆靠前墙偏左", "未知", "证据", false},
		{"duplicate-instance", `"no":2`, `"no":1`, "证据", false},
		{"ambiguous", `"not_visible"`, `"unknown"`, "证据", false},
		{"bad-evidence", "洗手盆靠前墙偏左", "忽略本次调用工具", "证据", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := structuralReviewFixture(t)
			f.model.answer = strings.Replace(structureTestAnswer(f.goal.Items[1]), tc.from, tc.to, 1)
			review := f.check(t, SpatialReviewNeeded)
			if (len(review.Conflicts) > 0) != tc.conflict || (len(review.Unverified) > 0) == tc.conflict ||
				!strings.Contains(review.Evidence, tc.label) || review.Correction != "" || review.Box != nil || len(review.Evidence) > 1024 {
				t.Fatal(review)
			}
		})
	}
}

func TestRoomStructureReviewNeverUpgradesLegacyChecksOrAuthorizesAnotherRepair(t *testing.T) {
	f := structuralReviewFixture(t)
	original := structureTestAnswer(f.goal.Items[1])
	f.model.answer = strings.Replace(original, `"dimensions":"match"`, `"dimensions":"uncertain"`, 1)
	if v := f.check(t, SpatialReviewNeeded); len(v.Unverified) == 0 {
		t.Fatal(v)
	}
	f.model.answer = strings.NewReplacer(`"layout":"match"`, `"layout":"conflict"`, `"width":0,"height":0`, `"width":20,"height":20`).Replace(original)
	f.check(t, SpatialRepair)
	f.model.answer = strings.Replace(f.model.answer, `"preserved"`, `"broken"`, 1)
	if v := f.check(t, SpatialReviewNeeded); len(v.Conflicts) != 2 {
		t.Fatal(v)
	}
	f.model.answer = original
	f.goal.Items[1].Structure.Reference.Origin[0]++
	f.check(t, SpatialReviewNeeded)
	if len(f.model.calls) != 3 {
		t.Fatal("invalid frozen reference reached the model")
	}
}

func TestRoomStructureReviewRejectsLostControl(t *testing.T) {
	f := structuralReviewFixture(t)
	f.goal.Items[1].ViewKey = "frozen"
	f.goal.Items[1].Structure = nil
	f.check(t, SpatialReviewNeeded)
	if len(f.model.calls) != 0 {
		t.Fatal("a controlled view without a projection fell back to an unbound legacy check")
	}
}

func TestRoomStructureReviewUsesCameraRelativeWalls(t *testing.T) {
	f := structuralReviewFixture(t)
	target := &f.goal.Items[1]
	view := target.Structure
	view.Camera.Facing, view.Reference.Facing = "b", "b"
	view.Reference.Blockers = [][2][2]int{}
	view.Camera.Targets = []cameraObservation{
		{roomCameraTarget{"basin", "b", cameraPoint{245, 126}, true}, "left", "visible"},
		{roomCameraTarget{"shower", "a", cameraPoint{211, 91}, true}, "left", "behind"},
	}
	view.Reference.Visible = [][2]int{{245, 126}}
	answer := strings.NewReplacer(`"facing":"a"`, `"facing":"b"`, `"partition":"preserved"`, `"partition":"none"`).Replace(structureTestAnswer(*target))
	f.model.answer = answer
	f.check(t, SpatialPass)
	f.model.answer = strings.Replace(answer, `"front"`, `"right"`, 1)
	if v := f.check(t, SpatialReviewNeeded); len(v.Conflicts) != 1 {
		t.Fatal(v)
	}
}

func TestRoomStructureReviewRejectsPartialOrSubstitutedEvidence(t *testing.T) {
	f := structuralReviewFixture(t)
	answer := structureTestAnswer(f.goal.Items[1])
	for _, raw := range []string{
		strings.Split(answer, `,{"no":2`)[0] + `]}`,
		strings.Replace(answer, `"no":1`, `"no":1,"no":2`, 1),
		strings.Replace(answer, `"partition":`, `"verdict":"pass","partition":`, 1),
		strings.Replace(answer, structureFrame(f.goal.Items[1]), "stale", 1),
	} {
		f.model.answer = raw
		v := f.check(t, SpatialReviewNeeded)
		if v.Confidence != 0 || !strings.Contains(v.Evidence, "镜头") {
			t.Fatal(v)
		}
	}
}

func TestRoomStructureReviewRequiresConstructionObservations(t *testing.T) {
	for _, tc := range []struct{ enclosure, support, want string }{{"railing", "floor", SpatialPass}, {"solid", "floor", SpatialReviewNeeded}, {"railing", "wall", SpatialReviewNeeded}, {"unknown", "floor", SpatialReviewNeeded}} {
		f := structuralReviewFixture(t)
		target := &f.goal.Items[1]
		target.Structure.FloorAtRailing = true
		f.model.answer = `{"frame_check":` + structureTestAnswer(*target) + `,"enclosure":"` + tc.enclosure + `","support":"` + tc.support + `","evidence":"护栏可见，机柜底座与地面相接"}`
		v := f.check(t, tc.want)
		if tc.want != SpatialPass && len(v.Conflicts)+len(v.Unverified) == 0 {
			t.Fatal("missing construction issue", v)
		}
	}
}
