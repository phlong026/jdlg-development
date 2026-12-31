package whitebox

import (
	"math"
	"testing"
)

func TestStudioFinishWorldSpaceAndFiltering(t *testing.T) {
	p, q := Vec{.136, .211, .445}, Vec{.167, .262, .497}
	for _, code := range []uint16{oak, floorOak, flutedOak, linen, blueLinen, stone, quartz, champagne, ceramic} {
		for _, n := range []Vec{{0, 0, 1}, {1, 0, 0}, {0, 1, 0}, unit(Vec{.87, .35, .42})} {
			a, r := studioMicrofinish(code, p, n, .0003)
			b, s := studioMicrofinish(code, q, n, .0003)
			back, br := studioMicrofinish(code, p, times(n, -1), .0003)
			if a == b || r == s || r < .1 || r > 1 || math.Abs(dot(a, a)-1) > 1e-10 || dot(a, n) < .98 {
				t.Fatalf("material %d has a flat or invalid surface %v %v %v %v", code, a, b, r, s)
			}
			if dot(a, back) > -.999999 || br != r {
				t.Fatalf("material %d depends on winding %v %v", code, a, back)
			}
			smooth, sr := studioMicrofinish(code, p, n, .2)
			if smooth != n || sr != studioRoughness(code) {
				t.Fatalf("material %d subpixel relief persists at distance", code)
			}
			if studioAlbedo(code, p, n, .0003) == studioAlbedo(code, q, n, .0003) {
				t.Fatalf("material %d has uniform colour", code)
			}
		}
	}
}

func TestStudioFinishGrazingAndGeometry(t *testing.T) {
	n := Vec{0, 0, 1}
	if studioFootprint(.003, n, n) != .003 || studioFootprint(.003, n, Vec{1, 0, 0}) <= .003 || studioFootprint(.003, n, Vec{1, 0, 0}) > .03 {
		t.Fatal("grazing view needs finite anisotropic footprint")
	}
	for _, code := range []uint16{neutral, glazing, ivory} {
		a, r := studioMicrofinish(code, Vec{}, n, .001)
		if a != n || r != studioRoughness(code) {
			t.Fatalf("untextured finish %d changed", code)
		}
	}
}

func BenchmarkStudioFinish(b *testing.B) {
	for i := range b.N {
		_, _ = studioMicrofinish(oak, Vec{.257, float64(i) * .001, 1}, Vec{0, 0, 1}, .001)
	}
}
