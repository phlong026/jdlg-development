package whitebox

import (
	"image/color"
	"math"
)

// Stable, continuously interpolated value noise in sheet coordinates.
func grain(x, y float64) float64 {
	i, j := math.Floor(x), math.Floor(y)
	u, v := x-i, y-j
	u, v = u*u*(3-2*u), v*v*(3-2*v)
	hash := func(a, b int64) float64 {
		n := uint32(a)*0x8da6b343 ^ uint32(b)*0xd8163841
		n = (n ^ (n >> 16)) * 0x7feb352d
		n = (n ^ (n >> 15)) * 0x846ca68b
		return float64(n^(n>>16))/4294967295 - .5
	}
	a, b := int64(i), int64(j)
	return (1-v)*((1-u)*hash(a, b)+u*hash(a+1, b)) + v*((1-u)*hash(a, b+1)+u*hash(a+1, b+1))
}

func jointShade(x, period, footprint float64) float64 {
	d := math.Abs(math.Remainder(x, period))
	return max(0, 1-d/max(.0018, footprint)) * min(1, .0018/footprint)
}

func texture(code uint16, p, n Vec, shade, footprint float64) color.RGBA {
	u, v := p[0], p[1]
	if math.Abs(n[2]) < .7 {
		v = p[2]
		if math.Abs(n[0]) > math.Abs(n[1]) {
			u = p[1]
		}
	}
	light := (.84 + .14*n[2] + .10*n[0] - .065*n[1] + .05*min(1, max(0, p[2]/2.8))) * shade
	fine := min(1, .005/footprint)
	switch code {
	case oak, floorOak, flutedOak:
		if code == floorOak {
			row := math.Floor(v / .165)
			u += .417 * row
			light += .09*grain(row, 12) - .17*(jointShade(v, .165, footprint)+jointShade(u, 1.18, footprint))
		} else {
			u, v = v, u
			if code == flutedOak {
				light -= .24 * jointShade(v, .033, footprint)
			}
		}
		g := v + .013*grain(1.8*u, 4*v) + .004*grain(6*u, 12*v)
		light += .09*grain(u*1.5, g*39) + .08*grain(u*5, g*130) + .065*fine*grain(u*12, g*540)
	case stone, quartz:
		g := grain(4*u, 4*v)
		light += .035*g + .025*grain(26*u, 26*v) + .036*fine*grain(215*u, 215*v)
		if code == stone {
			light -= .12 * (jointShade(u, .9, footprint) + jointShade(v, .6, footprint))
			light -= .025 * math.Exp(-math.Abs(.55*math.Sin(9*u+2*v)+g)*15)
		}
	case linen, blueLinen:
		light += .08*fine*grain(400*u, 400*v) + .047*grain(17*u, 17*v)
	case champagne:
		light += .10 + .13*math.Sin(13*u+1.1*v) + .055*grain(u*14, v*220)
	case glazing:
		light = .97 + .045*min(1, max(0, p[2]-1))
	default:
		light += .017 * fine * grain(u*220, v*220)
	}
	rgb := palette[code].rgb
	channel := func(c float64) uint8 { return uint8(math.Round(max(0, min(255, c*light)))) }
	return color.RGBA{channel(rgb[0]), channel(rgb[1]), channel(rgb[2]), 255}
}
