package component

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
)

// The reference alone owns every stroke, including the fine digits. A provider
// image is untrusted for geometry, even if it has the correct canvas size.
// Only one bounded material swatch per enclosed paper region can enter the
// reconstruction. Lighting and grain are functions of original coordinates.
var ErrPlanGeometry = errors.New("plan geometry: source or result needs review")

type PlanGeometryReport struct {
	Width         int  `json:"width"`
	Height        int  `json:"height"`
	InkPixels     int  `json:"ink_pixels"`
	Fields        int  `json:"fields"`
	PaintedPixels int  `json:"painted_pixels"`
	ChangedPixels int  `json:"changed_pixels"`
	GridChanged   bool `json:"grid_changed"`
}

func planRaster(raw []byte, maxPixels int64) (*image.RGBA, error) {
	cfg, format, e := image.DecodeConfig(bytes.NewReader(raw))
	if e != nil || len(raw) > AgentDrawMaxImageBytes || (format != "png" && format != "jpeg" && format != "webp") || cfg.Width < 32 || cfg.Height < 32 || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return nil, ErrPlanGeometry
	}
	im, _, e := image.Decode(bytes.NewReader(raw))
	if e != nil || im.Bounds().Size() != image.Pt(cfg.Width, cfg.Height) {
		return nil, ErrPlanGeometry
	}
	if c, ok := im.(*image.RGBA); ok && c.Opaque() && c.Rect.Min == (image.Point{}) && c.Stride == cfg.Width*4 {
		return c, nil
	}
	out := image.NewRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(out, out.Bounds(), im, im.Bounds().Min, draw.Over)
	return out, nil
}

// CheckPlanGeometry reconstructs regions from the source again. No claims from
// the provider or the generation receipt are trusted, including floor identity.
func CheckPlanGeometry(result, source []byte) (PlanGeometryReport, error) {
	_, r, e := planGeometry(result, source, false)
	if e != nil || r.ChangedPixels != 0 {
		return r, ErrPlanGeometry
	}
	return r, nil
}

// LockPlanGeometry also handles imported historical results. A good candidate
// is returned byte-for-byte. An unregistered candidate is never pasted on top.
func LockPlanGeometry(candidate, source []byte) ([]byte, PlanGeometryReport, error) {
	if len(candidate) == 0 || bytes.Equal(candidate, source) {
		return nil, PlanGeometryReport{}, ErrPlanGeometry
	}
	if r, e := CheckPlanGeometry(candidate, source); e == nil {
		return candidate, r, nil
	}
	raw, r, e := planGeometry(candidate, source, true)
	if e != nil {
		return nil, r, e
	}
	if _, e = CheckPlanGeometry(raw, source); e != nil {
		return nil, r, e
	}
	return raw, r, nil
}

