package agent

import (
	"context"
	"math/bits"
	"slices"
)

type jointView struct {
	camera roomCameraResult
	seen   uint64
}

// planJointViews returns no proposal when the evidence is incomplete or the
// constraints cannot be covered in three views. The caller confirms extra
// origins against the source and rechecks the whole layout before use.
func planJointViews(ctx context.Context, r preflightRoom, extra []cameraPoint) ([]roomCameraResult, error) {
	if ctx == nil {
		return nil, ErrToolResultInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := r.Camera
	if c == nil || c.Blockers == nil || len(c.Origins) == 0 || len(c.Targets) == 0 ||
		len(extra) > 6 || !slices.Contains(paperSides, r.Facing) || !r.valid() {
		return nil, nil
	}
	if len(extra) > 0 {
		// Each source has its own limit. Never extend the frozen origin slice.
		supplement := *c
		supplement.Origins = extra
		if !supplement.valid(r) || slices.ContainsFunc(extra, func(p cameraPoint) bool { return slices.Contains(c.Origins, p) }) {
			return nil, nil
		}
	}
	var fixed RoomPreflightReport
	fixed.checkCameraTargets(r)
	if len(fixed.Issues) != 0 {
		return nil, nil
	}

	// Up to 32 distinct target instances followed by up to 8 kind bits.
	// A missing MustShow kind must remain unsatisfied even when no target
	// was supplied for it.
	var required uint64
	for i, target := range c.Targets {
		if target.Required {
			required |= 1 << i
		}
	}
	for i := range r.MustShow {
		required |= 1 << (len(c.Targets) + i)
	}

	origins := slices.Concat(c.Origins, extra)
	var candidates []jointView
	seenMasks := make(map[uint64]bool)
	for rotation, facing := range paperSides {
		r.Facing = facing
		for _, origin := range origins {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			var v RoomPreflightReport
			v.assessCamera(r, origin, rotation)
			// Only these two obligations can be met by another frame.
			if slices.ContainsFunc(v.Issues, func(i RoomPreflightIssue) bool {
				return !oneOf(i.Code, "camera_required", "camera_must_show")
			}) {
				continue
			}
			if r.Structure != nil {
				if _, ok := r.reference(*v.Camera); !ok {
					continue
				}
			}
			var seen uint64
			for i, target := range v.Camera.Targets {
				if target.Visibility == "visible" {
					seen |= 1 << i
					if k := slices.Index(r.MustShow, target.Kind); k >= 0 {
						seen |= 1 << (len(c.Targets) + k)
					}
				}
			}
			// Equal masks are interchangeable. Keep the first in page order,
			// then original origin order, followed by confirmed extra origins.
			if !seenMasks[seen] {
				seenMasks[seen] = true
				candidates = append(candidates, jointView{*v.Camera, seen})
			}
		}
	}
	return selectJointViews(ctx, candidates, required)
}

// Enumerate combinations, not permutations. At most 88 candidates yield
// 109,736 triples, with each projection computed just once before search.
func selectJointViews(ctx context.Context, candidates []jointView, required uint64) ([]roomCameraResult, error) {
	var selected [3]roomCameraResult
	for size := 1; size <= len(selected); size++ {
		var best []roomCameraResult
		bestCoverage := -1
		var search func(start, depth int, seen uint64) error
		search = func(start, depth int, seen uint64) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			for i := start; i <= len(candidates)-(size-depth); i++ {
				selected[depth] = candidates[i].camera
				union := seen | candidates[i].seen
				if depth+1 < size {
					if err := search(i+1, depth+1, union); err != nil {
						return err
					}
					continue
				}
				// All feasible unions have the same MustShow bits, so only
				// distinct visible instances can improve the score.
				if union&required == required && bits.OnesCount64(union) > bestCoverage {
					bestCoverage = bits.OnesCount64(union)
					best = slices.Clone(selected[:size])
				}
			}
			return nil
		}
		if err := search(0, 0, 0); err != nil {
			return nil, err
		}
		if best != nil {
			return best, nil
		}
	}
	return nil, nil
}
