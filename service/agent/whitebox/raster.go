package whitebox

import (
	"context"
	"image"
	"math"
)

type hit struct {
	triangle int32
	depth    float32
}
type material struct {
	id     int
	normal Vec
	tone   float64
}

type raster struct {
	projection
	center, samples []hit
	materials       []material
}

func (r *raster) draw(f Face, index int32) {
	n := unit(cross(subtract(f.B, f.A), subtract(f.C, f.A)))
	if n == (Vec{}) {
		return
	}
	// Consistent viewer-facing normals also for reversed OBJ winding.
	view := r.forward
	if !r.ortho {
		view = subtract(f.A, r.eye)
	}
	if dot(n, view) > 0 {
		n = times(n, -1)
	}
	nc := Vec{dot(n, r.right), dot(n, r.down), dot(n, r.forward)}
	light := .87 + .085*n[2] - .073*nc[0] - .055*nc[2]
	tone := min(250, float64(f.Tone)*light)
	if f.Tone >= 254 {
		tone = 255
	}
	r.materials[index] = material{id: f.ID, normal: nc, tone: tone}
	poly, k, _ := r.clipFace(f)
	for i := 2; i < k; i++ {
		r.triangle(poly[0], poly[i-1], poly[i], index)
	}
}

func (p projection) clipFace(f Face) (poly [4]Vec, k int, clipped bool) {
	// Clip before division. A wall crossing the camera plane may still
	// cover most of the image. The clipped triangle has at most four corners.
	prev := p.view(f.C)
	for _, v := range [3]Vec{p.view(f.A), p.view(f.B), prev} {
		if (prev[2] < nearPlane) != (v[2] < nearPlane) {
			t := (nearPlane - prev[2]) / (v[2] - prev[2])
			poly[k] = p.screen(Vec{prev[0] + (v[0]-prev[0])*t, prev[1] + (v[1]-prev[1])*t, nearPlane})
			k++
		}
		if v[2] >= nearPlane {
			poly[k] = p.screen(v)
			k++
		}
		clipped = clipped || v[2] < nearPlane
		prev = v
	}
	return poly, k, clipped
}

func (r *raster) triangle(a, b, c Vec, index int32) {
	e, g := subtract(b, a), subtract(c, a)
	det := e[0]*g[1] - g[0]*e[1]
	if math.Abs(det) < 1e-10 {
		return
	}
	x0 := max(0, int(math.Floor(min(a[0], b[0], c[0]))))
	x1 := min(r.width, int(math.Ceil(max(a[0], b[0], c[0]))))
	y0 := max(0, int(math.Floor(min(a[1], b[1], c[1]))))
	y1 := min(r.height, int(math.Ceil(max(a[1], b[1], c[1]))))
	if x0 >= x1 || y0 >= y1 {
		return
	}
	for scale := 1; scale <= 2; scale++ {
		buffer := r.center
		if scale == 2 {
			if r.samples == nil {
				break
			}
			buffer = r.samples
		}
		step := 1 / float64(scale)
		du, dv := g[1]*step/det, -e[1]*step/det
		dx := (float64(x0) + step*.5) - a[0]
		for y := y0 * scale; y < y1*scale; y++ {
			dy := (float64(y)+.5)*step - a[1]
			u, v := (dx*g[1]-dy*g[0])/det, (e[0]*dy-e[1]*dx)/det
			pixels := buffer[(y*r.width+x0)*scale : (y*r.width+x1)*scale]
			for j := range pixels {
				if u >= -1e-9 && v >= -1e-9 && u+v <= 1+1e-9 {
					z := a[2] + e[2]*u + g[2]*v
					if !r.ortho {
						z = 1 / z
					}
					if z > 0 && (pixels[j].triangle == 0 || float32(z) < pixels[j].depth) {
						pixels[j] = hit{index, float32(z)}
					}
				}
				u += du
				v += dv
			}
		}
	}
}

// Surface samples in the camera basis give soft contact shadows independent
// of triangle size. Ignore samples beyond 55 cm to avoid projecting silhouettes
// into the far background. Edges depend on surfaces, not triangle identities.
// Rotate the sample pattern across a 3x3 cell. A small screen-space
// reconstruction filter below combines the nine patterns without random noise.
var kernels = func() [9][24][2]float64 {
	var offsets [9][24][2]float64
	for k := range offsets {
		for i := range offsets[k] {
			s, c := math.Sincos(float64(i+24*k) * 2.39996323)
			d := float64(i+1) / float64(len(offsets[k]))
			offsets[k][i] = [2]float64{c * d * d, s * d * d}
		}
	}
	return offsets
}()

