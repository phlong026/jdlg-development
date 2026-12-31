package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"service/agent/whitebox"
)

func TestControlSurveysOnlyRemoveTheBoundBlocker(t *testing.T) {
	square := func(x float64, id int) []whitebox.Face {
		a, b, c, d := whitebox.Vec{x, -1, 0}, whitebox.Vec{x, 1, 0}, whitebox.Vec{x, 1, 2}, whitebox.Vec{x, -1, 2}
		return []whitebox.Face{{A: a, B: b, C: c, ID: id}, {A: a, B: c, C: d, ID: id}}
	}
	derived := append(square(2, 2), square(3, 2)...)
	derived = append(derived, square(4, 1)...)
	original := append(append([]whitebox.Face{}, derived...), square(1, 3)...)
	original = append(original, square(1.5, 4)...)
	req := input{Scale: .01, Subjects: []int{1}, Suppressed: map[int][]int{3: {2}, 4: {2}},
		Components: []whitebox.Component{{Part: whitebox.Part{Kind: "table"}, Index: 1},
			{Part: whitebox.Part{Kind: "cabinet", Back: "b"}, Index: 2},
			{Part: whitebox.Part{Kind: "partition"}, Index: 3}, {Part: whitebox.Part{Kind: "partition"}, Index: 4}}}
	ctx := context.Background()
	controls, err := req.controls(ctx, original, derived)
	if err != nil {
		t.Fatal(err)
	}
	c := whitebox.Camera{Eye: whitebox.Vec{0, 0, 1}, Look: whitebox.Vec{1, 0, 1}, FOV: 90}
	final, err := controls.base.Measure(ctx, c, 40)
	if err != nil {
		t.Fatal(err)
	}
	r := result{Final: final}
	if err := controls.inspect(ctx, c, 40, final, &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Panels) != 2 || r.Baseline[3] == 0 || r.Final.Hits[3] > 0 {
		t.Fatal(r)
	}
	for _, p := range r.Panels {
		if p.FrontBefore != 0 || p.FrontWithoutBlocker != 0 || p.FrontAfter != 400 {
			t.Fatal("removing multiple screens cannot prove individual clearance", p)
		}
	}
}

func TestRejectsMissingObjectAndUnboundedWork(t *testing.T) {
	for _, input := range []string{`{}`, `{"obj":"v 0 0 0","scale":0.007,"subjects":[1]}`, `{"obj":"/a/path","scale":0.007}`} {
		var out bytes.Buffer
		if err := run(context.Background(), strings.NewReader(input), &out); err == nil || out.Len() != 0 {
			t.Fatal("accepted incomplete scene")
		}
	}
}
