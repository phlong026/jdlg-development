package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

var ErrInvalidIntentObject = errors.New("invalid intent object")

// DecodeIntentObject validates signed purchase and consent objects before binding.
// Preserve integer precision while producing a canonical request digest.
func DecodeIntentObject(raw []byte) (map[string]any, error) {
	if len(raw) > 1<<20 || !utf8.Valid(raw) {
		return nil, ErrInvalidIntentObject
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if agentIntentUniqueJSON(d, 0) != nil {
		return nil, ErrInvalidIntentObject
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrInvalidIntentObject
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var fields map[string]any
	if d.Decode(&fields) != nil || fields == nil {
		return nil, ErrInvalidIntentObject
	}
	return fields, nil
}