func (r *raster) shading(x, y int, h hit) float64 {
	m := r.materials[h.triangle]
	z := float64(h.depth)
	unitSize := 1 / r.focal
	if !r.ortho {
		unitSize *= z
	}
	radius := min(72, .47/unitSize)
	sx, sy := (float64(x)+.5-float64(r.width)*.5)/r.focal, (float64(y)+.5-float64(r.height)*.5)/r.focal
	occlusion, edge := 0., 0.
	for i, o := range &kernels[(y%3)*3+x%3] {
		dx, dy := int(math.Round(o[0]*radius)), int(math.Round(o[1]*radius))
		if i < 4 {
			dx, dy = [4]int{-1, 1, 0, 0}[i], [4]int{0, 0, -1, 1}[i]
		}
		xx, yy := x+dx, y+dy
		if xx < 0 || xx >= r.width || yy < 0 || yy >= r.height {
			continue
		}
		q := r.center[yy*r.width+xx]
		if q.triangle == h.triangle {
			continue
		}
		if q.triangle == 0 {
			if i < 4 {
				edge = .27
			}
			continue
		}
		dz := float64(q.depth) - z
		if i >= 4 && math.Abs(dz) > .55 {
			continue
		}
		diff := Vec{float64(dx) * unitSize, float64(dy) * unitSize, dz}
		if !r.ortho {
			diff[0] += dz * (sx + float64(dx)/r.focal)
			diff[1] += dz * (sy + float64(dy)/r.focal)
		}
		slope := dot(diff, m.normal)
		if i < 4 {
			other := r.materials[q.triangle]
			switch {
			case dz > 3*unitSize && math.Abs(slope) > .0002:
				edge = max(edge, .25)
			case dot(m.normal, other.normal) < .92:
				edge = max(edge, .13)
			case m.id != other.id:
				edge = max(edge, .08)
			}
		}
		if slope > .0002 {
			d := math.Sqrt(dot(diff, diff))
			if d < .55 {
				occlusion += slope * (1/d - 1/.55)
			}
		}
	}
	return max(.48, 1-1.26*occlusion/float64(len(kernels[0]))) * (1 - edge)
}

func (r *raster) finish(ctx context.Context) (Frame, error) {
	n := len(r.center)
	lighting := make([]float32, n)
	for y := range r.height {
		if err := ctx.Err(); err != nil {
			return Frame{}, err
		}
		for x := range r.width {
			i := y*r.width + x
			if h := r.center[i]; h.triangle != 0 {
				lighting[i] = float32(r.shading(x, y, h))
			}
		}
	}
	f := Frame{Image: image.NewRGBA(image.Rect(0, 0, r.width, r.height)), IDs: make([]int, n), Depth: make([]float64, n)}
	for y := range r.height {
		if err := ctx.Err(); err != nil {
			return Frame{}, err
		}
		for x := range r.width {
			i := y*r.width + x
			h := r.center[i]
			f.IDs[i], f.Depth[i] = r.materials[h.triangle].id, float64(h.depth)
			shade := 1.
			if h.triangle != 0 {
				sum, weight := 0., 0.
				for yy := max(y-1, 0); yy <= min(y+1, r.height-1); yy++ {
					for xx := max(x-1, 0); xx <= min(x+1, r.width-1); xx++ {
						if light := lighting[yy*r.width+xx]; light > 0 {
							sum += float64(light)
							weight++
						}
					}
				}
				shade = .78*sum/weight + .22*float64(lighting[i])
			}
			j := 4*y*r.width + 2*x
			tone, bg, aperture := 0., 0., 0.
			for _, s := range [4]int{j, j + 1, j + 2*r.width, j + 2*r.width + 1} {
				k := r.samples[s].triangle
				switch {
				case k == 0:
					bg += .25
				case r.materials[k].tone == 255:
					aperture += .25
				default:
					tone += r.materials[k].tone * .25
				}
			}
			// A warm cast on the model distinguishes it from the cool sky.
			opaque := 1 - bg - aperture
			v := tone*shade + bg*(245+7*float64(y)/float64(r.height)) + aperture*252 + .5
			p := f.Image.Pix[4*i : 4*i+4]
			p[0] = uint8(v - 3*bg - 4*aperture)
			p[1] = uint8(max(0, v-opaque))
			p[2] = uint8(max(0, v-4*opaque+3*(bg+aperture)))
			p[3] = 255
		}
	}
	return f, nil
}
