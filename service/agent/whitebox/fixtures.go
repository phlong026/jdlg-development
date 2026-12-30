package whitebox

import (
	"math"
	"slices"
)

const (
	tableTop   = .78
	counterTop = .89
)

// A sink can sit on a desk, a table or a raised counter. Ignore a coincident
// boundary. Use the largest supported footprint, with the higher deck on ties.
func supportHeight(f Part, furniture []Part) float64 {
	var largest int64
	var level float64
	for _, host := range furniture {
		var top float64
		switch host.Kind {
		case "desk", "table":
			top = tableTop
		case "island", "counter":
			top = counterTop
		default:
			continue
		}
		w := min(f.B[0], host.B[0]) - max(f.A[0], host.A[0])
		d := min(f.B[1], host.B[1]) - max(f.A[1], host.A[1])
		if w <= 0 || d <= 0 {
			continue
		}
		area := int64(w) * int64(d)
		if area > largest || area == largest && top > level {
			largest, level = area, top
		}
	}
	return level
}

// The footprints and backing walls come from the measured sheet. Vertical
// profiles are schematic, in metres, and never used as dimension evidence.
func (m *Mesh) fixture(f Part, p Plan) bool {
	a, b := metric(f.A, p.Scale), metric(f.B, p.Scale)
	pt := func(u, v float64) Vec {
		switch f.Back {
		case "b":
			u, v = 1-v, u
		case "c":
			u, v = 1-u, 1-v
		case "d":
			u, v = v, 1-u
		}
		return Vec{a[0] + (b[0]-a[0])*u, a[1] + (b[1]-a[1])*v, 0}
	}
	depth := b[1] - a[1]
	if f.Back == "b" || f.Back == "d" {
		depth = b[0] - a[0]
	}
	block := func(x, y, u, v, low, high float64, tone uint8) {
		m.strip(pt(x, y), pt(u, y), 0, (v-y)*depth, low, high, tone)
	}
	// Rounded solids for sanitary fittings and circular fronts. Axis points
	// toward the user for laundry appliances and upward for horizontal plates.
	oval := func(x, y, w, d, low, high float64, tone uint8, front bool) {
		vertex := func(i int, z float64) Vec {
			// Swapping depth with Z reflects the local coordinates. Reverse
			// the ring so both caps and the side remain outward in OBJ.
			if front {
				i = -i
			}
			t := math.Pi * float64(i) / 12
			u, v := x+w*math.Cos(t), y+d*math.Sin(t)
			if front {
				v, z = z, v
			}
			q := pt(u, v)
			q[2] = z
			return q
		}
		for i := 0; i < 24; i++ {
			m.quad(vertex(i, low), vertex(i+1, low), vertex(i+1, high), vertex(i, high), tone)
			if i > 0 && i < 23 {
				m.tri(vertex(0, high), vertex(i, high), vertex(i+1, high), tone)
				m.tri(vertex(0, low), vertex(i+1, low), vertex(i, low), tone)
			}
		}
	}
	legs := func(top float64) {
		for _, u := range []float64{.055, .87} {
			for _, v := range []float64{.07, .84} {
				block(u, v, u+.075, v+.09, 0, top, 193)
			}
		}
	}
	switch f.Kind {
	case "column", "partition":
		h := p.Height
		if f.Kind == "partition" {
			h = 2.1
		}
		block(0, 0, 1, 1, 0, h, 224)
	case "bed":
		block(.035, .01, .965, .97, 0, .28, 191)
		block(0, 0, 1, .055, 0, 1.12, 210)
		block(0, .055, 1, 1, .28, .49, 233)
		block(.01, .32, .99, 1, .49, .56, 227)
		for _, u := range []float64{.07, .535} {
			block(u, .085, u+.395, .28, .49, .60, 250)
		}
	case "desk", "table":
		if slices.Contains(p.round, f) {
			oval(.5, .5, .12, .12, 0, .71, 197, false)
			oval(.5, .5, .5, .5, .71, tableTop, 238, false)
			break
		}
		legs(.71)
		block(0, 0, 1, 1, .71, tableTop, 238)
	case "chair", "bench", "sofa":
		legs(.35)
		block(0, 0, 1, 1, .35, .46, 224)
		if f.Kind == "chair" {
			for _, u := range []float64{.055, .87} {
				block(u, .07, u+.075, .16, .46, .72, 197)
			}
			block(0, .02, 1, .14, .68, .88, 221)
		}
		if f.Kind == "sofa" {
			block(0, 0, 1, .12, .46, .88, 216)
			block(0, .12, .13, 1, .46, .64, 216)
			block(.87, .12, 1, 1, .46, .64, 216)
		}
	case "wardrobe", "cabinet", "fridge", "appliance":
		h := .68
		if f.Kind == "fridge" || f.Kind == "appliance" {
			h = 1.94
		}
		if f.Kind == "wardrobe" {
			h = math.Min(2.36, p.Height-.08)
		}
		block(.02, .01, .98, .91, 0, .09, 178)
		block(0, 0, 1, .958, .09, h, 215)
		width := math.Hypot(pt(1, 0)[0]-pt(0, 0)[0], pt(1, 0)[1]-pt(0, 0)[1])
		count := math.Min(14, math.Ceil(width/.62))
		for i := 0.; i < count; i++ {
			left, right := (i+.009)/count, (i+.991)/count
			if f.Kind == "cabinet" {
				block(left, .958, right, 1, .1, h-.178, 226)
				block(left, .958, right, 1, h-.165, h-.01, 232)
			} else {
				block(left, .958, right, 1, .1, h-.01, 226)
			}
		}
	case "island", "counter":
		block(.035, .025, .965, .975, 0, .10, 184)
		block(.01, .01, .99, .99, .10, .84, 212)
		block(0, 0, 1, 1, .84, counterTop, 242)
	case "basin", "sink":
		top := supportHeight(f, p.Furniture)
		if top == 0 {
			top = counterTop
			if f.Kind == "basin" {
				block(.025, .01, .975, .98, .23, .84, 220)
			} else {
				legs(.84)
			}
			block(0, 0, 1, 1, .84, top, 235)
		}
		// Vessel bowl with four raised sides, an open recess and a tap.
		// Leave the independently measured supporting slab intact.
		block(.055, .018, .945, .96, top, top+.015, 221)
		block(.055, .018, .945, .21, top+.015, top+.08, 245)
		block(.055, .885, .945, .96, top+.015, top+.08, 245)
		for _, u := range []float64{.055, .875} {
			block(u, .21, u+.07, .885, top+.015, top+.08, 245)
		}
		oval(.5, .55, .042, .053, top+.015, top+.019, 168, false)
		block(.474, .04, .526, .12, top+.08, top+.295, 166)
		block(.474, .04, .526, .385, top+.295, top+.328, 182)
		block(.474, .318, .526, .385, top+.26, top+.295, 166)
	case "cooktop":
		block(0, 0, 1, 1, .89, .92, 171)
		for _, u := range []float64{.24, .76} {
			oval(u, .5, .18, .3, .92, .935, 210, false)
		}
	case "toilet":
		block(.09, 0, .91, .26, 0, .78, 239)
		oval(.5, .56, .365, .38, 0, .337, 216, false)
		oval(.5, .605, .49, .395, .337, .414, 245, false)
		oval(.5, .62, .33, .31, .414, .416, 179, false)
	case "shower":
		block(0, 0, 1, 1, 0, .025, 204)
		block(.488, .023, .512, .047, .86, 2.02, 157)
		block(.487, .024, .513, .28, 2, 2.03, 165)
		oval(.5, .28, .117, .11, 1.96, 2, 175, false)
		block(.40, .015, .60, .072, .94, 1.02, 180)
	case "tub", "bathtub":
		block(0, 0, 1, 1, 0, .53, 241)
		oval(.5, .5, .42, .43, .53, .535, 189, false)
	case "washer", "dryer":
		h := 0.
		if f.Kind == "dryer" && slices.ContainsFunc(p.Furniture, func(x Part) bool { return x.Kind == "washer" && x.A == f.A && x.B == f.B }) {
			h = .86
		}
		block(.01, .012, .99, .96, h, h+.855, 232)
		block(.015, .96, .985, .979, h+.69, h+.83, 203)
		oval(.5, h+.393, .374, .226, .96, .985, 178, true)
		oval(.5, h+.393, .30, .184, .985, 1, 211, true)
	case "elliptical":
		// The open centre between the two linked pedals distinguishes this
		// profile from the continuous running deck of a treadmill.
		for _, v := range []float64{.075, .89} {
			block(.035, v, .965, v+.065, 0, .075, 188)
		}
		block(.415, .09, .585, .94, .075, .18, 215)
		block(.465, .19, .535, .245, .18, 1.30, 184)
		block(.28, .145, .72, .26, 1.30, 1.43, 209)
		block(.12, .19, .88, .245, .86, .92, 184)
		for i, u := range []float64{.19, .81} {
			v, h := .42+float64(i)*.12, .25+float64(i)*.08
			block(u-.035, .215, u+.035, .26, h-.07, 1.44, 187)
			block(u-.047, .20, u+.047, .275, 1.22, 1.51, 156)
			block(u-.035, .215, u+.035, .83, h-.07, h, 196)
			block(u-.125, v, u+.125, v+.22, h, h+.044, 163)
		}
		block(.28, .705, .72, .875, .18, .497, 215)
		block(.16, .765, .84, .812, .286, .335, 185)
	case "treadmill":
		block(.04, 0, .96, 1, 0, .14, 206)
		block(.14, .12, .86, .985, .14, .16, 166)
		for _, u := range []float64{.05, .87} {
			block(u, .17, u+.08, .22, .14, 1.14, 177)
			block(u, .15, u+.08, .44, 1.04, 1.09, 186)
		}
		block(.03, .12, .97, .255, 1.14, 1.29, 200)
	default:
		return false
	}
	return true
}
