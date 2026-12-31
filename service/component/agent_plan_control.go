package component

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"

	"service/model"
)

// Only the first rendering of a room can have a controlled plan. Require the
// explicit server binding even though legacy crops default to reference zero.
func agentPlanControl(payload map[string]any, expected int) (*model.AgentPlanControl, error) {
	value, present := payload["agent_plan_control"]
	if !present {
		return nil, nil
	}
	refs, _ := payload["agent_reference_objects"].([]any)
	index, indexed := numberPayload(payload["agent_target_reference_index"])
	_, cropped := payload["agent_crop_box"].(map[string]any)
	_, repair := payload["agent_repair_box"]
	_, purpose := payload["agent_purpose"]
	_, kind := payload["agent_target_kind"]
	if expected != 1 || len(refs) != 1 || !indexed || index != 0 || !cropped || repair || purpose || kind {
		return nil, &agentDrawError{code: "reference_invalid"}
	}
	var control model.AgentPlanControl
	raw, err := json.Marshal(value)
	if err != nil || json.Unmarshal(raw, &control) != nil {
		return nil, &agentDrawError{code: "reference_invalid"}
	}
	return &control, nil
}

// Mark the exact PNG returned by CropImagePercent. Neither the archived page
// nor the private reference list is changed. All geometry stays in page pixels.
func markAgentPlanCrop(source, cropped []byte, box model.AgentImageRegion, c model.AgentPlanControl) ([]byte, error) {
	bounds, start, direction, ok := c.Project(box)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(source))
	if !ok || err != nil || cfg.Width != c.Width || cfg.Height != c.Height {
		return nil, ErrComposeInvalid
	}
	im, err := png.Decode(bytes.NewReader(cropped))
	dst, writable := im.(draw.Image)
	if err != nil || !writable || dst.Bounds().Size() != bounds.Size() {
		return nil, ErrComposeInvalid
	}
	if !drawAgentPlanMarks(dst, bounds, start, direction, c) {
		return nil, ErrComposeInvalid
	}
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil || out.Len() > AgentDrawMaxInputBytes {
		return nil, ErrComposeInvalid
	}
	return out.Bytes(), nil
}

func drawAgentPlanMarks(dst draw.Image, bounds image.Rectangle, start, direction image.Point, c model.AgentPlanControl) bool {
	scale := min(4, max(1, min(bounds.Dx(), bounds.Dy())/120))
	blue, orange, red := color.RGBA{24, 101, 234, 255}, color.RGBA{246, 137, 9, 255}, color.RGBA{222, 45, 45, 255}
	// Clip to the existing viewport without snapping blocker endpoints to
	// its edges. Preserve the original dark plan strokes under every mark.
	dot := func(p image.Point, ink color.RGBA) bool {
		if !p.In(bounds) {
			return false
		}
		q := p.Sub(bounds.Min)
		r, g, b, a := dst.At(q.X, q.Y).RGBA()
		if a > 0 && r+g+b < 3*a/2 {
			return false
		}
		// Tint light strokes proportionally so faint door swings and window
		// details remain distinguishable. Treat transparent paper as white.
		shade := max(r, g, b) + 0xffff - a
		ink.R = uint8(uint32(ink.R) * shade / 0xffff)
		ink.G = uint8(uint32(ink.G) * shade / 0xffff)
		ink.B = uint8(uint32(ink.B) * shade / 0xffff)
		dst.Set(q.X, q.Y, ink)
		return true
	}
	line := func(a, b image.Point, ink color.RGBA, dashed bool) int {
		painted := 0
		d := b.Sub(a)
		n := max(d.X, -d.X, d.Y, -d.Y)
		normal := image.Pt(1, 0)
		if max(d.X, -d.X) > max(d.Y, -d.Y) {
			normal = image.Pt(0, 1)
		}
		for i := 0; i <= n; i++ {
			if dashed && i%(7*scale) >= 4*scale {
				continue
			}
			t := float64(i) / float64(max(n, 1))
			p := a.Add(image.Pt(int(math.Round(t*float64(d.X))), int(math.Round(t*float64(d.Y)))))
			// Outline a dark structural stroke by one pixel rather than
			// overwriting the line or losing the entire marker behind it.
			if p.In(bounds) && (dot(p, ink) || dot(p.Add(normal), ink) || dot(p.Sub(normal), ink)) {
				painted++
			}
			if scale >= 3 && p.In(bounds) {
				dot(p.Add(image.Pt(1, 0)), ink)
				dot(p.Add(image.Pt(0, 1)), ink)
			}
		}
		return painted
	}
	for _, seg := range c.Blockers {
		line(image.Pt(seg[0][0], seg[0][1]), image.Pt(seg[1][0], seg[1][1]), red, true)
	}
	radius := 3 * scale
	inner := radius - (scale+1)/2
	for _, target := range c.Visible {
		for y := -radius; y <= radius; y++ {
			for x := -radius; x <= radius; x++ {
				d2 := x*x + y*y
				if d2 <= radius*radius && d2 > inner*inner {
					dot(image.Pt(target[0]+x, target[1]+y), orange)
				}
			}
		}
	}
	// Round the complete displacement, never a single step that would
	// collapse a shallow camera bearing to a horizontal or vertical arrow.
	dx, dy := float64(direction.X), float64(direction.Y)
	norm := math.Hypot(dx, dy)
	if norm == 0 {
		return false
	}
	offset := func(length int) image.Point {
		t := float64(length) / norm
		return image.Pt(int(math.Round(t*dx)), int(math.Round(t*dy)))
	}
	length := 9 * scale
	for length > 0 && !start.Add(offset(length)).In(bounds) {
		length--
	}
	tip := start.Add(offset(length))
	shaft := line(start, tip, blue, false)
	wing := offset(min(3*scale, max(1, length/2)))
	base := tip.Sub(wing)
	side := image.Pt(-wing.Y, wing.X)
	wings := line(tip, base.Add(side), blue, false) + line(tip, base.Sub(side), blue, false)
	return shaft >= 2 && wings >= 2
}
