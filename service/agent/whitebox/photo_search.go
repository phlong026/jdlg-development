package whitebox

import (
	"cmp"
	"context"
	"math"
	"slices"
)

// A geometric shortlist uses a conservative 3D box for each subject. The
// final crop test always uses actual triangle vertices, not these corners.
func (p *photoSearch) estimate(c Camera) float64 {
	proj, ok := newProjection(c, 160, 120)
	if !ok {
		return -1
	}
	group := emptyBounds()
	minimum, sum := 1., 0.
	for _, s := range p.subjects {
		box := emptyBounds()
		for i := 0; i < 8; i++ {
			q := s.lo
			for a := range q {
				if i&(1<<a) != 0 {
					q[a] = s.hi[a]
				}
			}
			if !box.include(proj, q) {
				return -1
			}
		}
		group.l, group.r = min(group.l, box.l), max(group.r, box.r)
		group.t, group.b = min(group.t, box.t), max(group.b, box.b)
		f := box.fraction()
		minimum = min(f, minimum)
		sum += f
	}
	size := max(group.r-group.l, group.b-group.t)
	center := math.Hypot((group.r+group.l)/2-.5, (group.t+group.b)/2-.5)
	return 5*minimum + 2*sum/float64(len(p.subjects)) - math.Abs(size-.74) - 1.3*center -
		.45*math.Abs(proj.forward[2]) - .13*math.Abs(turnAngle(heading(c)-heading(p.original))) - .002*math.Abs(75-c.FOV)
}

type photoCandidate struct {
	camera  Camera
	rank    float64
	quality PhotoQuality
}

// Balance framing across both elevated and low subjects. Centre the angular
// envelope as seen from each eye, not the floor midpoint of the room.
func (p *photoSearch) aim(eye Vec) photoCandidate {
	base := heading(p.original)
	left, right := math.Pi, -math.Pi
	up, down := math.Pi, -math.Pi
	for _, s := range p.subjects {
		dx, dy := (s.lo[0]+s.hi[0])/2-eye[0], (s.lo[1]+s.hi[1])/2-eye[1]
		a := turnAngle(math.Atan2(dy, dx) - base)
		left, right = min(left, a), max(right, a)
		d := math.Hypot(dx, dy)
		up = min(up, math.Atan2(eye[2]-s.hi[2], d))
		down = max(down, math.Atan2(eye[2]-s.lo[2], d))
	}
	yaw := max(-60., min(60., (left+right)*degrees/2))
	pitch := max(-15., min(20., (up+down)*degrees/2))
	best := photoCandidate{rank: math.Inf(-1)}
	for _, turn := range []float64{yaw, 0, yaw * .5, max(-60., yaw-9), min(60., yaw+9)} {
		dy, dx := math.Sincos(base + turn/degrees)
		for _, tilt := range []float64{pitch, 0, pitch * .5, 20} {
			look := Vec{eye[0] + dx, eye[1] + dy, eye[2] - math.Tan(tilt/degrees)}
			for _, fov := range []float64{62, 74, 84, 90, 96} {
				c := Camera{Eye: eye, Look: look, FOV: fov}
				if rank := p.estimate(c); rank > best.rank {
					best = photoCandidate{camera: c, rank: rank}
				}
			}
		}
	}
	return best
}

func (p *photoSearch) shortlist(ctx context.Context) ([]photoCandidate, error) {
	lo, hi := Point{100001, 100001}, Point{-1, -1}
	var eyes []Vec
	for i, c := range p.scene.Cells {
		if p.scene.Owners[i] != p.room {
			continue
		}
		var avg Vec
		for _, q := range c.Polygon {
			for d := range q {
				lo[d], hi[d] = min(lo[d], q[d]), max(hi[d], q[d])
				avg[d] += float64(q[d]) * p.scale / float64(len(c.Polygon))
			}
		}
		if len(eyes) < 32 {
			eyes = append(eyes, avg)
		}
	}
	if hi[0] < 0 {
		return nil, nil
	}
	eyes = append(eyes, p.original.Eye)
	for i := 0; i <= 7; i++ {
		for j := 0; j <= 7; j++ {
			point := func(d, k int) float64 {
				return float64(lo[d])*p.scale + .16 + float64(k)/7*(float64(hi[d]-lo[d])*p.scale-.32)
			}
			eyes = append(eyes, Vec{point(0, i), point(1, j), 0})
		}
	}
	var pool []photoCandidate
	for _, eye := range eyes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		best := photoCandidate{rank: math.Inf(-1)}
		for _, height := range []float64{1.4, 1.16, 1.58} {
			eye[2] = height
			if !photoStanding(p.scene, p.room, p.scale, eye) || !p.through(eye) {
				continue
			}
			cand := p.aim(eye)
			if cand.rank > best.rank {
				best = cand
			}
		}
		if math.IsInf(best.rank, -1) {
			continue
		}
		if !slices.ContainsFunc(pool, func(c photoCandidate) bool { return c.camera == best.camera }) {
			pool = append(pool, best)
		}
	}
	slices.SortStableFunc(pool, func(a, b photoCandidate) int { return cmp.Compare(b.rank, a.rank) })
	// Keep some viewpoints outside the top framing cluster: a slightly worse
	// angular bound can have a much better line of sight around a partition.
	var out []photoCandidate
	for _, c := range pool {
		if len(out) >= 20 {
			break
		}
		if len(out) < 8 || !slices.ContainsFunc(out, func(a photoCandidate) bool {
			return math.Hypot(a.camera.Eye[0]-c.camera.Eye[0], a.camera.Eye[1]-c.camera.Eye[1]) < .55
		}) {
			out = append(out, c)
		}
	}
	return out, nil
}

