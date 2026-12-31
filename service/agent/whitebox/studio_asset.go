package whitebox

import "math"

// Bend the two broad upholstered faces towards the sitter. The seat defines
// front and back without using the viewing angle or a particular plan's axes.
func (m *furnitureMesh) paddedRail(b, seat furnitureBlock) {
	d := 1
	if b.span(0) < b.span(1) {
		d = 0
	}
	across := 1 - d
	sign := 1.
	if b.lo[d]+b.hi[d] > seat.lo[d]+seat.hi[d] {
		sign = -1
	}
	start := len(m.faces)
	m.loft(b, .22*b.span(d), 7, [][2]float64{
		{0, .92}, {.045, .97}, {.12, .995}, {.18, 1}, {.22, .99}, {.25, 1},
		{.77, 1}, {.8, .99}, {.83, 1}, {.93, .98}, {.98, .94}, {1, .91},
	})
	bow := min(.025, .28*b.span(d))
	for i := start; i < len(m.faces); i++ {
		f := &m.faces[i]
		for _, v := range [...]*Vec{&f.A, &f.B, &f.C} {
			u := 2*(v[across]-b.lo[across])/b.span(across) - 1
			q := (v[d] - .5*(b.lo[d]+b.hi[d])) / b.span(d)
			// Preserve the original envelope: rear centre and front tips
			// stay in the old backrest's depth range.
			v[d] += bow * (sign*(u*u-.5) - q)
		}
	}
}

// A recessed line separates the lower chamfer from the solid top. All
// changes stay below the flat face used to support accessories.
func (m *furnitureMesh) tableEdge(b furnitureBlock) {
	steps := 4
	if b.oval {
		steps = 15
	}
	m.edgeProfile(b, .038, steps, [][2]float64{
		{0, .019}, {.06, .014}, {.32, .003}, {.36, .002}, {.38, .005}, {.43, .005},
		{.45, .001}, {.5, 0}, {.88, 0}, {.96, .002}, {1, .006},
	})
}

func (m *furnitureMesh) mattress(b furnitureBlock) {
	m.edgeProfile(b, .07, 5, [][2]float64{
		{0, .034}, {.04, .014}, {.10, .004}, {.13, 0}, {.15, 0}, {.17, .005}, {.20, .003},
		{.80, .003}, {.83, .005}, {.85, 0}, {.87, 0}, {.90, .004}, {.96, .014}, {1, .034},
	})
}

// Each profile row specifies the fraction of height and the inset in metres.
func (m *furnitureMesh) edgeProfile(b furnitureBlock, radius float64, steps int, profile [][2]float64) {
	var prev []Vec
	for _, row := range profile {
		inset := min(row[1], .15*min(b.span(0), b.span(1)))
		z := b.lo[2] + b.span(2)*row[0]
		r := b.inset(inset, inset).ring(z, radius-inset, steps)
		if prev == nil {
			m.cap(r, b, b.lo[2], false)
		} else {
			m.join(prev, r)
		}
		prev = r
	}
	m.cap(prev, b, b.hi[2], true)
}

func tapBlock(z, h float64) bool {
	for _, deck := range [...]float64{tableTop, counterTop} {
		for _, span := range [...][2]float64{{.08, .215}, {.295, .033}, {.26, .035}} {
			if math.Abs(z-deck-span[0]) <= surfaceTolerance && math.Abs(h-span[1]) <= surfaceTolerance {
				return true
			}
		}
	}
	return false
}

// Differentiate the base flange, mixer body, flat spout and aerator within
// the three fixture blocks. Leave the existing rim and bowl untouched.
func (m *furnitureMesh) tapPart(b furnitureBlock) {
	switch {
	case b.span(2) > .12:
		b.oval = true
		m.loft(b, 0, 7, [][2]float64{
			{0, .94}, {.01, 1}, {.045, 1}, {.055, .94}, {.065, .86}, {.08, .84},
			{.80, .84}, {.81, .81}, {.825, .81}, {.835, .88}, {.97, .88}, {1, .84},
		})
	case math.Abs(b.span(2)-.035) < 1e-6:
		b.oval = true
		start := len(m.faces)
		m.loft(b, 0, 6, [][2]float64{{0, .81}, {.01, .86}, {.23, .86}, {.28, .8}, {.31, .94}, {.37, 1}, {.91, 1}, {1, .93}})
		for i := start; i < len(m.faces); i++ {
			f := &m.faces[i]
			if max(f.A[2], f.B[2], f.C[2]) == b.lo[2] {
				f.Tone = studioFinishTag + uint8(charcoal)
			}
		}
	default:
		m.rounded(b, .017, .006, 6)
	}
}
