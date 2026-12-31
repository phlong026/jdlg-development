package model

import (
	"bytes"
	"encoding/json"
	"image"
	"math"
	"reflect"
)

// AgentPlanControl is the server's selected view, in original page pixels.
// The crop is only a viewport. It never changes the stored camera or walls.
type AgentPlanControl struct {
	Width    int         `json:"width"`
	Height   int         `json:"height"`
	Origin   [2]int      `json:"origin"`
	Facing   string      `json:"facing"`
	YawMilli int         `json:"yaw_milli,omitempty"` // clockwise thousandths of a degree from Facing
	FOV      int         `json:"fov"`
	Blockers [][2][2]int `json:"blockers"`
	Visible  [][2]int    `json:"visible"`
}

func validPlanYaw(milli int) bool { return milli >= -45000 && milli <= 45000 }

// Reject incomplete or extended coordinate tuples. encoding/json otherwise
// silently pads or truncates fixed arrays, and turns null coordinates into 0.
func (c *AgentPlanControl) UnmarshalJSON(raw []byte) error {
	type control AgentPlanControl
	var parsed control
	if len(raw) > 8<<10 || agentIntentUniqueJSON(json.NewDecoder(bytes.NewReader(raw)), 0) != nil ||
		json.Unmarshal(raw, &parsed) != nil || !validPlanYaw(parsed.YawMilli) {
		return ErrAIDrawInvalid
	}
	// Compare JSON values, as the database may reorder keys and add whitespace.
	var original, canonical map[string]any
	frozen, err := json.Marshal(parsed)
	if err != nil || json.Unmarshal(raw, &original) != nil || json.Unmarshal(frozen, &canonical) != nil {
		return ErrAIDrawInvalid
	}
	// A zero offset has the historical wire format, even if given explicitly.
	if original["yaw_milli"] == float64(0) {
		delete(original, "yaw_milli")
	}
	if !reflect.DeepEqual(original, canonical) {
		return ErrAIDrawInvalid
	}
	*c = AgentPlanControl(parsed)
	return nil
}

func (c AgentPlanControl) Valid(box AgentImageRegion) bool {
	_, _, _, ok := c.Project(box)
	return ok
}

// Project returns the half-open page crop, first camera-ray pixel inside it
// and direction. Zero yaw retains the legacy unit step. Oblique vectors
// preserve their slope and must be normalized before stepping in pixels.
// A camera in an open passage may be outside the crop.
// Keep the same arithmetic and order of operations as CropImagePercent.
func (c AgentPlanControl) Project(box AgentImageRegion) (bounds image.Rectangle, start, direction image.Point, ok bool) {
	if !box.Valid() || c.Width < 1 || c.Height < 1 || c.Width > 8192 || c.Height > 8192 || c.Width*c.Height > 32_000_000 ||
		c.FOV < 1 || c.FOV >= 180 || !validPlanYaw(c.YawMilli) ||
		c.Blockers == nil || c.Visible == nil || len(c.Blockers) > 32 || len(c.Visible) > 32 {
		return
	}
	w, h := float64(c.Width), float64(c.Height)
	bounds = image.Rect(int(w*box.X/100), int(h*box.Y/100), int(w*(box.X+box.Width)/100), int(h*(box.Y+box.Height)/100))
	page := image.Rect(0, 0, c.Width, c.Height)
	start = image.Pt(c.Origin[0], c.Origin[1])
	if bounds.Empty() || !start.In(page) {
		return
	}
	for _, target := range c.Visible {
		if target == c.Origin || !image.Pt(target[0], target[1]).In(bounds) {
			return
		}
	}
	for _, seg := range c.Blockers {
		if seg[0] == seg[1] || !image.Pt(seg[0][0], seg[0][1]).In(page) || !image.Pt(seg[1][0], seg[1][1]).In(page) {
			return
		}
	}
	origin := start
	switch c.Facing {
	case "a":
		direction.Y = -1
		start.Y = min(start.Y, bounds.Max.Y-1)
	case "b":
		direction.X = 1
		start.X = max(start.X, bounds.Min.X)
	case "c":
		direction.Y = 1
		start.Y = max(start.Y, bounds.Min.Y)
	case "d":
		direction.X = -1
		start.X = min(start.X, bounds.Max.X-1)
	default:
		return
	}
	if c.YawMilli != 0 {
		start, direction, ok = projectPlanRay(bounds, origin, direction, c.YawMilli)
		return
	}
	// An outward-facing camera on the last pixel cannot show an arrow.
	ok = start.In(bounds) && start.Add(direction).In(bounds)
	return
}

func projectPlanRay(bounds image.Rectangle, origin, axis image.Point, yaw int) (image.Point, image.Point, bool) {
	// Page y grows downward, so positive angles rotate clockwise.
	s, c := math.Sincos(float64(yaw) * math.Pi / 180000)
	dx := float64(axis.X)*c - float64(axis.Y)*s
	dy := float64(axis.X)*s + float64(axis.Y)*c
	// Intersect the forward ray with both strips of pixel centres. Both
	// components are nonzero for the allowed non-cardinal yaw range.
	enter, leave := 0.0, math.Inf(1)
	clip := func(o, lo, hi int, d float64) {
		a, b := float64(lo-o)/d, float64(hi-1-o)/d
		enter, leave = max(enter, min(a, b)), min(leave, max(a, b))
	}
	clip(origin.X, bounds.Min.X, bounds.Max.X, dx)
	clip(origin.Y, bounds.Min.Y, bounds.Max.Y, dy)
	if leave-enter < 1 {
		return image.Point{}, image.Point{}, false
	}
	start := image.Pt(int(math.Round(float64(origin.X)+enter*dx)), int(math.Round(float64(origin.Y)+enter*dy)))
	// Preserve sub-degree differences in the existing integer vector API.
	direction := image.Pt(int(math.Round(dx*1e6)), int(math.Round(dy*1e6)))
	return start, direction, start.In(bounds)
}

func (g *AIDrawAgentGuard) acceptsPlanControl(c AgentPlanControl) bool {
	return !g.ManagedColorPlan && g.SourceArtifactID == "" && g.RepairBox == nil && g.RoomCrop != nil && c.Valid(*g.RoomCrop)
}

// Historical children may be reconciled after their preflight is unavailable.
// A fresh guard, when present, must match every frozen coordinate and setting.
func (g *AIDrawAgentGuard) checkPlanControlReplay(raw json.RawMessage, exists bool) error {
	if !exists {
		if g.PlanControl != nil {
			return ErrAIDrawConflict
		}
		return nil
	}
	var frozen AgentPlanControl
	if json.Unmarshal(raw, &frozen) != nil || !g.acceptsPlanControl(frozen) ||
		g.PlanControl != nil && !reflect.DeepEqual(*g.PlanControl, frozen) {
		return ErrAIDrawConflict
	}
	return nil
}
