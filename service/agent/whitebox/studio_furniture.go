package whitebox

import (
	"math"
	"slices"
)

// Refined geometry has one material per original block. Preserve it across
// tessellation: a pillow's lower half otherwise falls in the duvet's height
// band. Imported OBJ tones are 200 and the whitebox uses values above 150.
const studioFinishTag uint8 = 32

// IsWindowPane uses the material policy even when an OBJ round trip erased
// the original grayscale tone. Frame strips must remain opaque.
func IsWindowPane(f Face, c Finish) bool {
	code, _ := faceFinish(f, c, "")
	return c.Kind == "window" && code == glazing
}

func studioFurnitureFinish(f Face, c Finish, floor string) (uint16, bool) {
	if (furniturePriority(c.Kind) > 0 || c.Kind == "decoration") && f.Tone > studioFinishTag && int(f.Tone-studioFinishTag) < len(palette) {
		return uint16(f.Tone - studioFinishTag), false
	}
	return faceFinish(f, c, floor)
}

func furniturePriority(kind string) int {
	switch kind {
	case "bed", "basin", "sink", "sofa", "toilet":
		return 3
	case "table", "desk", "chair", "bench", "shower":
		return 2
	case "cabinet", "wardrobe", "fridge", "appliance", "counter", "island", "cooktop", "washer", "dryer":
		return 1
	}
	return 0
}

// RefineFurniture replaces recognized whitebox primitives inside their
// measured bounds. The input remains the authority for component identity,
// placement and visibility checks. Atomic fallback keeps the floor inside
// the rasterizer's triangle budget even for large furnishing schedules.
func RefineFurniture(faces []Face, spec MaterialSpec) ([]Face, int) {
	type group struct {
		start, end, priority int
		refined              []Face
	}
	var groups []group
	seen := map[int]int{}
	for i := 0; i < len(faces); {
		j := i + 1
		for j < len(faces) && faces[j].ID == faces[i].ID {
			j++
		}
		id := faces[i].ID
		seen[id]++
		groups = append(groups, group{start: i, end: j, priority: furniturePriority(spec.Components[id].Kind)})
		i = j
	}
	remaining, count := (1<<17)-len(faces), 0
	for priority := 3; priority > 0; priority-- {
		for k := range groups {
			g := &groups[k]
			id := faces[g.start].ID
			if g.priority != priority || seen[id] != 1 || remaining <= 0 {
				continue
			}
			refined := refineInstance(faces[g.start:g.end], spec.Components[id], remaining)
			if len(refined) > 0 {
				remaining -= len(refined) - (g.end - g.start)
				g.refined = refined
				count++
			}
		}
	}
	if count == 0 {
		return slices.Clone(faces), 0
	}
	out := make([]Face, 0, (1<<17)-remaining)
	for _, g := range groups {
		if g.refined != nil {
			out = append(out, g.refined...)
		} else {
			out = append(out, faces[g.start:g.end]...)
		}
	}
	return out, count
}

func refineInstance(ff []Face, c Finish, budget int) []Face {
	if ff[0].Tone > studioFinishTag && int(ff[0].Tone-studioFinishTag) < len(palette) {
		return nil
	}
	m := furnitureMesh{id: ff[0].ID}
	var seat furnitureBlock
	done := false
	for i := 0; i < len(ff); {
		b, ok := readFurnitureBlock(ff[i:], 12)
		n := 12
		if !ok {
			b, ok = readFurnitureBlock(ff[i:], 92)
			n = 92
		}
		if !ok {
			// Front-loading appliance drums have a horizontal axis. Keep
			// their original mesh rather than assuming an upright cylinder.
			if done && (c.Kind == "washer" || c.Kind == "dryer") {
				m.faces = append(m.faces, ff[i:]...)
				break
			}
			return nil
		}
		code, _ := faceFinish(Face{A: b.lo, B: b.hi, C: b.hi}, c, "")
		m.tone = studioFinishTag + uint8(code)
		if c.Kind == "chair" && b.lo[2] > 0 && b.hi[2] <= .46 && min(b.span(0), b.span(1)) > .20 {
			seat = b
		}
		if c.Kind == "chair" && b.lo[2] >= .68 && seat.span(0) > 0 && !b.oval {
			m.paddedRail(b, seat)
		} else if (c.Kind == "sink" || c.Kind == "basin") && !b.oval && math.Abs(b.span(2)-.015) < 1e-6 && m.vessel(b, ff[i:]) {
			n = 60
		} else {
			m.detailBlock(c, b)
		}
		i += n
		if len(m.faces)-i > budget {
			return nil
		}
		done = true
	}
	return m.faces
}

