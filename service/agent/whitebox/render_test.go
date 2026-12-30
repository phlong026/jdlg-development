package whitebox

import (
	"bytes"
	"context"
	"errors"
	"image"
	"math"
	"slices"
	"testing"
)

func TestProjectPageAxes(t *testing.T) {
	for _, tc := range []struct{ look, right Vec }{
		{Vec{0, -1, 0}, Vec{1, 0, 0}},
		{Vec{1, 0, 0}, Vec{0, 1, 0}},
		{Vec{0, 1, 0}, Vec{-1, 0, 0}},
		{Vec{-1, 0, 0}, Vec{0, -1, 0}},
	} {
		camera := Camera{Look: tc.look, FOV: 90}
		p := Vec{tc.look[0]*2 + tc.right[0], tc.look[1]*2 + tc.right[1], .5}
		x, y, z, ok := Project(camera, 160, 100, p)
		if !ok || math.Abs(x-120) > 1e-8 || math.Abs(y-30) > 1e-8 || z != 2 {
			t.Fatalf("wrong screen orientation at %v: %g %g %g %v", tc.look, x, y, z, ok)
		}
	}
	plan := Camera{Eye: Vec{5, 10, 5}, Look: Vec{5, 10, 0}, OrthoWidth: 8}
	for _, height := range []float64{0, 1, 4} {
		x, y, z, ok := Project(plan, 160, 100, Vec{7, 9, height})
		if !ok || x != 120 || y != 30 || z != 5-height {
			t.Fatalf("ortho changed: %g,%g,%g %v", x, y, z, ok)
		}
	}
	for _, p := range []Vec{{7, 9, 6}, {10, 9, 0}, {5, 13, 0}, {5, 10, 4.995}, {0, math.NaN(), 0}} {
		if _, _, _, ok := Project(plan, 160, 100, p); ok {
			t.Fatalf("out of view point accepted: %v", p)
		}
	}
}

func renderPanel(y float64, id int) []Face {
	a, b, c, d := Vec{-1, y, -1}, Vec{1, y, -1}, Vec{1, y, 1}, Vec{-1, y, 1}
	return []Face{{a, b, c, id, 238}, {a, d, c, id, 238}} // opposite winding
}

