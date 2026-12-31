// Command agent_visibility_check measures achievable camera coverage by ray
// intersection. Its entire interface is JSON on stdin/stdout. It has no image
// writer, file lookup, rendering path or proposal authorization.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"time"

	"service/agent/whitebox"
)

type input struct {
	OBJ        string                    `json:"obj"`
	Scale      float64                   `json:"scale"`
	Components []whitebox.Component      `json:"components"`
	Finishes   map[int]whitebox.Finish   `json:"finishes"`
	Poses      []whitebox.FurniturePose  `json:"poses"`
	Assets     []whitebox.CatalogBinding `json:"assets"`
	Subjects   []int                     `json:"subjects"`
	Suppressed map[int][]int             `json:"suppressed"`
	Candidates []whitebox.Camera         `json:"candidates"`
}
type result struct {
	Index    int                  `json:"index"`
	Final    whitebox.SightResult `json:"final"`
	Support  map[int]int          `json:"support"`
	Original map[int]int          `json:"original"`
	Baseline map[int]int          `json:"baseline"`
	Panels   []projection         `json:"panels"`
	Overlap  map[int]int          `json:"overlap"`
}
type output struct {
	Candidates   int                   `json:"candidates"`
	Shortlist    int                   `json:"shortlist"`
	Decorations  []whitebox.Decoration `json:"decorations"`
	Triangles    int                   `json:"triangles"`
	Measurements []result              `json:"measurements"`
}

type projection struct {
	Blocker             int `json:"blocker"`
	Fixture             int `json:"fixture"`
	FrontBefore         int `json:"front_before"`
	FrontWithoutBlocker int `json:"front_without_blocker"`
	FrontAfter          int `json:"front_after"`
}

type controlSurveys struct {
	base, baseline *whitebox.SightSurvey
	individual     []screenSurvey
}

type screenSurvey struct {
	blocker  int
	fixtures []int
	survey   *whitebox.SightSurvey
}

// Each counterfactual removes just one inferred screen. Removing them
// together can turn two obstructed fronts into false independent evidence.
func (r *input) controls(ctx context.Context, original, derived []whitebox.Face) (*controlSurveys, error) {
	survey := func(faces []whitebox.Face) (*whitebox.SightSurvey, error) {
		return whitebox.NewSightSurvey(ctx, faces, r.Components, r.Scale, r.Subjects)
	}
	base, err := survey(derived)
	if err != nil {
		return nil, err
	}
	m := &controlSurveys{base: base, baseline: base}
	if len(r.Suppressed) == 0 {
		return m, nil
	}
	m.baseline, err = survey(original)
	if err != nil {
		return nil, err
	}
	ids := make([]int, 0, len(r.Suppressed))
	for id := range r.Suppressed {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		probe := base
		if len(ids) > 1 {
			probe, err = survey(slices.DeleteFunc(slices.Clone(original), func(f whitebox.Face) bool { return f.ID == id }))
			if err != nil {
				return nil, err
			}
		}
		m.individual = append(m.individual, screenSurvey{id, r.Suppressed[id], probe})
	}
	return m, nil
}

func (s *controlSurveys) inspect(ctx context.Context, c whitebox.Camera, width int, base whitebox.SightResult, record *result) error {
	baseline := base
	var err error
	if s.baseline != s.base {
		baseline, err = s.baseline.Measure(ctx, c, width)
		if err != nil {
			return err
		}
	}
	record.Baseline = baseline.Hits
	for _, p := range s.individual {
		removed := base
		if p.survey != s.base {
			removed, err = p.survey.Measure(ctx, c, width)
			if err != nil {
				return err
			}
		}
		for _, id := range p.fixtures {
			a, okA := baseline.Front[id]
			b, okB := removed.Front[id]
			d, okD := record.Final.Front[id]
			if okA && okB && okD {
				record.Panels = append(record.Panels, projection{p.blocker, id, a, b, d})
			}
		}
	}
	return nil
}

func (r *input) geometry(ctx context.Context) (*controlSurveys, []whitebox.Face, []whitebox.Face, []whitebox.Decoration, error) {
	raw, maxID, err := whitebox.ParseOBJ([]byte(r.OBJ))
	if err != nil || maxID > 65535 {
		return nil, nil, nil, nil, errors.New("invalid sight OBJ")
	}
	spec := whitebox.MaterialSpec{Scale: r.Scale, Components: r.Finishes}
	parts := map[int]whitebox.Component{}
	for _, p := range r.Components {
		parts[p.Index] = p
		if p.Index != 0 && spec.Components[p.Index].Kind != p.Kind {
			return nil, nil, nil, nil, errors.New("missing material component")
		}
	}
	derived := raw
	if len(r.Suppressed) > 0 {
		for i, fixtures := range r.Suppressed {
			p := parts[i]
			if i <= 0 || p.Kind != "partition" || p.Back != "" || p.Depth != 0 || p.Opposite != nil ||
				len(fixtures) == 0 || len(fixtures) > 16 || !slices.ContainsFunc(raw, func(f whitebox.Face) bool { return f.ID == i }) {
				return nil, nil, nil, nil, errors.New("invalid suppressed screen")
			}
		}
		derived = slices.DeleteFunc(slices.Clone(raw), func(f whitebox.Face) bool { return r.Suppressed[f.ID] != nil })
	}
	controls, err := r.controls(ctx, raw, derived)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	detailed, _ := whitebox.RefineFurniture(derived, spec)
	posed, err := whitebox.PoseFurniture(detailed, spec, r.Poses)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	support, err := whitebox.ApplyCatalog(posed, spec, r.Assets)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	final, _, decor, err := whitebox.FurnishScene(support, spec)
	return controls, support, final, decor, err
}

