package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"service/model"
)

// Plans for multiple deliverables and partial details are deliberately
// distinct from a single room that can enter the existing one-image queue.
type roomStructureControl struct {
	Mode       string          `json:"mode"`
	Polygon    []cameraPoint   `json:"polygon"`
	Views      []structureView `json:"views"`
	Extra      []cameraPoint   `json:"verified_origins,omitempty"`
	Screen     string          `json:"screen,omitempty"`
	Equipment  *equipmentBand  `json:"equipment,omitempty"`
	Unresolved []string        `json:"unresolved,omitempty"`
}
type structureView struct {
	Inventory       uint8                  `json:"inventory,omitempty"`
	DimensionStatus string                 `json:"dimensions,omitempty"`
	Origins         []cameraPoint          `json:"origins,omitempty"`
	Polygon         []cameraPoint          `json:"polygon,omitempty"`
	Shared          []sharedRun            `json:"shared,omitempty"`
	MustShow        []string               `json:"must_show,omitempty"`
	FloorAtRailing  bool                   `json:"floor_at_railing,omitempty"`
	Camera          roomCameraResult       `json:"camera"`
	Reference       model.AgentPlanControl `json:"reference"`
	Guidance        string                 `json:"guidance"`
}

func (r preflightRoom) reference(c roomCameraResult) (model.AgentPlanControl, bool) {
	return r.referenceAt(c, 0)
}

// A small discrepancy between the two measured endpoints must not make a
// blocked ray usable as evidence, even for an optional background object.
func (r preflightRoom) partitionBlocks(origin, point cameraPoint) bool {
	for _, read := range []structureReading{r.Structure.Detail, r.Structure.Survey} {
		for _, line := range read.Partitions {
			if cameraTouch(origin, point, line[0], line[1]) {
				return true
			}
		}
	}
	return false
}

func (r preflightRoom) referenceAt(c roomCameraResult, yaw int) (model.AgentPlanControl, bool) {
	ref := model.AgentPlanControl{YawMilli: yaw, Width: r.Structure.Width, Height: r.Structure.Height, Origin: c.Origin, Facing: c.Facing, FOV: c.FOV,
		Blockers: make([][2][2]int, 0, len(r.Camera.blockers())), Visible: make([][2]int, 0, len(c.Targets))}
	for _, b := range r.Camera.blockers() {
		ref.Blockers = append(ref.Blockers, [2][2]int{b[0], b[1]})
	}
	for _, t := range c.Targets {
		if t.Visibility == "visible" && !slices.Contains(ref.Visible, [2]int(t.Point)) {
			if r.partitionBlocks(c.Origin, t.Point) {
				return ref, false
			}
			ref.Visible = append(ref.Visible, t.Point)
		}
	}
	b := r.Box
	return ref, ref.Valid(model.AgentImageRegion{X: b.X * 100, Y: b.Y * 100, Width: b.Width * 100, Height: b.Height * 100})
}

