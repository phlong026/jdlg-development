// Command agent_projection_check measures alignment with a whitebox projection.
// Only the explicit -align mode can write a new local candidate.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
)

const (
	width      = 384
	radius     = 6
	bins       = 12
	cell       = 8
	minSamples = 20
)

type report struct {
	Samples       int     `json:"samples"`
	Before        float64 `json:"before"`
	After         float64 `json:"after"`
	BeforeChance  float64 `json:"before_chance"`
	AfterChance   float64 `json:"after_chance"`
	BeforeLift    float64 `json:"before_lift"`
	AfterLift     float64 `json:"after_lift"`
	WhiteSize     [2]int  `json:"white_size"`
	OldSize       [2]int  `json:"old_size"`
	NewSize       [2]int  `json:"new_size"`
	Grid          [2]int  `json:"grid"`
	AspectChanged bool    `json:"aspect_changed"`
	Normalization string  `json:"normalization"`
	Radius        int     `json:"radius_px"`
	AngleBin      int     `json:"angle_bin_degrees"`
	Method        string  `json:"method"`
}

func read(name string) (image.Image, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 40<<20 {
		return nil, errors.New("missing or oversized image")
	}
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width < 96 || cfg.Height < 96 || cfg.Width > 25000000/cfg.Height {
		return nil, errors.New("expected a PNG or JPEG from 96 px per side to 25 MP")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	im, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	return im, nil
}

// Equal normalized positions correspond to the same grid pixel in all views.
// Box-average source pixels, then smooth along both axes to attenuate texture.
func grayscale(im image.Image, h int) []float64 {
	b := im.Bounds()
	w0, h0 := b.Dx(), b.Dy()
	gray := make([]float64, width*h)
	for y := 0; y < h; y++ {
		y0 := y * h0 / h
		y1 := max(y0+1, (y+1)*h0/h)
		for x := 0; x < width; x++ {
			x0 := x * w0 / width
			x1 := max(x0+1, (x+1)*w0/width)
			var sum float64
			for v := y0; v < y1; v++ {
				for u := x0; u < x1; u++ {
					r, g, b, a := im.At(u+b.Min.X, v+b.Min.Y).RGBA()
					sum += (.299*float64(r) + .587*float64(g) + .114*float64(b) + float64(65535-a)) / 257
				}
			}
			gray[y*width+x] = sum / float64((y1-y0)*(x1-x0))
		}
	}
	tmp := make([]float64, len(gray))
	for _, step := range []int{1, width} {
		copy(tmp, gray)
		for y := 2; y < h-2; y++ {
			for i := y*width + 2; i < (y+1)*width-2; i++ {
				tmp[i] = (gray[i-2*step] + 4*gray[i-step] + 6*gray[i] + 4*gray[i+step] + gray[i+2*step]) / 16
			}
		}
		gray, tmp = tmp, gray
	}
	return gray
}

type sample struct {
	at, bin  int
	strength float64
}

func directions(bin int) uint16 {
	return 1<<bin | 1<<((bin+1)%bins) | 1<<((bin+bins-1)%bins)
}

// Non-maximum suppression across the normal, then require sustained support
// along the tangent. Reversing the sign of the contrast preserves an edge.
func contours(im image.Image, h int) []sample {
	gray := grayscale(im, h)
	mag := make([]float64, len(gray))
	angle := make([]float64, len(gray))
	for y := 3; y < h-3; y++ {
		for i := y*width + 3; i < (y+1)*width-3; i++ {
			dx, dy := gray[i+1]-gray[i-1], gray[i+width]-gray[i-width]
			mag[i] = math.Hypot(dx, dy)
			angle[i] = math.Atan2(dy, dx)
		}
	}
	edges := make([]uint16, len(gray))
	var candidates []sample
	for i, m := range mag {
		if m < 4 {
			continue
		}
		sn, cs := math.Sincos(angle[i])
		step := int(math.Round(sn))*width + int(math.Round(cs))
		if mag[i+step] >= m || mag[i-step] > m {
			continue
		}
		bin := (int(math.Round(angle[i]*bins/math.Pi)) + bins) % bins
		edges[i] = 1 << bin
		candidates = append(candidates, sample{i, bin, m})
	}
	var result []sample
	for _, s := range candidates {
		sn, cs := math.Sincos(angle[s.at])
		mask := directions(s.bin)
		length := 0
		for offset := -12; offset <= 12; offset++ {
			x := s.at%width - int(math.Round(float64(offset)*sn))
			y := s.at/width + int(math.Round(float64(offset)*cs))
			if x < 2 || x >= width-2 || y < 2 || y >= h-2 {
				continue
			}
			i := y*width + x
			// A single-pixel tolerance is needed for sloped, rasterized lines.
			if (edges[i]|edges[i-1]|edges[i+1]|edges[i-width]|edges[i+width])&mask != 0 {
				length++
			}
		}
		if length >= 18 {
			result = append(result, s)
		}
	}
	return result
}

// Prevent thick outlines and clusters from receiving multiple votes per cell.
func anchors(lines []sample, h int) []sample {
	slots := make([]sample, width/cell*((h+cell-1)/cell))
	for _, s := range lines {
		j := s.at/width/cell*(width/cell) + (s.at%width)/cell
		if slots[j].strength < s.strength {
			slots[j] = s
		}
	}
	result := slots[:0]
	for _, s := range slots {
		if s.strength > 0 {
			result = append(result, s)
		}
	}
	return result
}

// For each direction, count the grid pixels close to a compatible target
// edge. Sampling a uniform random position with the same reference direction
// hits one of those pixels with exactly this fraction of the full grid.
func coverage(ref, lines []sample, h int) (float64, float64) {
	occupied := make([]uint16, width*h)
	for _, s := range lines {
		x, y := s.at%width, s.at/width
		bits := directions(s.bin)
		for v := max(0, y-radius); v <= min(h-1, y+radius); v++ {
			d := int(math.Sqrt(float64(radius*radius - (v-y)*(v-y))))
			for u := max(0, x-d); u <= min(width-1, x+d); u++ {
				occupied[v*width+u] |= bits
			}
		}
	}
	var area [bins]int
	for _, m := range occupied {
		for k := range bins {
			if m&(1<<k) != 0 {
				area[k]++
			}
		}
	}
	var matches int
	var chance float64
	for _, p := range ref {
		if occupied[p.at]&(1<<p.bin) != 0 {
			matches++
		}
		chance += float64(area[p.bin]) / float64(len(occupied))
	}
	return float64(matches) / float64(len(ref)), chance / float64(len(ref))
}

func compare(white, old, current string) (report, error) {
	r := report{Method: "directional-contour-v1", Normalization: "full frame scaled to reference aspect; no crop, registration or rotation", Radius: radius, AngleBin: 180 / bins}
	var ref []sample
	var aspect float64
	for i, path := range []string{white, old, current} {
		im, err := read(path)
		if err != nil {
			return report{}, err
		}
		b := im.Bounds()
		shape := [2]int{b.Dx(), b.Dy()}
		ratio := float64(shape[0]) / float64(shape[1])
		if i == 0 {
			aspect = ratio
			if aspect < .5 || aspect > 3 {
				return report{}, errors.New("reference ratio outside 1:2 through 3:1")
			}
			r.Grid = [2]int{width, int(math.Round(width / aspect))}
		}
		r.AspectChanged = r.AspectChanged || math.Abs(ratio/aspect-1) > .01
		h := r.Grid[1]
		lines := contours(im, h)
		points := anchors(lines, h)
		if len(points) < minSamples {
			return report{}, fmt.Errorf("insufficient contours in %s", []string{"white", "old", "new"}[i])
		}
		switch i {
		case 0:
			r.WhiteSize = shape
			ref = points
			r.Samples = len(ref)
		case 1:
			r.OldSize = shape
			r.Before, r.BeforeChance = coverage(ref, lines, h)
		case 2:
			r.NewSize = shape
			r.After, r.AfterChance = coverage(ref, lines, h)
		}
	}
	r.BeforeLift = r.Before - r.BeforeChance
	r.AfterLift = r.After - r.AfterChance
	return r, nil
}

func main() {
	white := flag.String("white", "", "whitebox projection")
	old := flag.String("old", "", "previous view")
	rendered := flag.String("new", "", "current view")
	correct := flag.Bool("align", false, "attempt a bounded local correction")
	ids := flag.String("ids", "", "registered 16-bit instance image")
	allowed := flag.String("allow", "", "comma-separated approved object IDs")
	out := flag.String("out", "", "fresh output path for an improved local candidate")
	flag.Parse()
	if *correct {
		if *white == "" || *old != "" || *rendered == "" || *ids == "" || *out == "" || flag.NArg() != 0 {
			flag.Usage()
			os.Exit(2)
		}
		r, err := align(*white, *rendered, *ids, *allowed, *out)
		if err == nil {
			err = json.NewEncoder(os.Stdout).Encode(r)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *white == "" || *old == "" || *rendered == "" || *ids != "" || *out != "" || *allowed != "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	r, err := compare(*white, *old, *rendered)
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(r)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
