package main

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"strconv"
	"strings"
)

// A diagnostic correction never moves the silhouette, creates a missing
// object, or treats a contour match as evidence of a component's identity.
type alignment struct {
	Method         string       `json:"method"`
	Changed        bool         `json:"changed"`
	OutsideChanged int          `json:"outside_changed"`
	Details        []assessment `json:"details"`
	Before         float64      `json:"before"`
	After          float64      `json:"after"`
}

type assessment struct {
	Index           int     `json:"index"`
	Reason          string  `json:"reason"`
	Offset          [2]int  `json:"observed_offset_grid"`
	Boundary        float64 `json:"boundary"`
	FineBoundary    float64 `json:"fine_boundary"`
	ShiftedBoundary float64 `json:"shifted_boundary"`
	Fit             int     `json:"fit_samples"`
	Held            int     `json:"held_samples"`
	FitBefore       float64 `json:"fit_before"`
	FitAfter        float64 `json:"fit_predicted"`
	HeldBefore      float64 `json:"held_before"`
	HeldAfter       float64 `json:"held_after"`
	ChangedPixels   int     `json:"changed_pixels"`
}

func allowedIDs(raw string) ([]int, error) {
	if raw == "" {
		return []int{}, nil
	}
	var result []int
	seen := map[int]bool{}
	for _, f := range strings.Split(raw, ",") {
		id, err := strconv.Atoi(f)
		if err != nil || id < 1 || id > 65535 || strconv.Itoa(id) != f || seen[id] || len(result) >= 64 {
			return nil, errors.New("expected up to 64 distinct nonzero 16-bit IDs")
		}
		seen[id] = true
		result = append(result, id)
	}
	return result, nil
}

// Distances to the nearest different ID under eight-neighbour motion.
// This includes holes from foreground occluders, even those smaller than
// a cell on the contour grid. The outer frame is always protected.
func inward(ids *image.Gray16, size image.Point, id int) ([]uint8, bool) {
	w, h := size.X, size.Y
	im := ids.Bounds().Size()
	d := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		sy := (2*y + 1) * im.Y / (2 * h)
		for x := 0; x < w; x++ {
			sx := (2*x + 1) * im.X / (2 * w)
			if int(ids.Gray16At(sx, sy).Y) != id {
				continue
			}
			if x == 0 || x == w-1 || y == 0 || y == h-1 {
				return nil, true
			}
			d[y*w+x] = 1
		}
	}
	measureMargin(d, w)
	return d, false
}

// Compute on the actual output lattice after intersecting permissions,
// so its boundary feather cannot jump when input resolutions differ.
func measureMargin(d []uint8, w int) {
	for p := w + 1; p < len(d)-w-1; p++ {
		if d[p] != 0 {
			d[p] = min(254, d[p-1], d[p-w-1], d[p-w], d[p-w+1]) + 1
		}
	}
	for p := len(d) - w - 2; p > w; p-- {
		if d[p] != 0 {
			d[p] = min(d[p], min(254, d[p+1], d[p+w-1], d[p+w], d[p+w+1])+1)
		}
	}
}

func touchesFrame(ids *image.Gray16, id int) bool {
	w, h := ids.Bounds().Dx(), ids.Bounds().Dy()
	for x := range w {
		if int(ids.Gray16At(x, 0).Y) == id || int(ids.Gray16At(x, h-1).Y) == id {
			return true
		}
	}
	for y := range h {
		if int(ids.Gray16At(0, y).Y) == id || int(ids.Gray16At(w-1, y).Y) == id {
			return true
		}
	}
	return false
}

func edgeMap(lines []sample, h int) []uint16 {
	m := make([]uint16, width*h)
	for _, s := range lines {
		m[s.at] |= directions(s.bin)
	}
	return m
}

// Independent 16x16 spatial tiles are held out from offset fitting.
// The existing six-cell hit tolerance is too wide to locate a small
// internal shift. Use distances to a compatible edge within two cells.
func interior(ref []sample, d []uint8) (fit, held []sample) {
	for _, s := range ref {
		if d[s.at] < 10 {
			continue
		}
		if (s.at%width/16+s.at/width/16)%2 == 0 {
			fit = append(fit, s)
		} else {
			held = append(held, s)
		}
	}
	return fit, held
}

func nearby(edges []uint16, points []sample, dx, dy int) float64 {
	score := 0.
	for _, p := range points {
		x, y := p.at%width+dx, p.at/width+dy
		if x < 2 || x >= width-2 || y < 2 || y >= len(edges)/width-2 {
			continue
		}
		at := y*width + x
		best := 0.
		for v := -2; v <= 2; v++ {
			for u := -2; u <= 2; u++ {
				if edges[at+v*width+u]&(1<<p.bin) != 0 {
					best = max(best, 1-float64(u*u+v*v)/5)
				}
			}
		}
		score += best
	}
	return score / float64(len(points))
}

