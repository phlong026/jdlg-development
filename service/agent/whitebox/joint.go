package whitebox

import (
	"context"
	"math"
	"math/bits"
	"slices"
)

// JointShot uses the same physical triangle IDs as the original plan. Source
// is the standing domain, which can differ from the owner of the subjects.
type JointShot struct {
	Camera    Camera       `json:"camera"`
	Quality   PhotoQuality `json:"quality"`
	Source    string       `json:"source"`
	Portal    string       `json:"portal,omitempty"`
	PNG       []byte       `json:"png,omitempty"`
	Landmarks []int        `json:"landmarks,omitempty"`
}

type JointPlan struct {
	Pass     bool        `json:"pass"`
	Reason   string      `json:"reason"`
	Expected []int       `json:"expected"`
	Shots    []JointShot `json:"shots"`
	Tried    int         `json:"tried"`
	Openings []string    `json:"openings"`
}

// Compare compositions using a fixed principal direction, not a new camera
// heading chosen after the fact. Refined views must pass the same portal test.
func (p *photoSearch) through(eye Vec) bool {
	if p.portal == nil {
		return true
	}
	for _, subject := range p.subjects {
		var center Vec
		for i := range center {
			center[i] = (subject.lo[i] + subject.hi[i]) / 2
		}
		if !p.portal.allows(eye, center) {
			return false
		}
	}
	return true
}

func (p *photoSearch) cross(ctx context.Context) (PhotoPlan, error) {
	var plan PhotoPlan
	pool, err := p.shortlist(ctx)
	if err != nil {
		return plan, err
	}
	for _, candidates := range [][]photoCandidate{pool, nil} {
		if candidates == nil {
			candidates = p.refine(pool)
		}
		candidates = slices.DeleteFunc(candidates, func(c photoCandidate) bool { return !p.through(c.camera.Eye) })
		if err = p.evaluate(ctx, candidates, 2, &plan); err != nil {
			return PhotoPlan{}, err
		}
		if plan.Selected.Pass {
			return plan, nil
		}
	}
	if plan.Selected.Standing && photoMargin(plan.Selected) > .70 {
		pool = p.nearby(plan.Camera)
		pool = slices.DeleteFunc(pool, func(c photoCandidate) bool { return !p.through(c.camera.Eye) })
		err = p.evaluate(ctx, pool, 2, &plan)
	}
	return plan, err
}

func distinctShot(a, b Camera) bool {
	return math.Hypot(a.Eye[0]-b.Eye[0], a.Eye[1]-b.Eye[1]) >= .18 ||
		math.Abs(a.Eye[2]-b.Eye[2]) >= .18 || math.Abs(turnAngle(heading(a)-heading(b)))*degrees >= 12
}

// Exact bounded set cover. Prefer fewer shots, then fewer trips outside the
// room, then a better weakest shot. No credit for repeating a pose.
func chooseCover(ids []int, shots []JointShot) []JointShot {
	if len(ids) == 0 || len(ids) > 32 || len(shots) > 48 {
		return nil
	}
	bitsOf := make([]uint64, len(shots))
	for i, s := range shots {
		if !s.Quality.Pass || !s.Quality.Standing {
			continue
		}
		for _, t := range s.Quality.Targets {
			j := slices.Index(ids, t.Index)
			if j < 0 || !t.Pass || !t.Visible {
				bitsOf[i] = 0
				break
			}
			bitsOf[i] |= 1 << j
		}
	}
	var result []JointShot
	bestOutside, bestMin := 4, -1.
	var visit func(int, uint64, []JointShot, int, float64)
	visit = func(next int, covered uint64, seq []JointShot, outside int, score float64) {
		if bits.OnesCount64(covered) == len(ids) {
			if result == nil || len(seq) < len(result) || len(seq) == len(result) && (outside < bestOutside || outside == bestOutside && score > bestMin) {
				result, bestOutside, bestMin = slices.Clone(seq), outside, score
			}
			return
		}
		if len(seq) >= 3 || result != nil && len(seq) >= len(result) {
			return
		}
		for i := next; i < len(shots); i++ {
			s := shots[i]
			if bitsOf[i]&^covered == 0 || slices.ContainsFunc(seq, func(old JointShot) bool { return !distinctShot(old.Camera, s.Camera) }) {
				continue
			}
			ext := outside
			if s.Portal != "" {
				ext++
			}
			visit(i+1, covered|bitsOf[i], append(seq, s), ext, min(score, s.Quality.Score))
		}
	}
	visit(0, 0, nil, 0, 100)
	return result
}

