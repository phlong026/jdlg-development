package whitebox

import (
	"math"
	"testing"
)

func TestStudioWorldAlbedo(t *testing.T) {
	p := Vec{.342, .203, .42}
	n := Vec{0, 1, 0}
	seen := map[Vec]bool{}
	for code := neutral; code <= flutedOak; code++ {
		a := studioAlbedo(code, p, n, .0008)
		if a != studioAlbedo(code, p, times(n, -1), .0008) {
			t.Fatal("camera changed surface", code)
		}
		for _, v := range a {
			if !(v > 0 && v <= 1) {
				t.Fatal(code, v)
			}
		}
		seen[a] = true
	}
	if len(seen) < 12 {
		t.Fatal("indistinct materials")
	}
	if v := studioAlbedo(ivory, p, n, .002)[0]; v < .7 || v > .94 {
		t.Fatal("expected diffuse white", v)
	}
	if studioAlbedo(oak, p, n, .001) == studioAlbedo(oak, Vec{p[0] + .12, p[1], p[2]}, n, .001) {
		t.Fatal("flat timber")
	}
	z := Vec{0, 0, 1}
	if studioAlbedo(stone, Vec{.9, .3, 0}, z, .001)[0] >= studioAlbedo(stone, Vec{.92, .3, 0}, z, .001)[0] {
		t.Fatal("missing grout")
	}
	for _, fp := range []float64{0, .0002, .015, .1} {
		if math.IsNaN(studioAlbedo(linen, p, n, fp)[1]) {
			t.Fatal("sampling pitch")
		}
	}
}
