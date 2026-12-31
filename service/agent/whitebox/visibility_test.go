package whitebox

import (
	"context"
	"testing"
)

func TestSightSurveyMeasuresFrontsOutsidePrimaryTargets(t *testing.T) {
	panel := func(x float64, id int) []Face {
		a, b, c, d := Vec{x, -1, 0}, Vec{x, 1, 0}, Vec{x, 1, 2}, Vec{x, -1, 2}
		return []Face{{A: a, B: b, C: c, ID: id}, {A: a, B: c, C: d, ID: id}}
	}
	faces := append(panel(2, 2), panel(3, 2)...)
	faces = append(faces, panel(4, 1)...)
	components := []Component{{Part: Part{Kind: "table"}, Index: 1}, {Part: Part{Kind: "cabinet", Back: "b"}, Index: 2}}
	ctx := context.Background()
	for _, hide := range []bool{false, true} {
		if hide {
			faces = append(faces, panel(1, 3)...)
		}
		survey, err := NewSightSurvey(ctx, faces, components, .01, []int{1})
		if err != nil {
			t.Fatal(err)
		}
		q, err := survey.Measure(ctx, Camera{Eye: Vec{0, 0, 1}, Look: Vec{1, 0, 1}, FOV: 90}, 40)
		if err != nil {
			t.Fatal(err)
		}
		front, ok := q.Front[2]
		if !ok || front != q.Hits[2] || (front == 0) != hide || len(q.Subjects) != 1 {
			t.Fatal("hidden panel, unbound panel and unmeasured panel must remain distinct", q)
		}
	}
}

func TestSightSurveyCountsOcclusionWithNoImages(t *testing.T) {
	// A 20 x 20 square on a 40 x 30 projection. An intervening half
	// width panel is closer and hides exactly its left half.
	square := func(x, y float64, id int) []Face {
		a, b, c, d := Vec{x, -x / 2, 1 - x/2}, Vec{x, y, 1 - x/2}, Vec{x, y, 1 + x/2}, Vec{x, -x / 2, 1 + x/2}
		return []Face{{A: a, B: b, C: c, ID: id}, {A: a, B: c, C: d, ID: id}}
	}
	ctx := context.Background()
	parts := []Component{{Part: Part{Kind: "table"}, Index: 1}, {Part: Part{Kind: "partition"}, Index: 2}}
	lens := Camera{Eye: Vec{0, 0, 1}, Look: Vec{1, 0, 1}, FOV: 90}
	survey, err := NewSightSurvey(ctx, append(square(2, 1, 1), square(1, 0, 2)...), parts, .01, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	q, err := survey.Measure(ctx, lens, 40)
	if err != nil {
		t.Fatal(err)
	}
	if q.Hits[1] != 200 || q.Hits[2] != 200 || q.Hits[0] != 800 || q.Subjects[1].Isolated != 400 || q.Subjects[1].Blockers[2] != 200 || q.Subjects[1].Parts["other"] != 200 || q.Subjects[1].InFrame < .99999 {
		t.Fatalf("unexpected ray census %+v %+v", q, q.Subjects[1])
	}
	if _, err := survey.Measure(ctx, lens, 5000); err == nil {
		t.Fatal("unbounded survey")
	}
	base, err := NewSightSurvey(ctx, square(2, 1, 1), parts, .01, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	paired, err := base.MeasureAgainst(ctx, lens, 40, survey)
	if err != nil || paired.Overlap[1] != 200 || paired.Hits[1] != 400 {
		t.Fatalf("different rays counted as common source evidence: %+v %v", paired, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := survey.Measure(cancelled, lens, 40); err == nil {
		t.Fatal("ignored cancellation")
	}
	if _, err := NewSightSurvey(ctx, square(2, 1, 1), parts, .01, []int{2}); err == nil {
		t.Fatal("unbound subject")
	}
}

func TestSightSurveyDoesNotAcceptNearClippedFragments(t *testing.T) {
	f := Face{ID: 1, A: Vec{-1, 0, 0}, B: Vec{1, -1, 0}, C: Vec{1, 1, 2}}
	ctx := context.Background()
	survey, err := NewSightSurvey(ctx, []Face{f}, []Component{{Part: Part{Kind: "table"}, Index: 1}}, .01, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	camera := Camera{Eye: Vec{0, 0, 1}, Look: Vec{1, 0, 1}, FOV: 90}
	result, err := survey.Measure(ctx, camera, 40)
	if err != nil || !result.Subjects[1].NearClipped {
		t.Fatal("near plane ignored")
	}
}
