package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Geometry is a read-only second opinion on a frozen workflow-two batch.
// The caller binds observations to files. Only an ID can be passed by a tool call.
// No result grants a spatial pass, changes an artifact, or authorizes a repair.
type geometryRoom struct {
	ID     string         `json:"id"`
	PlanID string         `json:"plan_id"`
	Box    analyzePlanBox `json:"box"` // normalized to the source page, not a wall polygon
	Facts  []geometryFact `json:"facts"`
}

type geometryFact struct {
	SharedID string         `json:"shared_id,omitempty"`
	Sight    *geometrySight `json:"sight,omitempty"`
	Key      string         `json:"key"`
	Kind     string         `json:"kind"`
	Facing   string         `json:"facing"` // direction toward the fixture, in drawing coordinates
	Plan     string         `json:"plan"`
	Survey   string         `json:"survey"`
	Render   string         `json:"render"`
	Review   string         `json:"review"`
	Edge     *geometryEdge  `json:"edge,omitempty"`
}

type geometryCheck struct {
	Key      string `json:"key"`
	Status   string `json:"status"`
	Expected string `json:"expected,omitempty"`
	Observed string `json:"observed,omitempty"`
	Reason   string `json:"reason"`
}

type RoomGeometryReport struct {
	Shared     []sharedCheck   `json:"shared,omitempty"`
	ID         string          `json:"id"`
	Verdict    string          `json:"verdict"`
	Checks     []geometryCheck `json:"checks"`
	MirrorRisk bool            `json:"mirror_risk"`
	Overlaps   []string        `json:"overlaps,omitempty"`
}

var drawingAxis = map[string]int{"上": 0, "右": 1, "下": 2, "左": 3}

// Use a signed quarter-turn. A landmark on the line of sight cannot identify a side.
func relativeWall(plan, facing string) string {
	front, ok := drawingAxis[facing]
	wall, present := drawingAxis[strings.TrimPrefix(plan, "图")]
	if !ok || !present || !strings.HasPrefix(plan, "图") {
		return ""
	}
	switch (wall - front + 4) % 4 {
	case 1:
		return "右"
	case 3:
		return "左"
	}
	return ""
}

// The supplementary readings describe the physical boundary, independently
// of the coarse classification "indoors/outdoors". A void may itself be indoors.
type geometryEdge struct {
	Kind string `json:"kind"`
	Wall string `json:"wall"`
	Edge string `json:"edge"`
}

func (e geometryEdge) valid() bool {
	switch e.Kind {
	case "boundary":
		return slices.Contains([]string{"open", "partition", "outside", "drop", "balcony", "X"}, e.Wall) &&
			slices.Contains([]string{"open", "partition", "window", "drop", "balcony", "X"}, e.Edge)
	case "span":
		return slices.Contains([]string{"window", "near_corner", "solid", "X"}, e.Wall) &&
			slices.Contains([]string{"window", "occluded", "solid", "X"}, e.Edge)
	}
	return false
}

// Evidence about the same surface must be consistent. A railing describes
// a drop, not whether the space beyond it is indoors.
func contradictsSurface(value, surface string) bool {
	switch surface {
	case "solid":
		return value == "有" || value == "有窗"
	case "near_corner", "window":
		return value == "无" || value == "无窗" || value == "实墙与壁龛" || value == "连续实墙"
	case "outside":
		return value == "室内" || value == "室内走廊" || value == "生活阳台"
	case "open", "partition":
		return value == "室外" || value == "室外树木" || value == "生活阳台"
	case "balcony":
		return value == "室内走廊" || value == "室外树木"
	}
	return false
}

func compareGeometry(f geometryFact) geometryCheck {
	c := compareSurface(f)
	if f.Sight != nil {
		// Seeing a window can prove it exists without exposing the full
		// wall. Its absence or extent still requires both ends.
		if f.Sight.Topic == "span" && f.Edge != nil && f.Edge.Kind == "span" && f.Edge.Edge == "window" && c.Status == "match" && oneOf(f.Render, "有窗", "有") && slices.Contains(f.Sight.Inspect, "surface") && slices.Contains(f.Sight.Verify, "surface") {
			return c
		}
		return f.Sight.constrain(c)
	}
	return c
}

