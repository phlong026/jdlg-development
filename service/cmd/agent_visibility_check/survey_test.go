package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"service/agent/whitebox"
)

func TestSurveyRebuildsSharedApertureAndBlockers(t *testing.T) {
	const readings = `{"page":"D2P9","spaces":[
      {"id":"l","plan":{"outline":[[0,0],[400,0],[400,300],[0,300]],"scale":0.01,"height":2.9,
      "cuts":[{"kind":"door","a":[400,100],"b":[400,200]}],
      "blockers":[[[100,150],[200,150]]]}},
      {"id":"r","plan":{"outline":[[412,0],[712,0],[712,300],[412,300]],"scale":0.01,"height":2.9,
      "cuts":[{"kind":"door","a":[412,200],"b":[412,100]}]}}
    ],"landing":[[[0,300],[712,300],[712,450],[0,450]],[[0,310],[712,310],[712,500],[0,500]]]}`
	var b bytes.Buffer
	if err := runSurvey(context.Background(), strings.NewReader(readings), &b); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Floor whitebox.Scene
		OBJ   string
	}
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	faces, _, err := whitebox.ParseOBJ([]byte(got.OBJ))
	if err != nil || len(faces) == 0 || len(got.Floor.Links) != 1 || !got.Floor.Links[0].Passage ||
		len(got.Floor.Landing) != 1 || got.Floor.Landing[0][0][1] != 310 || got.Floor.Landing[0][2][1] != 450 ||
		!strings.Contains(got.OBJ, "g partition_") {
		t.Fatal("missing computed geometry", err, got.Floor)
	}
	for _, bad := range []string{readings + "{}", strings.Replace(readings, "412,100", "411,100", 1),
		strings.Replace(readings, "0.01", "0.04", 1), strings.Replace(readings, "spaces", "override", 1),
		strings.Replace(readings, "2.9", "3.5", 1)} {
		if err := runSurvey(context.Background(), strings.NewReader(bad), &bytes.Buffer{}); err == nil {
			t.Fatal("accepted inconsistent readings")
		}
	}
	if err := runSurvey(context.Background(), strings.NewReader(strings.ReplaceAll(readings, "2.9", "3.25")), &bytes.Buffer{}); err != nil {
		t.Fatal("consistent measured heights rejected", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runSurvey(ctx, strings.NewReader(readings), &bytes.Buffer{}); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestSurveyProbeMeasuresThePanelBehindASingleLine(t *testing.T) {
	ctx := context.Background()
	plan := whitebox.Plan{
		Outline:   []whitebox.Point{{0, 0}, {300, 0}, {300, 300}, {0, 300}},
		Furniture: []whitebox.Part{{Kind: "cabinet", A: whitebox.Point{20, 50}, B: whitebox.Point{80, 250}, Back: "d"}},
		Blockers:  [][2]whitebox.Point{{{80, 50}, {80, 250}}}, Scale: .01, Height: 3,
	}
	scene, err := whitebox.Assemble("office", []whitebox.Space{{ID: "desk", Plan: plan}})
	if err != nil {
		t.Fatal(err)
	}
	var mesh bytes.Buffer
	if err := scene.Mesh.OBJ(&mesh); err != nil {
		t.Fatal(err)
	}
	var line, fixture int
	spec := make(map[int]whitebox.Finish)
	for _, c := range scene.Components {
		spec[c.Index] = whitebox.Finish{Kind: c.Kind}
		if c.Kind == "partition" {
			line = c.Index
		}
		if c.Kind == "cabinet" {
			fixture = c.Index
		}
	}
	q := input{OBJ: mesh.String(), Scale: plan.Scale, Components: scene.Components, Finishes: spec,
		Subjects: []int{fixture}, Suppressed: map[int][]int{line: {fixture}},
		Candidates: []whitebox.Camera{{Eye: whitebox.Vec{2.8, 1.5, 1.4}, Look: whitebox.Vec{1, 1.5, 1.4}, FOV: 90}}}
	runProbe := func() ([]byte, error) {
		var b bytes.Buffer
		raw, e := json.Marshal(q)
		if e != nil {
			t.Fatal(e)
		}
		e = surveyProbes(ctx, bytes.NewReader(raw), &b)
		return b.Bytes(), e
	}
	answer, err := runProbe()
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Triangles int
		Frames    []struct {
			Before  map[int]int
			Without map[int]map[int]int
		}
	}
	if err := json.Unmarshal(answer, &result); err != nil || result.Triangles == 0 ||
		len(result.Frames) != 1 || result.Frames[0].Before[fixture] != 0 ||
		result.Frames[0].Without[line][fixture] < 100 {
		t.Fatal("unverified panel counterfactual", string(answer), err)
	}
	q.Suppressed = map[int][]int{fixture: {line}}
	if raw, err := runProbe(); err == nil || len(raw) > 0 {
		t.Fatal("removed a physical unit")
	}
}
