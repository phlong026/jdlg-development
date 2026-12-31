package whitebox

import (
	"context"
	"errors"
	"image"
	"math"
	"runtime"
	"sync"
)

// StudioLight renders an interior photograph from a metric whitebox mesh.
// Primary visibility stays with the camera rasterizer. Secondary rays see
// the whole floor. Values are relative radiance, not a lux calculation.
func StudioLight(ctx context.Context, faces []Face, camera Camera, width, height int, spec MaterialSpec) (*image.RGBA, error) {
	if !StudioPaletteValid(spec.StudioPalette) {
		return nil, errors.New("unsupported studio palette")
	}
	if err := spec.validate(); err != nil {
		return nil, err
	}
	r, err := rasterize(ctx, faces, camera, width, height, true)
	if err != nil {
		return nil, err
	}
	bvh, err := makeStudioBVH(ctx, faces)
	if err != nil {
		return nil, err
	}
	s := studioLighting{raster: r, bvh: bvh, spec: spec}
	s.prepare(faces)
	return s.render(ctx)
}

type studioCoat struct {
	n     Vec
	code  uint16
	role  uint16
	floor bool
}

type studioEmitter struct {
	a, e, g, n       Vec
	cdf, areaOverPDF float64
}

type studioLighting struct {
	raster
	bvh    *studioBVH
	spec   MaterialSpec
	coats  []studioCoat
	colors [studioColorCount]Vec
	lights []studioEmitter
}

// Only actual glazed triangles emit daylight. Area and camera distance guide
// importance sampling. Even an unseen window can illuminate a visible wall.
func (s *studioLighting) prepare(faces []Face) {
	s.colors = studioColors(s.spec.StudioPalette)
	s.coats = make([]studioCoat, len(faces))
	total := 0.
	for i, f := range faces {
		part := s.spec.Components[f.ID]
		code, floor := studioFurnitureFinish(f, part, s.spec.FloorFinish)
		n := s.fromView(s.materials[i+1].normal)
		s.coats[i] = studioCoat{n: n, code: code, role: studioColorRole(code, part.Kind), floor: floor}
		if code != glazing || n == (Vec{}) {
			continue
		}
		e, g := subtract(f.B, f.A), subtract(f.C, f.A)
		v := cross(e, g)
		area := .5 * math.Sqrt(dot(v, v))
		center := studioPoint(studioPoint(f.A, e, 1./3), g, 1./3)
		d := subtract(center, s.eye)
		dist := math.Sqrt(dot(d, d))
		weight := area / (1 + dist*dist)
		// A pane is a thin closed slab. Favor the side facing this room;
		// visibility at each receiving point is still tested independently.
		if hit, _ := s.bvh.trace(s.eye, unit(d), dist-.0005, true); hit >= 0 {
			weight *= .12
		}
		total += weight
		s.lights = append(s.lights, studioEmitter{f.A, e, g, n, total, area / weight})
	}
	for i := range s.lights {
		s.lights[i].cdf /= total
		s.lights[i].areaOverPDF *= total
	}
}

func (s *studioLighting) coating(index int, p Vec) studioCoat {
	m := s.coats[index]
	if m.floor {
		m.code = s.spec.floorAt(p, m.code)
		m.role = m.code
	}
	return m
}

// A separate random stream for each pixel makes sampling independent of
// worker scheduling. Stratify across the light CDF and the cosine hemisphere.
type studioSeed uint32

func (u *studioSeed) next() float64 {
	*u = *u*1664525 + 1013904223
	x := uint32(*u)
	x = (x ^ (x >> 16)) * 0x7feb352d
	x = (x ^ (x >> 15)) * 0x846ca68b
	return float64(x^(x>>16)) * (1. / 4294967296)
}

