package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"service/agent/whitebox"
)

// Build from measured spaces, never from previously generated OBJ/image files.
// The two common-area polygons are independent observations. Only their
// intersection outside rooms can become additional standing support.
func runSurvey(ctx context.Context, in io.Reader, out io.Writer) error {
	var r struct {
		Page    string
		Spaces  []whitebox.Space
		Changes []whitebox.Change
		Landing [][]whitebox.Point
	}
	const size = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(in, size+1))
	if err != nil || len(raw) > size {
		return errors.New("invalid survey size")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&r) != nil || dec.Decode(new(any)) != io.EOF || len(r.Page) > 64 ||
		(len(r.Landing) != 0 && len(r.Landing) != 2) {
		return errors.New("invalid survey input")
	}
	for _, sp := range r.Spaces {
		if len(sp.ID) > 128 {
			return errors.New("invalid survey space")
		}
	}
	floor, spaces, decisions, err := whitebox.Repair(ctx, r.Page, r.Spaces, r.Changes)
	if err != nil {
		return err
	}
	if len(r.Landing) == 2 {
		if err := floor.AddLanding(spaces, r.Landing[0], r.Landing[1]); err != nil {
			return err
		}
	}
	var obj bytes.Buffer
	if err := floor.Mesh.OBJ(&obj); err != nil {
		return err
	}
	if obj.Len() > 12<<20 {
		return errors.New("survey mesh too large for visibility check")
	}
	return json.NewEncoder(out).Encode(struct {
		Floor     *whitebox.Scene     `json:"floor"`
		Decisions []whitebox.Decision `json:"decisions"`
		OBJ       string              `json:"obj"`
	}{floor, decisions, obj.String()})
}

// Test proposed cabinet-line classifications before applying any. Each
// counterfactual holds every other screen in place, including in other rooms.
func surveyProbes(ctx context.Context, in io.Reader, out io.Writer) error {
	const size = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(in, size+1))
	var r input
	if err != nil || len(raw) > size || json.Unmarshal(raw, &r) != nil || len(r.Candidates) > 128 ||
		len(r.Suppressed) > 4 || len(r.Components) > 8192 || len(r.Finishes) > 8192 ||
		len(r.Subjects) != 1 || r.Scale < .0001 || r.Scale > 1 {
		return errors.New("invalid survey probe")
	}
	controls, _, final, decor, err := r.geometry(ctx)
	if err != nil {
		return err
	}
	type sample struct {
		Before  map[int]int         `json:"before"`
		Without map[int]map[int]int `json:"without"`
	}
	frames := make([]sample, 0, len(r.Candidates))
	for _, camera := range r.Candidates {
		baseline, err := controls.baseline.Measure(ctx, camera, 960)
		if err != nil {
			return err
		}
		frame := sample{baseline.Front, map[int]map[int]int{}}
		for _, s := range controls.individual {
			result, err := s.survey.Measure(ctx, camera, 960)
			if err != nil {
				return err
			}
			frame.Without[s.blocker] = result.Front
		}
		frames = append(frames, frame)
	}
	return json.NewEncoder(out).Encode(struct {
		Frames      []sample              `json:"frames"`
		Decorations []whitebox.Decoration `json:"decorations"`
		Triangles   int                   `json:"triangles"`
	}{frames, decor, len(final)})
}