// For incomplete shots, rank the weakest requirement before the mean.
// A large clear subject should not compensate for cropping a second one.
func photoMargin(q PhotoQuality) float64 {
	margin, biggest := 1., 0.
	if q.Blank > .30 {
		margin = .30 / q.Blank
	}
	for _, t := range q.Targets {
		margin = min(margin, t.Fraction/.0015, t.framingScore()/.88, t.Unoccluded/.60)
		biggest = max(biggest, t.Fraction)
	}
	return min(margin, biggest/.02)
}

func betterPhoto(a, b PhotoQuality) bool {
	if a.Pass != b.Pass {
		return a.Pass
	}
	if a.Visible != b.Visible {
		return a.Visible > b.Visible
	}
	if a.Standing != b.Standing {
		return a.Standing
	}
	if !a.Pass && photoMargin(a) != photoMargin(b) {
		return photoMargin(a) > photoMargin(b)
	}
	return a.Score > b.Score
}

// PlanPhoto keeps the original measured camera and all of its intended
// instances. Only a full resolution recheck can replace the original pose.
func PlanPhoto(ctx context.Context, scene *Scene, room string, scale float64, original Camera, targets []int) (PhotoPlan, error) {
	var result PhotoPlan
	if ctx == nil || scene == nil || scene.Mesh == nil || !(scale >= .0001 && scale <= 1) || len(scene.Cells) != len(scene.Owners) || len(scene.Mesh.Faces) > 1<<17 {
		return result, errInput
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	r := slices.Index(scene.Rooms, room)
	if r < 0 {
		return result, errInput
	}
	for _, f := range scene.Mesh.Faces {
		if f.ID <= 0 || f.ID > len(scene.Mesh.Parts) || !validPosition(f.A) || !validPosition(f.B) || !validPosition(f.C) {
			return result, errInput
		}
	}
	subjects, err := photoSubjects(scene, room, targets)
	if err != nil {
		return result, err
	}
	p := photoSearch{scene: scene, room: r, scale: scale, original: original, subjects: subjects}
	control, err := p.measure(ctx, original, 960)
	if err != nil {
		return result, err
	}
	result = PhotoPlan{Original: control, Selected: control, Camera: original, Tried: 1}
	pool, err := p.shortlist(ctx)
	if err != nil {
		return PhotoPlan{}, err
	}
	if err = p.evaluate(ctx, pool, 3, &result); err != nil {
		return PhotoPlan{}, err
	}
	if !result.Selected.Pass {
		if err = p.evaluate(ctx, p.refine(pool), 2, &result); err != nil {
			return PhotoPlan{}, err
		}
	}
	if !result.Selected.Pass && result.Selected.Standing && photoMargin(result.Selected) > .70 {
		if err = p.evaluate(ctx, p.nearby(result.Camera), 3, &result); err != nil {
			return PhotoPlan{}, err
		}
	}
	return result, ctx.Err()
}

// evaluate ranks the preview masks first. Changes to the selected camera
// require a new 960x720 measurement against the same physical instances.
func (p *photoSearch) evaluate(ctx context.Context, pool []photoCandidate, limit int, result *PhotoPlan) error {
	for i, c := range pool {
		q, e := p.measure(ctx, c.camera, 160)
		if e != nil {
			return e
		}
		pool[i].quality = q
		result.Tried++
	}
	slices.SortStableFunc(pool, func(a, b photoCandidate) int {
		if betterPhoto(a.quality, b.quality) {
			return -1
		}
		if betterPhoto(b.quality, a.quality) {
			return 1
		}
		return 0
	})
	for _, cand := range pool {
		if limit == 0 {
			break
		}
		if p.portal == nil && !photoPreserves(result.Original, cand.quality) {
			continue
		}
		q, e := p.measure(ctx, cand.camera, 960)
		if e != nil {
			return e
		}
		limit--
		if !result.Original.Standing && q.Visible != len(p.subjects) {
			continue
		}
		if q.Standing && (p.portal != nil || photoPreserves(result.Original, q)) && betterPhoto(q, result.Selected) {
			result.Camera, result.Selected = cand.camera, q
		}
		if result.Selected.Pass {
			break
		}
	}
	return nil
}

// Geometric framing alone cannot predict the appearance of a thin surface,
// an intervening object or an open side. Revisit the best standing sites after
// seeing their depth masks. Limit this second pass to 20 additional previews.
func (p *photoSearch) refine(pool []photoCandidate) []photoCandidate {
	seen := map[Camera]bool{p.original: true}
	for _, v := range pool {
		seen[v.camera] = true
	}
	var out []photoCandidate
	for _, v := range pool {
		if len(out) >= 20 {
			break
		}
		if !v.quality.Standing {
			continue
		}
		dx, dy := math.Cos(heading(v.camera)), math.Sin(heading(v.camera))
		clipped := slices.ContainsFunc(v.quality.Targets, func(t PhotoTarget) bool { return t.framingScore() < .88 })
		zoom := slices.Contains(v.quality.Reasons, "subject_size") || slices.Contains(v.quality.Reasons, "blank")
		// As the eye rises, aim further down at the same subject depth.
		dist := math.Inf(1)
		for _, s := range p.subjects {
			d := math.Hypot((s.lo[0]+s.hi[0])*.5-v.camera.Eye[0], (s.lo[1]+s.hi[1])*.5-v.camera.Eye[1])
			dist = min(dist, d)
		}
		dist = max(.30, dist)
		pitch := math.Tan(v.quality.PitchDeg / degrees)
		tilt := func(z float64) float64 { return max(-20., min(20., math.Atan(pitch+(z-v.camera.Eye[2])/dist)*degrees)) }
		add := func(z, fov, angle, step float64) {
			if len(out) >= 20 {
				return
			}
			eye := v.camera.Eye
			eye[0] += step * dx
			eye[1] += step * dy
			eye[2] = z
			shot := Camera{Eye: eye, Look: Vec{eye[0] + dx, eye[1] + dy, z - math.Tan(angle/degrees)}, FOV: fov}
			if !seen[shot] && photoStanding(p.scene, p.room, p.scale, eye) {
				seen[shot] = true
				out = append(out, photoCandidate{camera: shot})
			}
		}
		fov, step := v.camera.FOV, 0.
		if clipped {
			fov, step = 96, -.18
		} else if zoom {
			fov, step = max(56, fov-14), .18
		}
		add(1.65, fov, tilt(1.65), 0)
		add(1.1, fov, tilt(1.1), 0)
		add(v.camera.Eye[2], fov, 20, 0)
		add(1.4, fov, tilt(1.4), step)
		if zoom || clipped {
			add(1.65, fov, 20, step)
		} else {
			add(1.65, min(96, fov+10), 20, 0)
		}
	}
	return out
}

// Once most of the frame is usable, move the tripod a few centimetres
// without changing the lens or optical axis. This can clear a sill or an
// appliance in front of a lower subject. Do not cross a blocked footprint.
func (p *photoSearch) nearby(camera Camera) []photoCandidate {
	dy, dx := math.Sincos(heading(camera))
	var out []photoCandidate
	for _, d := range []float64{-.15, -.07, .07, .15} {
		for _, delta := range []Vec{{-dy * d, dx * d, 0}, {dx * d, dy * d, 0}, {0, 0, d}, {-dy * d, dx * d, -.1}, {-dy * d, dx * d, .1}, {dx * d, dy * d, -.1}} {
			c := camera
			for j := range delta {
				c.Eye[j] += delta[j]
				c.Look[j] += delta[j]
			}
			if c.Eye[2] >= 1.1 && c.Eye[2] <= 1.65 && photoStanding(p.scene, p.room, p.scale, c.Eye) {
				out = append(out, photoCandidate{camera: c})
			}
		}
	}
	return out
}