func planGeometry(candidate, source []byte, paint bool) ([]byte, PlanGeometryReport, error) {
	var report PlanGeometryReport
	cfg, _, e := image.DecodeConfig(bytes.NewReader(source))
	if e != nil {
		return nil, report, ErrPlanGeometry
	}
	sourceOnly := paint && candidate == nil
	cc := cfg
	if !sourceOnly {
		cc, _, e = image.DecodeConfig(bytes.NewReader(candidate))
	}
	if e != nil {
		return nil, report, ErrPlanGeometry
	}
	report.Width, report.Height = cfg.Width, cfg.Height
	report.GridChanged = cfg.Width != cc.Width || cfg.Height != cc.Height
	if !paint && report.GridChanged {
		return nil, report, ErrPlanGeometry
	}
	line, e := planRaster(source, 8<<20)
	if e != nil {
		return nil, report, e
	}
	var swatch *image.RGBA
	if !sourceOnly {
		swatch, e = planRaster(candidate, AgentDrawMaxPixels)
		if e != nil {
			return nil, report, e
		}
		if paint {
			// An empty provider image must never produce a synthetic success.
			samples := 0
			for i := 0; i < len(swatch.Pix); i += 4 {
				rgb := swatch.Pix[i:]
				if max(rgb[0], rgb[1], rgb[2]) <= 247 && min(rgb[0], rgb[1], rgb[2]) >= 90 {
					samples++
				}
			}
			if samples < max(1, len(swatch.Pix)/4000) {
				return nil, report, ErrPlanGeometry
			}
		}
	}
	w, h := cfg.Width, cfg.Height
	total := w * h
	// 0 is an original stroke; 1 is unvisited paper. Four neighbours avoid
	// leaking through an oblique wall touching only a corner of another pixel.
	states := make([]byte, total)
	for j := range states {
		pix := line.Pix[4*j:]
		// Preserve even the lightest antialiased ink. Only pure white is paper.
		if min(pix[0], pix[1], pix[2]) == 255 {
			states[j] = 1
		} else {
			report.InkPixels++
		}
	}
	if report.InkPixels < total/1500 || report.InkPixels > total/2 {
		return nil, report, ErrPlanGeometry
	}
	queue := make([]int32, 0, min(total, 1<<16))
	add := func(j int) {
		if states[j] == 1 {
			states[j] = 2
			queue = append(queue, int32(j))
		}
	}
	for start, flag := range states {
		if flag != 1 {
			continue
		}
		queue = queue[:0]
		add(start)
		left, top, right, bottom := start%w, start/w, 0, 0
		for k := 0; k < len(queue); k++ {
			j := int(queue[k])
			x, y := j%w, j/w
			left, right = min(left, x), max(right, x)
			bottom = max(bottom, y)
			if x > 0 {
				add(j - 1)
			}
			if x+1 < w {
				add(j + 1)
			}
			if y > 0 {
				add(j - w)
			}
			if y+1 < h {
				add(j + w)
			}
		}
		// Keep exterior paper, title counters, small letters and dimension ticks
		// untouched. Blank, open or badly scanned sheets cannot earn a pass.
		if left == 0 || top == 0 || right == w-1 || bottom == h-1 || (right-left > w*9/10 && bottom-top > h*9/10) || (right-left)*100 > w*40 && (bottom-top)*100 < h*5 || (bottom-top)*100 > h*40 && (right-left)*100 < w*5 || len(queue) < max(14, total/18000) {
			continue
		}
		report.Fields++
		report.PaintedPixels += len(queue)
		if sourceOnly {
			continue
		}
		var base color.RGBA
		if paint {
			base = planMaterial(swatch, queue, w, h, right-left+1, bottom-top+1)
		} else {
			base = swatch.RGBAAt(start%w, start/w)
			if min(base.R, base.G, base.B) < 136 || max(base.R, base.G, base.B) > 249 {
				return nil, report, ErrPlanGeometry
			}
		}
		// One material sample at a deterministic anchor. Every other pixel is
		// checked, even on an input already bearing an old processing receipt.
		for k, idx := range queue {
			j := int(idx)
			x, y := j%w, j/w
			c := base
			if k > 0 {
				shade := planShade(states, w, x, y, len(queue), int(base.R)-int(base.B))
				c.R = uint8(clampInt(int(c.R)+shade, 0, 255))
				c.G = uint8(clampInt(int(c.G)+shade, 0, 255))
				c.B = uint8(clampInt(int(c.B)+shade, 0, 255))
			}
			line.SetRGBA(x, y, c)
		}
	}
	if report.Fields == 0 || report.PaintedPixels < total/60 {
		return nil, report, ErrPlanGeometry
	}
	if sourceOnly {
		return nil, report, nil
	}
	if report.GridChanged {
		report.ChangedPixels = total
	} else {
		for j := 0; j < len(line.Pix); j += 4 {
			if line.Pix[j] != swatch.Pix[j] || line.Pix[j+1] != swatch.Pix[j+1] || line.Pix[j+2] != swatch.Pix[j+2] {
				report.ChangedPixels++
			}
		}
	}
	if !paint {
		return nil, report, nil
	}
	var buf bytes.Buffer
	if e := png.Encode(&buf, line); e != nil || buf.Len() > AgentDrawMaxImageBytes {
		return nil, report, ErrPlanGeometry
	}
	return buf.Bytes(), report, nil
}

// Sample the distribution of material colours, never individual strokes or
// raw patches. A saturated annotation on a white plan cannot paint a wall.
func planMaterial(im *image.RGBA, field []int32, w, h, dx, dy int) color.RGBA {
	var r, g, b, n int
	for i := 0; i < len(field); i += max(1, len(field)/640) {
		pos := int(field[i])
		rgb := im.RGBAAt((pos%w)*im.Rect.Dx()/w, (pos/w)*im.Rect.Dy()/h)
		if max(rgb.R, rgb.G, rgb.B) > 247 || min(rgb.R, rgb.G, rgb.B) < 90 {
			continue
		}
		r += int(rgb.R)
		g += int(rgb.G)
		b += int(rgb.B)
		n++
	}
	if n == 0 {
		r, g, b, n = 224, 213, 197, 1
	}
	r, g, b = r/n, g/n, b/n
	// Reduce cast from glyphs and dark furniture, keep narrow wall cores distinct.
	brightness := (r + 2*g + b) / 4
	level := clampInt((brightness+218)/2, 183, 232)
	if len(field) < w*h/85 {
		level = min(242, level+12)
	}
	if min(dx, dy)*45 < min(w, h) && max(dx, dy) > min(w, h)/20 {
		level = 158
	}
	tone := func(v int) uint8 { return uint8(clampInt(level+v-brightness, 136, 249)) }
	return color.RGBA{tone(r + 2), tone(g), tone(b - 2), 255}
}

// Deterministic small-scale detail. Only the reference supplies shadow edges.
func planShade(states []byte, w, x, y, area, warmth int) int {
	step := max(1, w/700)
	shade := 0
	for i := 1; i <= 5; i++ {
		d := i * step
		span := step * 2
		vertical := x >= d && y >= span && y+span < len(states)/w && states[y*w+x-d] == 0 && states[(y-span)*w+x-d] == 0 && states[(y+span)*w+x-d] == 0
		horizontal := y >= d && x >= span && x+span < w && states[(y-d)*w+x] == 0 && states[(y-d)*w+x-span] == 0 && states[(y-d)*w+x+span] == 0
		if vertical || horizontal {
			shade -= max(2, 15-i*2)
		}
	}
	if area > len(states)/100 {
		if warmth >= 20 {
			plank := max(5, w/85)
			if y%plank == 0 {
				shade -= 7
			}
			shade += (y/plank*13+x/plank/8)%7 - 3
		} else {
			tile := max(16, w/21)
			if x%tile == 0 || y%tile == 0 {
				shade -= 5
			}
		}
	}
	return shade
}
