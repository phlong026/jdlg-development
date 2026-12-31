package whitebox

import (
	"image"
	"math"
)

// A-trous reconstruction with surface, depth and radiance edge stops. The
// fine pass reduces sample noise, wider passes preserve sharp contact shadows.
func (s *studioLighting) filter(y, step int, src, dst []studioIrradiance) {
	for x := range s.width {
		i := y*s.width + x
		h := s.center[i]
		if h.triangle == 0 {
			continue
		}
		c := s.materials[h.triangle]
		m := s.coats[h.triangle-1]
		sum := src[i]
		weight := float32(1)
		size := 1 / s.focal
		if !s.ortho {
			size *= float64(h.depth)
		}
		for dy := -step; dy <= step; dy += step {
			if y+dy < 0 || y+dy >= s.height {
				continue
			}
			for dx := -step; dx <= step; dx += step {
				if (dx == 0 && dy == 0) || x+dx < 0 || x+dx >= s.width {
					continue
				}
				j := i + dy*s.width + dx
				other := s.center[j]
				if other.triangle == 0 {
					continue
				}
				if other.triangle != h.triangle {
					a := s.coats[other.triangle-1]
					if s.materials[other.triangle].id != c.id || a.code != m.code || dot(a.n, m.n) < .94 ||
						math.Abs(float64(h.depth-other.depth)) > .006+8*size*float64(step) {
						continue
					}
				}
				w := float32(.62)
				if dx != 0 && dy != 0 {
					w *= .62
				}
				if step > 1 {
					delta := (src[i][1] - src[j][1]) / (.16 + src[i][1] + src[j][1])
					w /= 1 + float32(step*3)*delta*delta
				}
				for k := range sum {
					sum[k] += src[j][k] * w
				}
				weight += w
			}
		}
		for k := range sum {
			dst[i][k] = sum[k] / weight
		}
		if step > 1 {
			dst[i][4] = src[i][4]
		}
	}
}

// Apply the highlight shoulder in linear light, then encode for sRGB display.
func studioDisplay(c float64) byte {
	c = max(0, c)
	v := min(1, c*(2.51*c+.03)/(c*(2.43*c+.59)+.14))
	if v <= .0031308 {
		return byte(255*12.92*v + .5)
	}
	return byte(255*(1.055*math.Pow(v, 1./2.4)-.055) + .5)
}

func (s *studioLighting) shade(x, y float64, h hit, light studioIrradiance) Vec {
	p, view, size := s.position(x, y, h)
	m := s.coating(int(h.triangle)-1, p)
	if m.code == glazing {
		// The pane transmits diffuse daylight and reflects what actually
		// faces it. The source mesh contains no outdoor geometry.
		cosine := max(0, dot(view, m.n))
		d := studioPoint(times(view, -1), m.n, 2*cosine)
		o := studioPoint(p, m.n, .00025)
		transmission := 1.55 + .85*max(0, min(1, p[2]/2.4)) + .3*d[2]
		result := times(Vec{.84, .965, 1.08}, transmission)
		if j, t := s.bvh.trace(o, d, 12, false); j >= 0 {
			reflected := s.coating(j, studioPoint(o, d, t))
			f := 1 - min(1, cosine)
			weight := .12 + .72*f*f*f*f*f
			for k, a := range s.colors[reflected.role] {
				result[k] = result[k]*(1-weight) + a*weight
			}
		}
		return result
	}
	fp := studioFootprint(size, m.n, view)
	albedo := studioTintedAlbedo(m.code, p, m.n, fp, s.colors[m.role])
	result := Vec{}
	for k := range result {
		result[k] = albedo[k]*float64(light[k]) + float64(light[3])
	}
	// Polished finishes also reflect actual room surfaces. Direct emitter
	// highlights are integrated over the pane by the GGX samples above.
	if studioRoughness(m.code) < .55 {
		surface, rough := studioMicrofinish(m.code, p, m.n, fp)
		cos := max(0, dot(view, surface))
		d := studioPoint(times(view, -1), surface, 2*cos)
		if dot(d, m.n) <= 0 {
			cos = max(0, dot(view, m.n))
			d = studioPoint(times(view, -1), m.n, 2*cos)
		}
		o := studioPoint(p, m.n, .00025)
		reflection := Vec{.47, .46, .45}
		if j, t := s.bvh.trace(o, d, 12, false); j >= 0 {
			reflected := s.coating(j, studioPoint(o, d, t))
			reflection = times(s.colors[reflected.role], .62)
		}
		f := 1 - min(1, cos)
		fresnel := (.04 + .96*f*f*f*f*f) * (1 - rough)
		for k := range result {
			if m.code == champagne {
				result[k] = albedo[k] * (.32*float64(light[k]) + float64(light[3]) + .9*reflection[k])
			} else {
				result[k] += fresnel * reflection[k]
			}
		}
	}
	// Ambient and reflected light both drop near surface contacts.
	return times(result, max(.23, 1-1.38*float64(light[4])))
}

var studioBackdrop = Vec{1.16, 1.12, 1.04}

// At a silhouette, resolve the rasterizer's four real sub-rays. A thin
// frame with no neighbouring centre sample still receives its own lighting.
func (s *studioLighting) edgeColor(x, y int, h hit, dx, dy int, light []studioIrradiance) Vec {
	if h.triangle == 0 {
		return studioBackdrop
	}
	px, py := float64(x)+.25+.5*float64(dx), float64(y)+.25+.5*float64(dy)
	anchor := s.center[y*s.width+x]
	if h.triangle == anchor.triangle {
		return s.shade(px, py, h, light[y*s.width+x])
	}
	for yy := max(0, y-1); yy <= min(s.height-1, y+1); yy++ {
		for xx := max(0, x-1); xx <= min(s.width-1, x+1); xx++ {
			i := yy*s.width + xx
			if s.center[i].triangle == h.triangle {
				return s.shade(px, py, h, light[i])
			}
		}
	}
	p, view, size := s.position(px, py, h)
	sample := s.lighting(p, view, size, s.coating(int(h.triangle)-1, p), studioSeed(y*s.width+x))
	return s.shade(px, py, h, sample)
}

func (s *studioLighting) resolve(y int, light []studioIrradiance, out *image.RGBA) {
	for x := range s.width {
		i := y*s.width + x
		h := s.center[i]
		j := 4*y*s.width + 2*x
		taps := [4]hit{s.samples[j], s.samples[j+1], s.samples[j+2*s.width], s.samples[j+2*s.width+1]}
		rgb := studioBackdrop
		if taps[0].triangle != h.triangle || taps[1].triangle != h.triangle ||
			taps[2].triangle != h.triangle || taps[3].triangle != h.triangle {
			rgb = Vec{}
			for k, tap := range taps {
				rgb = studioPoint(rgb, s.edgeColor(x, y, tap, k&1, k>>1, light), .25)
			}
		} else if h.triangle != 0 {
			rgb = s.shade(float64(x)+.5, float64(y)+.5, h, light[i])
		}
		pix := out.Pix[4*i : 4*i+4]
		pix[0], pix[1], pix[2], pix[3] = studioDisplay(rgb[0]), studioDisplay(rgb[1]), studioDisplay(rgb[2]), 255
	}
}
