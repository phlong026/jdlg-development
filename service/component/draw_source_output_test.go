package component

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestNormalizeDrawSourceOutputPreservesMatchingImages(t *testing.T) {
	const blueWebP = "UklGRhwAAABXRUJQVlA4TBAAAAAvA0AAAAdQqCho/wMR0f8A"
	webp, err := base64.StdEncoding.DecodeString(blueWebP)
	if err != nil {
		t.Fatal(err)
	}
	for name, encoded := range map[string][]byte{
		"png":  encodeDrawSourceFixture(t, image.NewRGBA(image.Rect(0, 0, 64, 32)), false),
		"jpeg": encodeDrawSourceFixture(t, image.NewRGBA(image.Rect(0, 0, 64, 32)), true),
		"webp": webp,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := normalizeDrawOutput(encoded, 96, 48, false)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, encoded) {
				t.Fatalf("%s was re-encoded despite matching the requested aspect ratio", name)
			}
		})
	}
}

func TestNormalizeDrawSourceOutputFitsWithoutCropping(t *testing.T) {
	red := color.RGBA{R: 240, A: 255}
	blue := color.RGBA{B: 240, A: 255}
	for _, test := range []struct {
		name     string
		width    int
		height   int
		redArea  image.Rectangle
		blueArea image.Rectangle
		redAt    image.Point
		blueAt   image.Point
		pad      [2]image.Point
	}{
		{"landscape upscale", 64, 32, image.Rect(0, 0, 32, 32), image.Rect(32, 0, 64, 32),
			image.Pt(4, 48), image.Pt(91, 48), [2]image.Point{image.Pt(48, 8), image.Pt(48, 87)}},
		{"portrait downscale", 64, 128, image.Rect(0, 0, 64, 64), image.Rect(0, 64, 64, 128),
			image.Pt(48, 4), image.Pt(48, 91), [2]image.Point{image.Pt(8, 48), image.Pt(87, 48)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := image.NewRGBA(image.Rect(0, 0, test.width, test.height))
			draw.Draw(source, test.redArea, image.NewUniform(red), image.Point{}, draw.Src)
			draw.Draw(source, test.blueArea, image.NewUniform(blue), image.Point{}, draw.Src)
			normalized, err := normalizeDrawOutput(encodeDrawSourceFixture(t, source, false), 96, 96, false)
			if err != nil {
				t.Fatal(err)
			}
			fitted, err := jpeg.Decode(bytes.NewReader(normalized))
			if err != nil {
				t.Fatal(err)
			}
			if fitted.Bounds() != image.Rect(0, 0, 96, 96) {
				t.Fatalf("output dimensions = %v, want 96×96", fitted.Bounds())
			}
			assertDrawSourcePixel(t, fitted, test.redAt, red)
			assertDrawSourcePixel(t, fitted, test.blueAt, blue)
			for _, point := range test.pad {
				assertDrawSourcePixel(t, fitted, point, color.RGBA{R: 255, G: 255, B: 255, A: 255})
			}
		})
	}
}

func TestNormalizeDrawSourceOutputRejectsInvalidDimensionsOrData(t *testing.T) {
	valid := encodeDrawSourceFixture(t, image.NewRGBA(image.Rect(0, 0, 16, 16)), false)
	oversized := append([]byte(nil), valid...)
	binary.BigEndian.PutUint32(oversized[16:20], 4097)
	binary.BigEndian.PutUint32(oversized[20:24], 4097)
	binary.BigEndian.PutUint32(oversized[29:33], crc32.ChecksumIEEE(oversized[12:29]))
	if config, _, err := image.DecodeConfig(bytes.NewReader(oversized)); err != nil || config.Width != 4097 || config.Height != 4097 {
		t.Fatalf("oversized fixture header invalid: %+v, %v", config, err)
	}
	truncated := valid[:len(valid)-12]
	if _, _, err := image.DecodeConfig(bytes.NewReader(truncated)); err != nil {
		t.Fatalf("truncated fixture lacks a valid header: %v", err)
	}
	for _, test := range []struct {
		name          string
		data          []byte
		width, height int
	}{
		{"invalid bytes", []byte("not an image"), 32, 32},
		{"truncated body on matching aspect ratio", truncated, 32, 32},
		{"oversized source header on matching aspect ratio", oversized, 32, 32},
		{"oversized target pixels", valid, 4097, 4097},
		{"oversized target edge", valid, 16385, 1},
		{"empty target", valid, 0, 32},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := normalizeDrawOutput(test.data, test.width, test.height, false); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func encodeDrawSourceFixture(t *testing.T, source image.Image, asJPEG bool) []byte {
	t.Helper()
	var result bytes.Buffer
	var err error
	if asJPEG {
		err = jpeg.Encode(&result, source, nil)
	} else {
		err = png.Encode(&result, source)
	}
	if err != nil {
		t.Fatal(err)
	}
	return result.Bytes()
}

func assertDrawSourcePixel(t *testing.T, img image.Image, point image.Point, want color.RGBA) {
	t.Helper()
	got := color.RGBAModel.Convert(img.At(point.X, point.Y)).(color.RGBA)
	for _, difference := range []int{int(got.R) - int(want.R), int(got.G) - int(want.G), int(got.B) - int(want.B)} {
		if difference < -12 || difference > 12 {
			t.Fatalf("pixel %v = %v, want approximately %v", point, got, want)
		}
	}
}

func TestNormalizeDrawOutputManualSizeResizesEvenWhenRatioMatches(t *testing.T) {
	source := encodeDrawSourceFixture(t, image.NewRGBA(image.Rect(0, 0, 64, 32)), false)
	result, err := normalizeDrawOutput(source, 96, 48, true)
	if err != nil {
		t.Fatal(err)
	}
	header, _, err := image.DecodeConfig(bytes.NewReader(result))
	if err != nil || header.Width != 96 || header.Height != 48 {
		t.Fatalf("manual result dimensions = %dx%d, error = %v", header.Width, header.Height, err)
	}
}

func TestNewMinnanManualCanvasIsLimitedToItsOwnImagePayload(t *testing.T) {
	payload := map[string]interface{}{
		"canvas": DrawCanvasManualSize, "tool_code": "new_minnan_tool",
		"width": 1280.0, "height": 848.0,
	}
	if !isNewMinnanManualCanvas(payload) {
		t.Fatal("new minnan manual image payload should fit the result exactly")
	}
	if err := ValidateDrawManualSize(payload); err != nil {
		t.Fatal(err)
	}
	payload["tool_code"] = "another_tool"
	if isNewMinnanManualCanvas(payload) {
		t.Fatal("other providers and tools must retain their old manual sizing")
	}
}