func (v *RoomPreflightReport) withStructure(ctx context.Context, r preflightRoom) error {
	c := &roomStructureControl{Mode: "hold", Polygon: r.Camera.Polygon, Views: []structureView{}}
	v.Control = c
	if v.Status == "ready" {
		// The host never asks for new facts on an already cleared room.
		// Refuse any unexpected reading rather than silently discarding it.
		if !r.Structure.Detail.empty() || !r.Structure.Survey.empty() || v.Camera == nil {
			return ErrToolResultInvalid
		}
		ref, ok := r.reference(*v.Camera)
		if !ok {
			v.Guidance = ""
			v.flag("review", "reference_outside_crop", "camera", "", "")
			return nil
		}
		c.Mode = "single"
		c.Views = append(c.Views, structureView{Camera: *v.Camera, Reference: ref, Guidance: v.Guidance})
		return nil
	}
	equipment := slices.ContainsFunc(v.Issues, func(i RoomPreflightIssue) bool { return i.Code == "order_boundary" })
	// Each request has one scope. Never let a footprint be silently
	// discarded in the camera branch or treated as free floor.
	for _, a := range []structureReading{r.Structure.Detail, r.Structure.Survey} {
		hasEquipment := a.Band != nil || a.Split != 0 || a.Pair != "" || a.SinkSide != "" || a.Enclosure != "" || a.Support != ""
		if equipment && (len(a.Clear) > 0 || a.Screen != "") || !equipment && hasEquipment {
			c.Unresolved = []string{"unexpected_evidence"}
			return nil
		}
	}
	if equipment {
		return v.planEquipment(r)
	}
	// A new viewpoint cannot override room identity, an unknown wall, shared
	// geometry, dimensions, target ordering or any other non-visual conflict.
	for _, i := range v.Issues {
		if !oneOf(i.Code, "camera_required", "camera_empty", "camera_fixture", "camera_must_show", "camera_missing", "camera_away", "camera_wall") {
			return nil
		}
	}
	s := r.Structure
	c.Screen = agreedMaterial(s.Detail.Screen, s.Survey.Screen)
	if c.Screen == "conflict" {
		c.Unresolved = []string{"screen_disagreement"}
		return nil
	}
	extra, ok := s.extraOrigins(r.Camera)
	if !ok {
		c.Unresolved = []string{"partition_disagreement"}
		return nil
	}
	c.Extra = extra
	views, err := planJointViews(ctx, r, extra)
	if err != nil {
		return err
	}
	if len(views) == 0 {
		c.Unresolved = []string{"no_coverage"}
		return nil
	}
	var frames []structureView
	for _, view := range views {
		ref, ok := r.reference(view)
		if !ok {
			c.Unresolved = []string{"reference_outside_crop"}
			return nil
		}
		// Rotate the independent shot and check every frame's layout. Required
		// objects in another frame stay in the observations but out of this
		// frame's must-show list. Never ask for a view through a divider.
		shot := r
		rot := slices.Index(paperSides, view.Facing)
		shot.Shot = reframeShot(r.Shot, slices.Index(paperSides, r.Facing), rot)
		shot.Facing = view.Facing
		shot.MustShow = slices.DeleteFunc(slices.Clone(r.MustShow), func(k string) bool { return !view.visible(k) })
		var review RoomPreflightReport
		confirmed := shot.applyOrders(&review, rot)
		review.checkLayout(shot, rot, confirmed)
		if len(review.Issues) > 0 {
			return nil
		}
		guide := shot.guidance() + shot.sharedGuidance() + view.guidance()
		if len(r.Camera.blockers()) > 0 {
			guide += "保留图纸隔断，不拆除隔断或强行展示另一侧目标。"
			switch c.Screen {
			case "transparent":
				guide += "按明确标注保留透明隔屏。"
			case "opaque":
				guide += "按明确标注保留不透光隔屏。"
			default:
				guide += "隔断材质待核，不指定玻璃或实体做法。"
			}
		}
		frames = append(frames, structureView{Camera: view, Reference: ref, Guidance: guide})
	}
	c.Views = frames
	if len(views) == 1 {
		c.Mode = "single"
		v.Status, v.Issues, v.Guidance = "ready", []RoomPreflightIssue{}, frames[0].Guidance
		v.Camera, v.facing = &frames[0].Camera, frames[0].Camera.Facing
		return nil
	}
	c.Mode = "joint"
	c.Unresolved = []string{"separate_views_required"}
	// Retain the failed original single view and issues in the report. The
	// existing target represents exactly one image, never an implicit series.
	return nil
}

