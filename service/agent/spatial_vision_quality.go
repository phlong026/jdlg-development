package agent

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"

	xdraw "golang.org/x/image/draw"
)

const spatialImageEdge = 1280

// Keep a single orientation and the same transmitted pixel budget as the
// original page. The red border is only on the overview, never over details.
func spatialRoomSheet(data []byte, box *analyzePlanBox) []byte {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || validProposalRoomBox(box) == nil {
		return nil
	}
	full := src.Bounds()
	w, h := full.Dx(), full.Dy()
	if edge := max(w, h); edge > spatialImageEdge {
		w, h = w*spatialImageEdge/edge, h*spatialImageEdge/edge
	}
	project := func(r image.Rectangle) image.Rectangle {
		x, y := float64(r.Dx())/100, float64(r.Dy())/100
		return image.Rect(int(box.X*x), int(box.Y*y), int((box.X+box.Width)*x), int((box.Y+box.Height)*y)).Add(r.Min)
	}
	projected := project(image.Rect(0, 0, w, h))
	room := project(full)
	// Check inside the room before adding marks or neighboring rooms.
	if min(projected.Dx(), projected.Dy()) < 12 || spatialImageQuality(src, room, false) != "" {
		return nil
	}
	sheet := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(sheet, sheet.Bounds(), image.White, image.Point{}, draw.Src)
	overview, detail := image.Rect(0, 0, w/2-1, h), image.Rect(w/2+1, 0, w, h)
	if room.Dx() > room.Dy() {
		overview, detail = image.Rect(0, 0, w, h/2-1), image.Rect(0, h/2+1, w, h)
	}
	fit := func(tile, region image.Rectangle) image.Rectangle {
		width, height := tile.Dx(), tile.Dy()
		if width*region.Dy() > height*region.Dx() {
			width = max(1, height*region.Dx()/region.Dy())
		} else {
			height = max(1, width*region.Dy()/region.Dx())
		}
		start := tile.Min.Add(image.Pt((tile.Dx()-width)/2, (tile.Dy()-height)/2))
		dest := image.Rectangle{Min: start, Max: start.Add(image.Pt(width, height))}
		xdraw.CatmullRom.Scale(sheet, dest, src, region, draw.Over, nil)
		return dest
	}
	marker := project(fit(overview, full))
	red := image.NewUniform(color.RGBA{R: 207, G: 44, B: 28, A: 255})
	for _, r := range []image.Rectangle{
		image.Rect(marker.Min.X, marker.Min.Y, marker.Max.X, marker.Min.Y+2),
		image.Rect(marker.Min.X, marker.Max.Y-2, marker.Max.X, marker.Max.Y),
		image.Rect(marker.Min.X, marker.Min.Y, marker.Min.X+2, marker.Max.Y),
		image.Rect(marker.Max.X-2, marker.Min.Y, marker.Max.X, marker.Max.Y),
	} {
		draw.Draw(sheet, r, red, image.Point{}, draw.Src)
	}
	// Include a small margin to retain openings and adjacent wall context.
	fit(detail, room.Inset(-min(room.Dx(), room.Dy())/5).Intersect(full))
	var b bytes.Buffer
	if png.Encode(&b, sheet) != nil {
		return nil
	}
	return b.Bytes()
}

// Only obvious failures stop a review locally. These measurements never
// approve an image or authorize an edit. Geometry still requires a model.
func spatialImageQuality(im image.Image, bounds image.Rectangle, result bool) string {
	luma := func(x, y int) int {
		r, g, b, a := im.At(x, y).RGBA()
		return int((r+2*g+b)/4 + (65535 - a))
	}
	lo, hi := 65535, 0
	// Preserve 16-bit contrast until the final comparison (257 = 65535/255).
	// Ignore lens blur heuristics on tiny thumbnails with too few samples.
	var samples, black, white, edges int
	for y := bounds.Min.Y; y < bounds.Max.Y; y += max(1, bounds.Dy()/160) {
		for x := bounds.Min.X; x < bounds.Max.X; x += max(1, bounds.Dx()/160) {
			v := luma(x, y)
			lo, hi = min(lo, v), max(hi, v)
			if !result {
				continue
			}
			samples++
			if v <= 4*257 {
				black++
			}
			if v >= 251*257 {
				white++
			}
			if x+2 < bounds.Max.X && y+2 < bounds.Max.Y {
				dx, dy := v-luma(x+2, y), v-luma(x, y+2)
				if max(dx, -dx, dy, -dy) >= 12*257 {
					edges++
				}
			}
		}
	}
	switch {
	case result && black*100 > samples*99:
		return "成图接近全黑，无法辨认空间，请核对原始成图。"
	case result && white*100 > samples*99:
		return "成图接近空白或过曝，无法辨认空间，请核对原始成图。"
	case hi-lo < 12*257:
		return "图片对比度过低，无法辨认空间，请人工核对。"
	case result && min(bounds.Dx(), bounds.Dy()) >= 256 && edges*2000 < samples:
		return "成图几乎没有清晰边缘，可能失焦，请人工核对。"
	}
	return ""
}
