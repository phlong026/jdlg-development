package component

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func plateFixture(t *testing.T, divider int) []byte {
	return composeTestPNG(t, 400, 300, func(x, y int) color.RGBA {
		if x >= 40 && x <= 360 && (y == 55 || y == 245) || y >= 55 && y <= 245 && (x == 40 || x == 360 || x == divider) || y >= 261 && y <= 272 && x >= 112 && x < 141 && x%3 == 0 {
			return color.RGBA{39, 39, 39, 255}
		}
		return color.RGBA{255, 255, 255, 255}
	})
}

func TestPlanGeometryRepairAndIndependentVerification(t *testing.T) {
	source := plateFixture(t, 175)
	bad := composeTestPNG(t, 400, 300, func(x, y int) color.RGBA {
		if x >= 260 && x <= 276 || (y > 254 && y < 285 && x > 50 && x < 130) {
			return color.RGBA{0, 0, 0, 255}
		}
		return color.RGBA{214, 180, 137, 255}
	})
	if _, err := CheckPlanGeometry(bad, source); err == nil {
		t.Fatal("moved wall and model digits accepted")
	}
	fixed, report, err := LockPlanGeometry(bad, source)
	if err != nil || report.Fields != 2 || report.InkPixels == 0 || report.ChangedPixels == 0 {
		t.Fatal(report, err)
	}
	v, err := CheckPlanGeometry(fixed, source)
	if err != nil || v.ChangedPixels != 0 {
		t.Fatal(v, err)
	}
	im := decodeComposed(t, fixed)
	if im.At(268, 144) == color.Black || color.GrayModel.Convert(im.At(264, 144)).(color.Gray).Y < 110 || color.GrayModel.Convert(im.At(80, 265)).(color.Gray).Y != 255 || color.GrayModel.Convert(im.At(175, 133)).(color.Gray).Y != 39 {
		t.Fatal("geometry or text not restored")
	}
	if bytes.Equal(fixed, source) {
		t.Fatal("missing color")
	}
	if _, err := CheckPlanGeometry(fixed, plateFixture(t, 176)); err == nil {
		t.Fatal("wrong source accepted")
	}
	for _, pt := range []image.Point{{112, 262}, {203, 150}, {175, 150}} {
		mut := image.NewRGBA(im.Bounds())
		for y := 0; y < 300; y++ {
			for x := 0; x < 400; x++ {
				mut.Set(x, y, im.At(x, y))
			}
		}
		mut.Set(pt.X, pt.Y, color.RGBA{77, 92, 78, 255})
		var b bytes.Buffer
		png.Encode(&b, mut)
		if _, err := CheckPlanGeometry(b.Bytes(), source); err == nil {
			t.Fatalf("missed change at %v", pt)
		}
	}
	same, _, err := LockPlanGeometry(fixed, source)
	if err != nil || !bytes.Equal(same, fixed) {
		t.Fatal("repair drifted on resume", err)
	}
}
func TestPlanGeometryRejectsIncompleteEvidence(t *testing.T) {
	blank := composeTestPNG(t, 400, 300, func(x, y int) color.RGBA { return color.RGBA{255, 255, 255, 255} })
	for _, v := range [][2][]byte{{nil, nil}, {blank, plateFixture(t, 175)}, {blank, blank}, {plateFixture(t, 175), blank}, {[]byte("bad"), plateFixture(t, 175)}, {plateFixture(t, 175), plateFixture(t, 175)}} {
		if _, _, e := LockPlanGeometry(v[0], v[1]); e == nil {
			t.Fatal("accepted blank, unreadable or unchanged plan")
		}
	}
}

func TestPlanGeometryPreservesNearWhiteDimensionAndWallEdges(t *testing.T) {
	source := composeTestPNG(t, 400, 300, func(x, y int) color.RGBA {
		if x >= 30 && x <= 370 && (y == 40 || y == 260) || y >= 40 && y <= 260 && (x == 30 || x == 370 || x == 200) {
			return color.RGBA{39, 39, 39, 255}
		}
		if x == 201 && y > 40 && y < 260 || x == 140 && y >= 95 && y < 106 {
			v := uint8(249 + y%6)
			return color.RGBA{v, v, v, 255}
		}
		return color.RGBA{255, 255, 255, 255}
	})
	candidate := composeTestPNG(t, 400, 300, func(x, y int) color.RGBA { return color.RGBA{201, 190, 180, 255} })
	raw, _, e := LockPlanGeometry(candidate, source)
	if e != nil {
		t.Fatal(e)
	}
	got, e := png.Decode(bytes.NewReader(raw))
	if e != nil {
		t.Fatal(e)
	}
	for y := 95; y < 106; y++ {
		for _, x := range []int{140, 201} {
			r, g, b, _ := got.At(x, y).RGBA()
			if r != uint32(249+y%6)*257 || r != g || r != b {
				t.Fatalf("changed light ink at %d,%d", x, y)
			}
		}
	}
}