func compareSurface(f geometryFact) geometryCheck {
	c := compareReadings(f)
	e := f.Edge
	if e == nil {
		return c
	}
	if contradictsSurface(f.Plan, e.Wall) || contradictsSurface(f.Survey, e.Wall) ||
		contradictsSurface(f.Render, e.Edge) || contradictsSurface(f.Review, e.Edge) {
		return geometryCheck{Key: f.Key, Status: "unknown", Reason: "contradictory_surface"}
	}
	if e.Kind == "span" {
		// A cabinet end is not the end of a wall. Absence needs a complete span.
		absent := f.Render == "无" || f.Render == "无窗" || f.Render == "连续实墙" || f.Render == "实墙与壁龛"
		if absent && (e.Edge != "solid" || e.Wall == "near_corner" || e.Wall == "X") {
			return geometryCheck{Key: f.Key, Status: "unknown", Reason: "incomplete_wall_span"}
		}
		return c
	}
	// An explicit guard over a drop and an internal room sharing a wall
	// cannot describe the same edge. A window by itself never proves an exterior.
	if f.Plan == "室内" && f.Survey == f.Plan {
		if e.Edge == "drop" && (e.Wall == "open" || e.Wall == "partition") {
			return geometryCheck{Key: f.Key, Status: "conflict", Reason: "boundary_drop", Expected: "同层室内相邻", Observed: "栏杆临空或下行"}
		}
		if e.Wall == "open" && e.Edge == "window" {
			return geometryCheck{Key: f.Key, Status: "conflict", Reason: "boundary_window", Expected: "室内连续分区", Observed: "固定窗墙"}
		}
	}
	if e.Edge == "window" && c.Status == "conflict" {
		return geometryCheck{Key: f.Key, Status: "unknown", Reason: "unproven_adjacency"}
	}
	return c
}

func compareReadings(f geometryFact) geometryCheck {
	c := geometryCheck{Key: f.Key, Status: "unknown"}
	if f.Plan == "X" || f.Survey == "X" || f.Render == "X" || f.Review == "X" {
		c.Reason = "insufficient_visibility"
		return c
	}
	if f.Plan != f.Survey || f.Render != f.Review {
		c.Reason = "reader_disagreement"
		return c
	}
	p, r := f.Plan, f.Render
	_, isAxis := drawingAxis[strings.TrimPrefix(p, "图")]
	if f.Facing != "" || (strings.HasPrefix(p, "图") && isAxis) {
		p = relativeWall(p, f.Facing)
		if p == "" || (r != "左" && r != "右") {
			c.Reason = "unresolved_axis"
			return c
		}
	}
	// Only compare like-for-like claims. No symbol is not evidence of absence.
	if p == "无柜体符号" {
		c.Reason = "unspecified"
		return c
	}
	if p == "有窗" || p == "无窗" {
		switch r {
		case "连续实墙", "实墙与壁龛":
			r = "无窗"
		case "有窗", "无窗":
		default:
			c.Reason = "unresolved_opening"
			return c
		}
	}
	c.Expected, c.Observed = p, r
	switch {
	case p == r:
		c.Status = "match"
		c.Reason = "agreement"
	case f.Kind == "furniture":
		c.Status = "furniture"
		c.Reason = "furniture_difference"
	default:
		c.Status = "conflict"
		c.Reason = "structural_difference"
	}
	return c
}

// Large overlaps are localization warnings, never evidence for or against a wall.
func nestedBoxes(a, b analyzePlanBox) bool {
	w := math.Min(a.X+a.Width, b.X+b.Width) - math.Max(a.X, b.X)
	h := math.Min(a.Y+a.Height, b.Y+b.Height) - math.Max(a.Y, b.Y)
	return w > 0 && h > 0 && w*h >= .9*math.Min(a.Width*a.Height, b.Width*b.Height)
}

func validGeometryRoom(r geometryRoom) bool {
	b := r.Box
	if !strings.HasPrefix(r.ID, r.PlanID+"R") || r.PlanID == "" || len(r.Facts) == 0 || len(r.Facts) > 64 ||
		validProposalRoomBox(&b) == nil || b.X+b.Width > 1.000001 || b.Y+b.Height > 1.000001 {
		return false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(r.ID, r.PlanID+"R"))
	if err != nil || n < 1 || r.ID != r.PlanID+"R"+strconv.Itoa(n) {
		return false
	}
	seen := make(map[string]bool)
	for _, f := range r.Facts {
		if f.Sight != nil && !f.Sight.valid() {
			return false
		}
		if f.Edge != nil && (f.Kind != "structure" || !f.Edge.valid()) {
			return false
		}
		if _, ok := drawingAxis[f.Facing]; (!ok && f.Facing != "") || seen[f.Key] || (f.Kind != "structure" && f.Kind != "furniture") {
			return false
		}
		for _, s := range []string{f.Key, f.Plan, f.Survey, f.Render, f.Review} {
			if strings.TrimSpace(s) == "" || len(s) > 256 {
				return false
			}
		}
		seen[f.Key] = true
	}
	return true
}

