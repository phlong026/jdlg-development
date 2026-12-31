package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
)

type profileHeader struct {
	sha   string
	scale float64
	spans [][]*int
}
type lineProfile struct {
	Axis   int   `json:"axis"`
	Tracks []int `json:"tracks"`
}

var errProfile = errors.New("invalid plan profile input")

// Consume exactly one header line. A separate binary payload avoids a second
// base64 copy of the drawing and pins all spans to the same original PNG.
func readProfileHeader(line []byte) (profileHeader, error) {
	var h profileHeader
	d := json.NewDecoder(bytes.NewReader(line))
	tok, e := d.Token()
	if e != nil || tok != json.Delim('{') {
		return h, errProfile
	}
	seen := map[string]bool{}
	for d.More() {
		field, e := d.Token()
		key, ok := field.(string)
		if e != nil || !ok || seen[key] {
			return h, errProfile
		}
		seen[key] = true
		switch key {
		case "sha":
			e = d.Decode(&h.sha)
		case "scale":
			e = d.Decode(&h.scale)
		case "spans":
			e = d.Decode(&h.spans)
		default:
			return h, errProfile
		}
		if e != nil {
			return h, errProfile
		}
	}
	if end, e := d.Token(); e != nil || end != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return h, errProfile
	}
	if len(h.sha) != 64 || !(h.scale >= .0001 && h.scale <= 1) || h.spans == nil || len(h.spans) > 1024 {
		return h, errProfile
	}
	return h, nil
}

func runProfiles(in io.Reader, out io.Writer) error {
	const maxPNG = 32 << 20
	r := bufio.NewReaderSize(in, 64<<10)
	line, err := r.ReadSlice('\n')
	if err != nil {
		return errProfile
	}
	h, err := readProfileHeader(line)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxPNG+1))
	if err != nil {
		return err
	}
	if len(raw) > maxPNG || fmt.Sprintf("%x", sha256.Sum256(raw)) != h.sha {
		return errProfile
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width > 16384 || cfg.Height > 16384 || cfg.Width*cfg.Height > 32_000_000 {
		return errProfile
	}
	size := [2]int{cfg.Width, cfg.Height}
	radius := int(math.Floor(.28/h.scale + 1e-9))
	type strip struct{ axis, start, end, lo, hi int }
	strips := make([]strip, 0, len(h.spans))
	budget := 64_000_000
	for _, p := range h.spans {
		if len(p) != 4 {
			return errProfile
		}
		for i, v := range p {
			if v == nil || *v < 0 || *v >= size[i%2] {
				return errProfile
			}
		}
		axis := 0
		if *p[0] == *p[2] {
			axis = 1
		}
		normal := 1 - axis
		if *p[normal] != *p[normal+2] || *p[axis] == *p[axis+2] {
			return errProfile
		}
		a, b := *p[axis], *p[axis+2]
		center := *p[normal]
		v := strip{axis, min(a, b), max(a, b), max(0, center-radius), min(size[normal]-1, center+radius)}
		budget -= (v.hi - v.lo + 1) * (v.end - v.start + 1)
		if budget < 0 {
			return errProfile
		}
		strips = append(strips, v)
	}
	m, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return errProfile
	}
	result := make([]lineProfile, 0, len(strips))
	for _, s := range strips {
		row := lineProfile{Axis: s.axis, Tracks: []int{}}
		first := -1
		for offset := s.lo; offset <= s.hi+1; offset++ {
			if offset <= s.hi && continuousInk(m, s.axis, s.start, s.end, offset) {
				if first < 0 {
					first = offset
				}
			} else if first >= 0 {
				row.Tracks = append(row.Tracks, (first+offset-1)/2)
				first = -1
			}
		}
		result = append(result, row)
	}
	return json.NewEncoder(out).Encode(result)
}

// Measure only neutral strokes on white. RGBA is premultiplied, so the
// difference between alpha and the brightest channel is the contrast on paper.
// Disconnected text or dotted construction marks are not continuous tracks.
func continuousInk(m image.Image, axis, start, end, offset int) bool {
	n := end - start + 1
	count, run, longest := 0, 0, 0
	for v := start; v <= end; v++ {
		x, y := v, offset
		if axis == 1 {
			x, y = y, x
		}
		r, g, b, a := m.At(x, y).RGBA()
		high := max(r, g, b)
		if high+15*257 <= a && high-min(r, g, b) <= 16*257 {
			count++
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return count*100 >= 70*n && longest >= 5 && longest*100 >= 38*n
}
