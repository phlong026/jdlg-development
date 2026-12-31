package agent

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// Visible uses zero-based indices into the independently checked original
// inventory. It does not introduce objects, rename them or rotate their walls.
type roomScenePose struct {
	Origin     cameraPoint `json:"origin"`
	Facing     string      `json:"facing"`
	FOV        int         `json:"fov"`
	YawMilli   int         `json:"yaw_milli"`
	Height     int         `json:"height_mm"`
	PitchMilli int         `json:"pitch_milli"`
	Through    bool        `json:"through_portal"`
	Visible    []int       `json:"visible"`
}

// Do not round an oblique camera to a cardinal direction when testing
// which side of the optical axis contains the subject.
func sceneProjection(p, at cameraPoint, rotation, fov, yaw int) (float64, bool) {
	if yaw == 0 {
		return roomProjection(p, at, rotation, fov)
	}
	if rotation < 0 || rotation > 3 || fov < 1 || fov >= 180 || yaw < -45000 || yaw > 45000 {
		return 0, false
	}
	theta := float64(rotation*90000+yaw) * math.Pi / 180000
	dx, dy := float64(at[0]-p[0]), float64(at[1]-p[1])
	sine, cosine := math.Sincos(theta)
	depth := dx*sine - dy*cosine
	if depth <= 0 {
		return 0, false
	}
	return (dx*cosine + dy*sine) / (depth * math.Tan(float64(fov)*math.Pi/360)), true
}

func (p roomScenePose) project(base structureView, layout *preflightRoom) (structureView, bool) {
	rot := slices.Index(paperSides, p.Facing)
	if rot < 0 || !p.Origin.valid() || p.Height < 1100 || p.Height > 1650 || p.PitchMilli < -20000 || p.PitchMilli > 20000 ||
		p.YawMilli < -45000 || p.YawMilli > 45000 || p.FOV < 56 || p.FOV > 96 || len(p.Visible) == 0 || len(p.Visible) > len(base.Camera.Targets) {
		return structureView{}, false
	}
	if !simpleCameraPolygon(base.Polygon) {
		return structureView{}, false
	}
	c := roomCamera{Polygon: base.Polygon}
	if !p.Through && c.location(p.Origin, p.Origin) != 1 {
		return structureView{}, false
	}
	view := *base.snapshot()
	view.Camera.Origin, view.Camera.Facing, view.Camera.FOV = p.Origin, p.Facing, p.FOV
	ref := &view.Reference

	for i, n := range p.Visible {
		if n < 0 || n >= len(view.Camera.Targets) || slices.Contains(p.Visible[:i], n) {
			return structureView{}, false
		}
	}
	for i := range view.Camera.Targets {
		t := &view.Camera.Targets[i]
		x, front := sceneProjection(p.Origin, t.Point, rot, p.FOV, p.YawMilli)
		t.Side = "center"
		if x < -roomAxisBand {
			t.Side = "left"
		} else if x > roomAxisBand {
			t.Side = "right"
		}
		inside := front && math.Abs(x) <= 1
		switch {
		case slices.Contains(p.Visible, i):
			if !inside || !p.Through && !view.clearRay(p.Origin, t.Point) || slices.ContainsFunc(ref.Blockers, func(b [2][2]int) bool { return cameraTouch(p.Origin, t.Point, b[0], b[1]) }) {
				return structureView{}, false
			}
			t.Visibility = "visible"

		case !front:
			t.Visibility = "behind"
		case !view.clearRay(p.Origin, t.Point) || layout.partitionBlocks(p.Origin, t.Point):
			// A slight framing tolerance never overrides solid partitions.
			t.Visibility = "occluded"
		case !inside:
			t.Visibility = "outside_fov"
		default:
			// In frame but not a subject. A visible instance is not an
			// obstruction, nor can it replace a required observation.
			t.Visibility = "incidental"
		}
	}
	var ok bool
	view.Reference, ok = layout.referenceAt(view.Camera, p.YawMilli)
	if !ok {
		return structureView{}, false
	}
	return view, true
}

