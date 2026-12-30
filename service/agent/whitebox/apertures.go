package whitebox

import (
	"fmt"
	"slices"
)

// Resolve a shared aperture before splitting its flanking walls. Retain the
// two source readings in the input and report any clipped range. The opening
// never extends past either survey, even when the jitter is within tolerance.
func reconcileApertures(edges []edge, rooms []string, s float64) ([]edge, []string) {
	// The same limit is enforced by fragments. Do not attempt a quadratic
	// pairing pass on data the next stage will reject.
	if len(edges) > 2048 {
		return edges, nil
	}
	partner := candidates(edges, s)
	out := slices.Clone(edges)
	var warnings []string
	for i, a := range edges {
		if a.axis < 0 || (a.Kind != "door" && a.Kind != "window") {
			continue
		}
		j := partner[i]
		if j < 0 || partner[j] != i {
			for _, b := range edges {
				if !facesOpening(a, b, s) {
					continue
				}
				out[i].unpaired = true
				warnings = append(warnings, fmt.Sprintf("%s %s %v-%v: conflicting opposite %s %s %v-%v", rooms[a.room], a.Kind, a.A, a.B, rooms[b.room], b.Kind, b.A, b.B))
				break
			}
			continue
		}
		if j < i {
			continue
		}
		b := edges[j]
		lo, hi := max(a.low, b.low), min(a.high, b.high)
		x, y := a.interval(lo, hi), b.interval(lo, hi)
		label := fmt.Sprintf("%s %s %v-%v / %s %v-%v", rooms[a.room], a.Kind, a.A, a.B, rooms[b.room], b.A, b.B)
		// An apparently unique match can still cross a third room's wall.
		// Never convert a blocked or unrenderable overlap into a shared link.
		obstructed := slices.ContainsFunc(edges, func(c edge) bool {
			return c.room != a.room && c.room != b.room && (facesOpening(x, c, s) || facesOpening(y, c, s))
		})
		if float64(hi-lo)*s < .065 || obstructed {
			out[i].unpaired, out[j].unpaired = true, true
			warnings = append(warnings, label+": conflicting or too narrow shared opening")
			continue
		}
		if x == a && y == b {
			continue
		}
		warnings = append(warnings, fmt.Sprintf("%s: trimmed to shared interval %d..%d", label, lo, hi))
		out[i], out[j] = x, y
		for _, e := range []edge{a, b} {
			e.Kind = "wall"
			if e.low < lo {
				out = append(out, e.interval(e.low, lo))
			}
			if e.high > hi {
				out = append(out, e.interval(hi, e.high))
			}
		}
	}
	return out, warnings
}

// Apply the same depth and overlap tests as pair, but ignore endpoint drift
// and opposite kind to catch a blank wall, wrong type or displaced jamb.
func facesOpening(a, b edge, s float64) bool {
	if a.room == b.room || a.axis != b.axis || a.sign == b.sign || max(a.low, b.low) >= min(a.high, b.high) {
		return false
	}
	if b.Kind != "wall" && b.Kind != "door" && b.Kind != "window" {
		return false
	}
	b.Kind, b.low, b.high = a.Kind, a.low, a.high
	return a.pair(b, s)
}
