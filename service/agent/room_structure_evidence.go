package agent

import (
	"reflect"
	"slices"
)

// All observations use full-page pixels. The two readers supply facts, never
// a preferred shot, visibility verdict, executable instruction or permission.
type structureInput struct {
	Width  int              `json:"width"`
	Height int              `json:"height"`
	Detail structureReading `json:"detail"`
	Survey structureReading `json:"survey2"`
}
type pageRect [4]int
type structureReading struct {
	Support    string           `json:"support,omitempty"`
	Clear      []pageRect       `json:"clear_zones,omitempty"`
	Partitions [][2]cameraPoint `json:"partitions,omitempty"`
	Screen     string           `json:"screen,omitempty"`
	Band       *pageRect        `json:"band,omitempty"`
	Split      int              `json:"split_x,omitempty"`
	Pair       string           `json:"pair,omitempty"`
	SinkSide   string           `json:"sink_side,omitempty"`
	Enclosure  string           `json:"enclosure,omitempty"`
}

func (a structureReading) empty() bool { return reflect.DeepEqual(a, structureReading{}) }

func (s structureInput) contains(p cameraPoint) bool {
	return p.valid() && p[0] < s.Width && p[1] < s.Height
}
func (s structureInput) valid(r preflightRoom) bool {
	if s.Width < 1 || s.Height < 1 || s.Width > 8192 || s.Height > 8192 || s.Width*s.Height > 32000000 ||
		r.Camera == nil || r.Camera.Blockers == nil {
		return false
	}
	for _, v := range r.Camera.Polygon {
		if !s.contains(v) {
			return false
		}
	}
	for _, v := range r.Shared {
		if v.Width != s.Width || v.Height != s.Height {
			return false
		}
	}
	for _, a := range []structureReading{s.Detail, s.Survey} {
		if len(a.Clear) > 6 || len(a.Partitions) > 32 || a.Split < 0 || a.Split >= s.Width ||
			!oneOf(a.Screen, "", "unknown", "opaque", "transparent") || !oneOf(a.Enclosure, "", "unknown", "solid", "railing", "glazing") ||
			!oneOf(a.Support, "", "unknown", "floor", "wall") || !oneOf(a.Pair, "", "unknown", "shared", "separate") || !oneOf(a.SinkSide, "", "unknown", "left", "right") {
			return false
		}
		for _, line := range a.Partitions {
			if !s.contains(line[0]) || !s.contains(line[1]) || line[0] == line[1] {
				return false
			}
		}
		valid := func(b pageRect) bool {
			return s.contains(cameraPoint{b[0], b[1]}) && s.contains(cameraPoint{b[2], b[3]}) && b[0] < b[2] && b[1] < b[3]
		}
		if a.Band != nil && !valid(*a.Band) {
			return false
		}
		for _, b := range a.Clear {
			if !valid(b) {
				return false
			}
		}
	}
	return true
}

func (b pageRect) inside(p cameraPoint) bool {
	return p[0] >= b[0] && p[0] <= b[2] && p[1] >= b[1] && p[1] <= b[3]
}
func (b pageRect) intersect(a pageRect) pageRect {
	return pageRect{max(b[0], a[0]), max(b[1], a[1]), min(b[2], a[2]), min(b[3], a[3])}
}

// Exclude recesses, wall crossings, blockers entirely within the rectangle
// and occupied target points, including an obstacle away from its centre.
func (b pageRect) clear(c *roomCamera) bool {
	return b.contained(c) && !slices.ContainsFunc(c.Targets, func(t roomCameraTarget) bool { return b.inside(t.Point) })
}
func (b pageRect) contained(c *roomCamera) bool {
	if b[2]-b[0] < 2 || b[3]-b[1] < 2 {
		return false
	}
	corners := [4]cameraPoint{{b[0], b[1]}, {b[2], b[1]}, {b[2], b[3]}, {b[0], b[3]}}
	for i, p := range corners {
		q := corners[(i+1)%4]
		if c.location(p, p) != 1 || !c.clearOfWalls(p, q) {
			return false
		}
		for _, line := range c.blockers() {
			if b.inside(line[0]) || cameraTouch(p, q, line[0], line[1]) {
				return false
			}
		}
	}
	return true
}

