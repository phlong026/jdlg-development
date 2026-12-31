package whitebox

import "math"

// Diffuse reflectance in linear RGB. Avoid baking a camera direction or a
// lighting gradient into these swatches. Metal and glass carry a tint here.
var studioSwatches = [...]Vec{
	neutral: {.55, .53, .50}, ivory: {.81, .77, .69}, oak: {.59, .394, .229},
	floorOak: {.64, .461, .291}, stone: {.69, .59, .48}, quartz: {.83, .77, .675},
	ceramic: {.88, .865, .83}, champagne: {.53, .361, .202}, linen: {.74, .66, .53},
	blueLinen: {.29, .414, .508}, glazing: {.79, .875, .94}, charcoal: {.055, .058, .064},
	flutedOak: {.49, .314, .167},
}

// studioAlbedo samples the finish in metres on the dominant surface plane.
// Reduce grain finer than the pixel footprint, preserving broad variations.
func studioAlbedo(code uint16, p, n Vec, footprint float64) Vec {
	return studioTintedAlbedo(code, p, n, footprint, studioSwatches[code])
}

func studioTintedAlbedo(code uint16, p, n Vec, footprint float64, a Vec) Vec {
	i, j := studioFinishAxes(n)
	u, v := p[i], p[j]
	fp := max(footprint, .0001)
	fine := studioBand(fp, .005)
	medium := studioBand(fp, .019)
	value := 1.0
	switch code {
	case oak, flutedOak, floorOak:
		if code == floorOak {
			row := math.Floor(v / .165)
			u += .417 * row
			board := math.Floor(u / 1.18)
			value += .135*grain(row, board) - .235*(jointShade(v, .165, fp)+jointShade(u, 1.18, fp))
			v += .311 * board
		} else {
			u, v = v, u
			if code == flutedOak {
				value -= .36 * jointShade(v, .033, fp)
			}
		}
		// Wavy annual rings and longitudinal fibres in the same world frame.
		g := v + .018*grain(u*1.2, v*6) + .005*grain(u*4, v*17)
		value += .16*grain(1.8*u, g*38) + medium*(.115*grain(u*5, g*135)+.048*grain(u*13, g*91))
		value += fine * (.12*grain(u*15, g*540) + .031*math.Sin(g*950+4*grain(7*u, 73*g)))
	case stone, quartz:
		vein := v + .22*u + .11*grain(3*u, 3*v) + .025*grain(11*u, 11*v)
		value += .044*grain(4*u, 4*v) + .033*grain(u*25, v*25) + fine*.049*grain(u*250, v*250)
		if code == stone {
			value -= .19 * (jointShade(u, .9, fp) + jointShade(v, .6, fp))
			value -= .07 * math.Exp(-math.Abs(math.Remainder(vein, .41))*110)
			value += .05 * medium * grain(u*17, vein*133)
		}
	case ceramic:
		value += .018*grain(u*14, v*14) + .014*medium*grain(u*84, v*84)
	case linen, blueLinen:
		value += .058*grain(u*12, v*12) + medium*(.088*grain(u*103, v*19)+.08*grain(u*23, v*92))
		value += fine*.175*grain(u*455, v*455) + studioBand(fp, .00216)*.03*math.Sin(u*2900)*math.Sin(v*2900)
	case champagne:
		value += .069*medium*grain(u*7, v*78) + .09*fine*grain(u*13, v*460)
	case ivory:
		value += .027*grain(u*24, v*24) + .034*fine*grain(u*447, v*447)
	}
	for i := range a {
		a[i] = max(.002, min(.98, a[i]*value))
	}
	return a
}
