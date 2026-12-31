package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"reflect"
	"slices"

	"service/agent/whitebox"
	"unicode/utf8"
)

// Diagnostic only. The plan owns the camera, identity, polygon and blockers.
// Supplemental measurements may define openings and furniture, never jobs.
type modelReading struct {
	Apron     *apronReading   `json:"apron,omitempty"`
	ID        string          `json:"id"`
	ReviewKey string          `json:"review_key"`
	Scale     float64         `json:"scale"`
	Cuts      []whitebox.Part `json:"cuts"`
	Furniture []whitebox.Part `json:"furniture"`
}

type RoomWhiteModel struct {
	ID       string           `json:"id"`
	Key      string           `json:"review_key"`
	Parts    []whitebox.Part  `json:"parts"`
	Frames   []RoomWhiteFrame `json:"frames"`
	Overview []byte           `json:"overview"`
	OBJ      []byte           `json:"obj"`
}
type RoomWhiteFrame struct {
	Candidates []RoomWhiteFrame `json:"candidates,omitempty"`
	Down       int              `json:"down,omitempty"`
	PNG        []byte           `json:"png"`
	Pixels     []int            `json:"pixels"`
	EyeBlocked bool             `json:"eye_blocked"`
	Camera     whitebox.Camera  `json:"camera"`
}

func modelPlan(r RoomPreflightReport, x modelReading) (whitebox.Plan, error) {
	c := r.Control
	p := whitebox.Plan{Scale: x.Scale, Height: 2.9, Cuts: x.Cuts, Furniture: x.Furniture}
	if len(c.Views) == 0 {
		return p, ErrToolResultInvalid
	}
	v := c.Views[0]
	ref := v.Reference
	for _, a := range c.Polygon {
		p.Outline = append(p.Outline, whitebox.Point(a))
	}
	for _, s := range ref.Blockers {
		p.Blockers = append(p.Blockers, [2]whitebox.Point{s[0], s[1]})
	}
	for _, list := range [][]whitebox.Part{x.Cuts, x.Furniture} {
		for _, part := range list {
			for _, q := range []whitebox.Point{part.A, part.B} {
				if q[0] < 0 || q[1] < 0 || q[0] >= ref.Width || q[1] >= ref.Height {
					return p, ErrToolResultInvalid
				}
			}
		}
	}
	// Do not silently seal a known open side of a rectangular room.
	if len(p.Outline) == 4 {
		for i, a := range p.Outline {
			b := p.Outline[(i+1)%4]
			if a[0] != b[0] && a[1] != b[1] {
				continue
			}
			side := 0
			if a[0] == b[0] {
				side = 1
				if slices.ContainsFunc(p.Outline, func(c whitebox.Point) bool { return c[0] > a[0] }) {
					side = 3
				}
			} else if slices.ContainsFunc(p.Outline, func(c whitebox.Point) bool { return c[1] < a[1] }) {
				side = 2
			}
			if r.plan.Walls[side] == "open" && !slices.ContainsFunc(x.Cuts, func(q whitebox.Part) bool {
				return (q.Kind == "open" || q.Kind == "unknown") && cameraPoint(q.A).on(cameraPoint(a), cameraPoint(b)) && cameraPoint(q.B).on(cameraPoint(a), cameraPoint(b))
			}) {
				return p, fmt.Errorf("%s: missing open edge", r.ID)
			}
		}
	}
	for _, target := range v.Camera.Targets {
		if !target.Required {
			continue
		}
		matches := func(f whitebox.Part) bool { return f.Kind == target.Kind }
		if !slices.ContainsFunc(x.Cuts, matches) && !slices.ContainsFunc(x.Furniture, matches) {
			if (target.Kind == "window" || target.Kind == "door") && slices.ContainsFunc(x.Cuts, func(q whitebox.Part) bool { return q.Kind == "unknown" }) {
				continue
			}
			return p, fmt.Errorf("%s: missing required %s", r.ID, target.Kind)
		}
	}
	return p, nil
}

func renderModel(ctx context.Context, m *whitebox.Mesh, cam whitebox.Camera) (RoomWhiteFrame, error) {
	f, err := whitebox.Render(ctx, m.Faces, cam, 960, 720)
	if err != nil {
		return RoomWhiteFrame{}, err
	}
	counts := make([]int, len(m.Parts)+1)
	for _, id := range f.IDs {
		counts[id]++
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, f.Image); err != nil {
		return RoomWhiteFrame{}, err
	}
	return RoomWhiteFrame{Camera: cam, PNG: buf.Bytes(), Pixels: counts, EyeBlocked: m.Intersects(cam.Eye)}, nil
}

