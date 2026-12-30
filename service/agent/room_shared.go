package agent

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Both rooms must carry the same directed run in original page pixels.
// Start and End are never relative to a crop or to the current camera.
type sharedRun struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Wall     string `json:"wall"`
	FromRoom string `json:"from_room"`
	ToRoom   string `json:"to_room"`
	FromKind string `json:"from_kind"`
	ToKind   string `json:"to_kind"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Start    [2]int `json:"start"`
	End      [2]int `json:"end"`
}

var sharedLabels = map[string]string{"counter": "台面", "cabinet": "柜体", "window_band": "窗带"}

func validSharedID(id string) bool {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "run"))
	return err == nil && n > 0 && n <= 999999 && id == "run"+strconv.Itoa(n)
}

func (r preflightRoom) validShared() bool {
	if len(r.Shared) > 16 {
		return false
	}
	seen := map[string]bool{}
	claims := map[sharedRun]bool{}
	for _, s := range r.Shared {
		if seen[s.ID] || !validSharedID(s.ID) || sharedLabels[s.Kind] == "" || !slices.Contains(paperSides, s.Wall) ||
			!roomBriefObject(s.FromKind) || !roomBriefObject(s.ToKind) || !oneOf(r.ID, s.FromRoom, s.ToRoom) ||
			s.FromRoom == s.ToRoom || !validPreflightID(s.FromRoom, r.PlanID) || !validPreflightID(s.ToRoom, r.PlanID) ||
			s.Width < 1 || s.Width > 100000 || s.Height < 1 || s.Height > 100000 {
			return false
		}
		for _, p := range [][2]int{s.Start, s.End} {
			if p[0] < 0 || p[0] >= s.Width || p[1] < 0 || p[1] >= s.Height {
				return false
			}
		}
		seen[s.ID] = true
		s.ID = ""
		if claims[s] {
			return false
		}
		claims[s] = true
	}
	return true
}

// Use boxes only to localize each end along the run. A room label box
// often excludes the back counter. Its edge cannot establish a wall.
func (s sharedRun) located(a, b analyzePlanBox, side int) bool {
	axis := side % 2
	start, end := s.Start[axis], s.End[axis]
	if s.Start[1-axis] != s.End[1-axis] || start == end || (end > start) != (side < 2) {
		return false
	}
	project := func(box analyzePlanBox, pixel int) (float64, bool) {
		min, span, size := box.X, box.Width, s.Width
		if axis == 1 {
			min, span, size = box.Y, box.Height, s.Height
		}
		pos := float64(pixel) / float64(size)
		margin := span * .1
		return min + span/2, pos >= min-margin && pos <= min+span+margin
	}
	// Exclude a line on the far side of the page without treating the
	// localization box as an architectural wall or an exact endpoint.
	near := func(box analyzePlanBox) bool {
		lo, span, pixel := box.Y, box.Height, float64(s.Start[1])/float64(s.Height)
		if axis == 1 {
			lo, span, pixel = box.X, box.Width, float64(s.Start[0])/float64(s.Width)
		}
		return pixel >= lo-.1*span && pixel <= lo+1.1*span
	}
	if !near(a) || !near(b) {
		return false
	}
	from, okFrom := project(a, start)
	to, okTo := project(b, end)
	return okFrom && okTo && from != to && (to > from) == (end > start)
}

// A freestanding object such as a table can identify the end of a run
// behind it. The wall and the passage still need independent evidence.
func (s sharedRun) anchored(r preflightRoom, kind string, side int) bool {
	rotation := slices.Index(paperSides, r.Facing)
	if rotation < 0 || r.Plan.Walls[side] != "solid" || r.Shot.Walls[(side+4-rotation)%4] != "solid" {
		return false
	}
	for _, wall := range []string{s.Wall, "center"} {
		i := findAnchor(r.Plan.Anchors, kind, wall)
		j := findAnchor(r.Shot.Anchors, kind, shotSide(wall, rotation))
		if i >= 0 && j >= 0 && r.Plan.Anchors[i].Count == 1 && r.Shot.Anchors[j].Count == 1 {
			return true
		}
	}
	return false
}

func (v *RoomPreflightReport) checkShared(r preflightRoom, byID map[string]preflightRoom) {
	// Check incoming claims too. A room that omitted its half cannot get
	// ready merely because the other room already received a warning.
	var missing []string
	count := map[string]int{}
	sameSize := true
	for _, other := range byID {
		for _, s := range other.Shared {
			count[s.ID]++
			if oneOf(r.ID, s.FromRoom, s.ToRoom) && !slices.ContainsFunc(r.Shared, func(own sharedRun) bool { return own.ID == s.ID }) {
				missing = append(missing, s.ID)
			}
			if other.PlanID == r.PlanID && len(r.Shared) > 0 && (s.Width != r.Shared[0].Width || s.Height != r.Shared[0].Height) {
				sameSize = false
			}
		}
	}
	slices.Sort(missing)
	for _, id := range slices.Compact(missing) {
		v.flag("review", "shared_missing", id, "", "")
	}
	for _, s := range r.Shared {
		a, b := byID[s.FromRoom], byID[s.ToRoom]
		i := slices.Index(paperSides, s.Wall)
		forward, reverse := paperSides[(i+1)%4], paperSides[(i+3)%4]
		switch {
		case a.ID == "" || b.ID == "" || count[s.ID] < 2:
			v.flag("review", "shared_missing", s.ID, "", "")
		case count[s.ID] != 2 || !slices.Contains(a.Shared, s) || !slices.Contains(b.Shared, s) ||
			!sameSize || a.PlanID != b.PlanID || a.PageSHA256 != b.PageSHA256:
			v.flag("conflict", "shared_mismatch", s.ID, "", "")
		case !s.located(a.Box, b.Box, i):
			v.flag("conflict", "shared_direction", s.ID, s.Wall, "")
		case neighborWall(a.Plan, b.ID) != forward || neighborWall(b.Plan, a.ID) != reverse ||
			a.Plan.Walls[(i+1)%4] != b.Plan.Walls[(i+3)%4] || !a.confirmsPassage(forward) || !b.confirmsPassage(reverse):
			v.flag("review", "shared_connection", s.ID, "", "")
		case !s.anchored(a, s.FromKind, i) || !s.anchored(b, s.ToKind, i):
			v.flag("review", "shared_anchor", s.ID, "", "")
		}
	}
}

func (r preflightRoom) sharedGuidance() string {
	direction := map[string]string{"a": "上侧向右", "b": "右侧向下", "c": "下侧向左", "d": "左侧向上"}
	var b strings.Builder
	for _, s := range r.Shared {
		end := roomObjectLabels[s.ToKind] + "所在处"
		if s.ToKind == "table" {
			end = "餐桌后方"
		}
		fmt.Fprintf(&b, "%s沿图纸%s，从%s的%s所在一侧连续延伸至%s的%s，不得在房界截断。",
			sharedLabels[s.Kind], direction[s.Wall], s.FromRoom, roomObjectLabels[s.FromKind], s.ToRoom, end)
	}
	return b.String()
}

type sharedCheck struct {
	ID     string   `json:"id"`
	Rooms  []string `json:"rooms"`
	Status string   `json:"status"`
	Reason string   `json:"reason"`
}

type sharedView struct {
	room  int
	check geometryCheck
}

// Only explicitly bound structural observations in a common frame can
// be compared. A repeated key, a shared box or a similar name is no link.
func checkSharedGeometry(rooms []geometryRoom, reports []RoomGeometryReport) error {
	if len(rooms) != len(reports) {
		return ErrToolResultInvalid
	}
	groups := map[string][]sharedView{}
	var order []string
	for i, room := range rooms {
		if room.ID != reports[i].ID || len(room.Facts) != len(reports[i].Checks) {
			return ErrToolResultInvalid
		}
		for j, f := range room.Facts {
			id := f.SharedID
			if id == "" {
				continue
			}
			if !validSharedID(id) || f.Kind != "structure" || f.Facing != "" || f.Key != reports[i].Checks[j].Key {
				return ErrToolResultInvalid
			}
			views := groups[id]
			if len(views) == 0 {
				order = append(order, id)
			} else if views[len(views)-1].room == i || rooms[views[0].room].PlanID != room.PlanID {
				return ErrToolResultInvalid
			}
			groups[id] = append(views, sharedView{i, reports[i].Checks[j]})
		}
	}
	for _, views := range groups {
		if len(views) < 2 {
			return ErrToolResultInvalid
		}
	}
	for _, id := range order {
		views := groups[id]
		c := sharedCheck{ID: id}
		for _, v := range views {
			c.Rooms = append(c.Rooms, rooms[v.room].ID)
		}
		c.Status, c.Reason = compareSharedViews(views)
		for _, v := range views {
			row := &reports[v.room]
			row.Shared = append(row.Shared, c)
		}
	}
	return nil
}

// Compare the resolved physical readings, retaining the original per-room
// verdicts and every check even when another camera cannot confirm them.
func compareSharedViews(views []sharedView) (string, string) {
	first := views[0].check
	for _, v := range views {
		if v.check.Status == "unknown" || v.check.Expected == "" || v.check.Observed == "" {
			return "unknown", "shared_unconfirmed"
		}
	}
	for _, v := range views[1:] {
		if v.check.Expected != first.Expected {
			return "unknown", "shared_plan_disagreement"
		}
	}
	for _, v := range views[1:] {
		if v.check.Observed != first.Observed {
			return "conflict", "shared_view_disagreement"
		}
	}
	if first.Status == "conflict" {
		target, extended := strings.CutPrefix(first.Expected, "延至")
		end, stopped := strings.CutPrefix(first.Observed, "止于")
		if extended && stopped && target != "" && end != "" && target != end {
			return "conflict", "shared_shortened"
		}
		return "conflict", "shared_difference"
	}
	return "match", "shared_agreement"
}
