package component

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func composeTestPNG(t *testing.T, width, height int, paint func(x, y int) color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, paint(x, y))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func decodeComposed(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestComposeColorPlanMultipliesColorLayerOntoLineArt(t *testing.T) {
	// Line art: white paper with a black wall line down the middle.
	line := composeTestPNG(t, 40, 20, func(x, y int) color.RGBA {
		if x == 20 {
			return color.RGBA{0, 0, 0, 255}
		}
		return color.RGBA{255, 255, 255, 255}
	})
	// Colour layer: a uniform warm colour with a stray dark line (the kind the
	// image model draws), at a smaller size.
	colour := composeTestPNG(t, 20, 10, func(x, y int) color.RGBA {
		if x == 10 {
			return color.RGBA{20, 20, 20, 255}
		}
		return color.RGBA{200, 120, 60, 255}
	})
	out, err := ComposeColorPlan(colour, line, 11)
	if err != nil {
		t.Fatal(err)
	}
	img := decodeComposed(t, out)
	if img.Bounds().Dx() != 40 || img.Bounds().Dy() != 20 {
		t.Fatalf("composed size %dx%d, want 40x20", img.Bounds().Dx(), img.Bounds().Dy())
	}
	// A wall pixel stays black, and a clean area takes the colour layer's hue.
	wall := color.RGBAModel.Convert(img.At(20, 5)).(color.RGBA)
	if wall.R > 20 || wall.G > 20 || wall.B > 20 {
		t.Fatalf("wall line not preserved: %+v", wall)
	}
	clean := color.RGBAModel.Convert(img.At(5, 5)).(color.RGBA)
	if clean.R < 150 || clean.G < 80 || clean.B > 100 {
		t.Fatalf("colour layer not applied: %+v", clean)
	}
	stray := color.RGBAModel.Convert(img.At(10, 5)).(color.RGBA)
	if stray.R < 100 {
		t.Fatalf("the model's stray line was not washed out: %+v", stray)
	}
}

func TestComposeColorPlanValidatesInputs(t *testing.T) {
	valid := composeTestPNG(t, 8, 8, func(int, int) color.RGBA { return color.RGBA{255, 255, 255, 255} })
	for name, tc := range map[string]struct {
		colour, line []byte
		radius       int
	}{
		"no_colour":      {nil, valid, 11},
		"no_line":        {valid, nil, 11},
		"bad_colour":     {[]byte("not png"), valid, 11},
		"bad_line":       {valid, []byte("not png"), 11},
		"even_radius":    {valid, valid, 10},
		"radius_zero":    {valid, valid, 0},
		"radius_too_big": {valid, valid, 100},
	} {
		if _, err := ComposeColorPlan(tc.colour, tc.line, tc.radius); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestCropImagePercentUsesNormalizedRoomBox(t *testing.T) {
	source := composeTestPNG(t, 100, 60, func(int, int) color.RGBA { return color.RGBA{R: 30, G: 90, B: 150, A: 255} })
	cropped, err := CropImagePercent(source, 10, 20, 50, 50)
	if err != nil {
		t.Fatal(err)
	}
	im, _, err := image.Decode(bytes.NewReader(cropped))
	if err != nil {
		t.Fatal(err)
	}
	if got := im.Bounds().Size(); got.X != 50 || got.Y != 30 {
		t.Fatalf("crop size = %v, want 50x30", got)
	}
}

func TestComposeColorPlanWashLineRemovesThinDarkStrokes(t *testing.T) {
	// A colour field with a one-pixel dark line: median filtering with radius 5
	// removes it, leaving the field clean.
	colour := composeTestPNG(t, 21, 21, func(x, y int) color.RGBA {
		if x == 10 {
			return color.RGBA{0, 0, 0, 255}
		}
		return color.RGBA{180, 180, 180, 255}
	})
	line := composeTestPNG(t, 21, 21, func(int, int) color.RGBA { return color.RGBA{255, 255, 255, 255} })
	out, err := ComposeColorPlan(colour, line, 5)
	if err != nil {
		t.Fatal(err)
	}
	img := decodeComposed(t, out)
	center := color.RGBAModel.Convert(img.At(10, 10)).(color.RGBA)
	if center.R < 150 {
		t.Fatalf("thin stroke survived washing: %+v", center)
	}
}