// Fit a near-translation by exhaustive search on a bounded grid. A wider
// guard search catches large drifts that would otherwise sit at the cap.
func fitShift(points []sample, edges []uint16) ([2]int, float64, bool) {
	var offset [2]int
	var scores [13][13]float64
	best := -1.
	for y := -6; y <= 6; y++ {
		for x := -6; x <= 6; x++ {
			s := nearby(edges, points, x, y) - .01*math.Hypot(float64(x), float64(y))
			scores[y+6][x+6] = s
			if s > best {
				best = s
				offset = [2]int{x, y}
			}
		}
	}
	dx, dy := offset[0], offset[1]
	for y, row := range scores {
		for x, s := range row {
			if (x-6-dx)*(x-6-dx)+(y-6-dy)*(y-6-dy) >= 9 && best-s < .065 {
				return offset, nearby(edges, points, dx, dy), false
			}
		}
	}
	return offset, nearby(edges, points, dx, dy), true
}

func assess(id int, ids *image.Gray16, ref, lines []sample, edges []uint16, h int) (assessment, []sample) {
	a := assessment{Index: id, Reason: "insufficient_interior"}
	d, clipped := inward(ids, image.Pt(width, h), id)
	if clipped || touchesFrame(ids, id) {
		a.Reason = "touches_frame"
		return a, nil
	}
	fit, held := interior(ref, d)
	a.Fit, a.Held = len(fit), len(held)
	if a.Fit < 6 || a.Held < 6 {
		return a, nil
	}
	mask := image.NewGray(image.Rect(0, 0, width, h))
	for p, n := range d {
		if n > 0 {
			mask.Pix[p] = 255
		}
	}
	outline := anchors(contours(mask, h), h)
	if len(outline) < minSamples {
		return a, nil
	}
	var chance float64
	a.Boundary, chance = coverage(outline, lines, h)
	if a.Boundary < .8 || a.Boundary-chance < .45 {
		a.Reason = "unconfirmed_silhouette"
		return a, nil
	}
	a.FitBefore = nearby(edges, fit, 0, 0)
	a.HeldBefore = nearby(edges, held, 0, 0)
	a.HeldAfter = a.HeldBefore
	var unique bool
	a.Offset, a.FitAfter, unique = fitShift(fit, edges)
	x, y := a.Offset[0], a.Offset[1]
	if !unique {
		a.Reason = "ambiguous_shift"
		return a, nil
	}
	if x*x+y*y < 4 {
		a.Reason = "no_material_shift"
		return a, nil
	}
	if x*x+y*y > 16 {
		a.Reason = "excessive_shift"
		return a, nil
	}
	// Reject a coherent whole-object displacement that can also pass
	// the coarse six-cell silhouette threshold.
	a.FineBoundary = nearby(edges, outline, 0, 0)
	a.ShiftedBoundary = nearby(edges, outline, x, y)
	if a.FineBoundary < .65 || a.ShiftedBoundary > a.FineBoundary+.03 {
		a.Reason = "moving_silhouette"
		return a, nil
	}
	if a.FitAfter < .75 || a.FitAfter-a.FitBefore < .20 {
		a.Reason = "weak_shift"
		return a, nil
	}
	a.Reason = "deferred"
	return a, held
}

// Propagate a bounded influence around the whitebox line network within
// the same visible ID. Other surfaces of the same item can be disjoint.
func limitToEvidence(d []uint8, size image.Point, ids *image.Gray16, id int, ref []sample, h int) {
	shape := image.Pt(width, h)
	margin, _ := inward(ids, shape, id)
	influence := make([]uint8, width*h)
	q := make([]int, 0, len(ref))
	for _, s := range ref {
		if margin[s.at] >= 10 {
			influence[s.at] = 24
			q = append(q, s.at)
		}
	}
	for j := 0; j < len(q); j++ {
		p := q[j]
		if influence[p] == 1 {
			continue
		}
		for _, delta := range [...]int{-width - 1, -width, -width + 1, -1, 1, width - 1, width, width + 1} {
			u := p + delta
			if margin[u] > 0 && influence[u] == 0 {
				influence[u] = influence[p] - 1
				q = append(q, u)
			}
		}
	}
	for p, v := range d {
		if v == 0 {
			continue
		}
		x, y := p%size.X, p/size.X
		ix, iy := (2*x+1)*width/(2*size.X), (2*y+1)*h/(2*size.Y)
		if influence[iy*width+ix] == 0 {
			d[p] = 0
		}
	}
	measureMargin(d, size.X)
}

