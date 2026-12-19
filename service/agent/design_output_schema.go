package agent

import (
	"encoding/json"
	"slices"
	"unicode/utf8"
)

// The two design tools use closed objects with all fields required. Validate
// new model output against their original definitions before storing anything.
// Stored plans and old style cards are read by their existing versioned paths.
type designOutputField struct {
	Type       string                       `json:"type"`
	Properties map[string]designOutputField `json:"properties"`
	Items      *designOutputField           `json:"items"`
	Enum       []string                     `json:"enum"`
	MaxLength  int                          `json:"maxLength"`
	MaxItems   int                          `json:"maxItems"`
}

func decodeDesignOutput(raw json.RawMessage, schema string, dst any) bool {
	obj, err := responsesJSONObject(raw, ResponsesMaxTextBytes)
	var root designOutputField
	return err == nil && json.Unmarshal([]byte(schema), &root) == nil && root.accepts(obj) && json.Unmarshal(raw, dst) == nil
}

func (field designOutputField) accepts(value any) bool {
	switch field.Type {
	case "object":
		obj, ok := value.(map[string]any)
		if !ok || len(obj) != len(field.Properties) {
			return false
		}
		for key, child := range field.Properties {
			if !child.accepts(obj[key]) {
				return false
			}
		}
		return true
	case "array":
		items, ok := value.([]any)
		if !ok || field.Items == nil || field.MaxItems > 0 && len(items) > field.MaxItems {
			return false
		}
		for _, item := range items {
			if !field.Items.accepts(item) {
				return false
			}
		}
		return true
	case "string":
		s, ok := value.(string)
		return ok && (field.MaxLength == 0 || utf8.RuneCountInString(s) <= field.MaxLength) && (len(field.Enum) == 0 || slices.Contains(field.Enum, s))
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "number":
		_, ok := value.(json.Number)
		return ok
	default:
		return false
	}
}
