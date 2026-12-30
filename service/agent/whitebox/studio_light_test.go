package whitebox

import (
	"bytes"
	"context"
	"errors"
	"image"
	"math"
	"testing"
)

func studioTestRoom() ([]Face, Camera, MaterialSpec) {
	// The opening is completely outside the camera frustum, to the left.
	// The only visible geometry is the back wall.
	faces := []Face{
		{Vec{-2, -2, -1.3}, Vec{2, -2, -1.3}, Vec{2, -2, 1.3}, 1, 240},
		{Vec{-2, -2, -1.3}, Vec{2, -2, 1.3}, Vec{-2, -2, 1.3}, 1, 240},
		{Vec{-1.85, -1.65, -.45}, Vec{-1.85, -.2, -.45}, Vec{-1.85, -.2, 1.1}, 2, 254},
		{Vec{-1.85, -1.65, -.45}, Vec{-1.85, -.2, 1.1}, Vec{-1.85, -1.65, 1.1}, 2, 254},
	}
	return faces, Camera{Look: Vec{0, -2, 0}, OrthoWidth: 2.4}, MaterialSpec{Components: map[int]Finish{
		1: {Kind: "wall", FinishID: "wall_ivory"},
		2: {Kind: "window", FinishID: "window_champagne"},
		3: {Kind: "wall", FinishID: "wall_ivory"},
	}}
}

func TestStudioLightOffscreenWindowAndOcclusion(t *testing.T) {
	faces, cam, spec := studioTestRoom()
	render := func(f []Face) *image.RGBA {
		m, err := StudioLight(t.Context(), f, cam, 96, 72, spec)
		if err != nil {
			t.Fatal(err)
		}
		if m.Bounds() != image.Rect(0, 0, 96, 72) {
			t.Fatalf("changed framing %v", m.Bounds())
		}
		return m
	}
	level := func(m *image.RGBA, x int) float64 {
		sum := 0
		for j := 18; j < 54; j++ {
			for i := x; i < x+18; i++ {
				c := m.RGBAAt(i, j)
				if c.A != 255 {
					t.Fatal("non-opaque surface")
				}
				sum += int(c.G)
			}
		}
		return float64(sum) / (36 * 18)
	}
	open := render(faces)
	if !bytes.Equal(open.Pix, render(faces).Pix) {
		t.Fatal("non-deterministic light sampling")
	}
	// A second plane intercepts the path to the pane but does not enter
	// the photograph. Screen-space darkening cannot satisfy this check.
	screen := append(faces,
		Face{Vec{-1.4, -2, -2}, Vec{-1.4, 0, -2}, Vec{-1.4, 0, 2}, 3, 240},
		Face{Vec{-1.4, -2, -2}, Vec{-1.4, 0, 2}, Vec{-1.4, -2, 2}, 3, 240})
	blocked := render(screen)
	spec.Components[2] = Finish{Kind: "wall", FinishID: "wall_ivory"}
	closed := render(faces)
	near, far, shaded, ambient := level(open, 5), level(open, 73), level(blocked, 5), level(closed, 5)
	t.Logf("window side %.1f, far wall %.1f, behind screen %.1f, no window %.1f", near, far, shaded, ambient)
	if near < shaded+12 || near < ambient+12 || near < far+7 {
		t.Fatal("daylight must attenuate and be shadowed by real geometry")
	}
	if ambient < 85 || ambient > 235 || near > 251 {
		t.Fatal("lost indoor fill or clipped highlight rolloff")
	}
}

func TestStudioLightInputAndCancellation(t *testing.T) {
	faces, cam, spec := studioTestRoom()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := StudioLight(ctx, faces, cam, 96, 72, spec); !errors.Is(err, context.Canceled) {
		t.Fatalf("missing cancellation: %v", err)
	}
	if _, err := StudioLight(t.Context(), faces, cam, 0, 72, spec); err == nil {
		t.Fatal("invalid resolution accepted")
	}
	spec.FloorFinish = "invented"
	if _, err := StudioLight(t.Context(), faces, cam, 96, 72, spec); err == nil {
		t.Fatal("unrecognized floor finish accepted")
	}
}

