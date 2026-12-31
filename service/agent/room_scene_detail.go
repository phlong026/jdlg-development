package agent

import (
	"fmt"
	"slices"
	"strings"
)

// Dimensions are supplied by the independently reviewed supplement. Page
// pixels locate each component but never supply a real-world dimension.
type roomSceneDetail struct {
	Kind      string         `json:"kind"`
	A         cameraPoint    `json:"a"`
	B         cameraPoint    `json:"b"`
	Length    int            `json:"length_mm"`
	Height    int            `json:"height_mm"`
	Thickness int            `json:"thickness_mm"`
	Gaps      []roomSceneGap `json:"gaps"`
}

type roomSceneGap struct {
	Start int `json:"start_mm"`
	Width int `json:"width_mm"`
	Head  int `json:"head_mm"`
}

func (d roomSceneDetail) valid(sheet *structureInput) bool {
	if !oneOf(d.Kind, "wall", "partition") || !sheet.contains(d.A) || !sheet.contains(d.B) ||
		(d.A[0] == d.B[0]) == (d.A[1] == d.B[1]) || d.Length <= 0 || d.Length > 1_000_000 ||
		d.Height <= 0 || d.Height > 20000 || d.Thickness <= 0 || d.Thickness > 3000 ||
		d.Gaps == nil || len(d.Gaps) > 64 {
		return false
	}
	last, air := 0, 0
	for _, gap := range d.Gaps {
		if gap.Start < last || gap.Start > d.Length || gap.Width <= 0 || gap.Width > d.Length-gap.Start || gap.Head <= 0 || gap.Head > d.Height {
			return false
		}
		last = gap.Start + gap.Width
		if gap.Head == d.Height {
			air += gap.Width
		}
	}
	return air < d.Length
}

// Bind a perimeter segment to one actual polygon edge and its plan side.
// A room can be nonrectangular and either vertex order is admissible. A
// solid detail must not overwrite an opening, guard, void or shared passage.
func (d roomSceneDetail) solidBoundary(r *preflightRoom) bool {
	poly := r.Camera.Polygon
	var area int64
	side := -1
	for i, a := range poly {
		b := poly[(i+1)%len(poly)]
		area += cameraTurn(cameraPoint{}, a, b)
		if d.A.on(a, b) && d.B.on(a, b) {
			side = 0
			if a[0] == b[0] {
				side = 1
			}
			if a[side] > b[side] {
				side += 2
			}
		}
	}
	if side < 0 || area == 0 {
		return false
	}
	if area < 0 {
		side = (side + 2) % 4
	}
	rot := slices.Index(paperSides, r.Facing)
	return r.Plan.Walls[side] == "solid" && r.Shot.Walls[(side+4-rot)%4] == "solid" && !r.resolved.mixed[side] &&
		!slices.ContainsFunc(r.Plan.Anchors, func(a roomAnchor) bool {
			return a.Wall == paperSides[side] && oneOf(a.Kind, "door", "window")
		}) && !slices.ContainsFunc(r.Plan.Neighbors, func(n roomNeighbor) bool { return n.Wall == paperSides[side] })
}

func (d roomSceneDetail) overlaps(other roomSceneDetail) bool {
	if cameraTurn(d.A, d.B, other.A) != 0 || cameraTurn(d.A, d.B, other.B) != 0 {
		return false
	}
	axis := 0
	if d.A[0] == d.B[0] {
		axis = 1
	}
	lo, hi := min(d.A[axis], d.B[axis]), max(d.A[axis], d.B[axis])
	return lo < max(other.A[axis], other.B[axis]) && min(other.A[axis], other.B[axis]) < hi
}

// Include every verified value in the server-built guidance. The view key
// binds this guidance before snapshot() drops it, including for joint shots.
func (r *RoomPreflightReport) detailGuide(details []roomSceneDetail) (string, int, bool) {
	if len(details) == 0 {
		return "", 0, true
	}
	layout := r.layout
	if len(details) > 32 || layout == nil || layout.Camera == nil || layout.Structure == nil {
		return "", 0, false
	}
	var b strings.Builder
	b.WriteString("按核实的构造资料保留以下线段，端点为原页像素，长度、高度、厚度和净空均以毫米计。")
	used := map[int]bool{}
	for i, d := range details {
		if !d.valid(layout.Structure) || slices.ContainsFunc(details[:i], d.overlaps) {
			return "", 0, false
		}
		kind := "实墙"
		if d.Kind == "partition" {
			kind = "不透明隔断"
			if oneOf(r.Control.Screen, "transparent", "conflict") || layout.Structure.Detail.Screen == "transparent" || layout.Structure.Survey.Screen == "transparent" {
				return "", 0, false
			}
			match := -1
			for j, seg := range layout.Camera.blockers() {
				if corroborates([][2]cameraPoint{{d.A, d.B}}, [][2]cameraPoint{seg}) {
					if match != -1 || used[j] {
						return "", 0, false
					}
					match = j
				}
			}
			if match < 0 {
				return "", 0, false
			}
			used[match] = true
		} else if !d.solidBoundary(layout) {
			return "", 0, false
		}
		fmt.Fprintf(&b, "%s（%d，%d）至（%d，%d），长%d，高%d，厚%d。", kind, d.A[0], d.A[1], d.B[0], d.B[1], d.Length, d.Height, d.Thickness)
		for _, gap := range d.Gaps {
			fmt.Fprintf(&b, "从坐标较小端量起%d，保留净空宽%d、净高%d。", gap.Start, gap.Width, gap.Head)
		}
		if b.Len() > 4096 {
			return "", 0, false
		}
	}
	b.WriteString("只保留已标明的净空，不增开门窗，不得穿墙取景，不强制入镜。")
	return b.String(), len(used), true
}