func TestRenderDepthNoTriangleSeams(t *testing.T) {
	cam := Camera{FOV: 90, Look: Vec{0, -1, 0}}
	faces := append(renderPanel(-2, 18), renderPanel(-3, 19)...)
	frame, err := Render(t.Context(), faces, cam, 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(frame.IDs) != 10000 || len(frame.Depth) != 10000 || frame.Image.Bounds().Dx() != 100 {
		t.Fatal("bad frame size")
	}
	for i, id := range frame.IDs {
		x, y := i%100, i/100
		if x >= 25 && x < 75 && y >= 25 && y < 75 {
			if id != 18 || math.Abs(frame.Depth[i]-2) > 1e-8 {
				t.Fatalf("lost face at %d,%d", x, y)
			}
		} else if id != 0 || frame.Depth[i] != 0 {
			t.Fatalf("background at %d,%d", x, y)
		}
	}
	r := frame.Image.RGBAAt(50, 50)
	if r.R < 160 || r.R >= 255 || r.A != 255 {
		t.Fatal("unusable white value", r)
	}
	for i := 41; i < 59; i++ {
		if delta := int(frame.Image.RGBAAt(i, 49).R) - int(r.R); delta < -4 || delta > 4 {
			t.Fatal("shared diagonal visible", delta)
		}
	}
	slices.Reverse(faces)
	again, err := Render(t.Context(), faces, cam, 100, 100)
	if err != nil || !bytes.Equal(frame.Image.Pix, again.Image.Pix) || !slices.Equal(frame.IDs, again.IDs) {
		t.Fatal("order dependent", err)
	}
}

func TestRenderNearClipAndPerspectiveDepth(t *testing.T) {
	cam := Camera{Look: Vec{0, -1, 0}, FOV: 90}
	// Ground crosses the viewer. Downward rays at column centre hit it
	// at depth focal_length / pixel offset from the horizon.
	ground := []Face{
		{Vec{-3, 1, -1}, Vec{3, 1, -1}, Vec{3, -5, -1}, 2, 230},
		{Vec{-3, 1, -1}, Vec{-3, -5, -1}, Vec{3, -5, -1}, 2, 230},
	}
	frame, err := Render(t.Context(), append(ground, renderPanel(1, 9)...), cam, 101, 101)
	if err != nil {
		t.Fatal(err)
	}
	for _, y := range []int{64, 72, 83, 100} {
		i := y*101 + 50
		if frame.IDs[i] != 2 || math.Abs(frame.Depth[i]-50.5/float64(y-50)) > 1e-6 {
			t.Fatalf("ground ray y=%d: %d %g", y, frame.IDs[i], frame.Depth[i])
		}
	}
	if frame.IDs[35*101+50] != 0 {
		t.Fatal("rear face shows through")
	}
}

func TestRenderInvalidInputs(t *testing.T) {
	cam := Camera{FOV: 75, Look: Vec{0, -1, 0}}
	faces := renderPanel(-2, 3)
	for _, c := range []Camera{{}, {Look: Vec{0, -1, 0}, FOV: 180}, {Look: Vec{0, -1, 0}, FOV: math.NaN()}, {Eye: Vec{0, 0, math.Inf(1)}, OrthoWidth: 10}} {
		if _, err := Render(t.Context(), faces, c, 30, 20); err == nil {
			t.Fatal("invalid camera", c)
		}
	}
	for _, size := range [][2]int{{0, 50}, {80, -1}, {1000000000, 1000000000}} {
		if _, err := Render(t.Context(), faces, cam, size[0], size[1]); err == nil {
			t.Fatal("invalid size", size)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Render(ctx, faces, cam, 120, 80); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := Render(t.Context(), renderPanel(-2, 0), cam, 100, 100); err == nil {
		t.Fatal("invalid instance id")
	}
	faces[0].A[0] = math.Inf(-1)
	if _, err := Render(t.Context(), faces, cam, 100, 100); err == nil {
		t.Fatal("invalid geometry")
	}
}

// On a grazing plane adjacent rays can differ by many centimetres. That
// gradient is not a crease. Retriangulation must preserve its appearance.
func TestRenderGrazingPlaneHasNoDiagonal(t *testing.T) {
	cam := Camera{Look: Vec{0, -1, 0}, FOV: 84}
	a, b, c, d := Vec{-1, -1, -.45}, Vec{1, -1, -.45}, Vec{1, -6, -.45}, Vec{-1, -6, -.45}
	get := func(faces []Face) *image.RGBA {
		frame, err := Render(t.Context(), faces, cam, 320, 240)
		if err != nil {
			t.Fatal(err)
		}
		return frame.Image
	}
	first := get([]Face{{a, b, c, 2, 230}, {a, c, d, 2, 230}})
	second := get([]Face{{a, b, d, 2, 230}, {b, c, d, 2, 230}})
	if !bytes.Equal(first.Pix, second.Pix) {
		t.Fatal("triangle seam appeared at grazing angles")
	}
}

func TestRenderBrightWindowRemainsOpaqueToMeasurements(t *testing.T) {
	cam := Camera{Eye: Vec{1, 2, 3}, Look: Vec{1, 2, 0}, OrthoWidth: 4}
	window := []Face{{Vec{0, 1, 1}, Vec{2, 1, 1}, Vec{1, 3, 1}, 7, 254}}
	frame, err := Render(t.Context(), window, cam, 140, 120)
	if err != nil {
		t.Fatal(err)
	}
	mid := 60*140 + 70
	c := frame.Image.RGBAAt(70, 60)
	if frame.IDs[mid] != 7 || frame.Depth[mid] != 2 || c.G < 250 || c.B < c.R {
		t.Fatal("window lost or darkened", frame.IDs[mid], frame.Depth[mid], c)
	}
}

func TestRenderSurfacesMatchesUnshadedCentreHits(t *testing.T) {
	cam := Camera{Look: Vec{0, -1, 0}, FOV: 90}
	faces := append(renderPanel(-3, 12), renderPanel(-2, 7)...)
	faces = append(faces, Face{Vec{-2, 1, -.4}, Vec{2, 1, -.4}, Vec{0, -5, -.4}, 9, 200})
	want, err := Render(t.Context(), faces, cam, 113, 87)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RenderSurfaces(t.Context(), faces, cam, 113, 87)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.IDs, want.IDs) || !slices.Equal(got.Depth, want.Depth) ||
		len(got.Triangles) != len(want.IDs) {
		t.Fatal("centre measurements diverged")
	}
	seen := map[int]bool{}
	for i, tri := range got.Triangles {
		seen[tri] = true
		if want.IDs[i] == 0 {
			if tri != -1 {
				t.Fatal("background mislabeled", tri)
			}
		} else if tri < 0 || tri >= len(faces) || faces[tri].ID != want.IDs[i] {
			t.Fatal("wrong visible triangle", tri)
		}
	}
	if !seen[-1] || !seen[2] || !seen[3] || !seen[4] || seen[0] || seen[1] {
		t.Fatal("wrong visibility", seen)
	}
	if _, err := RenderSurfaces(t.Context(), faces, Camera{}, 1, 1); err == nil {
		t.Fatal("invalid camera")
	}
}
