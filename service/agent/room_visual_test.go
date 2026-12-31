package agent

import (
	"strings"
	"testing"
)

func TestRoomVisualPerspectiveNeedsNoDimensionLabels(t *testing.T) {
	f := structuralReviewFixture(t)
	target := &f.goal.Items[1]
	target.Structure.DimensionStatus = "unverified"
	f.model.answer = strings.Replace(structureTestAnswer(*target), `"dimensions":"match"`, `"dimensions":"not_visible"`, 1)
	v := f.check(t, SpatialPass)
	if v.Visual == nil || v.Visual.Dimensions != "unverified" || v.Visual.Grade != "A" || !strongSpatialPass(&v, target.ID, target.ArtifactID) {
		t.Fatal(v)
	}
}

func TestRoomVisualDimensionProvenance(t *testing.T) {
	room := withRoomCamera(strings.Replace(preflightExample, `"x":0,"y":0.2,"width":0.3,"height":0.4`, `"x":0,"y":0,"width":0.75,"height":0.75`, 1), strings.Replace(cameraExample, `"fov"`, `"blockers":[],"fov"`, 1))
	room = withStructureFixture(room, "{}")
	for _, tc := range []struct {
		parts string
		n     int
		want  string
	}{{"3,7", 0, "unverified"}, {"3,7", 2, "checked"}, {"3,7", 1, "hold"}, {"3,6", 2, "hold"}} {
		src := strings.Replace(room, `"walls":`, `"chain":{"total_mm":10,"parts_mm":[`+tc.parts+`]},"walls":`, tc.n)
		g, err := NewRoomPreflightGate(t.Context(), 11, 45, 700, []string{"att_" + strings.Repeat("b", 32)}, []byte("["+src+"]"))
		if err != nil {
			t.Fatal(err)
		}
		c := g.reports["D1P1R1"].Control
		if tc.want == "hold" {
			if len(c.Views) > 0 {
				t.Fatal(c)
			}
			continue
		}
		if len(c.Views) != 1 || c.Views[0].DimensionStatus != tc.want || len(c.Views[0].Origins) == 0 || len(c.Views[0].Polygon) == 0 {
			t.Fatal(c)
		}
	}
}

func TestRoomVisualGradesKeepNonVisualGates(t *testing.T) {
	for _, tc := range []struct{ name, from, to, grade, verdict string }{
		{"low confidence", `"confidence":0.96`, `"confidence":0.77`, "", SpatialReviewNeeded},
		{"quality", `"clear"`, `"blurred"`, "", SpatialReviewNeeded},
		{"changed door", `"openings":"match","layout":"match"`, `"openings":"conflict","layout":"match"`, "D", SpatialReviewNeeded},
		{"uncertain wall", `"layout":"match"`, `"layout":"uncertain"`, "C", SpatialReviewNeeded},
		{"sofa", `"furniture_layout":"match"`, `"furniture_layout":"conflict"`, "B", SpatialReviewNeeded},
		{"optional occlusion", `"proportions":"match"`, `"proportions":"uncertain"`, "A", SpatialPass},
		{"mirror", `"orientation":"match"`, `"orientation":"conflict"`, "D", SpatialReviewNeeded},
		{"removed divider", `"preserved"`, `"broken"`, "D", SpatialReviewNeeded},
		{"insufficient evidence", `"visibility":"visible","wall":"front","side":"left"`, `"visibility":"not_visible","wall":"unknown","side":"unknown"`, "C", SpatialReviewNeeded},
		{"malformed", `"no":1`, `"no":3`, "C", SpatialReviewNeeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := structuralReviewFixture(t)
			target := &f.goal.Items[1]
			target.Structure.DimensionStatus = "checked"
			raw := strings.Replace(structureTestAnswer(*target), `"dimensions":"match"`, `"dimensions":"not_visible"`, 1)
			f.model.answer = strings.Replace(raw, tc.from, tc.to, 1)
			if raw == f.model.answer {
				t.Fatal(tc.from)
			}
			v := f.check(t, tc.verdict)
			if tc.grade == "" {
				if v.Visual != nil {
					t.Fatal(v.Visual)
				}
				return
			}
			if v.Visual == nil || v.Visual.Grade != tc.grade || v.Visual.Dimensions != "checked" {
				t.Fatal(v.Visual, v)
			}
			if tc.name == "optional occlusion" && (v.Visual.Coverage != 90 || v.Visual.Score != 100) {
				t.Fatal(v.Visual)
			}
			if tc.name == "sofa" && (v.Visual.Coverage != 100 || v.Visual.Score != 95) {
				t.Fatal(v.Visual)
			}
		})
	}
}

func TestRoomVisualSharedRunMustHaveBoundAnswer(t *testing.T) {
	f := structuralReviewFixture(t)
	target := &f.goal.Items[1]
	target.Structure.DimensionStatus = "unverified"
	target.Structure.Shared = []sharedRun{{ID: "run11", Kind: "counter", Start: [2]int{125, 34}, End: [2]int{327, 34}}}
	f.model.answer = structureTestAnswer(*target)
	if v := f.check(t, SpatialReviewNeeded); v.Visual != nil {
		t.Fatal(v)
	}
	f.model.answer = `{"image":` + f.model.answer + `,"runs":[{"no":1,"state":"interrupted","evidence":"右侧台面提前终止"}]}`
	v := f.check(t, SpatialReviewNeeded)
	if v.Visual == nil || v.Visual.Shared != "n" || v.Visual.Grade != "D" {
		t.Fatal(v)
	}
	f.model.answer = strings.Replace(f.model.answer, "interrupted", "continuous", 1)
	v = f.check(t, SpatialPass)
	if v.Visual == nil || v.Visual.Shared != "y" {
		t.Fatal(v)
	}
	f.model.answer = strings.Replace(f.model.answer, `"no":1,"state"`, `"no":2,"state"`, 1)
	f.check(t, SpatialReviewNeeded)
}