// Coarse measurements rank candidates only. No coarse count is returned as
// evidence or checked against the delivery thresholds.
func rank(q whitebox.SightResult, ids []int) float64 {
	total := float64(q.Samples)
	margin := .30 - float64(q.Hits[0])/total
	primary := 0.
	for _, id := range ids {
		t := q.Subjects[id]
		if t.NearClipped || t.Isolated == 0 {
			return -2
		}
		fraction := float64(q.Hits[id]) / total
		primary = max(primary, fraction)
		margin = min(margin, t.InFrame-.88, float64(q.Hits[id])/float64(t.Isolated)-.60, (fraction-.0015)*12)
	}
	return min(margin, (primary-.02)*3)
}

func run(ctx context.Context, in io.Reader, out io.Writer) error {
	const limit = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(raw) > limit {
		return errors.New("oversized survey")
	}
	var req input
	if err = json.Unmarshal(raw, &req); err != nil {
		return err
	}
	if len(req.Candidates) < 1 || len(req.Candidates) > 2048 || len(req.Subjects) < 1 || len(req.Subjects) > 8 ||
		len(req.Components) > 8192 || len(req.Finishes) > 8192 || len(req.Suppressed) > 4 || req.Scale < .0001 || req.Scale > 1 {
		return errors.New("invalid sight search limits")
	}
	controls, support, final, decor, err := req.geometry(ctx)
	if err != nil {
		return err
	}
	survey, err := whitebox.NewSightSurvey(ctx, final, req.Components, req.Scale, req.Subjects)
	if err != nil {
		return err
	}
	stats := output{Candidates: len(req.Candidates), Decorations: decor, Triangles: len(final), Measurements: []result{}}
	type candidate struct {
		i     int
		score float64
	}
	var pool []candidate
	for i, c := range req.Candidates {
		if c.Eye[2] < 1.1 || c.Eye[2] > 1.65 {
			return errors.New("invalid eye height")
		}
		counts, err := survey.Measure(ctx, c, 36)
		if err != nil {
			return err
		}
		score := rank(counts, req.Subjects)
		if score >= -.06 {
			stats.Shortlist++
		}
		pool = append(pool, candidate{i, score})
	}
	slices.SortStableFunc(pool, func(x, y candidate) int {
		if x.score > y.score {
			return -1
		}
		if x.score < y.score {
			return 1
		}
		return 0
	})
	before, err := whitebox.NewSightSurvey(ctx, support, req.Components, req.Scale, req.Subjects)
	if err != nil {
		return err
	}
	for _, cand := range pool {
		c := req.Candidates[cand.i]
		if len(stats.Measurements) > 0 && (cand.score < -.06 || len(stats.Measurements) >= 3) {
			break
		}
		if slices.ContainsFunc(stats.Measurements, func(prev result) bool {
			eye := req.Candidates[prev.Index].Eye
			return math.Hypot(eye[0]-c.Eye[0], eye[1]-c.Eye[1]) < .10 && math.Abs(eye[2]-c.Eye[2]) < .10
		}) {
			continue
		}
		measured, err := survey.Measure(ctx, c, 960)
		if err != nil {
			return err
		}
		record := result{Index: cand.i, Final: measured}
		if rank(measured, req.Subjects) >= 0 {
			previous, err := before.Measure(ctx, c, 960)
			if err != nil {
				return err
			}
			initial, err := controls.base.MeasureAgainst(ctx, c, 960, survey)
			if err != nil {
				return err
			}
			record.Support, record.Original = previous.Hits, initial.Hits
			record.Overlap = initial.Overlap
			if err := controls.inspect(ctx, c, 960, initial, &record); err != nil {
				return err
			}
		}
		stats.Measurements = append(stats.Measurements, record)
	}
	return json.NewEncoder(out).Encode(stats)
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	task := run
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--survey":
			task = runSurvey
		case "--survey-probes":
			task = surveyProbes
		default:
			fmt.Fprintln(os.Stderr, "invalid survey option")
			os.Exit(2)
		}
	} else if len(os.Args) > 2 {
		fmt.Fprintln(os.Stderr, "invalid survey options")
		os.Exit(2)
	}
	if err := task(ctx, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