// Materialise the measured sequence before quoting. A valid single room can
// become a pair, but only after independent visibility and union checks. A
// missing target never disappears just because it is absent from the new shot.
func (r *RoomPreflightReport) useScenePoses(poses []roomScenePose, details ...roomSceneDetail) bool {
	ctrl := r.Control
	if r.layout == nil || !slices.Contains(paperSides, r.layout.Facing) || ctrl == nil || !oneOf(ctrl.Mode, "single", "joint") || len(ctrl.Views) == 0 || len(poses) < 1 || len(poses) > 3 {
		return false
	}
	construction, verifiedDividers, ok := r.detailGuide(details)
	if !ok {
		return false
	}
	base := ctrl.Views[0]
	if len(base.MustShow) == 0 && !slices.ContainsFunc(base.Camera.Targets, func(t cameraObservation) bool { return t.Required }) {
		return false
	}
	base.Origins = slices.Clone(base.Origins)
	for _, p := range poses {
		if !slices.Contains(base.Origins, p.Origin) {
			base.Origins = append(base.Origins, p.Origin)
		}
	}
	frames := make([]structureView, 0, len(poses))
	seen := map[int]bool{}
	for i, pose := range poses {
		for _, prior := range poses[:i] {
			if prior.Origin == pose.Origin && cameraHeading(prior.Facing, prior.YawMilli) == cameraHeading(pose.Facing, pose.YawMilli) {
				return false
			}
		}
		frame, ok := pose.project(base, r.layout)
		if !ok {
			return false
		}
		for _, n := range pose.Visible {
			// A measured gap is not authority to look through an opaque
			// segment, including the extended endpoint of a short blocker.
			for _, d := range details {
				if cameraTouch(pose.Origin, frame.Camera.Targets[n].Point, d.A, d.B) {
					return false
				}
			}
			seen[n] = true
		}
		// Only the checked visible points are promoted to a framing request.
		// The original plan brief still supplies all original wall positions.
		layout := *r.layout
		layout.Shot = reframeShot(layout.Shot, slices.Index(paperSides, layout.Facing), slices.Index(paperSides, pose.Facing))
		layout.Facing = pose.Facing
		layout.MustShow = slices.DeleteFunc(slices.Clone(layout.MustShow), func(kind string) bool { return !frame.Camera.visible(kind) })
		location := layout.guidance()
		if pose.Through {
			location = "从相邻空间经已核实的开口取景，严禁拆墙或扩大洞口。" + strings.TrimPrefix(location, "从房内")
		}
		if frame.FloorAtRailing {
			location += "台面独立落地，不得固定于护栏，不推断洗烘上下关系。"
		}
		switch ctrl.Screen {
		case "transparent":
			location += "按明确标注保留透明隔屏。"
		case "opaque":
			location += "按明确标注保留不透光隔屏。"
		default:
			if verifiedDividers > 0 && verifiedDividers < len(frame.Reference.Blockers) {
				location += "其余隔断按原线保留，不推断材质。"
			} else if verifiedDividers == 0 && len(frame.Reference.Blockers) > 0 {
				location += "隔断材质待核，不指定玻璃或实体做法。"
			}
		}
		frame.Guidance = location + construction + frame.Camera.guidance() + fmt.Sprintf("实际视轴相对上述图纸主方向顺时针偏转 %.3f°，机高 %.3f 米，仰角 %.3f°。负值分别表示逆时针和俯拍。", float64(pose.YawMilli)/1000, float64(pose.Height)/1000, float64(pose.PitchMilli)/1000)
		if len(frame.Reference.Blockers) > 0 {
			frame.Guidance += "保留图纸隔断、端点和过道。"
		}
		if len(frame.Shared) > 0 {
			frame.Guidance += (preflightRoom{ID: r.ID, Shared: frame.Shared}).sharedGuidance()
		}
		frames = append(frames, frame)
	}
	for i, t := range base.Camera.Targets {
		if t.Required && !seen[i] {
			return false
		}
	}
	for _, kind := range base.MustShow {
		if !slices.ContainsFunc(frames, func(v structureView) bool { return v.Camera.visible(kind) }) {
			return false
		}
	}
	ctrl.Views = frames
	r.Camera, r.facing = &frames[0].Camera, frames[0].Camera.Facing
	if len(frames) == 1 {
		ctrl.Mode, ctrl.Unresolved = "single", nil
		r.Status, r.Guidance, r.Issues = "ready", frames[0].Guidance, []RoomPreflightIssue{}
	} else {
		ctrl.Mode, ctrl.Unresolved = "joint", []string{"separate_views_required"}
		r.Status, r.Guidance = "review", ""
	}
	return true
}
