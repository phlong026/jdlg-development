package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"os"
	"path/filepath"
	"testing"
)

func layout(scale, dx, dy int, absent bool) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, width*scale, 288*scale))
	add := func(r image.Rectangle, v uint8) {
		draw.Draw(m, image.Rect(r.Min.X*scale, r.Min.Y*scale, r.Max.X*scale, r.Max.Y*scale),
			image.NewUniform(color.RGBA{v, v, v, 255}), image.Point{}, draw.Src)
	}
	add(m.Bounds(), 218)
	if absent {
		return m
	}
	add(image.Rect(55, 45, 265, 245), 105)
	// A displaced inset panel. The outer cabinet outline is in register.
	add(image.Rect(85+dx, 75+dy, 223+dx, 198+dy), 188)
	add(image.Rect(310, 40, 355, 220), 90)
	return m
}

func labels(rect image.Rectangle) *image.Gray16 {
	ids := image.NewGray16(image.Rect(0, 0, width, 288))
	draw.Draw(ids, rect, image.NewUniform(color.Gray16{Y: 1025}), image.Point{}, draw.Src)
	return ids
}

func TestAlignRecoversInteriorInsetOnly(t *testing.T) {
	white := fixture(t, layout(1, 0, 0, false))
	ids := fixture(t, labels(image.Rect(55, 45, 265, 245)))
	src := fixture(t, layout(2, 3, -2, false))
	original, _ := os.ReadFile(src)
	file := filepath.Join(t.TempDir(), "correction.png")
	got, err := align(white, src, ids, "1025", file)
	if err != nil || !got.Changed || got.OutsideChanged != 0 || len(got.Details) != 1 || got.Details[0].ChangedPixels < 500 {
		t.Fatalf("%+v %v", got, err)
	}
	after, _ := os.ReadFile(src)
	if !bytes.Equal(original, after) {
		t.Fatal("original modified")
	}
	result, err := read(file)
	if err != nil {
		t.Fatal(err)
	}
	want := layout(2, 0, 0, false)
	for y := 0; y < 576; y++ {
		for x := 0; x < 768; x++ {
			u, _, _, _ := result.At(x, y).RGBA()
			v, _, _, _ := want.At(x, y).RGBA()
			if u != v {
				t.Fatalf("incorrect correction or protected pixels changed %d,%d: %d / %d", x, y, u, v)
			}
		}
	}
	if _, err = align(white, src, ids, "1025", file); err == nil {
		t.Fatal("existing output replaced")
	}
}

func TestAlignRefusesWeakAndContradictoryViews(t *testing.T) {
	white := fixture(t, layout(1, 0, 0, false))
	ids := fixture(t, labels(image.Rect(55, 45, 265, 245)))
	clipped := fixture(t, labels(image.Rect(0, 45, 265, 245)))
	conflict := layout(1, 3, 0, false)
	draw.Draw(conflict, image.Rect(0, 145, 384, 288), layout(1, -3, 0, false), image.Pt(0, 145), draw.Src)
	for _, tc := range []struct {
		name       string
		src        image.Image
		ids, allow string
	}{
		{"correct", layout(1, 0, 0, false), ids, "1025"},
		{"missing", layout(1, 0, 0, true), ids, "1025"},
		{"far", layout(1, 12, -9, false), ids, "1025"},
		{"conflict", conflict, ids, "1025"},
		{"clipped", layout(1, 3, 0, false), clipped, "1025"},
		{"unbound", layout(1, 3, 0, false), ids, "2"},
		{"empty", layout(1, 3, 0, false), ids, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.png")
			got, err := align(white, fixture(t, tc.src), tc.ids, tc.allow, out)
			if err != nil || got.Changed || got.OutsideChanged != 0 || len(got.Details) == 0 && tc.allow != "" {
				t.Fatalf("%+v %v", got, err)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatal("unsafe candidate written")
			}
		})
	}
}

