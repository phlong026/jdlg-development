package whitebox

import (
	"math"
	"testing"
)

func TestAssetChairBackCurvesAcrossTheFrontFace(t *testing.T) {
	for side, back := range []string{"a", "b", "c", "d"} {
		spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "chair", FinishID: "chair_oak_linen"}}}
		mesh, _ := RefineFurniture(fixtureOnly(t, "chair", back).Faces, spec)
		middle, flank := -1., -1.
		for _, f := range mesh {
			for _, v := range []Vec{f.A, f.B, f.C} {
				if v[2] < .73 || v[2] > .82 {
					continue
				}
				x, y := v[0]-1.5, v[1]-1.5
				for range side {
					x, y = y, -x
				}
				if math.Abs(x) < .09 {
					middle = max(middle, y)
				}
				if math.Abs(x) > .34 {
					flank = max(flank, y)
				}
			}
		}
		if middle < -.42 || flank-middle < .008 {
			t.Errorf("%s flat or missing upholstered back centre %.3f side %.3f", back, middle, flank)
		}
	}
}

func TestAssetTableRevealPreservesHorizontalSupport(t *testing.T) {
	for _, oval := range []bool{false, true} {
		b := furnitureBlock{lo: Vec{0, 0, .71}, hi: Vec{1.2, 1.2, .78}, oval: oval}
		m := furnitureMesh{id: 1}
		m.detailBlock(Finish{Kind: "table"}, b)
		inset := false
		area := 0.
		for _, f := range m.faces {
			if f.A[2] == .78 && f.B[2] == .78 && f.C[2] == .78 {
				area += math.Abs(cross(subtract(f.B, f.A), subtract(f.C, f.A))[2]) / 2
			}
			for _, v := range []Vec{f.A, f.B, f.C} {
				if v[2] > .73 && v[2] < .76 && v[0] > .001 && v[0] < .008 {
					inset = true
				}
			}
		}
		if !inset || area < 1 {
			t.Errorf("oval %v missing reveal %v or support area %.3f", oval, !inset, area)
		}
	}
}

func TestAssetTapTracksSupportedVesselHeight(t *testing.T) {
	for _, deck := range []float64{tableTop, counterTop} {
		m := furnitureMesh{id: 1}
		m.detailBlock(Finish{Kind: "sink"}, furnitureBlock{lo: Vec{0, 0, deck + .08}, hi: Vec{.031, .037, deck + .295}})
		collar := false
		for _, f := range m.faces {
			if math.Abs(f.A[2]-(deck+.08+.215*.045)) < 1e-7 {
				collar = true
			}
		}
		if !collar {
			t.Errorf("no collar on deck %.2f", deck)
		}
	}
}

func TestAssetTapHasCollarAndAerator(t *testing.T) {
	spec := MaterialSpec{Components: map[int]Finish{1: {Kind: "basin", FinishID: "basin_vessel_oak"}}}
	mesh, _ := RefineFurniture(fixtureOnly(t, "basin", "a").Faces, spec)
	heights := map[float64]bool{}
	aerator := false
	for _, f := range mesh {
		if f.A[2] > .97 && f.A[2] < 1.18 && f.A[1] < 1.17 {
			heights[f.A[2]] = true
		}
		if f.A[2] >= 1.149 && f.A[1] > 1.3 && f.Tone == studioFinishTag+uint8(charcoal) {
			aerator = true
		}
	}
	if len(heights) < 7 || !aerator {
		t.Fatal("missing collar or aerator", len(heights), aerator)
	}
}

func TestAssetMattressHasRaisedPipingAndFlatContact(t *testing.T) {
	b := furnitureBlock{lo: Vec{0, 0, .28}, hi: Vec{1.5, 2, .49}}
	m := furnitureMesh{id: 1}
	m.detailBlock(Finish{Kind: "bed"}, b)
	outside := map[int]bool{}
	topArea := 0.
	for _, f := range m.faces {
		for _, v := range []Vec{f.A, f.B, f.C} {
			if v[0] < 1e-7 {
				outside[int(math.Round(v[2]*1000))] = true
			}
		}
		if f.A[2] == .49 && f.B[2] == .49 && f.C[2] == .49 {
			topArea += math.Abs(cross(subtract(f.B, f.A), subtract(f.C, f.A))[2]) / 2
		}
	}
	if len(outside) < 4 || topArea < 2.7 {
		t.Fatal("missing piped mattress or inadequate contact area", outside, topArea)
	}
}
