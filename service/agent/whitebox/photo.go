package whitebox

import (
	"context"
	"math"
	"slices"
)

// PhotoPlan preserves the requested composition as a control. Tried counts
// distinct viewpoints tested with a depth buffer, including the control.
type PhotoPlan struct {
	Original PhotoQuality `json:"original"`
	Selected PhotoQuality `json:"selected"`
	Camera   Camera       `json:"camera"`
	Tried    int          `json:"tried"`
}

type PhotoQuality struct {
	Pass        bool          `json:"pass"`
	Score       float64       `json:"score"`
	Visible     int           `json:"visible"`
	Targets     []PhotoTarget `json:"targets"`
	Blank       float64       `json:"blank"`
	PitchDeg    float64       `json:"pitch_deg"` // positive looks down
	YawDeltaDeg float64       `json:"yaw_delta_deg"`
	Standing    bool          `json:"standing"`
	Reasons     []string      `json:"reasons"`
}

type PhotoTarget struct {
	Index       int     `json:"index"`
	Pixels      int     `json:"pixels"`
	Fraction    float64 `json:"fraction"`
	InFrame     float64 `json:"in_frame"` // projected rectangle after clipping to the near plane
	NearClipped bool    `json:"near_clipped,omitempty"`
	Unoccluded  float64 `json:"unoccluded"` // visible / isolated in-frame silhouette
	Visible     bool    `json:"visible"`    // historical threshold
	Pass        bool    `json:"pass"`
}

// Keep the clipped projection as evidence without ranking a surviving
// fragment as if the entire object were in front of the camera.
func (t PhotoTarget) framingScore() float64 {
	if t.NearClipped {
		return 0
	}
	return t.InFrame
}

const degrees = 180 / math.Pi

// Preserve the original subject identities even if more favourable masks of
// the same kind are visible in adjacent rooms.
type photoSubject struct {
	id     int
	faces  []int
	lo, hi Vec
}

func photoSubjects(scene *Scene, room string, ids []int) ([]photoSubject, error) {
	if len(ids) == 0 || len(ids) > 32 {
		return nil, errInput
	}
	out := make([]photoSubject, len(ids))
	for i, id := range ids {
		if id <= 0 || id > len(scene.Mesh.Parts) || slices.Contains(ids[:i], id) || !slices.ContainsFunc(scene.Components, func(c Component) bool { return c.Index == id && slices.Contains(c.Rooms, room) }) {
			return nil, errInput
		}
		s := &out[i]
		s.id = id
		for j, f := range scene.Mesh.Faces {
			if f.ID != id {
				continue
			}
			if len(s.faces) == 0 {
				s.lo, s.hi = f.A, f.A
			}
			s.faces = append(s.faces, j)
			for _, v := range []Vec{f.A, f.B, f.C} {
				for k := range v {
					s.lo[k] = min(s.lo[k], v[k])
					s.hi[k] = max(s.hi[k], v[k])
				}
			}
		}
		if len(s.faces) == 0 {
			return nil, errInput
		}
	}
	return out, nil
}