func TestAlignInputGuards(t *testing.T) {
	white := fixture(t, layout(1, 0, 0, false))
	src := fixture(t, layout(1, 3, 0, false))
	ids := fixture(t, labels(image.Rect(55, 45, 265, 245)))
	rect := fixture(t, image.NewGray16(image.Rect(0, 0, 192, 144)))
	aspect := fixture(t, image.NewGray(image.Rect(0, 0, 383, 288)))
	for _, tc := range [][3]string{{src, ids, "0"}, {src, ids, "1025,1025"}, {src, ids, "65536"}, {src, ids, "-1"}, {src, white, "1025"}, {src, rect, "1025"}, {aspect, ids, "1025"}} {
		if _, err := align(white, tc[0], tc[1], tc[2], filepath.Join(t.TempDir(), "out.png")); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}

// Correcting only a drawer does not fix a cabinet that moved as a whole.
func TestAlignRejectsMovingAnEntireCabinet(t *testing.T) {
	white := layout(1, 0, 0, false)
	src := layout(1, 0, 0, false)
	draw.Draw(src, image.Rect(35, 30, 285, 265), white, image.Pt(32, 32), draw.Src)
	ids := fixture(t, labels(image.Rect(55, 45, 265, 245)))
	got, err := align(fixture(t, white), fixture(t, src), ids, "1025", filepath.Join(t.TempDir(), "out.png"))
	if err != nil || got.Changed {
		t.Fatalf("mismatched silhouette %+v %v", got, err)
	}
}

func TestAlignLeavesForegroundOccluderAndOuterFrameProtected(t *testing.T) {
	ids := labels(image.Rect(55, 45, 265, 245))
	draw.Draw(ids, image.Rect(138, 116, 148, 126), image.NewUniform(color.Gray16{Y: 64}), image.Point{}, draw.Src)
	white, src := layout(1, 0, 0, false), layout(1, 3, -2, false)
	for _, im := range []*image.RGBA{white, src} {
		draw.Draw(im, image.Rect(138, 116, 148, 126), image.NewUniform(color.RGBA{9, 7, 5, 255}), image.Point{}, draw.Src)
	}
	out := filepath.Join(t.TempDir(), "out.png")
	got, err := align(fixture(t, white), fixture(t, src), fixture(t, ids), "1025", out)
	if err != nil || !got.Changed || got.OutsideChanged != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	im, err := read(out)
	if err != nil {
		t.Fatal(err)
	}
	for y := 112; y < 130; y++ {
		for x := 134; x < 152; x++ {
			if im.At(x, y) != src.At(x, y) {
				t.Fatal("foreground occlusion lost")
			}
		}
	}
}

func TestAlignDoesNotWarpAnUnrelatedPanelOfTheSameInstance(t *testing.T) {
	ids := labels(image.Rect(55, 45, 265, 245))
	draw.Draw(ids, image.Rect(288, 29, 374, 236), image.NewUniform(color.Gray16{Y: 1025}), image.Point{}, draw.Src)
	white, src := layout(1, 0, 0, false), layout(1, 3, -2, false)
	for _, im := range []*image.RGBA{white, src} {
		draw.Draw(im, image.Rect(288, 29, 374, 236), image.NewUniform(color.RGBA{102, 102, 102, 255}), image.Point{}, draw.Src)
	}
	// A grain feature with no counterpart on the white model.
	draw.Draw(src, image.Rect(316, 82, 346, 175), image.NewUniform(color.RGBA{112, 114, 115, 255}), image.Point{}, draw.Src)
	out := filepath.Join(t.TempDir(), "out.png")
	got, err := align(fixture(t, white), fixture(t, src), fixture(t, ids), "1025", out)
	if err != nil || !got.Changed {
		t.Fatalf("%+v %v", got, err)
	}
	im, err := read(out)
	if err != nil {
		t.Fatal(err)
	}
	for y := 29; y < 236; y++ {
		for x := 288; x < 374; x++ {
			if im.At(x, y) != src.At(x, y) {
				t.Fatal("unrelated same-ID panel changed")
			}
		}
	}
}

// The source ID may touch the camera edge only at a sub-grid fragment.
func TestTinyClippedFragmentStopsWholeObject(t *testing.T) {
	base := labels(image.Rect(55, 45, 265, 245))
	ids := image.NewGray16(image.Rect(0, 0, 768, 576))
	for y := 0; y < 576; y++ {
		for x := 0; x < 768; x++ {
			ids.SetGray16(x, y, base.Gray16At(x/2, y/2))
		}
	}
	ids.SetGray16(0, 0, color.Gray16{Y: 1025})
	got, err := align(fixture(t, layout(2, 0, 0, false)), fixture(t, layout(1, 3, 0, false)), fixture(t, ids), "1025", filepath.Join(t.TempDir(), "out.png"))
	if err != nil || got.Changed || got.Details[0].Reason != "touches_frame" {
		t.Fatalf("%+v %v", got, err)
	}
}
