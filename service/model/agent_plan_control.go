package model

import (
	"bytes"
	"encoding/json"
	"image"
	"reflect"
)

// AgentPlanControl is the server's selected view, in original page pixels.
// The crop is only a viewport. It never changes the stored camera or walls.
type AgentPlanControl struct {
	Width    int         `json:"width"`
	Height   int         `json:"height"`
	Origin   [2]int      `json:"origin"`
	Facing   string      `json:"facing"`
	FOV      int         `json:"fov"`
	Blockers [][2][2]int `json:"blockers"`
	Visible  [][2]int    `json:"visible"`
}

// Reject incomplete or extended coordinate tuples. encoding/json otherwise
// silently pads or truncates fixed arrays, and turns null coordinates into 0.
func (c *AgentPlanControl) UnmarshalJSON(raw []byte) error {
	type control AgentPlanControl
	var parsed control
	if len(raw) > 8<<10 || agentIntentUniqueJSON(json.NewDecoder(bytes.NewReader(raw)), 0) != nil ||
		json.Unmarshal(raw, &parsed) != nil {
		return ErrAIDrawInvalid
	}
	// Compare JSON values, as the database may reorder keys and add whitespace.
	var original, canonical map[string]any
	frozen, err := json.Marshal(parsed)
	if err != nil || json.Unmarshal(raw, &original) != nil || json.Unmarshal(frozen, &canonical) != nil ||
		!reflect.DeepEqual(original, canonical) {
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
// and unit direction. A camera in an open passage may be outside the crop.
// Keep the same arithmetic and order of operations as CropImagePercent.
func (c AgentPlanControl) Project(box AgentImageRegion) (bounds image.Rectangle, start, direction image.Point, ok bool) {
	if !box.Valid() || c.Width < 1 || c.Height < 1 || c.Width > 8192 || c.Height > 8192 || c.Width*c.Height > 32_000_000 ||
		c.FOV < 1 || c.FOV >= 180 || c.Blockers == nil || c.Visible == nil || len(c.Blockers) > 32 || len(c.Visible) > 32 {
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
	// An outward-facing camera on the last pixel cannot show an arrow.
	ok = start.In(bounds) && start.Add(direction).In(bounds)
	return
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