// Fit all vertices, including external cabinets, instead of the target box.
// A steep orthographic view keeps the interior visible above the walls.
func overviewCamera(m *whitebox.Mesh) whitebox.Camera {
	lo, hi := m.Faces[0].A, m.Faces[0].A
	for _, f := range m.Faces {
		for _, q := range []whitebox.Vec{f.A, f.B, f.C} {
			for i := range q {
				lo[i] = min(lo[i], q[i])
				hi[i] = max(hi[i], q[i])
			}
		}
	}
	center := whitebox.Vec{(lo[0] + hi[0]) / 2, (lo[1] + hi[1]) / 2, (lo[2] + hi[2]) / 2}
	dx, dy, dz := hi[0]-lo[0], hi[1]-lo[1], hi[2]-lo[2]
	span := math.Max(.8*dx+.6*dy, 4./3*((.6*dx+.8*dy)*.96+dz*.28))
	dist := span + dz
	return whitebox.Camera{Eye: whitebox.Vec{center[0] + .168*dist, center[1] + .224*dist, center[2] + .96*dist}, Look: center, OrthoWidth: 1.08 * span}
}

func makeWhiteModel(ctx context.Context, r RoomDeliveryPlan, p whitebox.Plan) (RoomWhiteModel, error) {
	result := RoomWhiteModel{ID: r.Room.ID, Key: r.ReviewKey}
	m, err := whitebox.Build(p)
	if err != nil {
		return result, fmt.Errorf("%s: %w", result.ID, err)
	}
	result.Parts = m.Parts
	var obj bytes.Buffer
	if err = m.OBJ(&obj); err != nil {
		return result, err
	}
	result.OBJ = obj.Bytes()
	overview, err := renderModel(ctx, m, overviewCamera(m))
	if err != nil {
		return result, err
	}
	result.Overview = overview.PNG
	return renderRoomViews(ctx, r, p.Scale, m, m.Parts, result)
}

func renderRoomViews(ctx context.Context, r RoomDeliveryPlan, scale float64, m *whitebox.Mesh, local []whitebox.Part, result RoomWhiteModel) (RoomWhiteModel, error) {
	for _, view := range r.Room.Control.Views {
		c := view.Camera
		front, ok := map[string][2]float64{"a": {0, -1}, "b": {1, 0}, "c": {0, 1}, "d": {-1, 0}}[c.Facing]
		if !ok {
			return result, ErrToolResultInvalid
		}
		eye := whitebox.Vec{float64(c.Origin[0]) * scale, float64(c.Origin[1]) * scale, 1.5}
		cam := whitebox.Camera{Eye: eye, Look: whitebox.Vec{eye[0] + front[0], eye[1] + front[1], eye[2]}, FOV: float64(c.FOV)}
		frame, e := renderModel(ctx, m, cam)
		if e != nil {
			return result, e
		}
		// The level shot always remains the benchmark. Pitch trials do not
		// move the camera through a wall or change the horizontal field of view.
		if !frame.EyeBlocked && needsTilt(c, local, frame.Pixels) {
			for _, angle := range []int{15, 30, 45} {
				trial := cam
				trial.Look[2] -= math.Tan(float64(angle) * math.Pi / 180)
				alternative, e := renderModel(ctx, m, trial)
				if e != nil {
					return result, e
				}
				alternative.Down = angle
				frame.Candidates = append(frame.Candidates, alternative)
			}
		}
		result.Frames = append(result.Frames, frame)
	}
	return result, nil
}

// ReviewRoomWhiteboxes streams one diagnostic per room, never opening an image
// or contacting a model. A consumer must discard the whole stream on error.
func ReviewRoomWhiteboxes(ctx context.Context, input []byte, emit func(RoomWhiteModel) error) error {
	if emit == nil {
		return ErrToolResultInvalid
	}
	plans, readings, err := verifiedReadings(ctx, input, nil, nil, false)
	if err != nil {
		return err
	}
	for i, r := range plans {
		if err := ctx.Err(); err != nil {
			return err
		}
		result := RoomWhiteModel{ID: r.Room.ID, Key: r.ReviewKey}
		if r.Room.Control.Mode != "hold" {
			p, err := modelPlan(r.Room, readings[i])
			if err != nil {
				return err
			}
			result, err = makeWhiteModel(ctx, r, p)
			if err != nil {
				return err
			}
		}
		if err := emit(result); err != nil {
			return err
		}
	}
	return nil
}