// Inverse sample within the same physical object only. The transition
// width exceeds three times the maximum travel, preventing fold-overs.
func deform(src *image.RGBA, d []uint8, offset [2]int) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	copy(dst.Pix, src.Pix)
	scale := float64(b.Dx()) / width
	dx, dy := scale*float64(offset[0]), scale*float64(offset[1])
	guard := max(2., 2*scale)
	span := 3.5 * math.Hypot(dx, dy)
	for p, n := range d {
		if float64(n) <= guard {
			continue
		}
		k := min(1., (float64(n)-guard)/span)
		k = k * k * (3 - 2*k)
		x, y := p%b.Dx(), p/b.Dx()
		u, v := float64(x)+k*dx, float64(y)+k*dy
		i, j := int(u), int(v)
		if i < 0 || j < 0 || i+1 >= b.Dx() || j+1 >= b.Dy() || d[j*b.Dx()+i] == 0 || d[j*b.Dx()+i+1] == 0 || d[(j+1)*b.Dx()+i] == 0 || d[(j+1)*b.Dx()+i+1] == 0 {
			continue
		}
		t, s := u-float64(i), v-float64(j)
		for c := range 3 {
			q := j*src.Stride + 4*i + c
			a := float64(src.Pix[q])*(1-t) + float64(src.Pix[q+4])*t
			q += src.Stride
			b := float64(src.Pix[q])*(1-t) + float64(src.Pix[q+4])*t
			dst.Pix[p*4+c] = uint8(math.Round((1-s)*a + s*b))
		}
	}
	return dst
}

func verifyPixels(src *image.RGBA, dst image.Image, d []uint8) (int, int) {
	inside, outside := 0, 0
	for p, n := range d {
		x, y := p%src.Bounds().Dx(), p/src.Bounds().Dx()
		if src.RGBAAt(x, y) == color.RGBAModel.Convert(dst.At(x, y)).(color.RGBA) {
			continue
		}
		if float64(n) <= 2*float64(src.Bounds().Dx())/width {
			outside++
		} else {
			inside++
		}
	}
	return inside, outside
}

func align(white, current, instance, allow, out string) (alignment, error) {
	r := alignment{Method: "interior-alignment-v1", Details: []assessment{}}
	allowed, err := allowedIDs(allow)
	if err != nil {
		return r, err
	}
	if _, err = os.Lstat(out); out == "" || !os.IsNotExist(err) {
		return r, errors.New("fresh alignment output required")
	}
	w, err := read(white)
	if err != nil {
		return r, err
	}
	view, err := read(current)
	if err != nil {
		return r, err
	}
	im, err := read(instance)
	if err != nil {
		return r, err
	}
	ids, ok := im.(*image.Gray16)
	shape, b := w.Bounds().Size(), view.Bounds()
	ratio := float64(shape.X) / float64(shape.Y)
	src, opaqueRGB := view.(*image.RGBA)
	if !ok || ids.Bounds() != w.Bounds() || !opaqueRGB || !src.Opaque() || b.Dx() < width || ratio < .5 || ratio > 3 || b.Dx()*shape.Y != b.Dy()*shape.X {
		return r, errors.New("expected registered 16-bit labels and opaque RGB frame of identical aspect")
	}
	h := int(math.Round(width / ratio))
	ref := anchors(contours(w, h), h)
	lines := contours(src, h)
	edges := edgeMap(lines, h)
	if len(ref) > 0 {
		r.Before, _ = coverage(ref, lines, h)
	}
	r.After = r.Before
	best := -1
	var hold []sample
	for _, id := range allowed {
		a, held := assess(id, ids, ref, lines, edges, h)
		r.Details = append(r.Details, a)
		if held != nil && (best < 0 || a.FitAfter > r.Details[best].FitAfter) {
			best, hold = len(r.Details)-1, held
		}
	}
	if best < 0 {
		return r, nil
	}
	a := &r.Details[best]
	d, clip := inward(ids, b.Size(), a.Index)
	if clip {
		a.Reason = "touches_frame"
		return r, nil
	}
	limitToEvidence(d, b.Size(), ids, a.Index, ref, h)
	corrected := deform(src, d, a.Offset)
	trial := contours(corrected, h)
	a.HeldAfter = nearby(edgeMap(trial, h), hold, 0, 0)
	after, _ := coverage(ref, trial, h)
	if a.HeldAfter < .75 || a.HeldAfter-a.HeldBefore < .15 || after < r.Before {
		a.Reason = "independent_check_failed"
		return r, nil
	}
	changed, outside := verifyPixels(src, corrected, d)
	if outside != 0 || changed == 0 {
		return r, errors.New("invalid correction footprint")
	}
	if err := publish(out, src, corrected, d, changed); err != nil {
		return r, err
	}
	r.Changed, r.After = true, after
	a.Reason, a.ChangedPixels = "corrected", changed
	return r, nil
}

func publish(out string, src, corrected *image.RGBA, d []uint8, changed int) error {
	var data bytes.Buffer
	if err := png.Encode(&data, corrected); err != nil {
		return err
	}
	decoded, err := png.Decode(bytes.NewReader(data.Bytes()))
	if err != nil {
		return err
	}
	pixels, leaked := verifyPixels(src, decoded, d)
	if pixels != changed || leaked != 0 {
		return errors.New("correction did not round trip")
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data.Bytes())
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, os.Remove(out))
	}
	return nil
}
