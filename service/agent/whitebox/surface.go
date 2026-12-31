package whitebox

import "math"

// SurfaceEvidence partitions the visible centre rays of one component.
// Framing is computed on its entire mesh, independently of occlusion.
type SurfaceEvidence struct {
	Parts       map[string]int `json:"parts"`
	NearClipped bool           `json:"near_clipped"`
	InFrame     float64        `json:"in_frame"`
}

// Whitebox OBJ positions are rounded to six decimal places in metres.
const surfaceTolerance = 2e-6

// SurfaceParts labels every triangle of one physical component. The full
// mesh is required so an occluded front cannot turn a side into a panel.
func SurfaceParts(c Part, faces []Face, scale float64) []string {
	parts := make([]string, len(faces))
	for i := range parts {
		parts[i] = "other"
	}
	switch c.Kind {
	case "cabinet", "wardrobe", "fridge", "appliance":
		cabinetParts(c.Back, faces, parts)
	case "door", "window":
		openingParts(c, faces, parts, scale)
	}
	return parts
}

func cabinetParts(back string, faces []Face, parts []string) {
	// The backing edge defines the local depth axis (whitebox.fixture).
	axis, sign := 1, 1.
	switch back {
	case "a":
	case "b":
		axis, sign = 0, -1
	case "c":
		sign = -1
	case "d":
		axis = 0
	default:
		return
	}
	far, near := math.Inf(-1), math.Inf(1)
	top, bottom := math.Inf(-1), math.Inf(1)
	for _, f := range faces {
		for _, v := range [...]Vec{f.A, f.B, f.C} {
			far, near = max(far, sign*v[axis]), min(near, sign*v[axis])
			top, bottom = max(top, v[2]), min(bottom, v[2])
		}
	}
	if far-near <= surfaceTolerance || top-bottom <= surfaceTolerance {
		return
	}
	for i, f := range faces {
		a, b, d := f.A, f.B, f.C
		switch {
		case a[2] == b[2] && b[2] == d[2]:
			if a[2] == top {
				parts[i] = "top"
			}
			if a[2] == bottom {
				parts[i] = "bottom"
			}
		case a[1-axis] == b[1-axis] && b[1-axis] == d[1-axis]:
			parts[i] = "side"
		case a[axis] == b[axis] && b[axis] == d[axis]:
			// A recessed plinth or gap behind the panels is not a front.
			if sign*a[axis] == far {
				parts[i] = "front"
			}
			if sign*a[axis] == near {
				parts[i] = "back"
			}
		}
	}
}

func openingParts(c Part, faces []Face, parts []string, scale float64) {
	ax, ay := float64(c.A[0])*scale, float64(c.A[1])*scale
	dx, dy := float64(c.B[0])*scale-ax, float64(c.B[1])*scale-ay
	length := math.Hypot(dx, dy)
	if length <= surfaceTolerance {
		return
	}
	// The whitebox exports the frame as separate closed strips with repeated
	// OBJ vertices. Group by coincident position rather than triangle order.
	// A welded, unfamiliar or incomplete frame remains unclassified.
	at := map[Vec][]int{}
	bottom, top := math.Inf(1), math.Inf(-1)
	for i, f := range faces {
		for _, v := range [...]Vec{f.A, f.B, f.C} {
			at[v] = append(at[v], i)
			bottom, top = min(bottom, v[2]), max(top, v[2])
		}
	}
	if top-bottom <= surfaceTolerance {
		return
	}
	visited := make([]bool, len(faces))
	for i := range faces {
		if visited[i] {
			continue
		}
		visited[i] = true
		strip := []int{i}
		left, right, low, high := math.Inf(1), math.Inf(-1), top, bottom
		for j := 0; j < len(strip); j++ {
			f := faces[strip[j]]
			for _, v := range [...]Vec{f.A, f.B, f.C} {
				u := ((v[0]-ax)*dx + (v[1]-ay)*dy) / length
				left, right = min(left, u), max(right, u)
				low, high = min(low, v[2]), max(high, v[2])
				for _, idx := range at[v] {
					if !visited[idx] {
						visited[idx] = true
						strip = append(strip, idx)
					}
				}
				delete(at, v)
			}
		}
		start, end := math.Abs(left) <= surfaceTolerance, math.Abs(right-length) <= surfaceTolerance
		fullHeight := low == bottom && high == top
		part := "other"
		switch {
		case start && fullHeight && right < length/2:
			part = "jamb_a"
		case end && fullHeight && left > length/2:
			part = "jamb_b"
		case start && end && high == top && low > (top+bottom)/2:
			part = "header"
		case c.Kind == "window" && start && end && low == bottom && high < (top+bottom)/2:
			part = "bottom"
		}
		for _, idx := range strip {
			parts[idx] = part
		}
	}
}
