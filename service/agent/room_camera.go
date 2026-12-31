package agent

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// All points are on the original page (+x right, +y down). The room box
// is only an identifier. It cannot supply missing walls or camera positions.
type cameraPoint [2]int

type roomCamera struct {
	Polygon  []cameraPoint      `json:"polygon"`
	Origins  []cameraPoint      `json:"origins"`
	FOV      int                `json:"fov"`
	Targets  []roomCameraTarget `json:"targets"`
	Blockers *[][2]cameraPoint  `json:"blockers,omitempty"`
}

type roomCameraTarget struct {
	Kind     string      `json:"kind"`
	Wall     string      `json:"wall"`
	Point    cameraPoint `json:"point"`
	Required bool        `json:"required"`
}

type roomCameraResult struct {
	Origin  cameraPoint         `json:"origin"`
	Facing  string              `json:"facing"`
	FOV     int                 `json:"fov"`
	Targets []cameraObservation `json:"targets"`
}

type cameraObservation struct {
	roomCameraTarget
	Side       string `json:"side"`
	Visibility string `json:"visibility"`
}

func (p cameraPoint) valid() bool {
	return p[0] >= 0 && p[0] <= 100000 && p[1] >= 0 && p[1] <= 100000
}

func cameraTurn(a, b, p cameraPoint) int64 {
	return int64(b[0]-a[0])*int64(p[1]-a[1]) - int64(b[1]-a[1])*int64(p[0]-a[0])
}

func (p cameraPoint) on(a, b cameraPoint) bool {
	return cameraTurn(a, b, p) == 0 && min(a[0], b[0]) <= p[0] && p[0] <= max(a[0], b[0]) &&
		min(a[1], b[1]) <= p[1] && p[1] <= max(a[1], b[1])
}

// Compare signs without multiplying cross products, which could overflow.
func cameraCross(a, b, c, d cameraPoint) bool {
	opposite := func(x, y int64) bool { return x < 0 && y > 0 || x > 0 && y < 0 }
	return opposite(cameraTurn(a, b, c), cameraTurn(a, b, d)) && opposite(cameraTurn(c, d, a), cameraTurn(c, d, b))
}

func cameraTouch(a, b, c, d cameraPoint) bool {
	return cameraCross(a, b, c, d) || c.on(a, b) || d.on(a, b) || a.on(c, d) || b.on(c, d)
}

func simpleCameraPolygon(poly []cameraPoint) bool {
	n := len(poly)
	if n < 3 || n > 64 || slices.ContainsFunc(poly, func(p cameraPoint) bool { return !p.valid() }) {
		return false
	}
	for i, a := range poly {
		prev, b := poly[(i+n-1)%n], poly[(i+1)%n]
		// Adjacent edges may meet at a, but may not double back.
		if a == b || prev.on(a, b) || b.on(prev, a) {
			return false
		}
		for j := i + 2; j < n; j++ {
			if !(i == 0 && j == n-1) && cameraTouch(a, b, poly[j], poly[(j+1)%n]) {
				return false
			}
		}
	}
	return true
}

// Classify the midpoint of pq exactly by doubling the polygon. Pass p twice
// to classify a single point. Return -1 outside, 0 on an edge, 1 inside.
func (c *roomCamera) location(p, q cameraPoint) int {
	m := cameraPoint{p[0] + q[0], p[1] + q[1]}
	side := -1
	last := c.Polygon[len(c.Polygon)-1]
	a := cameraPoint{2 * last[0], 2 * last[1]}
	for _, v := range c.Polygon {
		b := cameraPoint{2 * v[0], 2 * v[1]}
		if m.on(a, b) {
			return 0
		}
		if (a[1] > m[1]) != (b[1] > m[1]) && (cameraTurn(a, b, m) > 0) == (b[1] > a[1]) {
			side = -side
		}
		a = b
	}
	return side
}

// Only the endpoints may touch the perimeter. A line through a re-entrant
// corner is conservatively blocked, even if it merely grazes that corner.
func (c *roomCamera) clearOfWalls(a, b cameraPoint) bool {
	for i, p := range c.Polygon {
		if p != a && p != b && p.on(a, b) || cameraCross(a, b, p, c.Polygon[(i+1)%len(c.Polygon)]) {
			return false
		}
	}
	return true
}

func (c *roomCamera) blockers() [][2]cameraPoint {
	if c.Blockers == nil {
		return nil
	}
	return *c.Blockers
}

// Only the laundry pair can share a plan footprint. The existing wall
// order check separately verifies both readers and their observed groups.
func (a roomCameraTarget) laundryPair(b roomCameraTarget) bool {
	return a.Wall == b.Wall && (a.Kind == "washer" && b.Kind == "dryer" || a.Kind == "dryer" && b.Kind == "washer")
}

