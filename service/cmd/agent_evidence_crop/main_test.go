package main

import (
	"image"
	"image/color"
	"testing"
)

func TestContextROIExpandsAndClampsAtFrameEdge(t *testing.T) {
	got := contextROI([4]float64{0, 82.7777, 6.5625, 100})
	want := [4]float64{0, 70.7777, 18.5625, 100}
	for i := range got {
		if diff := got[i] - want[i]; diff < -.0001 || diff > .0001 {
			t.Fatalf("contextROI[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestCropAnnotatesTargetAndUpscales(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 200, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 200; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 180, G: 180, B: 180, A: 255})
		}
	}
	roi, box := [4]float64{20, 20, 80, 80}, [4]float64{40, 40, 60, 60}
	crop := cropAnnotated(src, roi, box)
	if crop.Bounds().Dx() != 120 || crop.Bounds().Dy() != 72 {
		t.Fatalf("unexpected crop size: %v", crop.Bounds())
	}
	if crop.RGBAAt(60, 24) != marker || crop.RGBAAt(60, 36) != (color.RGBA{R: 180, G: 180, B: 180, A: 255}) {
		t.Fatalf("target marker missing or center overwritten")
	}
	scaled := resizeMax(crop, maxSide)
	if max(scaled.Bounds().Dx(), scaled.Bounds().Dy()) != maxSide {
		t.Fatalf("not resized: %v", scaled.Bounds())
	}
	if scaled.Bounds().Dx()*72 != scaled.Bounds().Dy()*120 {
		t.Fatalf("aspect ratio changed: %v", scaled.Bounds())
	}
}

func TestParseBoxRejectsInvalidRegions(t *testing.T) {
	if _, err := parseBox("10,20,5,30"); err == nil {
		t.Fatal("accepted reversed box")
	}
	if _, err := parseBox("10,20,30,101"); err == nil {
		t.Fatal("accepted outside box")
	}
	if box, err := parseBox("0,82.8,6.6,100"); err != nil || box[2] != 6.6 {
		t.Fatalf("rejected valid box: %v %#v", err, box)
	}
}

func TestOverlayMaskMarksOnlyTargetRegionAndBoundary(t *testing.T) {
	dst := image.NewRGBA(image.Rect(0, 0, 80, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 80; x++ {
			dst.SetRGBA(x, y, color.RGBA{R: 200, G: 200, B: 200, A: 255})
		}
	}
	mask := image.NewRGBA(image.Rect(0, 0, 80, 60))
	for y := 20; y < 40; y++ {
		for x := 20; x < 50; x++ {
			mask.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	overlayMask(dst, mask, [4]float64{0, 0, 100, 100})
	if dst.RGBAAt(20, 30) != marker || dst.RGBAAt(35, 30) == (color.RGBA{R: 200, G: 200, B: 200, A: 255}) || dst.RGBAAt(5, 5) != (color.RGBA{R: 200, G: 200, B: 200, A: 255}) {
		t.Fatalf("mask overlay boundary, fill or background mismatch")
	}
}
