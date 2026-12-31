package whitebox

import "math"

// These profiles add joinery or upholstery to the actual posed host. Their
// proportions are local to its measured envelope. No plans, instance numbers,
// camera coordinates or product names are embedded in the renderer.
func (m *furnitureMesh) catalogDetails(profile string) {
	block := func(code uint16, lo, hi Vec, radius float64) {
		m.tone = studioFinishTag + uint8(code)
		m.rounded(furnitureBlock{lo: lo, hi: hi}, radius, .003, 2)
	}
	ring := func(code uint16, lo, hi Vec) {
		m.tone = studioFinishTag + uint8(code)
		m.rounded(furnitureBlock{lo: lo, hi: hi, oval: true}, .02, .003, 7)
	}
	switch profile {
	case "fridge":
		// An inset vertical finger pull sits behind the door plane. The shafts
		// of adjacent appliances are per-instance, never shared across panels.
		block(charcoal, Vec{.02, .01, 0}, Vec{.98, .91, .047}, .009)
		block(oak, Vec{0, 0, .047}, Vec{1, .958, 1}, .009)
		block(charcoal, Vec{.012, .958, .054}, Vec{.105, .968, .994}, .004)
		block(oak, Vec{.009, .958, .052}, Vec{.044, 1, .995}, .005)
		block(oak, Vec{.089, .958, .052}, Vec{.991, 1, .995}, .006)
		block(champagne, Vec{.077, .966, .055}, Vec{.089, .996, .993}, .004)
	case "round_table":
		// Turned collar under the solid top and a narrow plinth ferrule.
		ring(oak, Vec{.335, .335, .874}, Vec{.665, .665, .913})
		ring(champagne, Vec{.379, .379, .018}, Vec{.621, .621, .034})
	case "desk", "rectangular_table":
		m.apron(.849, .913)
		// A recessed ruler-thin metal edge between the apron and the slab.
		for _, y := range []float64{.086, .894} {
			block(champagne, Vec{.121, y, .889}, Vec{.879, y + .014, .900}, .004)
		}
	case "dining_chair":
		m.apron(.342, .401)
		// Metal shoes follow the actual four turned legs at their floor contacts.
		for _, x := range []float64{.0925, .9075} {
			for _, y := range []float64{.115, .885} {
				ring(champagne, Vec{x - .026, y - .031, .008}, Vec{x + .026, y + .031, .043})
			}
		}
	case "bench":
		m.apron(.665, .764)
	case "lounge_chair":
		ring(champagne, Vec{.16, .16, .064}, Vec{.84, .84, .088})
		ring(oak, Vec{.185, .185, .15}, Vec{.815, .815, .196})
	case "ottoman":
		block(champagne, Vec{.081, .081, .147}, Vec{.919, .919, .172}, .15)
	case "bed":
		// Two shallow rounded upholstered inserts abut the headboard. Their
		// front remains behind the existing pillow envelope (Y starts at .085).
		for _, x := range []float64{.027, .503} {
			block(linen, Vec{x, .052, .448}, Vec{x + .47, .082, .965}, .014)
		}
		block(champagne, Vec{.497, .055, .452}, Vec{.503, .061, .96}, .002)
		m.footThrow()
	case "sofa":
		m.apron(.315, .40)
		for _, x := range []float64{.135, .503} {
			b := furnitureBlock{lo: Vec{x, .115, .52}, hi: Vec{x + .362, .309, .945}}
			m.tone = studioFinishTag + uint8(linen)
			m.cushion(b, false)
		}
	}
}

// A closed woven throw drapes over the duvet's rolled sides. The lower
// surface beds into the cover, with soft ridges and a turned-back hem.
func (m *furnitureMesh) footThrow() {
	m.tone = studioFinishTag + uint8(linen)
	var prev []Vec
	const columns = 32
	for i := 0; i <= columns; i++ {
		u := float64(i) / columns
		roll := .032 * math.Pow(2*u-1, 8)
		x := .012 + .976*u
		section := make([]Vec, 0, 16)
		for _, point := range [][2]float64{
			{0, .49}, {.002, .503}, {.023, .511}, {.065, .514}, {.12, .512},
			{.17, .507}, {.34, .506}, {.5, .509}, {.69, .506}, {.84, .505},
			{.94, .503}, {.992, .50}, {1, .49}, {.98, .484}, {.09, .484}, {.012, .485},
		} {
			v := point[0]
			wave := .0045*math.Sin(31*u+2*v) + .002*math.Cos(53*u-3*v)
			y := .723 + .232*v + .006*math.Sin(16*u+v)
			section = append(section, Vec{x, y, point[1] + wave - roll})
		}
		if i > 0 {
			m.join(prev, section)
		}
		if i == 0 || i == columns {
			center := Vec{x, .83, .494 - roll + .0045*math.Sin(31*u+1) + .002*math.Cos(53*u-1.5)}
			for j, a := range section {
				b := section[(j+1)%len(section)]
				if i == columns {
					a, b = b, a
				}
				m.tri(a, b, center)
			}
		}
		prev = section
	}
}

// Four mortised stretchers meet the original leg centers and the underside
// of the seat or desk top. Keep a clear span between them for the sitter.
func (m *furnitureMesh) apron(z0, z1 float64) {
	m.tone = studioFinishTag + uint8(oak)
	for _, y := range []float64{.115, .885} {
		m.rounded(furnitureBlock{lo: Vec{.10, y - .018, z0}, hi: Vec{.90, y + .018, z1}}, .006, .002, 1)
	}
	for _, x := range []float64{.0925, .9075} {
		m.rounded(furnitureBlock{lo: Vec{x - .014, .12, z0}, hi: Vec{x + .014, .88, z1}}, .006, .002, 1)
	}
}