// The original endpoints may have been clipped to lie just inside the
// polygon. Every independently read line must have a unique frozen match.
func corroborates(lines, original [][2]cameraPoint) bool {
	if len(lines) != len(original) {
		return false
	}
	near := func(p, q cameraPoint) bool { return max(p[0]-q[0], q[0]-p[0], p[1]-q[1], q[1]-p[1]) <= 2 }
	used := make([]bool, len(original))
	for _, line := range lines {
		match := -1
		for i, seg := range original {
			if cameraTurn(seg[0], seg[1], line[0]) != 0 || cameraTurn(seg[0], seg[1], line[1]) != 0 {
				continue
			}
			if near(seg[0], line[0]) && near(seg[1], line[1]) || near(seg[1], line[0]) && near(seg[0], line[1]) {
				if match >= 0 || used[i] {
					return false
				}
				match = i
			}
		}
		if match < 0 {
			return false
		}
		used[match] = true
	}
	return true
}
func (s structureInput) extraOrigins(c *roomCamera) ([]cameraPoint, bool) {
	a, b := s.Detail, s.Survey
	if !corroborates(a.Partitions, c.blockers()) || !corroborates(b.Partitions, c.blockers()) {
		return nil, false
	}
	conservative := *c
	lines := slices.Concat(c.blockers(), a.Partitions, b.Partitions)
	conservative.Blockers = &lines
	var extra []cameraPoint
	// Match by overlap, not the order in which the readers listed the spaces.
	used := make([]bool, len(b.Clear))
	for _, x := range a.Clear {
		if !x.clear(&conservative) {
			continue
		}
		match := -1
		var center cameraPoint
		for j, y := range b.Clear {
			z := x.intersect(y)
			if z[2]-z[0] < 2 || z[3]-z[1] < 2 || !y.clear(&conservative) {
				continue
			}
			if match >= 0 || used[j] {
				return nil, false
			}
			match = j
			center = cameraPoint{(z[0] + z[2]) / 2, (z[1] + z[3]) / 2}
		}
		if match >= 0 {
			used[match] = true
			if !slices.Contains(c.Origins, center) && !slices.Contains(extra, center) {
				extra = append(extra, center)
			}
		}
	}
	return extra, true
}

type equipmentBand struct {
	Support   string   `json:"support"`
	Bounds    pageRect `json:"bounds"`
	Split     int      `json:"split_x"`
	SinkSide  string   `json:"sink_side"`
	Enclosure string   `json:"enclosure"`
}

// A counter is a physical ordering reference independent of the enclosure
// behind it. Do not infer a wall, a window, or a vertical stack from labels.
func (s structureInput) equipment(r preflightRoom) *equipmentBand {
	a, b := s.Detail, s.Survey
	if a.Band == nil || b.Band == nil || *a.Band != *b.Band || a.Split != b.Split || a.Pair != "shared" || b.Pair != "shared" ||
		!oneOf(a.SinkSide, "left", "right") || a.SinkSide != b.SinkSide || !oneOf(r.Plan.Walls[0], "railing", "unknown") ||
		len(r.Orders) != 1 || r.Orders[0].Wall != "a" || !r.Orders[0].confirmed(r, slices.Index(paperSides, r.Facing)) {
		return nil
	}
	band := *a.Band
	if a.Split <= band[0] || a.Split >= band[2] ||
		slices.ContainsFunc(r.Camera.Origins, band.inside) || !corroborates(a.Partitions, r.Camera.blockers()) || !corroborates(b.Partitions, r.Camera.blockers()) {
		return nil
	}
	groups := r.Orders[0].Layout
	sink := 0
	if a.SinkSide == "right" {
		sink = 1
	}
	if len(groups) != 2 || !slices.Equal(groups[sink], []string{"sink"}) || !slices.Equal(groups[1-sink], []string{"washer", "dryer"}) {
		return nil
	}
	var points [3]cameraPoint
	for i, k := range []string{"washer", "dryer", "sink"} {
		j := slices.IndexFunc(r.Camera.Targets, func(v roomCameraTarget) bool { return v.Kind == k && v.Wall == "a" })
		if j < 0 {
			return nil
		}
		p := r.Camera.Targets[j].Point
		if !band.inside(p) || p[0] == a.Split || (p[0] > a.Split) != ((i == 2) == (sink == 1)) {
			return nil
		}
		points[i] = p
	}
	if points[0] != points[1] {
		return nil
	}
	// Check the counter spans the recorded upper edge. Its outer ink may
	// extend slightly beyond the inside-face contour used by the camera.
	aligned := false
	for i, p := range r.Camera.Polygon {
		q := r.Camera.Polygon[(i+1)%len(r.Camera.Polygon)]
		if p[1] == q[1] && p[1] >= band[1]-2 && p[1] <= band[1]+2 && min(p[0], q[0]) <= band[0]+2 && max(p[0], q[0]) >= band[2]-2 {
			aligned = true
		}
	}
	if !aligned {
		return nil
	}
	// Inset the upper face and side strokes by the allowed two pixels
	// plus one interior pixel. Check the entire perimeter, including notches.
	core := pageRect{band[0] + 3, band[1] + 3, band[2] - 3, band[3]}
	work := *r.Camera
	lines := slices.Concat(work.blockers(), a.Partitions, b.Partitions)
	work.Blockers = &lines
	if !core.contained(&work) || a.Split <= core[0] || a.Split >= core[2] {
		return nil
	}
	enclosure := agreedMaterial(a.Enclosure, b.Enclosure)
	if enclosure != "unknown" && enclosure != r.Plan.Walls[0] {
		enclosure = "conflict"
	}
	return &equipmentBand{Support: agreedMaterial(a.Support, b.Support), Bounds: band, Split: a.Split, SinkSide: a.SinkSide, Enclosure: enclosure}
}

func agreedMaterial(a, b string) string {
	if oneOf(a, "", "unknown") || oneOf(b, "", "unknown") {
		return "unknown"
	}
	if a != b {
		return "conflict"
	}
	return a
}
