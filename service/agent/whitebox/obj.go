package whitebox

import (
	"bufio"
	"bytes"
	"errors"
	"strconv"
	"strings"
)

// ParseOBJ restores the mesh coordinate convention used by whitebox rendering.
// Physical group suffixes become face IDs so calls retain instance identity.
func ParseOBJ(raw []byte) ([]Face, int, error) {
	if len(raw) == 0 || len(raw) > 64<<20 {
		return nil, 0, errors.New("missing or oversized OBJ")
	}
	var vertices []Vec
	var faces []Face
	current, maxID := 0, 0
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "g":
			if len(fields) != 2 {
				return nil, 0, errors.New("invalid OBJ group")
			}
			at := strings.LastIndex(fields[1], "_")
			if at < 0 || at == len(fields[1])-1 {
				return nil, 0, errors.New("OBJ group has no physical identity")
			}
			id, err := strconv.Atoi(fields[1][at+1:])
			if err != nil || id <= 0 {
				return nil, 0, errors.New("invalid OBJ group identity")
			}
			current = id
			maxID = max(maxID, id)
		case "v":
			if len(fields) != 4 {
				return nil, 0, errors.New("invalid OBJ vertex")
			}
			var point [3]float64
			for i := range point {
				value, err := strconv.ParseFloat(fields[i+1], 64)
				if err != nil {
					return nil, 0, errors.New("invalid OBJ coordinate")
				}
				point[i] = value
			}
			vertices = append(vertices, Vec{point[0], -point[1], point[2]})
		case "f":
			if len(fields) != 4 || current == 0 {
				return nil, 0, errors.New("invalid OBJ face")
			}
			var ids [3]int
			for i := range ids {
				id, err := strconv.Atoi(fields[i+1])
				if err != nil || id <= 0 || id > len(vertices) {
					return nil, 0, errors.New("invalid OBJ face index")
				}
				ids[i] = id - 1
			}
			if ids[0] == ids[1] || ids[1] == ids[2] || ids[0] == ids[2] {
				return nil, 0, errors.New("repeated OBJ face vertex")
			}
			faces = append(faces, Face{
				A: vertices[ids[0]], B: vertices[ids[1]], C: vertices[ids[2]],
				ID: current, Tone: 200,
			})
			if len(faces) > 1<<17 || len(vertices) > 1<<20 {
				return nil, 0, errors.New("OBJ exceeds whitebox limits")
			}
		}
	}
	if err := scanner.Err(); err != nil || len(faces) == 0 {
		return nil, 0, errors.New("cannot read OBJ faces")
	}
	return faces, maxID, nil
}
