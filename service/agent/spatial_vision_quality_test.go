package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestSpatialVisionRoomDetailUsesOriginalAndSameBudget(t *testing.T) {
	f := newSpatialVisionFixture(t)
	f.check(t, SpatialPass)
	if len(f.model.calls) != 1 || len(f.model.calls[0].UserContent) != 3 {
		t.Fatal("room detail must not require an extra request or image")
	}
	call := f.model.calls[0]
	var message struct {
		URL string `json:"image_url"`
	}
	if err := json.Unmarshal(call.UserContent[1], &message); err != nil {
		t.Fatal(err)
	}
	_, encoded, ok := strings.Cut(message.URL, ";base64,")
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || err != nil {
		t.Fatal("invalid plan")
	}
	im, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if im.Bounds() != image.Rect(0, 0, 512, 416) {
		t.Fatal("unexpected token dimensions")
	}
	// The fixture room is a tall rectangle with its centre near (225,114).
	// A horizontal overview/detail split shows it enlarged on the right.
	r, g, b, _ := im.At(384, 208).RGBA()
	if r>>8 < 220 || r>>8 > 230 || g>>8 < 109 || g>>8 > 119 || b>>8 != 64 {
		t.Fatalf("detail does not show centre of selected room: %d,%d,%d", r>>8, g>>8, b>>8)
	}
	if !strings.Contains(call.Instructions, "相邻墙") || !strings.Contains(call.Instructions, "局部放大") {
		t.Fatal("missing camera and crop guidance")
	}
}

func TestSpatialVisionRejectsPoorPixelsWithoutModelOrRepair(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		pixel        func(x, y int) uint8
	}{
		{"blur", "失焦", func(x, y int) uint8 { return uint8(32 + (x+y)/6) }},
		{"washed-out", "过曝", func(x, y int) uint8 {
			if x < 2 && y < 2 {
				return 0
			}
			return 255
		}},
		{"blank", "全黑", func(x, y int) uint8 { return 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSpatialVisionFixture(t)
			im := image.NewGray(image.Rect(0, 0, 640, 480))
			for y := 0; y < 480; y++ {
				for x := 0; x < 640; x++ {
					im.SetGray(x, y, color.Gray{Y: tc.pixel(x, y)})
				}
			}
			var b bytes.Buffer
			if err := png.Encode(&b, im); err != nil {
				t.Fatal(err)
			}
			f.result = b.Bytes()
			v := f.check(t, SpatialReviewNeeded)
			if len(f.model.calls) != 0 || !strings.Contains(v.Evidence, tc.reason) {
				t.Fatalf("unexpected model calls %d or reason: %s", len(f.model.calls), v.Evidence)
			}
		})
	}
}

func TestSpatialVisionDefectsAndUncertaintyExplainWhyNoCharge(t *testing.T) {
	for _, tc := range []struct{ key, from, to, reason string }{
		{"visual_quality", "clear", "distorted", "变形"},
		{"visual_quality", "clear", "blurred", "模糊"},
		{"visual_quality", "clear", "artifacts", "破损"},
		{"visual_quality", "clear", "exposure", "曝光"},
		{"visual_quality", "clear", "uncertain", "画质"},
		{"openings", "not_visible", "uncertain", "门窗"},
		{"layout", "match", "uncertain", "布局"},
		{"proportions", "match", "uncertain", "比例"},
		{"layout", "match", "not_visible", "布局"},
	} {
		t.Run(tc.key+"_"+tc.to, func(t *testing.T) {
			f := newSpatialVisionFixture(t)
			f.model.answer = strings.Replace(f.model.answer, `"`+tc.key+`":"`+tc.from+`"`, `"`+tc.key+`":"`+tc.to+`"`, 1)
			if tc.key == "visual_quality" {
				f.model.answer = strings.Replace(f.model.answer, `"room"`, `"whole_floor"`, 1)
			}
			v := f.check(t, SpatialReviewNeeded)
			if len(f.model.calls) != 1 || !strings.Contains(v.Evidence, tc.reason) || !strings.Contains(v.Evidence, "洗手盆") {
				t.Fatalf("missing observation or reason: %+v", v)
			}
		})
	}
}

