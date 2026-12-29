package component

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

var errImagePollUnverified = errors.New("无法核验异步任务查询回执")

// A poll may omit the job number. Every explicit number in a status
// envelope must match the creation receipt before its status or URLs are used.
// Read keys before map assignment so a second id cannot obscure the first.
func parseImagePollReply(body []byte, accepted string, runningHub bool) (map[string]any, error) {
	if accepted == "" {
		return nil, errImagePollUnverified
	}
	fields, err := parseImageJobReply(body, accepted, runningHub)
	if err != nil || !validateImageJobOutputs(fields, runningHub) {
		return nil, errImagePollUnverified
	}
	return fields, nil
}

// Creation has no prior ID. Bind the first explicit ID and require the
// remaining aliases to agree before saving a receipt or using a terminal state.
func parseImageJobReply(body []byte, accepted string, runningHub bool) (map[string]any, error) {
	if !utf8.Valid(body) || !json.Valid(body) {
		return nil, errImagePollUnverified
	}
	d := json.NewDecoder(bytes.NewReader(body))
	value, err := readImagePollEnvelope(d, &accepted, !runningHub)
	fields, ok := value.(map[string]any)
	if err != nil || !ok || accepted == "" {
		return nil, errImagePollUnverified
	}
	return fields, nil
}

func readImagePollEnvelope(d *json.Decoder, accepted *string, idIsJob bool) (any, error) {
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		fields := make(map[string]any)
		for d.More() {
			name, err := d.Token()
			if err != nil {
				return nil, err
			}
			key := name.(string)
			if _, duplicate := fields[key]; duplicate {
				return nil, errImagePollUnverified
			}
			var value any
			if key == "data" || key == "result" || key == "results" {
				value, err = readImagePollEnvelope(d, accepted, idIsJob && key == "data")
			} else {
				err = d.Decode(&value)
			}
			if err != nil {
				return nil, err
			}
			if key == "taskId" || key == "task_id" || (idIsJob && key == "id") {
				id, ok := value.(string)
				id = strings.TrimSpace(id)
				if !ok || id == "" || *accepted != "" && id != *accepted {
					return nil, errImagePollUnverified
				}
				*accepted = id
			}
			fields[key] = value
		}
		_, err = d.Token()
		return fields, err
	case json.Delim('['):
		// Here data is an image list. Its item identifiers are not job IDs.
		items := []any{}
		for d.More() {
			item, err := readImagePollEnvelope(d, accepted, false)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		_, err = d.Token()
		return items, err
	default:
		return token, nil
	}
}

// Only an unambiguous terminal outcome may authorize delivery or settlement.
// An image may have its own id, but its explicit task identifiers were
// already checked against the accepted job while decoding the envelope.
func validateImageJobOutputs(fields map[string]any, runningHub bool) bool {
	success, failed := isToAPIsSuccessStatus, isToAPIsFailedStatus
	if runningHub {
		success, failed = isRunningHubSuccessStatus, isRunningHubFailedStatus
	}
	var state string
	var output, rejection, validItem, conflictingItem bool
	var visit func(map[string]any) bool
	visit = func(obj map[string]any) bool {
		if raw, found := obj["status"]; found {
			text, ok := raw.(string)
			if !ok {
				return false
			}
			value := strings.TrimSpace(text)
			if value != "" {
				switch {
				case success(value):
					value = "ok"
				case failed(value):
					value = "failed"
				default:
					value = "pending"
				}
				if state != "" && state != value {
					return false
				}
				state = value
			}
		}
		for _, key := range []string{"url", "b64_json", "image_url", "images", "output", "choices", "candidates"} {
			if v := obj[key]; v != nil && v != "" {
				output = true
			}
		}
		if imageOutputHasError(obj) {
			rejection = true
		}
		if success, _ := obj["success"].(bool); success {
			output = true
		}
		for _, key := range []string{"data", "result", "results"} {
			switch child := obj[key].(type) {
			case map[string]any:
				if !visit(child) {
					return false
				}
			case []any:
				for index, item := range child {
					output = true
					row, ok := item.(map[string]any)
					if !ok {
						if url, ok := item.(string); ok && strings.TrimSpace(url) != "" {
							validItem = true
						}
						continue
					}
					if !imageOutputStatusOK(row, success) {
						// Do not compact a native batch: keep later results in
						// their original slots and hold the conflicted one.
						child[index] = nil
						conflictingItem = true
						continue
					}
					if url, _ := row["url"].(string); strings.TrimSpace(url) != "" {
						validItem = true
					}
				}
			case string:
				if strings.TrimSpace(child) != "" {
					output = true
				}
			}
		}
		return true
	}
	if !visit(fields) || state == "failed" && output || state == "ok" && rejection {
		return false
	}
	return !conflictingItem || validItem
}

// For synchronous responses accept established positive status aliases,
// including suppliers which return the transport status as a number.
func syncImageOutputOK(row map[string]any) bool {
	if !imageOutputStatusOK(row, func(value string) bool {
		return isToAPIsSuccessStatus(value) || strings.EqualFold(value, "OK") || strings.EqualFold(value, "done")
	}) {
		return false
	}
	// Synchronous protocols can put bytes or a link inside a candidate,
	// content part or chat choice. A nested rejection overrides its payload.
	// Native data arrays are checked separately to preserve unaffected slots.
	for _, key := range []string{"candidates", "choices", "parts", "message", "content", "inlineData", "inline_data"} {
		switch v := row[key].(type) {
		case map[string]any:
			if !syncImageOutputOK(v) {
				return false
			}
		case []any:
			for _, item := range v {
				if obj, ok := item.(map[string]any); ok && !syncImageOutputOK(obj) {
					return false
				}
			}
		}
	}
	return true
}

func imageOutputStatusOK(row map[string]any, success func(string) bool) bool {
	if status, found := row["status"]; found {
		if value, ok := status.(string); status != float64(200) && (!ok || !success(value)) {
			return false
		}
	}
	return !imageOutputHasError(row)
}

func imageOutputHasError(row map[string]any) bool {
	if ok, found := row["success"]; found && ok != true {
		return true
	}
	for _, key := range []string{"error", "error_message", "errorMessage", "error_code", "errorCode"} {
		if v := row[key]; v != nil && v != "" && v != false && v != float64(0) && v != "0" {
			return true
		}
	}
	return false
}