func (m *furnitureMesh) detailBlock(c Finish, b furnitureBlock) {
	z, h := b.lo[2], b.span(2)
	short := min(b.span(0), b.span(1))
	switch c.Kind {
	case "bed":
		switch {
		case z >= .49 && h > .09:
			m.cushion(b, true)
		case z >= .49:
			m.duvet(b)
		case z >= .28:
			m.mattress(b)
		case h > 1:
			m.rounded(b, .043, .022, 5)
		default:
			m.rounded(b, .024, .008, 3)
		}
		return
	case "bench", "chair", "sofa", "desk", "table":
		if z == 0 && h <= .71 && (!b.oval || short < .6) {
			// Use the existing post centre and floor contact. Thick round
			// pedestal bases have a wider footing than their neck.
			pedestal := b.oval
			b.oval = true
			if pedestal {
				m.loft(b, 0, 11, [][2]float64{{0, .96}, {.025, 1}, {.07, .96}, {.18, .79}, {.75, .68}, {.91, .77}, {.98, .94}, {1, .94}})
			} else {
				m.loft(b, 0, 3, [][2]float64{{0, .58}, {.025, .65}, {.88, .98}, {.975, 1}, {1, .97}})
			}
			return
		}
		if c.Kind == "table" || c.Kind == "desk" {
			m.tableEdge(b)
			return
		}
		if z >= .46 && short < .075 && h > .20 && c.Kind == "chair" && z < .68 {
			b.oval = true
			if c.FinishID == "chair_oak_linen" {
				m.tone = studioFinishTag + uint8(oak)
			}
			m.rounded(b, .03, .004, 3)
			return
		}
		m.cushion(b, false)
		return
	case "basin", "sink":
		// Match the three tap blocks relative to either supported deck.
		if !b.oval && short < .12 && tapBlock(z, h) {
			m.tapPart(b)
			return
		}
		if !b.oval && z > .15 && h > .4 {
			m.panels(b, 2, 2)
			return
		}
	case "counter", "island":
		if h > .40 {
			axis := 0
			if b.span(1) > b.span(0) {
				axis = 1
			}
			m.panels(b, axis, min(12, int(math.Ceil(b.span(axis)/.62))))
			return
		}
	case "shower":
		if h > .4 {
			b.oval = true
		}
	case "toilet":
		if b.oval && h > .20 {
			m.loft(b, 0, 11, [][2]float64{{0, .74}, {.03, .76}, {.15, .77}, {.4, .79}, {.57, .86}, {.75, .97}, {.9, 1}, {1, .995}})
			return
		}
		m.rounded(b, .04, .018, 9)
		return
	}
	if b.oval {
		m.rounded(b, .018, .004, 9)
		return
	}
	m.rounded(b, .012, .004, 2)
}

// A shallow inset backing closes the reveal so seams never become holes.
func (m *furnitureMesh) panels(b furnitureBlock, axis, n int) {
	if n < 2 || min(b.span(0), b.span(1), b.span(2)) < .05 {
		m.rounded(b, .01, .003, 2)
		return
	}
	core := b.inset(.008, .008)
	core.lo[2] += .008
	core.hi[2] -= .008
	m.rounded(core, .008, .002, 1)
	for i := range n {
		p := b
		if i > 0 {
			p.lo[axis] += b.span(axis)*float64(i)/float64(n) + .002
		}
		if i < n-1 {
			p.hi[axis] = b.lo[axis] + b.span(axis)*float64(i+1)/float64(n) - .002
		}
		m.rounded(p, .008, .0035, 2)
	}
}

// Replace the vessel's original base and four rim strips together. The inner
// opening, floor height, and faucet side are inferred from those exact strips.
func (m *furnitureMesh) vessel(b furnitureBlock, ff []Face) bool {
	if len(ff) < 60 {
		return false
	}
	inner := b
	top := b.hi[2]
	for i := 1; i <= 4; i++ {
		edge, ok := readFurnitureBlock(ff[12*i:], 12)
		if !ok || edge.lo[2] != b.hi[2] || i > 1 && edge.hi[2] != top {
			return false
		}
		top = edge.hi[2]
		for a := range 2 {
			if edge.lo[a] == b.lo[a] && edge.hi[a] < b.hi[a] {
				inner.lo[a] = max(inner.lo[a], edge.hi[a])
			}
			if edge.hi[a] == b.hi[a] && edge.lo[a] > b.lo[a] {
				inner.hi[a] = min(inner.hi[a], edge.lo[a])
			}
		}
	}
	if top-b.hi[2] < .02 || min(inner.span(0), inner.span(1)) < .05 {
		return false
	}
	for a := range 2 {
		if inner.lo[a]-b.lo[a] < .01 || b.hi[a]-inner.hi[a] < .01 {
			return false
		}
	}
	var previous []Vec
	for _, layer := range []struct {
		block       furnitureBlock
		inset, z, r float64
	}{
		{b, .009, b.lo[2], .025}, {b, .002, b.lo[2] + .003, .032}, {b, 0, b.lo[2] + .009, .034},
		{b, 0, top - .004, .034}, {b, .001, top - .001, .033}, {b, .004, top, .03},
		{inner, -.004, top, .036}, {inner, -.001, top - .001, .033}, {inner, 0, top - .004, .032},
		{inner, .006, b.hi[2] + .015, .033}, {inner, .012, b.hi[2] + .004, .034}, {inner, .022, b.hi[2], .038},
	} {
		r := layer.block.inset(layer.inset, layer.inset).ring(layer.z, layer.r, 7)
		if previous == nil {
			m.cap(r, b, layer.z, false)
		} else {
			m.join(previous, r)
		}
		previous = r
	}
	m.cap(previous, inner, b.hi[2], true)
	return true
}
