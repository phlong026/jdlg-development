package whitebox

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"
)

func TestMaterialChannelsMatchFrozenGeometry(t *testing.T) {
	cam := Camera{FOV: 90, Look: Vec{0, -1, 0}}
	faces := append(renderPanel(-2, 315), renderPanel(-3, 17)...)
	spec := MaterialSpec{Components: map[int]Finish{315: {Kind: "door", FinishID: "door_oak"}}}
	frame, err := RenderMaterials(t.Context(), faces, cam, 101, 97, spec)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := RenderSurfaces(t.Context(), faces, cam, 101, 97)
	if err != nil {
		t.Fatal(err)
	}
	colors := map[uint8]bool{}
	for i, id := range ref.IDs {
		x, y := i%101, i/101
		if int(frame.Instance.Gray16At(x, y).Y) != id || int(frame.Depth.Gray16At(x, y).Y) != int(math.Round(ref.Depth[i]*1000)) {
			t.Fatal("geometry drift")
		}
		mid := frame.Material.Gray16At(x, y).Y
		n := frame.Normal.RGBAAt(x, y)
		if id == 0 {
			if mid != 0 || n.R+n.G+n.B != 0 {
				t.Fatal("background is a material")
			}
		} else {
			if frame.Materials[mid] != "oak" || n.R != 128 || n.G != 255 || n.B != 128 {
				t.Fatalf("unexpected material/normal %v %v", mid, n)
			}
			colors[frame.Base.RGBAAt(x, y).R] = true
		}
	}
	if len(colors) < 10 || frame.Background == 0 {
		t.Fatal("missing texture or background")
	}
	spec.Components[315] = Finish{Kind: "door", FinishID: "wall_ivory"}
	other, err := RenderMaterials(t.Context(), faces, cam, 101, 97, spec)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(frame.Base.Pix, other.Base.Pix) || bytes.Equal(frame.Material.Pix, other.Material.Pix) || !bytes.Equal(frame.Instance.Pix, other.Instance.Pix) || !bytes.Equal(frame.Depth.Pix, other.Depth.Pix) || !bytes.Equal(frame.Normal.Pix, other.Normal.Pix) {
		t.Fatal("changing finish must preserve geometry")
	}
}

func TestMaterialFloorRegionsFollowWorld(t *testing.T) {
	faces := []Face{
		{Vec{0, 0, 0}, Vec{6, 0, 0}, Vec{0, 3, 0}, 51, 200},
		{Vec{6, 0, 0}, Vec{6, 3, 0}, Vec{0, 3, 0}, 51, 200},
	}
	spec := MaterialSpec{Components: map[int]Finish{51: {Kind: "floor"}}, Scale: .01, FloorFinish: "floor_common_oak",
		FloorRegions: []FloorRegion{{Polygon: [][2]float64{{0, 0}, {300, 0}, {300, 300}, {0, 300}}, FinishID: "floor_wet_stone"}}}
	var reds []uint8
	for _, offset := range []float64{0, .5} {
		cam := Camera{Eye: Vec{3 + offset, 1.5, 2}, Look: Vec{3 + offset, 1.5, 0}, OrthoWidth: 4}
		frame, err := RenderMaterials(t.Context(), faces, cam, 160, 80, spec)
		if err != nil {
			t.Fatal(err)
		}
		x := 32 - int(offset*40)
		if frame.Materials[frame.Material.Gray16At(x, 40).Y] != "stone" || frame.Materials[frame.Material.Gray16At(120, 40).Y] != "floor_oak" {
			t.Fatal("room finish not applied in plan space")
		}
		reds = append(reds, frame.Base.RGBAAt(x, 40).R)
	}
	if reds[0] != reds[1] {
		t.Fatal("camera changed world texture")
	}
}

func TestMaterialNoTruncation(t *testing.T) {
	cam := Camera{Look: Vec{0, -1, 0}, OrthoWidth: 1}
	for _, faces := range [][]Face{renderPanel(-70, 1), renderPanel(-2, 65536)} {
		if _, err := RenderMaterials(t.Context(), faces, cam, 24, 24, MaterialSpec{}); err == nil {
			t.Fatal("expected channel overflow error")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := RenderMaterials(ctx, renderPanel(-2, 1), cam, 24, 24, MaterialSpec{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("missing cancellation %v", err)
	}
}

func TestMaterialBasinRimAndTapAreDifferent(t *testing.T) {
	finish := Finish{Kind: "basin", FinishID: "basin_vessel_oak"}
	rim := Face{A: Vec{0, 0, .97}, B: Vec{0, 1, .97}, C: Vec{1, 1, .97}}
	if id, _ := faceFinish(rim, finish, ""); id != ceramic {
		t.Fatalf("basin rim assigned %s", palette[id].name)
	}
	tap := rim
	tap.C[2] = 1.18
	if id, _ := faceFinish(tap, finish, ""); id != champagne {
		t.Fatal("faucet lost metal finish")
	}
}