func TestStudioLightRayHitsMatchPerspectiveAndOrtho(t *testing.T) {
	// Include both windings, a degenerate face, several depths and blockers
	// which cross the spatial partitions used by the acceleration structure.
	faces, _, _ := studioTestRoom()
	for j := range 19 {
		y := -1.5 - float64(j)/5
		off := (float64(j%5) - 2) * .6
		faces = append(faces, Face{Vec{off - 1, y, -1}, Vec{off + 1, y - .2, 1}, Vec{off, y + .25, -.9}, 5 + j, 200})
	}
	faces = append(faces, Face{ID: 30})
	tree, err := makeStudioBVH(t.Context(), faces)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.nodes) < 3 {
		t.Fatal("expected multiple BVH leaves")
	}
	for _, cam := range []Camera{
		{Look: Vec{0, -1, 0}, FOV: 93},
		{Look: Vec{0, -1, 0}, OrthoWidth: 5},
		{Eye: Vec{0, -6, 0}, Look: Vec{.2, 1, 0}, FOV: 84},
	} {
		r, err := rasterize(t.Context(), faces, cam, 81, 63, false)
		if err != nil {
			t.Fatal(err)
		}
		for i, hit := range r.center {
			q := r.fromView(Vec{(float64(i%r.width) + .5 - float64(r.width)*.5) / r.focal, (float64(i/r.width) + .5 - float64(r.height)*.5) / r.focal, 1})
			origin, d := r.eye, unit(q)
			if r.ortho {
				origin = studioPoint(origin, subtract(q, r.forward), 1)
				d = r.forward
			}
			j, dist := tree.trace(origin, d, 20, false)
			if hit.triangle == 0 {
				if j >= 0 {
					t.Fatalf("unexpected triangle at %d: %d", i, j)
				}
				continue
			}
			if j < 0 || faces[j].ID != r.materials[hit.triangle].id || math.Abs(dist*dot(d, r.forward)-float64(hit.depth)) > 1e-5 {
				t.Fatalf("inconsistent ray %d: face %d at %v, raster hit %+v", i, j, dist, hit)
			}
			if j, _ := tree.trace(origin, d, dist-.00001, true); j >= 0 {
				t.Fatal("blocker beyond light")
			}
			if j, _ := tree.trace(origin, d, dist+.00001, true); j < 0 {
				t.Fatal("lost blocker")
			}
		}
	}
}

func TestStudioLightContactAndReflectedGlass(t *testing.T) {
	faces, cam, spec := studioTestRoom()
	// No window light. The perpendicular wall starts one millimetre
	// outside the frame, so the contact response has to be geometric.
	inside := append(faces[:2:2],
		Face{Vec{-1.201, -2, -2}, Vec{-1.201, 0, -2}, Vec{-1.201, 0, 2}, 3, 240},
		Face{Vec{-1.201, -2, -2}, Vec{-1.201, 0, 2}, Vec{-1.201, -2, 2}, 3, 240})
	m, err := StudioLight(t.Context(), inside, cam, 144, 72, spec)
	if err != nil {
		t.Fatal(err)
	}
	var shadow, open int
	for y := 10; y < 62; y++ {
		shadow += int(m.RGBAAt(0, y).G)
		open += int(m.RGBAAt(25, y).G)
	}
	if open-shadow < 52*15 {
		t.Fatalf("missing contact shadow: %d versus %d", shadow/52, open/52)
	}
	// In front of a glass surface, an object behind the camera can only
	// affect the image through a reflection.
	pane := renderPanel(-1, 2)
	a, err := StudioLight(t.Context(), pane, cam, 64, 48, spec)
	if err != nil {
		t.Fatal(err)
	}
	b, err := StudioLight(t.Context(), append(pane, renderPanel(1, 1)...), cam, 64, 48, spec)
	if err != nil {
		t.Fatal(err)
	}
	if a.RGBAAt(32, 24) == b.RGBAAt(32, 24) {
		t.Fatal("glass did not reflect room geometry")
	}
}