type geometryTool struct {
	rooms map[string]geometryRoom
	order []string
}

const geometryName = "review_room_geometry"

func (*geometryTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: geometryName, Description: "比对指定房间的四份独立观测，只返回核验结果。", Parameters: json.RawMessage(`{"type":"object","properties":{"target_id":{"type":"string"}},"required":["target_id"],"additionalProperties":false}`)}}
}

func (t *geometryTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if in.CancelRequested {
		return ToolOutcome{}, context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return ToolOutcome{}, err
	}
	args, err := responsesJSONObject(in.Call.Arguments, 1024)
	id, _ := args["target_id"].(string)
	room, ok := t.rooms[id]
	if err != nil || !ok || len(args) != 1 || in.Call.Name != geometryName {
		return ToolOutcome{}, ErrToolResultInvalid
	}
	report := RoomGeometryReport{ID: id, Verdict: "match"}
	for _, otherID := range t.order {
		other := t.rooms[otherID]
		if id != otherID && room.PlanID == other.PlanID && nestedBoxes(room.Box, other.Box) {
			report.Overlaps = append(report.Overlaps, otherID)
		}
	}
	priority := map[string]int{"match": 0, "furniture": 1, "unknown": 2, "conflict": 3}
	type frame struct{ left, right, aligned bool }
	frames := map[string]frame{}
	for _, fact := range room.Facts {
		c := compareGeometry(fact)
		if priority[c.Status] > priority[report.Verdict] {
			report.Verdict = c.Status
		}
		report.Checks = append(report.Checks, c)
		if fact.Facing != "" && fact.Kind == "structure" {
			view := frames[fact.Facing]
			if c.Status == "match" {
				view.aligned = true
			}
			if c.Status == "conflict" {
				if c.Expected == "左" {
					view.left = true
				}
				if c.Expected == "右" {
					view.right = true
				}
			}
			frames[fact.Facing] = view
		}
	}
	// Require opposing landmarks, not two measurements of the same wall.
	for _, view := range frames {
		if view.left && view.right && !view.aligned {
			report.MirrorRisk = true
		}
	}
	raw, err := json.Marshal(report)
	return ToolOutcome{Status: "completed", Output: raw}, err
}

// ReviewRoomGeometry uses an isolated registry without drawing, billing, or database access.
// A partial batch must never be mistaken for a complete review.
func ReviewRoomGeometry(ctx context.Context, payload []byte) ([]RoomGeometryReport, error) {
	if ctx == nil || len(payload) > 1<<20 || !utf8.Valid(payload) || !json.Valid(payload) {
		return nil, ErrToolResultInvalid
	}
	check := json.NewDecoder(bytes.NewReader(payload))
	check.UseNumber()
	nodes := 0
	raw, err := responsesJSONValue(check, 0, &nodes)
	if err != nil || !validGeometryKeys(raw) {
		return nil, ErrToolResultInvalid
	}
	var rooms []geometryRoom
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&rooms); err != nil || len(rooms) < 1 || len(rooms) > 128 {
		return nil, ErrToolResultInvalid
	}
	runtime := &geometryTool{rooms: map[string]geometryRoom{}}
	for _, r := range rooms {
		if _, seen := runtime.rooms[r.ID]; seen || !validGeometryRoom(r) {
			return nil, fmt.Errorf("%w: invalid room %d", ErrToolResultInvalid, len(runtime.order)+1)
		}
		runtime.rooms[r.ID] = r
		runtime.order = append(runtime.order, r.ID)
	}
	registry := NewToolRegistry()
	if err := registry.Register(runtime, ToolSpec{Label: "复核建筑几何"}); err != nil {
		return nil, err
	}
	if len(registry.Enable(geometryName)) != 0 {
		return nil, ErrToolDefinition
	}
	reports := make([]RoomGeometryReport, 0, len(rooms))
	for _, r := range rooms {
		args, err := json.Marshal(map[string]string{"target_id": r.ID})
		if err != nil {
			return nil, err
		}
		out, err := registry.Advance(ctx, ToolInvocation{Call: ToolCall{Name: geometryName, Arguments: args}})
		if err != nil {
			return nil, err
		}
		var report RoomGeometryReport
		if out.Status != "completed" || json.Unmarshal(out.Output, &report) != nil || report.ID != r.ID {
			return nil, ErrToolResultInvalid
		}
		reports = append(reports, report)
	}
	if err := checkSharedGeometry(rooms, reports); err != nil {
		return nil, err
	}
	return reports, nil
}