func (c *roomCamera) valid(r preflightRoom) bool {
	if c.FOV < 1 || c.FOV >= 180 || c.Origins == nil || len(c.Origins) > 16 || c.Targets == nil || len(c.Targets) > 32 ||
		len(c.blockers()) > 32 || !simpleCameraPolygon(c.Polygon) {
		return false
	}
	for i, seg := range c.blockers() {
		a, b := seg[0], seg[1]
		if !a.valid() || !b.valid() || a == b || c.location(a, a) < 0 || c.location(b, b) < 0 || c.location(a, b) != 1 || !c.clearOfWalls(a, b) ||
			slices.Contains(c.blockers()[:i], seg) || slices.Contains(c.blockers()[:i], [2]cameraPoint{b, a}) {
			return false
		}
	}
	origins := map[cameraPoint]bool{}
	for _, p := range c.Origins {
		if origins[p] || !p.valid() || c.location(p, p) != 1 || slices.ContainsFunc(c.blockers(), func(seg [2]cameraPoint) bool { return p.on(seg[0], seg[1]) }) {
			return false
		}
		origins[p] = true
	}
	counts := map[int]int{}
	for j, t := range c.Targets {
		i := findAnchor(r.Plan.Anchors, t.Kind, t.Wall)
		if i < 0 || t.Wall == "" || t.Wall == "unknown" || origins[t.Point] || !t.Point.valid() || c.location(t.Point, t.Point) < 0 {
			return false
		}
		for _, prior := range c.Targets[:j] {
			if prior.Point == t.Point && !t.laundryPair(prior) {
				return false
			}
		}
		counts[i]++
		if counts[i] > r.Plan.Anchors[i].Count {
			return false
		}
	}
	return true
}

func (c *roomCamera) observe(p cameraPoint, rotation int, t roomCameraTarget) cameraObservation {
	// Rotate page coordinates into a camera facing up, then read depth and
	// signed offset. Include targets precisely on either edge of the FOV.
	dx, dy := t.Point[0]-p[0], t.Point[1]-p[1]
	for i := 0; i < rotation; i++ {
		dx, dy = dy, -dx
	}
	o := cameraObservation{roomCameraTarget: t, Side: "center", Visibility: "visible"}
	if dx < 0 {
		o.Side = "left"
	} else if dx > 0 {
		o.Side = "right"
	}
	switch {
	case dy > 0:
		o.Visibility = "behind"
	case math.Atan2(math.Abs(float64(dx)), float64(-dy))*360/math.Pi > float64(c.FOV):
		o.Visibility = "outside_fov"
	case !c.clearOfWalls(p, t.Point) || slices.ContainsFunc(c.blockers(), func(seg [2]cameraPoint) bool { return cameraTouch(p, t.Point, seg[0], seg[1]) }):
		o.Visibility = "occluded"
	}
	return o
}

func (c *roomCameraResult) visible(kind string) bool {
	return slices.ContainsFunc(c.Targets, func(o cameraObservation) bool { return o.Kind == kind && o.Visibility == "visible" })
}

// The page's clockwise coordinates are +x, +y, -x, -y. Compare only
// relative order, never infer a wall length or split a wall into equal spans.
func (t roomCameraTarget) alongWall() int {
	return [4]int{t.Point[0], t.Point[1], -t.Point[0], -t.Point[1]}[slices.Index(paperSides, t.Wall)]
}

func (v *RoomPreflightReport) checkCameraTargets(r preflightRoom) {
	c := r.Camera
	rank := map[[2]string]int{}
	// A subset of anchor groups is fine. A partial count within a group
	// cannot identify which of several indistinguishable items is visible.
	for _, a := range r.Plan.Anchors {
		rank[[2]string{a.Wall, a.Kind}] = 1 + slices.Index([]string{"start", "middle", "end"}, a.Position)
		n := 0
		for _, t := range c.Targets {
			if t.Kind == a.Kind && t.Wall == a.Wall {
				n++
			}
		}
		if n > 0 && n != a.Count {
			v.flag("review", "camera_count", a.Kind, fmt.Sprint(a.Count), fmt.Sprint(n))
		}
	}
	// applyOrders has already blocked unconfirmed orders. An agreed group
	// sequence still applies when the readers disagreed on absolute thirds.
	for _, order := range r.Orders {
		for i, group := range order.Layout {
			for _, kind := range group {
				rank[[2]string{order.Wall, kind}] = i + 1
			}
		}
	}
	for i, a := range c.Targets {
		for _, b := range c.Targets[:i] {
			if a.Wall != b.Wall || a.Kind == b.Kind {
				continue
			}
			if a.laundryPair(b) {
				shared := slices.ContainsFunc(r.Orders, func(o roomWallOrder) bool {
					return o.Wall == a.Wall && slices.ContainsFunc(o.Layout, func(g []string) bool { return len(g) == 2 })
				})
				if shared != (a.Point == b.Point) {
					v.flag("review", "camera_footprint", a.Wall, "", "")
				}
			}
			ra, rb := rank[[2]string{a.Wall, a.Kind}], rank[[2]string{b.Wall, b.Kind}]
			if ra == 0 || rb == 0 || ra == rb || !slices.Contains(paperSides, a.Wall) {
				continue
			}
			first, last := a, b
			if ra > rb {
				first, last = b, a
			}
			if first.alongWall() >= last.alongWall() {
				v.flag("review", "camera_order", a.Wall, first.Kind+"/"+last.Kind, "")
			}
		}
	}
}

