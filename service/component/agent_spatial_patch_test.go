package component

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"service/model"
	"testing"
)

func TestSpatialPatchLocksOutsideAndScalesInside(t *testing.T) {
	makeFrame := func(w int, c color.NRGBA) []byte {
		m := image.NewNRGBA(image.Rect(0, 0, w, w))
		for y := 0; y < w; y++ {
			for x := 0; x < w; x++ {
				m.SetNRGBA(x, y, c)
			}
		}
		var b bytes.Buffer
		if err := png.Encode(&b, m); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	old, next := color.NRGBA{8, 30, 120, 255}, color.NRGBA{185, 56, 65, 255}
	a, b := makeFrame(200, old), makeFrame(400, next)
	box := model.AgentImageRegion{X: 25, Y: 20, Width: 30, Height: 40}
	merged, err := composeRoomRepair(a, b, box)
	if err != nil {
		t.Fatal(err)
	}
	got, err := png.Decode(bytes.NewReader(merged))
	if err != nil || got.Bounds() != image.Rect(0, 0, 200, 200) {
		t.Fatal("invalid patch")
	}
	for y := 0; y < 200; y++ {
		for x := 0; x < 200; x++ {
			c := color.NRGBAModel.Convert(got.At(x, y)).(color.NRGBA)
			inside := image.Pt(x, y).In(image.Rect(50, 40, 110, 120))
			if !inside && c != old {
				t.Fatalf("outside changed at %d,%d", x, y)
			}
			if x == 80 && y == 80 && c != next {
				t.Fatal("center not corrected")
			}
		}
	}
	box.X = 75
	if _, err := composeRoomRepair(a, b, box); err == nil {
		t.Fatal("invalid patch accepted")
	}
}
