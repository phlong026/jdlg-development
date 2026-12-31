package whitebox

import "math"

// Tangent axes stay attached to the same world plane in every camera.
func studioFinishAxes(n Vec) (int, int) {
	if math.Abs(n[2]) >= .7 {
		return 0, 1
	}
	if math.Abs(n[0]) > math.Abs(n[1]) {
		return 1, 2
	}
	return 0, 2
}

// A grazing pixel covers a longer patch of the receiving surface.
func studioFootprint(size float64, n, view Vec) float64 {
	return size / max(.15, math.Abs(dot(n, view)))
}

// Fade a band before its shortest period drops below two pixels.
func studioBand(fp, period float64) float64 {
	t := max(0, min(1, 2-4*fp/period))
	return t * t * (3 - 2*t)
}

// Perturb the BRDF only. Silhouettes, ray offsets and visibility continue
// to use the original mesh. Dimensions are metres, slopes are dimensionless.
func studioMicrofinish(code uint16, p, n Vec, fp float64) (Vec, float64) {
	rough := studioRoughness(code)
	broad := studioBand(fp, .032)
	if broad == 0 {
		return n, rough
	}
	i, j := studioFinishAxes(n)
	u, v := p[i], p[j]
	fine := studioBand(fp, .006)
	var du, dv, dr float64
	switch code {
	case oak, flutedOak, floorOak:
		if code != floorOak {
			u, v = v, u
			i, j = j, i
		}
		ring := grain(u*4, v*72)
		fibre := fine * grain(u*17, v*360)
		du = .012 * ring
		dv = .055*ring + .08*fibre
		dr = .13*ring + .11*fibre
	case linen, blueLinen:
		warp := grain(u*79, v*16) + fine*grain(u*418, v*32)
		weft := grain(u*19, v*81) + fine*grain(u*29, v*426)
		du, dv, dr = .085*warp, .085*weft, .07*(warp+weft)
	case stone, quartz, ceramic:
		scale := 1.
		if code == quartz {
			scale = .58
		}
		if code == ceramic {
			scale = .25
		}
		a := grain(u*43, v*57) + fine*grain(u*285, v*285)
		b := grain(v*39, u*60)
		du, dv, dr = scale*.025*a, scale*.024*b, scale*(.1*a+.045*b)
	case champagne:
		brush := grain(u*7, v*78) + fine*grain(u*13, v*460)
		du, dv, dr = .006*brush, .047*brush, .15*brush
	default:
		return n, rough
	}
	var slope Vec
	slope[i], slope[j] = du, dv
	// Project onto sloping facets and preserve handedness on reversed faces.
	slope = studioPoint(slope, n, -dot(slope, n))
	return unit(studioPoint(n, slope, math.Copysign(broad, n[3-i-j]))), rough + broad*dr
}