// Evaluate every condition that depends on the viewpoint before comparing
// coverage. Only the selected viewpoint's issues belong in the report.
func (v *RoomPreflightReport) assessCamera(r preflightRoom, p cameraPoint, rotation int) int {
	c := r.Camera
	v.Camera = &roomCameraResult{Origin: p, Facing: r.Facing, FOV: c.FOV, Targets: make([]cameraObservation, 0, len(c.Targets))}
	visible := 0
	fixture := false
	for _, t := range c.Targets {
		o := c.observe(p, rotation, t)
		v.Camera.Targets = append(v.Camera.Targets, o)
		if o.Visibility != "visible" {
			if t.Required {
				v.flag("review", "camera_required", o.Kind, "visible", o.Visibility)
			}
			continue
		}
		visible++
		if !oneOf(o.Kind, "door", "window") {
			fixture = true
		}
		if shotSide(o.Wall, rotation) == "back" {
			v.flag("review", "camera_wall", o.Kind, "back", "visible")
		}
	}
	for _, kind := range r.MustShow {
		if !v.Camera.visible(kind) {
			v.flag("review", "camera_must_show", kind, "visible", "")
		}
	}
	if visible == 0 {
		v.flag("review", "camera_empty", "targets", "visible", "")
	} else if !fixture && slices.ContainsFunc(r.Plan.Anchors, func(a roomAnchor) bool { return !oneOf(a.Kind, "door", "window") }) {
		v.flag("review", "camera_fixture", "anchors", "visible", "")
	}
	return visible
}

func (v *RoomPreflightReport) checkCamera(r preflightRoom) {
	c := r.Camera
	if len(c.Origins) == 0 || len(c.Targets) == 0 {
		v.flag("review", "camera_incomplete", "camera", "", "")
		return
	}
	v.checkCameraTargets(r)
	rotation := slices.Index(paperSides, r.Facing)
	var best RoomPreflightReport
	bestVisible := 0
	for _, p := range c.Origins {
		var candidate RoomPreflightReport
		visible := candidate.assessCamera(r, p, rotation)
		if best.Camera == nil || len(candidate.Issues) < len(best.Issues) || len(candidate.Issues) == len(best.Issues) && visible > bestVisible {
			best, bestVisible = candidate, visible
		}
	}
	v.Camera = best.Camera
	for _, issue := range best.Issues {
		v.flag(issue.Status, issue.Code, issue.Subject, issue.Expected, issue.Proposed)
	}
}

func (c *roomCameraResult) guidance() string {
	rotation := slices.Index(paperSides, c.Facing)
	direction := []string{"上", "右", "下", "左"}[rotation]
	sides := map[string]string{"left": "画面偏左", "center": "画面中线", "right": "画面偏右"}
	hidden := map[string]string{"occluded": "受遮挡", "outside_fov": "在视场外", "behind": "在镜头后方"}
	var b strings.Builder
	fmt.Fprintf(&b, "机位参考原图像素（%d，%d），不代表实测尺寸。面向图纸%s方，水平视场角%d°。以下为目标点相对镜头的投影，保留原墙位和顺序。", c.Origin[0], c.Origin[1], direction, c.FOV)
	for _, t := range c.Targets {
		fmt.Fprintf(&b, "%s（%d，%d）", roomObjectLabels[t.Kind], t.Point[0], t.Point[1])
		if t.Visibility == "incidental" {
			b.WriteString("可自然入镜，不强制展示，保留原位置。")
			continue
		}
		if t.Visibility != "visible" {
			fmt.Fprintf(&b, "%s，不得强行入镜。", hidden[t.Visibility])
			continue
		}
		if t.Required {
			b.WriteString("须入镜，")
		}
		where := sides[t.Side]
		if wall := shotSide(t.Wall, rotation); oneOf(wall, "left", "right") && wall != t.Side {
			where = "原墙位"
		}
		fmt.Fprintf(&b, "在%s可见。", where)
	}
	return b.String()
}
