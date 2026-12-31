package whitebox

import (
	"context"
	"errors"
	"image"
	"math"
)

// Vec is in metres, with +X right on paper, +Y down the sheet and +Z up.
type Vec [3]float64

// Face is a two-sided triangle. Positive IDs identify physical instances,
// so several triangles (and several views) may refer to the same object.
// Tones 254 and 255 are reserved for bright apertures.
type Face struct {
	A, B, C Vec
	ID      int
	Tone    uint8
}

// Camera looks from Eye towards the point Look. FOV is the horizontal angle
// in degrees. A positive OrthoWidth in metres selects orthographic projection.
type Camera struct {
	Eye, Look       Vec
	FOV, OrthoWidth float64
}

// Frame contains the preview and the centre-ray measurements in row
// order. Background ID and depth are zero. Depth is forward distance in metres
// stored at float32 precision in the rasterizer.
type Frame struct {
	Image *image.RGBA
	IDs   []int
	Depth []float64
}

const nearPlane = .01

type projection struct {
	eye, right, down, forward Vec
	width, height             int
	focal                     float64
	ortho                     bool
}

func subtract(a, b Vec) Vec { return Vec{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func dot(a, b Vec) float64  { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func cross(a, b Vec) Vec {
	return Vec{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}
func times(a Vec, s float64) Vec { return Vec{a[0] * s, a[1] * s, a[2] * s} }
func unit(a Vec) Vec {
	if d := dot(a, a); d > 1e-24 {
		return times(a, 1/math.Sqrt(d))
	}
	return Vec{}
}
func validPosition(a Vec) bool {
	return math.Abs(a[0]) <= 1e6 && math.Abs(a[1]) <= 1e6 && math.Abs(a[2]) <= 1e6
}

func newProjection(c Camera, width, height int) (projection, bool) {
	if !validPosition(c.Eye) || !validPosition(c.Look) || width < 1 || height < 1 ||
		width > 4096 || height > 4096 || width*height > 4<<20 {
		return projection{}, false
	}
	f := unit(subtract(c.Look, c.Eye))
	if f == (Vec{}) {
		return projection{}, false
	}
	right := unit(Vec{-f[1], f[0], 0})
	if right == (Vec{}) {
		right = Vec{1, 0, 0}
	}
	p := projection{eye: c.Eye, right: right, down: cross(right, f), forward: f, width: width, height: height}
	switch {
	case c.OrthoWidth >= .001 && c.OrthoWidth <= 1e6:
		p.ortho = true
		p.focal = float64(width) / c.OrthoWidth
	case c.OrthoWidth == 0 && c.FOV >= 1 && c.FOV <= 179:
		p.focal = float64(width) * .5 / math.Tan(c.FOV*math.Pi/360)
	default:
		return projection{}, false
	}
	return p, true
}

func (p projection) view(a Vec) Vec {
	v := subtract(a, p.eye)
	return Vec{dot(v, p.right), dot(v, p.down), dot(v, p.forward)}
}

// The third coordinate is affine on screen: inverse depth in perspective.
func (p projection) screen(v Vec) Vec {
	scale := p.focal
	if !p.ortho {
		v[2] = 1 / v[2]
		scale *= v[2]
	}
	return Vec{v[0]*scale + float64(p.width)*.5, v[1]*scale + float64(p.height)*.5, v[2]}
}

// Project returns continuous pixel coordinates (centre i+0.5, j+0.5).
// In-frustum does not imply visible. Compare with Frame for occlusion.
func Project(camera Camera, width, height int, point Vec) (x, y, depth float64, ok bool) {
	p, valid := newProjection(camera, width, height)
	if !valid || !validPosition(point) {
		return 0, 0, 0, false
	}
	v := p.view(point)
	if v[2] < nearPlane {
		return 0, 0, v[2], false
	}
	s := p.screen(v)
	return s[0], s[1], v[2], s[0] >= 0 && s[0] < float64(width) && s[1] >= 0 && s[1] < float64(height)
}

// Render measures surfaces at pixel centres. Supersampled colour is computed
// separately, so edge antialiasing cannot invent a visible object or depth.
func Render(ctx context.Context, faces []Face, camera Camera, width, height int) (Frame, error) {
	r, err := rasterize(ctx, faces, camera, width, height, true)
	if err != nil {
		return Frame{}, err
	}
	return r.finish(ctx)
}

// SurfaceFrame records the actual first surface along each centre ray.
// Triangles holds zero-based indices into the supplied faces, -1 for background.
// IDs and Depth have the same meaning as in Frame.
type SurfaceFrame struct {
	IDs       []int
	Depth     []float64
	Triangles []int
}

// RenderSurfaces skips supersampled colour and shading. It uses the same
// near-plane clipping, tie breaking and depth precision as Render.
func RenderSurfaces(ctx context.Context, faces []Face, camera Camera, width, height int) (SurfaceFrame, error) {
	r, err := rasterize(ctx, faces, camera, width, height, false)
	if err != nil {
		return SurfaceFrame{}, err
	}
	n := len(r.center)
	out := SurfaceFrame{IDs: make([]int, n), Depth: make([]float64, n), Triangles: make([]int, n)}
	for i, h := range r.center {
		out.IDs[i] = r.materials[h.triangle].id
		out.Depth[i] = float64(h.depth)
		out.Triangles[i] = int(h.triangle) - 1
	}
	return out, ctx.Err()
}

func rasterize(ctx context.Context, faces []Face, camera Camera, width, height int, color bool) (raster, error) {
	p, ok := newProjection(camera, width, height)
	if !ok || ctx == nil || len(faces) > 1<<17 {
		return raster{}, errors.New("invalid white model camera, resolution or triangle count")
	}
	if err := ctx.Err(); err != nil {
		return raster{}, err
	}
	for _, f := range faces {
		if f.ID <= 0 || !validPosition(f.A) || !validPosition(f.B) || !validPosition(f.C) {
			return raster{}, errors.New("invalid white model triangle")
		}
	}
	n := width * height
	r := raster{projection: p, center: make([]hit, n), materials: make([]material, len(faces)+1)}
	if color {
		r.samples = make([]hit, 4*n)
	}
	for i, face := range faces {
		if err := ctx.Err(); err != nil {
			return raster{}, err
		}
		r.draw(face, int32(i+1))
	}
	return r, ctx.Err()
}