func (s *studioLighting) window(p, n Vec, index, u, v float64) (Vec, float64) {
	lo, hi := 0, len(s.lights)-1
	for lo < hi {
		mid := (lo + hi) / 2
		if s.lights[mid].cdf < index {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	l := &s.lights[lo]
	r := math.Sqrt(u)
	target := studioPoint(studioPoint(l.a, l.e, r*(1-v)), l.g, r*v)
	d := subtract(target, p)
	sq := dot(d, d)
	if sq < 1e-8 || dot(n, d) <= 0 {
		return Vec{}, 0
	}
	dist := math.Sqrt(sq)
	d = times(d, 1/dist)
	if hit, _ := s.bvh.trace(p, d, dist-.0005, true); hit >= 0 {
		return Vec{}, 0
	}
	// Area-to-solid-angle conversion and Lambert's 1/pi factor.
	cosine := math.Abs(dot(l.n, d))
	energy := 5.4 * l.areaOverPDF * cosine * dot(d, n) / (math.Pi * sq)
	return d, energy
}

func studioRoughness(code uint16) float64 {
	switch code {
	case champagne:
		return .29
	case ceramic, quartz:
		return .32
	case stone, floorOak, charcoal:
		return .48
	case oak, flutedOak:
		return .58
	default:
		return .85
	}
}

// GGX microfacet response relative to a unit Lambertian BRDF. Champagne
// metal uses tinted specular reflectance, painted surfaces are dielectrics.
func studioGloss(n, view, light Vec, roughness, f0 float64) float64 {
	h := unit(studioPoint(view, light, 1))
	v, l := max(.001, dot(view, n)), max(.001, dot(light, n))
	nh := min(1, max(0, dot(n, h)))
	a2 := roughness * roughness * roughness * roughness
	den := nh*nh*(a2-1) + 1
	k := .5 * roughness * roughness
	mask := (v*(1-k) + k) * (l*(1-k) + k)
	f := 1 - max(0, dot(view, h))
	return (f0 + (1-f0)*f*f*f*f*f) * a2 / (4 * mask * den * den)
}

// Irradiance is filtered before applying the full-resolution material, so
// a grain pattern, board seam or brushed finish cannot blur into a shadow.
// Diffuse RGB, specular intensity and short-range visibility loss.
type studioIrradiance [5]float32

func (s *studioLighting) lighting(p, view Vec, size float64, m studioCoat, seed studioSeed) studioIrradiance {
	n := m.n
	if m.code == glazing {
		return studioIrradiance{}
	}
	surface, rough := studioMicrofinish(m.code, p, n, studioFootprint(size, n, view))
	p = studioPoint(p, n, .00025)
	f0 := .038
	if m.code == champagne {
		f0 = .68
	}
	var direct, specular float64
	if len(s.lights) > 0 {
		const count = 24
		offset, u, v := seed.next(), seed.next(), seed.next()
		for j := range count {
			u += .754877666
			v += .569840291
			u -= math.Floor(u)
			v -= math.Floor(v)
			d, w := s.window(p, n, (float64(j)+offset)/count, u, v)
			if w > 0 {
				direct += min(9, w) / count
				specular += min(6, w*studioGloss(surface, view, d, rough, f0)) / count
			}
		}
	}

	// Cosine-weighted diffuse paths estimate local occlusion, color bleed
	// and indirect daylight. A soft, warm interior fill stands in for light
	// beyond the first bounce, including enclosed rooms without glazing.
	tangent := unit(Vec{-n[1], n[0], 0})
	if tangent == (Vec{}) {
		tangent = Vec{1, 0, 0}
	}
	bitangent := cross(n, tangent)
	const count = 24
	var ambient Vec
	var contact float64
	rotation, radial := 2*math.Pi*seed.next(), seed.next()
	for j := range count {
		r2 := (float64(j) + radial) / count
		r := math.Sqrt(r2)
		y, x := math.Sincos(rotation + float64(j)*2.39996323)
		d := studioPoint(studioPoint(times(n, math.Sqrt(1-r2)), tangent, r*x), bitangent, r*y)
		index, dist := s.bvh.trace(p, d, 12, false)
		if index < 0 {
			fill := .47 + .155*d[2] + .065*d[0] - .045*d[1]
			ambient = studioPoint(ambient, Vec{1.025, 1, .963}, fill/count)
			continue
		}
		q := studioPoint(p, d, dist)
		bounce := s.coating(index, q)
		if bounce.code == glazing {
			continue // already sampled as an emitter
		}
		// Preserve the very short paths around a foot or a joint separately
		// from the broad indirect field. Both distances are in metres.
		local := max(0, 1-dist/.145)
		contact += local * local / count
		bn := bounce.n
		if dot(bn, d) > 0 {
			bn = times(bn, -1)
		}
		reflectance := s.colors[bounce.role]
		reach := dist / (dist + .24)
		fill := (.45 + .095*bn[2] + .05*bn[0] - .03*bn[1]) * (.22 + .78*reach)
		for k := range ambient {
			ambient[k] += (.085*reach + fill*reflectance[k]) / count
		}
		if len(s.lights) > 0 && j%4 == 1 {
			offset := studioPoint(q, bn, .00025)
			_, w := s.window(offset, bn, seed.next(), seed.next(), seed.next())
			ambient = studioPoint(ambient, reflectance, min(1.8, w)*(2./count))
		}
	}
	return studioIrradiance{float32(ambient[0] + .965*direct), float32(ambient[1] + direct),
		float32(ambient[2] + 1.05*direct), float32(specular), float32(contact)}
}

func (s *studioLighting) position(x, y float64, h hit) (Vec, Vec, float64) {
	z := float64(h.depth)
	size := 1 / s.focal
	if !s.ortho {
		size *= z
	}
	q := s.fromView(Vec{(x - float64(s.width)*.5) * size, (y - float64(s.height)*.5) * size, z})
	view := times(s.forward, -1)
	if !s.ortho {
		view = times(unit(q), -1)
	}
	return studioPoint(s.eye, q, 1), view, size
}

// Workers own disjoint output rows. Every filter pass observes the completed
// previous buffer, and all workers stop before the caller consumes the image.
func (s *studioLighting) rows(ctx context.Context, fn func(int)) error {
	workers := min(runtime.GOMAXPROCS(0), s.height, 16)
	var group sync.WaitGroup
	for start := range workers {
		group.Go(func() {
			for y := start; y < s.height && ctx.Err() == nil; y += workers {
				fn(y)
			}
		})
	}
	group.Wait()
	return ctx.Err()
}

func (s *studioLighting) render(ctx context.Context) (*image.RGBA, error) {
	light := make([]studioIrradiance, len(s.center))
	err := s.rows(ctx, func(y int) {
		for x := range s.width {
			i := y*s.width + x
			h := s.center[i]
			if h.triangle == 0 {
				continue
			}
			p, view, size := s.position(float64(x)+.5, float64(y)+.5, h)
			light[i] = s.lighting(p, view, size, s.coating(int(h.triangle)-1, p), studioSeed(i))
		}
	})
	if err != nil {
		return nil, err
	}
	scratch := make([]studioIrradiance, len(light))
	for _, step := range []int{1, 2, 4} {
		if err := s.rows(ctx, func(y int) { s.filter(y, step, light, scratch) }); err != nil {
			return nil, err
		}
		light, scratch = scratch, light
	}
	out := image.NewRGBA(image.Rect(0, 0, s.width, s.height))
	if err := s.rows(ctx, func(y int) { s.resolve(y, light, out) }); err != nil {
		return nil, err
	}
	return out, nil
}
