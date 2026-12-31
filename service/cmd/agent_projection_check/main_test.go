package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func scene(n, shift int, inverted bool) *image.Gray {
	im := image.NewGray(image.Rect(0, 0, 384*n, 288*n))
	add := func(x, y, u, v int, light uint8) {
		if inverted {
			light = 255 - light
		}
		draw.Draw(im, image.Rect(x*n, y*n, u*n, v*n), image.NewUniform(color.Gray{Y: light}), image.Point{}, draw.Src)
	}
	add(0, 0, 384, 288, 215)
	add(40+shift, 32+shift, 148+shift, 144+shift, 150)
	add(47+shift, 40+shift, 141+shift, 138+shift, 238)
	add(205+shift, 60+shift, 306+shift, 245+shift, 163)
	add(15+shift, 185+shift, 162+shift, 220+shift, 45)
	return im
}

func fixture(t *testing.T, im image.Image) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "view.png")
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestRegisteredProjectionAndShift(t *testing.T) {
	w := fixture(t, scene(1, 0, false))
	b := fixture(t, scene(1, 24, false))
	a := fixture(t, scene(2, 0, true))
	r, err := compare(w, b, a)
	if err != nil {
		t.Fatal(err)
	}
	if r.Samples < 40 || r.After < .99 || r.Before > .20 || r.AfterChance <= 0 || r.AfterChance >= .5 || r.AspectChanged || r.NewSize != [2]int{768, 576} {
		t.Fatal(r)
	}
	if _, err := json.Marshal(r); err != nil {
		t.Fatal(err)
	}
}

func TestRejectBlankOrUnusable(t *testing.T) {
	w := fixture(t, scene(1, 0, false))
	blank := fixture(t, image.NewGray(image.Rect(0, 0, 384, 288)))
	for _, args := range [][3]string{{blank, w, w}, {w, w, blank}, {w, blank, w}, {w, "missing", w}} {
		if _, err := compare(args[0], args[1], args[2]); err == nil {
			t.Fatal("no usable contours")
		}
	}
}

func stripes(horizontal bool) *image.Gray {
	im := image.NewGray(image.Rect(0, 0, 384, 288))
	for y := 0; y < 288; y++ {
		for x := 0; x < 384; x++ {
			n := x
			if horizontal {
				n = y
			}
			im.SetGray(x, y, color.Gray{Y: uint8(n / 10 % 2 * 200)})
		}
	}
	return im
}

func TestDirectionAndChanceForDensePatterns(t *testing.T) {
	w := fixture(t, stripes(false))
	b := fixture(t, stripes(true))
	r, err := compare(w, b, w)
	if err != nil || r.Before != 0 || r.BeforeChance != 0 || r.After < .99 || r.AfterChance < .80 || r.AfterLift > .20 {
		t.Fatal(r, err)
	}
}

func TestMarkAspectChange(t *testing.T) {
	w := fixture(t, scene(1, 0, false))
	a := fixture(t, scene(1, 0, false).SubImage(image.Rect(0, 0, 360, 288)))
	r, err := compare(w, w, a)
	if err != nil || !r.AspectChanged {
		t.Fatal(r, err)
	}
}

func TestToleranceOnSlopedEdges(t *testing.T) {
	diagonal := func(dx int) string {
		im := image.NewGray(image.Rect(0, 0, 384, 288))
		for y := 0; y < 288; y++ {
			for x := 0; x < 384; x++ {
				if x > dx+40+y*2/3 && x < dx+160+y*2/3 {
					im.SetGray(x, y, color.Gray{Y: 185})
				}
			}
		}
		return fixture(t, im)
	}
	r, err := compare(diagonal(0), diagonal(18), diagonal(4))
	if err != nil || r.After < .95 || r.Before > .02 {
		t.Fatal(r, err)
	}
}
