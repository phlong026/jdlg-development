package agent

import "slices"

// A second pair of readers observes only the render. Missing cues cannot
// establish agreement OR absence. No reader supplies the final verdict.
type geometrySight struct {
	Topic   string   `json:"topic"`
	Inspect []string `json:"inspect"`
	Verify  []string `json:"verify"`
}

var sightCues = map[string][]string{
	"entrance":  {"frame", "return", "threshold"},
	"depth":     {"foot", "reference", "depth"},
	"passage":   {"floor", "destination"},
	"span":      {"start", "end", "surface"},
	"identity":  {"body", "identifier"},
	"adjacency": {"near", "beyond"},
	"divider":   {"floor", "junction"},
}

func (s geometrySight) valid() bool {
	allowed, ok := sightCues[s.Topic]
	if !ok || s.Inspect == nil || s.Verify == nil {
		return false
	}
	for _, answer := range [][]string{s.Inspect, s.Verify} {
		for i, cue := range answer {
			if !slices.Contains(allowed, cue) || slices.Contains(answer[:i], cue) {
				return false
			}
		}
	}
	return true
}

func (s geometrySight) constrain(c geometryCheck) geometryCheck {
	if c.Status == "unknown" {
		return c
	}
	for _, cue := range sightCues[s.Topic] {
		// A fixed window or an actual drop already contradicts a directly
		// open interior. The space beyond is a separate claim.
		if cue == "beyond" && oneOf(c.Reason, "boundary_drop", "boundary_window") {
			continue
		}
		if !slices.Contains(s.Inspect, cue) || !slices.Contains(s.Verify, cue) {
			return geometryCheck{Key: c.Key, Status: "unknown", Reason: "incomplete_" + s.Topic}
		}
	}
	return c
}

// encoding/json permits mixed-case aliases. Check exact nested keys before
// typed decoding so a second spelling cannot clear a previous observation.
func validGeometryKeys(raw any) bool {
	rows, _ := raw.([]any)
	for _, item := range rows {
		room, _ := item.(map[string]any)
		if len(room) != 4 || room["id"] == nil || room["plan_id"] == nil || room["box"] == nil || room["facts"] == nil {
			return false
		}
		facts, _ := room["facts"].([]any)
		for _, element := range facts {
			fields, _ := element.(map[string]any)
			for name, value := range fields {
				if value == nil {
					return false
				}
				switch name {
				case "kind", "key", "facing", "plan", "survey", "render", "review":
				case "shared_id":
					if value == "" {
						return false
					}
				case "sight":
					o, _ := value.(map[string]any)
					if len(o) != 3 || o["topic"] == nil || o["inspect"] == nil || o["verify"] == nil {
						return false
					}
				case "edge":
					o, _ := value.(map[string]any)
					if len(o) != 3 || o["kind"] == nil || o["wall"] == nil || o["edge"] == nil {
						return false
					}
				default:
					return false
				}
			}
		}
	}
	return len(rows) > 0
}
