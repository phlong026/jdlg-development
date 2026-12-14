package component

import (
	"bytes"
	"errors"
	xdraw "golang.org/x/image/draw"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
)

var ErrComposeInvalid = errors.New("plan compose: invalid image")

// CropImagePercent crops an image using a normalized top-left bounding box.
// Coordinates are percentages of the full image, matching analyze_plan's
// contract. The result remains PNG so it can be used as a private reference.
func CropImagePercent(source []byte, x, y, width, height float64) ([]byte, error) {
	if len(source) == 0 || x < 0 || y < 0 || width <= 0 || height <= 0 || x+width > 100 || y+height > 100 {
		return nil, ErrComposeInvalid
	}
	src, _, err := image.Decode(bytes.NewReader(source))
	if err != nil || src.Bounds().Dx() < 1 || src.Bounds().Dy() < 1 {
		return nil, ErrComposeInvalid
	}
	b := src.Bounds()
	x0 := b.Min.X + int(float64(b.Dx())*x/100)
	y0 := b.Min.Y + int(float64(b.Dy())*y/100)
	x1 := b.Min.X + int(float64(b.Dx())*(x+width)/100)
	y1 := b.Min.Y + int(float64(b.Dy())*(y+height)/100)
	if x1 <= x0 || y1 <= y0 {
		return nil, ErrComposeInvalid
	}
	out := image.NewRGBA(image.Rect(0, 0, x1-x0, y1-y0))
	for yy := y0; yy < y1; yy++ {
		for xx := x0; xx < x1; xx++ {
			out.Set(xx-x0, yy-y0, src.At(xx, yy))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil || buf.Len() > 64<<20 {
		return nil, ErrComposeInvalid
	}
	return buf.Bytes(), nil
}

// ComposeColorPlan overlays a model-produced colour layer onto the original
// line art of a floor plan, so walls, doors, dimensions and room names come
// from the original drawing and the floor plan is never redrawn (M0's finding:
// asking the model to edit the plan directly moved walls and lost detail).
//
// Steps: scale the colour layer to the line art with a smooth kernel, wash out
// thin dark strokes the model drew with a median filter, then multiply the
// washed colour layer onto the line art.
func ComposeColorPlan(colourPNG, linePNG []byte, radius int) ([]byte, error) {
	if len(colourPNG) == 0 || len(linePNG) == 0 || radius < 3 || radius > 51 || radius%2 == 0 {
		return nil, ErrComposeInvalid
	}
	colour, _, err := image.Decode(bytes.NewReader(colourPNG))
	if err != nil {
		return nil, ErrComposeInvalid
	}
	line, _, err := image.Decode(bytes.NewReader(linePNG))
	if err != nil {
		return nil, ErrComposeInvalid
	}
	bounds := line.Bounds()
	if bounds.Dx() < 1 || bounds.Dy() < 1 || bounds.Dx() > 1<<15 || bounds.Dy() > 1<<15 {
		return nil, ErrComposeInvalid
	}
	// Scale the colour layer onto the line-art canvas.
	scaled := image.NewRGBA(bounds)
	xdraw.CatmullRom.Scale(scaled, bounds, colour, colour.Bounds(), xdraw.Over, nil)
	washed := medianFilter(scaled, radius)
	out := image.NewRGBA(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := washed.At(x, y)
			base := color.RGBAModel.Convert(line.At(x, y)).(color.RGBA)
			r, g, b, _ := c.RGBA()
			// Multiply: the dark wall pixels of the line art stay dark, while
			// the white paper takes on the colour layer's hue.
			out.SetRGBA(x, y, color.RGBA{
				R: uint8((r >> 8) * uint32(base.R) / 255),
				G: uint8((g >> 8) * uint32(base.G) / 255),
				B: uint8((b >> 8) * uint32(base.B) / 255),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, ErrComposeInvalid
	}
	if buf.Len() > 64<<20 {
		return nil, ErrComposeInvalid
	}
	return buf.Bytes(), nil
}

// medianFilter replaces each pixel with the median of its channel values in
// a square window. An 11x11 window removes the thin strokes an image model
// draws on a colour layer while keeping broad colour fields (M0's method).
// A 256-bin histogram keeps each pixel O(256) instead of sorting the window.
func medianFilter(src *image.RGBA, radius int) *image.RGBA {
	bounds := src.Bounds()
	dst := image.NewRGBA(bounds)
	half := radius / 2
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			var histR, histG, histB [256]uint32
			count := uint32(0)
			for dy := -half; dy <= half; dy++ {
				sy := clampInt(y+dy, bounds.Min.Y, bounds.Max.Y-1)
				for dx := -half; dx <= half; dx++ {
					sx := clampInt(x+dx, bounds.Min.X, bounds.Max.X-1)
					c := src.RGBAAt(sx, sy)
					histR[c.R]++
					histG[c.G]++
					histB[c.B]++
					count++
				}
			}
			target := (count + 1) / 2
			dst.SetRGBA(x, y, color.RGBA{
				R: histogramMedian(histR[:], target),
				G: histogramMedian(histG[:], target),
				B: histogramMedian(histB[:], target),
				A: 255,
			})
		}
	}
	return dst
}

func histogramMedian(hist []uint32, target uint32) uint8 {
	var seen uint32
	for value, n := range hist {
		seen += n
		if seen >= target {
			return uint8(value)
		}
	}
	return 0
}

func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}