func TestSpatialVisionOpeningRepairMustBeSpecificAndContained(t *testing.T) {
	for _, tc := range []struct{ issue, want, reason string }{
		{"missing_window", SpatialRepair, "补回缺失的窗"},
		{"extra_door", SpatialRepair, "封闭多余的门洞"},
		{"multiple_walls", SpatialReviewNeeded, "跨墙"},
		{"none", SpatialReviewNeeded, "门窗"},
	} {
		t.Run(tc.issue, func(t *testing.T) {
			f := newSpatialVisionFixture(t)
			f.model.answer = strings.NewReplacer(`"openings":"not_visible"`, `"openings":"conflict"`, `"opening_issue":"none"`, `"opening_issue":"`+tc.issue+`"`, `"x":0,"y":0,"width":0,"height":0`, `"x":12,"y":24,"width":20,"height":30`).Replace(f.model.answer)
			v := f.check(t, tc.want)
			if !strings.Contains(v.Evidence+v.Correction, tc.reason) || strings.Contains(v.Correction, "洗手盆") {
				t.Fatalf("missing safe, specific decision: %+v", v)
			}
		})
	}
}

func TestSpatialVisionUsesOnlyFrozenStyleAndNeverRedrawsForTaste(t *testing.T) {
	const card = `{"name":"新宋式","palette":[{"name":"原木","hex":"#BB9869"}],"materials":["白橡木"],"lighting":"自然光","furniture_language":"细框","description":"不应发送的整段说明"}`
	for _, tc := range []struct{ style, want string }{
		{"match", SpatialPass}, {"conflict", SpatialReviewNeeded}, {"uncertain", SpatialReviewNeeded}, {"not_requested", SpatialReviewNeeded}, {"stale", SpatialReviewNeeded},
	} {
		t.Run(tc.style, func(t *testing.T) {
			f := newSpatialVisionFixture(t)
			hash := sha256.Sum256([]byte(card))
			f.goal.StyleHash = fmt.Sprintf("%x", hash[:8])
			state := f.in.Tasks.(*taskStateFake).state
			state.Style = json.RawMessage(card)
			if tc.style == "stale" {
				state.Style = json.RawMessage(strings.Replace(card, "新宋式", "法式", 1))
			} else {
				f.model.answer = strings.Replace(f.model.answer, `"style_check":"not_requested"`, `"style_check":"`+tc.style+`"`, 1)
			}
			v := f.check(t, tc.want)
			if tc.want == SpatialReviewNeeded && !strings.Contains(v.Evidence, "风格") {
				t.Fatalf("unsafe style verdict: %+v", v)
			}
			if tc.style == "stale" {
				if len(f.model.calls) != 0 {
					t.Fatal("stale style sent to model")
				}
				return
			}
			meta := string(f.model.calls[0].UserContent[0])
			if !strings.Contains(meta, "新宋式") || !strings.Contains(meta, "白橡木") || strings.Contains(meta, "不应发送") {
				t.Fatal("missing frozen style or raw notes leaked")
			}
		})
	}
}

func TestSpatialVisionPersistsSourceRatioAndRejectsChangedCandidate(t *testing.T) {
	f := newSpatialVisionFixture(t)
	f.result = thumbnailTestImage(t, 384, 512, "png")
	f.model.answer = strings.Replace(f.model.answer, `"room"`, `"whole_floor"`, 1)
	f.goal.Spatial = &spatialState{Status: "checking", Total: 1, Limit: 1, Unit: 5}
	if err := f.goal.acceptSpatialReview(f.check(t, SpatialRepair)); err != nil {
		t.Fatal(err)
	}
	state := f.in.Tasks.(*taskStateFake).state
	if err := f.goal.store(state); err != nil {
		t.Fatal(err)
	}
	restored, err := loadDesignGoal(state)
	if err != nil {
		t.Fatal(err)
	}
	_, raw, err := restored.spatialCall()
	var args ImageToolArguments
	if err != nil || json.Unmarshal(raw, &args) != nil || args.AspectRatio != "3:4" {
		t.Fatalf("portrait repair changed orientation: %v %s", err, raw)
	}
	if err := restored.acceptSpatialImage("art_"+repeatHex('7'), "execution"); err != nil {
		t.Fatal(err)
	}
	target, _ := restored.spatialTarget()
	f.goal = restored
	f.in.DesignTarget = &target
	f.result = thumbnailTestImage(t, 512, 384, "png")
	f.model.answer = spatialTestAnswer
	v := f.check(t, SpatialReviewNeeded)
	if len(f.model.calls) != 1 || !strings.Contains(v.Evidence, "比例") {
		t.Fatal("mismatched candidate sent to model")
	}
	if err := restored.acceptSpatialReview(v); err != nil || restored.Spatial.Status != "needs_review" {
		t.Fatal("changed candidate replaced original")
	}
}