func (v *RoomPreflightReport) planEquipment(r preflightRoom) error {
	c := v.Control
	for _, i := range v.Issues {
		if !(i.Code == "order_boundary" && i.Subject == "a" || i.Code == "order_unknown" && oneOf(i.Subject, "washer/dryer", "dryer/washer")) {
			return nil
		}
	}
	band := r.Structure.equipment(r)
	if band == nil || v.Camera == nil || !v.Camera.visible("washer") || !v.Camera.visible("dryer") || !v.Camera.visible("sink") {
		c.Unresolved = []string{"equipment_unverified"}
		return nil
	}
	ref, ok := r.reference(*v.Camera)
	if !ok {
		c.Unresolved = []string{"reference_outside_crop"}
		return nil
	}
	c.Equipment = band
	if band.Enclosure == "conflict" {
		c.Unresolved = []string{"enclosure_disagreement"}
		return nil
	}
	if band.Support == "conflict" || band.Support == "wall" {
		c.Unresolved = []string{"incompatible_support"}
		return nil
	}
	// A separately labelled floor-supported assembly can be ordered along
	// its own base. Keep the actual railing and verify every other anchor.
	if band.Enclosure == "railing" && band.Support == "floor" {
		var check RoomPreflightReport
		check.checkLayout(r, slices.Index(paperSides, r.Facing), map[string]bool{"a": true})
		check.checkCamera(r)
		if len(check.Issues) > 0 {
			return nil
		}
		v.Status, v.Issues = "ready", []RoomPreflightIssue{}
		v.orders = r.Orders
		v.Guidance = r.guidance() + r.sharedGuidance() + "台面独立落地，不得固定于护栏，不推断洗烘上下关系。" + v.Camera.guidance()
		c.Mode = "single"
		c.Views = []structureView{{Camera: *v.Camera, Reference: ref, Guidance: v.Guidance, FloorAtRailing: true}}
		return nil
	}
	// Do not repeat the coarse wall classifier's railing label in a detail
	// when a physical enclosure is not established. Limit the proposal to
	// the independently located worktop and fixtures.
	names := map[string]string{"left": "左", "right": "右"}
	b := band.Bounds
	detail := fmt.Sprintf("仅核对图纸设备台面范围（%d，%d）至（%d，%d），分格横坐标%d。水槽在图纸%s格，洗衣机和烘干机共用另一格。不得推断上下安装顺序、支承或围护做法。", b[0], b[1], b[2], b[3], band.Split, names[band.SinkSide])
	c.Views = []structureView{{Camera: *v.Camera, Reference: ref, Guidance: detail + v.Camera.guidance()}}
	c.Mode = "detail"
	if band.Support == "unknown" {
		c.Unresolved = []string{"installation_support"}
	}
	if band.Enclosure == "unknown" {
		c.Unresolved = append(c.Unresolved, "enclosure_type")
	}
	return nil
}

// This instruction is fixed by the server. It is appended only when
// materialization will actually place these marks on the plan reference.
const planMarkerGuide = "参考图上的蓝箭头标示机位朝向，机位在裁剪外时从入框处起画。橙圈标示可见目标，红虚线标示遮挡。以上标记仅用于定位，不得出现在成图中。"

func (gate *RoomPreflightGate) bindStructure(t *DesignTarget) {
	if gate == nil || !t.roomGuidanceRequired || t.Kind != "room_render" {
		return
	}
	r := gate.reports[t.roomID()]
	if r.Control == nil {
		return
	}
	v, ok := gate.forTarget(r, *t)
	if !ok || !strings.HasSuffix(t.roomGuidance, v.Guidance) {
		t.roomGuidance = ""
		return
	}
	frame := v.Control.Views[max(t.ViewIndex-1, 0)]
	t.Structure = frame.snapshot()
	ref := frame.Reference
	ref.Visible = slices.Clone(ref.Visible)
	ref.Blockers = slices.Clone(ref.Blockers)
	if !ref.Valid(model.AgentImageRegion(t.Box)) {
		t.roomGuidance = ""
		return
	}
	// The immutable crop overlay is only for the initial plan reference.
	// Revisions use the previous image plus a second, unmarked plan crop.
	if t.Previous == "" {
		t.planControl = &ref
	}
}