// Test owned slab cells rather than a room bounding box. A valid eye over a
// low bed or inside a desk footprint is not a valid standing camera position.
func photoStanding(scene *Scene, room int, s float64, eye Vec) bool {
	const pad = .12
	for _, c := range scene.Components {
		if c.Back == "" {
			continue
		}
		dx := max(0, float64(c.A[0])*s-eye[0], eye[0]-float64(c.B[0])*s)
		dy := max(0, float64(c.A[1])*s-eye[1], eye[1]-float64(c.B[1])*s)
		if math.Hypot(dx, dy) < pad {
			return false
		}
	}
	for _, solid := range scene.Mesh.solids {
		if solid.z0 > eye[2] || solid.z1 <= 0 {
			continue
		}
		v := subtract(solid.b, solid.a)
		d := math.Hypot(v[0], v[1])
		offset := subtract(eye, solid.a)
		across := (offset[1]*v[0] - offset[0]*v[1]) / d
		along := (offset[0]*v[0] + offset[1]*v[1]) / d
		if math.Hypot(max(0, solid.left-across, across-solid.right), max(0, -along, along-d)) < pad {
			return false
		}
	}
	// Orthogonal slabs are disjoint. Test the full 24 cm support square:
	// point samples alone can miss a thin unmeasured strip anywhere inside it.
	covered := 0.
	rectangular := true
	for i, cell := range scene.Cells {
		if scene.Owners[i] != room {
			continue
		}
		q := cell.Polygon
		if len(q) != 4 || q[0][1] != q[1][1] || q[1][0] != q[2][0] || q[2][1] != q[3][1] || q[3][0] != q[0][0] {
			rectangular = false
			break
		}
		area := 1.
		for k := 0; k < 2; k++ {
			a, b := float64(q[0][k])*s, float64(q[2][k])*s
			area *= max(0, min(max(a, b), eye[k]+pad)-max(min(a, b), eye[k]-pad))
		}
		covered += area
	}
	if rectangular && math.Abs(covered-4*pad*pad) > 1e-8 {
		return false
	}
	for _, offset := range [][2]float64{{0, 0}, {pad, 0}, {-pad, 0}, {0, pad}, {0, -pad}, {pad, pad}, {pad, -pad}, {-pad, pad}, {-pad, -pad}} {
		x, y := (eye[0]+offset[0])/s, (eye[1]+offset[1])/s
		ok := false
		for i, c := range scene.Cells {
			if scene.Owners[i] != room {
				continue
			}
			for j, a := range c.Polygon {
				b := c.Polygon[(j+1)%len(c.Polygon)]
				if (float64(a[1]) > y) != (float64(b[1]) > y) && x < float64(a[0])+(y-float64(a[1]))*float64(b[0]-a[0])/float64(b[1]-a[1]) {
					ok = !ok
				}
			}
			if ok {
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func photoPreserves(before, after PhotoQuality) bool {
	if len(before.Targets) != len(after.Targets) {
		return false
	}
	for i, t := range before.Targets {
		if t.Index != after.Targets[i].Index || t.Visible && !after.Targets[i].Visible {
			return false
		}
	}
	return true
}

type pictureBounds struct{ l, r, t, b float64 }

func (b *pictureBounds) include(p projection, v Vec) bool {
	q := p.view(v)
	if q[2] < nearPlane {
		return false
	}
	b.includeScreen(p, p.screen(q))
	return true
}

func (b *pictureBounds) includeScreen(p projection, xy Vec) {
	x, y := xy[0]/float64(p.width), xy[1]/float64(p.height)
	b.l, b.r = min(b.l, x), max(b.r, x)
	b.t, b.b = min(b.t, y), max(b.b, y)
}

func (b *pictureBounds) includeFace(p projection, f Face) bool {
	poly, n, clipped := p.clipFace(f)
	for _, xy := range poly[:n] {
		b.includeScreen(p, xy)
	}
	return clipped
}

// ProjectedFraming reports the fraction of a subject's projected bounding
// rectangle within the image and whether any geometry was near-clipped.
// A clipped fraction describes only the surviving portion of the subject.
func ProjectedFraming(camera Camera, width, height int, faces []Face) (fraction float64, nearClipped bool) {
	p, ok := newProjection(camera, width, height)
	if !ok {
		return 0, false
	}
	box := emptyBounds()
	for _, f := range faces {
		if box.includeFace(p, f) {
			nearClipped = true
		}
	}
	return box.fraction(), nearClipped
}

func (b pictureBounds) fraction() float64 {
	if b.l >= b.r || b.t >= b.b {
		return 0
	}
	return max(0, min(b.r, 1)-max(b.l, 0)) * max(0, min(b.b, 1)-max(b.t, 0)) / ((b.r - b.l) * (b.b - b.t))
}
func emptyBounds() pictureBounds {
	return pictureBounds{math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)}
}

func heading(c Camera) float64    { return math.Atan2(c.Look[1]-c.Eye[1], c.Look[0]-c.Eye[0]) }
func turnAngle(a float64) float64 { return math.Remainder(a, 2*math.Pi) }

type photoSearch struct {
	portal   *photoPortal
	scene    *Scene
	room     int
	scale    float64
	original Camera
	subjects []photoSubject
}

// Same pixel centres, triangle order and depth tests as Render. No colour or
// ambient occlusion is needed for the visibility test. Render each subject on
// its own to distinguish actual occlusion from empty space in a door frame.
func (p *photoSearch) measure(ctx context.Context, c Camera, width int) (PhotoQuality, error) {
	var q PhotoQuality
	h := width * 3 / 4
	proj, ok := newProjection(c, width, h)
	if !ok || proj.ortho {
		return q, errInput
	}
	q.Standing = photoStanding(p.scene, p.room, p.scale, c.Eye)
	q.PitchDeg = math.Asin(-proj.forward[2]) * degrees
	q.YawDeltaDeg = turnAngle(heading(c)-heading(p.original)) * degrees
	faces := p.scene.Mesh.Faces
	n := width * h
	r := raster{projection: proj, center: make([]hit, n), materials: make([]material, len(faces)+1)}
	for j, f := range faces {
		if err := ctx.Err(); err != nil {
			return q, err
		}
		r.draw(f, int32(j+1))
	}
	counts := make([]int, len(p.scene.Mesh.Parts)+1)
	for _, pix := range r.center {
		counts[r.materials[pix.triangle].id]++
	}
	q.Blank = float64(counts[0]) / float64(n)
	q.Reasons = []string{}
	if !q.Standing {
		q.Reasons = append(q.Reasons, "stance")
	}
	if c.Eye[2] < 1.1 || c.Eye[2] > 1.65 || c.FOV < 56 || c.FOV > 96 || math.Abs(q.PitchDeg) > 20.00001 || math.Abs(q.YawDeltaDeg) > 60.00001 {
		q.Reasons = append(q.Reasons, "lens_or_angle")
	}
	if q.Blank > .30 {
		q.Reasons = append(q.Reasons, "blank")
	}
	var best, subjectScore float64
	for _, obj := range p.subjects {
		if err := ctx.Err(); err != nil {
			return q, err
		}
		clear(r.center)
		box := emptyBounds()
		nearClipped := false
		for _, j := range obj.faces {
			f := faces[j]
			r.draw(f, int32(j+1))
			if box.includeFace(proj, f) {
				nearClipped = true
			}
		}
		isolated := 0
		for _, pix := range r.center {
			if pix.triangle != 0 {
				isolated++
			}
		}
		t := PhotoTarget{Index: obj.id, Pixels: counts[obj.id]}
		t.Fraction = float64(t.Pixels) / float64(n)
		t.NearClipped = nearClipped
		t.InFrame = box.fraction()
		if isolated > 0 {
			t.Unoccluded = float64(t.Pixels) / float64(isolated)
		}
		t.Visible = t.Fraction >= .0005
		if t.Visible {
			q.Visible++
		}
		t.Pass = t.Fraction >= .0015 && t.framingScore() >= .88 && t.Unoccluded >= .60
		if !t.Pass {
			q.Reasons = append(q.Reasons, "subject")
		}
		q.Targets = append(q.Targets, t)
		best = max(best, t.Fraction)
		subjectScore += .38*t.framingScore() + .38*t.Unoccluded + .24*min(1, t.Fraction/.025)
	}
	if best < .02 {
		q.Reasons = append(q.Reasons, "subject_size")
	}
	q.Pass = len(q.Reasons) == 0
	// Prefer a well framed group, modest perspective, and a nearly level camera.
	score := .55*subjectScore/float64(len(q.Targets)) + .15*(1-q.Blank) + .10*min(1, best/.10) + .10*max(0, 1-math.Abs(q.PitchDeg)/25) + .05*max(0, 1-math.Abs(q.YawDeltaDeg)/80) + .05*max(0, 1-math.Abs(c.FOV-75)/30)
	q.Score = math.Round(10000*score) / 100
	return q, nil
}