func TestRoomVisualJointVerdictInProgressAndBook(t *testing.T) {
	g := designGoal{Items: jointReviewFrames(), RoomChecks: true}
	g.Intent.Workflow = "design_document"
	for i := range g.Items {
		t := &g.Items[i]
		t.Structure.DimensionStatus = "unverified"
		v := t.Inspection
		v.Verdict = SpatialPass
		v.Evidence = "可见空间吻合"
		v.Issue = "none"
		v.Visual.Dimensions = "unverified"
		v.Visual.Framing = "match"
		v.Visual.Score = 100
		v.Visual.Coverage = 100
		v.bindRoomImage(*t, bookHash([]byte(t.ID)))
	}
	g.collectRoomChecks()
	if g.Spatial == nil || g.Spatial.Status != "completed" || g.pendingSpatialReview() || !strings.Contains(g.editionReviewNote(false), "原图尺寸待核") {
		t.Fatal(g.Spatial, g.editionReviewNote(false))
	}
	g.Spatial = nil
	g.Items[1].Inspection.Visual.Walls = "a-"
	g.Items[1].Inspection.Visual.Covered = 1
	g.collectRoomChecks()
	if g.Spatial == nil || g.Spatial.Status != "needs_review" || !g.pendingSpatialReview() {
		t.Fatal(g.Spatial)
	}
	p := QueryDesignProgress{Items: make([]QueryDesignItem, 2)}
	for i := range p.Items {
		p.Items[i].RoomCheck = SpatialPass
	}
	p.attachRoomVisuals(g.Items)
	for i, r := range p.Items {
		if r.RoomVisual == nil || r.RoomVisual.Joint != "review" || r.RoomCheck != SpatialReviewNeeded || len(r.RoomVisual.Notes) == 0 {
			t.Fatal(i, r)
		}
		if g.Items[i].Inspection.Verdict != SpatialPass {
			t.Fatal("joint review modified raw receipt")
		}
	}
}

func TestRoomVisualStrongPassCannotBypassGates(t *testing.T) {
	v := SpatialReview{TargetID: "x", ArtifactID: "a", Verdict: SpatialPass, Issue: "none", Confidence: .97, Evidence: "正常观察", Visual: &RoomVisualAssessment{Grade: "A", Facing: "c", Score: 98, Coverage: 91, Dimensions: "unverified", Framing: "different"}}
	if strongSpatialPass(&v, "x", "a") {
		t.Fatal("frame mismatch")
	}
	v.Visual.Framing = "match"
	v.Visual.Coverage = 70
	if strongSpatialPass(&v, "x", "a") {
		t.Fatal("low coverage")
	}
	v.Visual.Coverage = 90
	if !strongSpatialPass(&v, "x", "a") {
		t.Fatal("valid visual pass rejected")
	}
	c := cloneSpatialReview(v)
	c.Visual.Grade = "D"
	if v.Visual.Grade != "A" {
		t.Fatal("shared mutable review")
	}
}

func TestRoomVisualInvalidEvidenceCannotRequestRepair(t *testing.T) {
	for _, wrong := range []string{`"view":"whole_floor"`, `"view":"other"`} {
		f := structuralReviewFixture(t)
		item := &f.goal.Items[1]
		item.Structure.DimensionStatus = "unverified"
		f.model.answer = strings.NewReplacer(`"view":"room"`, wrong, `"partition":"preserved"`, `"partition":"broken"`, `"no":1`, `"no":3`).Replace(structureTestAnswer(*item))
		if v := f.check(t, SpatialReviewNeeded); v.Visual != nil || v.Correction != "" || v.Box != nil {
			t.Fatal(v)
		}
	}
}

func TestRoomVisualPartialOpeningsCannotExemptWholeCategory(t *testing.T) {
	f := structuralReviewFixture(t)
	item := &f.goal.Items[1]
	item.Structure.DimensionStatus = "unverified"
	item.Structure.Camera.Targets[1].Kind = "window"
	f.model.answer = strings.Replace(structureTestAnswer(*item), `"openings":"match"`, `"openings":"not_visible"`, 1)
	if v := f.check(t, SpatialReviewNeeded); v.Visual.Grade != "C" {
		t.Fatal(v)
	}
}

func TestRoomVisualVisibleFixtureCannotBeNotApplicable(t *testing.T) {
	f := structuralReviewFixture(t)
	item := &f.goal.Items[1]
	item.Structure.DimensionStatus = "unverified"
	f.model.answer = strings.Replace(structureTestAnswer(*item), `"fixed_features":"match"`, `"fixed_features":"not_applicable"`, 1)
	if v := f.check(t, SpatialReviewNeeded); v.Visual.Grade != "C" {
		t.Fatal(v)
	}
}