func TestSpatialVisionPlanMarkCannotHideWeakOrMissingRoom(t *testing.T) {
	b := &analyzePlanBox{X: 25, Y: 25, Width: 40, Height: 30}
	im := image.NewRGBA(image.Rect(0, 0, 512, 384))
	for y := 0; y < 384; y++ {
		for x := 0; x < 512; x++ {
			// The high-contrast border is unrelated to the selected room.
			c := color.RGBA{R: 23, G: 22, B: 22, A: 255}
			if x < 100 {
				c = color.RGBA{R: 255, G: 255, B: 255, A: 255}
			}
			if x > 125 && x < 235 {
				c = color.RGBA{R: 11, G: 10, B: 12, A: 255}
			}
			im.SetRGBA(x, y, c)
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, im); err != nil {
		t.Fatal(err)
	}
	if _, reason := spatialImage(data.Bytes(), "image/png", b); reason == "" {
		t.Fatal("contrast below 12 levels rounded up, or the overview border affected the check")
	}
}

func TestSpatialVisionLegacyRatioAndUnsupportedSource(t *testing.T) {
	f := newSpatialVisionFixture(t)
	f.result = thumbnailTestImage(t, 608, 288, "png")
	f.model.answer = strings.Replace(f.model.answer, `"room"`, `"whole_floor"`, 1)
	v := f.check(t, SpatialReviewNeeded)
	if !strings.Contains(v.Evidence, "比例") {
		t.Fatal("unsupported canvas must not be guessed")
	}
	f.goal.Spatial = &spatialState{Status: "repairing", Total: 1, Checked: 1, Limit: 1, Unit: 5, Issues: []spatialIssue{{TargetID: "D1P1R1", Correction: "还原原图视角", Status: "repair"}}}
	_, raw, err := f.goal.spatialCall()
	var args ImageToolArguments
	if err != nil || json.Unmarshal(raw, &args) != nil || args.AspectRatio != "4:3" {
		t.Fatalf("legacy repair arguments must remain stable: %v %s", err, raw)
	}
}

func TestSpatialVisionHonorsReviewedRoomOnlyOnFrozenPage(t *testing.T) {
	for _, scenario := range []string{"move", "add", "changed_box", "changed_page", "missing_plan", "not_confirmed"} {
		t.Run(scenario, func(t *testing.T) {
			f := newSpatialVisionFixture(t)
			f.goal.LastRun = f.goal.Version
			f.goal.Intent.Action = "generate"
			for i := range f.goal.Items {
				f.goal.Items[i].ArtifactID = ""
			}
			f.goal.refreshQuote(20, "", f.goal.LastRun)
			state := f.in.Tasks.(*taskStateFake).state
			form, err := f.goal.reviewForm(state)
			if err != nil {
				t.Fatal(err)
			}
			floor := &form.Floors[0]
			if scenario == "add" {
				floor.Rooms = append(floor.Rooms, PlanRoom{Name: "储物间", Box: &analyzePlanBox{X: 61, Y: 22, Width: 14, Height: 21}})
			} else {
				floor.Rooms[0].Box.X = 8
			}
			if err := f.goal.applyPlanReview(state, form); err != nil {
				t.Fatal(err)
			}
			f.goal, err = loadDesignGoal(state)
			if err != nil {
				t.Fatal(err)
			}
			target := &f.goal.Items[len(f.goal.Items)-1]
			target.ArtifactID = "art_" + repeatHex('b')
			f.model.answer = strings.Replace(f.model.answer, "D1P1R1", target.ID, 1)
			f.in.Call.Arguments = json.RawMessage(fmt.Sprintf(`{"target_id":"%s"}`, target.ID))
			switch scenario {
			case "move", "add":
				f.check(t, SpatialPass)
				return
			case "changed_box":
				target.RoomBox.X = 14
			case "changed_page":
				ref, err := f.store.Put(context.Background(), 41, 50, "image/png", thumbnailTestImage(t, 540, 390, "png"))
				if err != nil {
					t.Fatal(err)
				}
				f.goal.PageAssets[target.pageKey()] = ref
			case "missing_plan":
				state.Plan = nil
			case "not_confirmed":
				f.goal.PlanRevision = 0
			}
			f.check(t, SpatialReviewNeeded)
			if len(f.model.calls) != 0 {
				t.Fatal("unverified room sent to model")
			}
		})
	}
}