func PlanJoint(ctx context.Context, scene *Scene, room string, scale float64, original Camera, ids []int, base PhotoPlan, confirmed [][]Point, detail bool) (JointPlan, error) {
	out := JointPlan{Expected: slices.Clone(ids), Reason: "incomplete", Shots: []JointShot{}, Openings: []string{}}
	if ctx == nil || scene == nil || scene.Mesh == nil || !(scale >= .0001 && scale <= 1) || len(ids) > 32 || len(scene.Owners) != len(scene.Cells) {
		return out, errInput
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if len(ids) == 0 {
		out.Reason = "unbound"
		return out, nil
	}
	if _, err := photoSubjects(scene, room, ids); err != nil {
		return out, err
	}
	if len(base.Selected.Targets) != len(ids) {
		return out, errInput
	}
	for i, t := range base.Selected.Targets {
		if t.Index != ids[i] {
			return out, errInput
		}
	}
	if base.Selected.Pass && !detail {
		out.Pass, out.Reason = true, "preserved"
		out.Shots = []JointShot{{Camera: base.Camera, Quality: base.Selected, Source: room}}
		return out, nil
	}
	portals := photoPortals(scene, room, scale, confirmed)
	for _, p := range portals {
		out.Openings = append(out.Openings, p.ID)
	}
	var shots []JointShot
	budget := 40
	try := func(group []int, local bool) error {
		if local && budget > 0 {
			budget--
			q, err := PlanPhoto(ctx, scene, room, scale, original, group)
			if err != nil {
				return err
			}
			out.Tried += q.Tried
			if q.Selected.Pass {
				shots = append(shots, JointShot{Camera: q.Camera, Quality: q.Selected, Source: room})
				return nil
			}
		}
		subjects, err := photoSubjects(scene, room, group)
		if err != nil {
			return err
		}
		var best *JointShot
		for _, portal := range portals {
			if budget <= 0 {
				break
			}
			budget--
			p := photoSearch{scene: portal.Scene, room: portal.Owner, scale: scale, original: original, subjects: subjects, portal: &portal}
			q, e := p.cross(ctx)
			if e != nil {
				return e
			}
			out.Tried += q.Tried
			if q.Selected.Pass && (best == nil || betterPhoto(q.Selected, best.Quality)) {
				best = &JointShot{Camera: q.Camera, Quality: q.Selected, Source: portal.Source, Portal: portal.ID}
			}
		}
		if best != nil {
			shots = append(shots, *best)
		}
		return nil
	}
	if err := try(ids, false); err != nil {
		return out, err
	}
	if detail && base.Selected.Pass {
		// A secondary viewpoint can establish the relationship to a doorway.
		// It never upgrades a partial delivery to whole-room coverage.
		out.Pass, out.Reason = true, "preserved"
		out.Shots = []JointShot{{Camera: base.Camera, Quality: base.Selected, Source: room}}
		for _, id := range ids {
			if len(shots) > 0 || budget <= 0 || len(ids) == 1 {
				break
			}
			if e := try([]int{id}, false); e != nil {
				return out, e
			}
		}
		if len(shots) > 0 && distinctShot(shots[0].Camera, base.Camera) {
			out.Reason = "detail_pair"
			out.Shots = append(out.Shots, shots[0])
		}
		return out, nil
	}
	if len(shots) > 0 {
		out.Pass, out.Reason, out.Shots = true, "cross", shots
		return out, nil
	}
	// Do not silently drop a subject when the combinatorial budget is exhausted.
	if len(ids) > 5 {
		out.Reason = "split_limit"
		return out, nil
	}
	for size := len(ids) - 1; size > 0 && budget > 0; size-- {
		for mask := 1; mask < 1<<len(ids) && budget > 0; mask++ {
			if bits.OnesCount(uint(mask)) != size {
				continue
			}
			var group []int
			for i, id := range ids {
				if mask&(1<<i) != 0 {
					group = append(group, id)
				}
			}
			if err := try(group, true); err != nil {
				return out, err
			}
		}
		if cover := chooseCover(ids, shots); cover != nil {
			out.Pass, out.Reason, out.Shots = true, "split", cover
			break
		}
	}
	if budget == 0 && !out.Pass {
		out.Reason = "search_limit"
	}
	return out, ctx.Err()
}

// ConfirmedGround returns just the common floor of two independent readings.
// It conveys no room ownership. photoPortals also clips to the retained slab.
func ConfirmedGround(first, second []Point, scale float64) ([][]Point, error) {
	if len(first) < 4 || len(second) < 4 || len(first) > 128 || len(second) > 128 {
		return nil, errInput
	}
	cells, err := slabCells([]Plan{{Scale: scale, Outline: first}, {Scale: scale, Outline: second}})
	if err != nil {
		return nil, err
	}
	var common [][]Point
	for _, cell := range cells {
		if len(cell.Rooms) == 2 {
			common = append(common, cell.Polygon)
		}
	}
	return common, nil
}