func verifiedReadings(ctx context.Context, input []byte, landing *[]landingReading, changes *[]whitebox.Change, joint bool) ([]RoomDeliveryPlan, []modelReading, error) {
	var req struct {
		Delivery json.RawMessage   `json:"delivery"`
		Edits    []whitebox.Change `json:"changes,omitempty"`
		Landings []landingReading  `json:"landings,omitempty"`
		Rooms    []modelReading    `json:"rooms"`
	}
	if ctx == nil || len(input) > 1<<20 || !utf8.Valid(input) || !json.Valid(input) {
		return nil, nil, ErrToolResultInvalid
	}
	nodes := 0
	raw, err := responsesJSONValue(json.NewDecoder(bytes.NewReader(input)), 0, &nodes)
	if err != nil || json.Unmarshal(input, &req) != nil || len(req.Rooms) == 0 {
		return nil, nil, ErrToolResultInvalid
	}
	b, err := json.Marshal(req)
	var canonical any
	if err != nil || json.Unmarshal(b, &canonical) != nil || !reflect.DeepEqual(raw, canonical) {
		return nil, nil, ErrToolResultInvalid
	}
	plans, err := ReviewRoomDelivery(ctx, req.Delivery)
	if err != nil {
		return nil, nil, err
	}
	if len(plans) != len(req.Rooms) {
		return nil, nil, ErrToolResultInvalid
	}
	scales := map[string]float64{}
	for i, r := range plans {
		x := req.Rooms[i]
		if x.ID != r.Room.ID || x.ReviewKey != r.ReviewKey || x.Cuts == nil || x.Furniture == nil || !(x.Scale >= .0001 && x.Scale <= 1) {
			return nil, nil, ErrToolResultInvalid
		}
		if s, ok := scales[r.Room.PlanID]; ok && s != x.Scale {
			return nil, nil, ErrToolResultInvalid
		}
		if a := x.Apron; a != nil {
			if !joint || r.Room.Control == nil || len(r.Room.Control.Views) == 0 {
				return nil, nil, ErrToolResultInvalid
			}
			ref := r.Room.Control.Views[0].Reference
			for _, poly := range [][]whitebox.Point{a.First, a.Second} {
				for _, pt := range poly {
					if pt[0] < 0 || pt[0] >= ref.Width || pt[1] < 0 || pt[1] >= ref.Height {
						return nil, nil, ErrToolResultInvalid
					}
				}
			}
		}
		scales[r.Room.PlanID] = x.Scale
	}
	if landing != nil {
		*landing = req.Landings
	} else if len(req.Landings) > 0 {
		return nil, nil, ErrToolResultInvalid
	}
	if len(req.Edits) > 0 {
		if changes == nil || len(req.Edits) > 128 {
			return nil, nil, ErrToolResultInvalid
		}
		for _, edit := range req.Edits {
			found := false
			for _, p := range plans {
				if edit.Room != p.Room.ID || p.Room.Control == nil || len(p.Room.Control.Views) == 0 {
					continue
				}
				ref := p.Room.Control.Views[0].Reference
				for _, point := range []whitebox.Point{edit.To.A, edit.To.B} {
					if point[0] < 0 || point[0] >= ref.Width || point[1] < 0 || point[1] >= ref.Height {
						return nil, nil, ErrToolResultInvalid
					}
				}
				found = true
				break
			}
			if !found {
				return nil, nil, ErrToolResultInvalid
			}
		}
		*changes = req.Edits
	}
	return plans, req.Rooms, nil
}

// Supplementary shots are useful when even the silhouette is small.
// Actual per-instance measurements, including repeats, are checked by the host.
func needsTilt(c roomCameraResult, parts []whitebox.Part, pixels []int) bool {
	for _, t := range c.Targets {
		if t.Visibility != "visible" {
			continue
		}
		for i, p := range parts {
			if t.Kind == p.Kind && pixels[i+1] < 960*720/100 {
				return true
			}
		}
	}
	return false
}
