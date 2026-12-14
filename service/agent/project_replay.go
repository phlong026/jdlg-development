package agent

import (
	"context"
	"encoding/json"
)

// A search receipt binds the historical call to its project. Note text is
// fetched under current access immediately before each provider request.
func projectSearchReceipt(output json.RawMessage) (json.RawMessage, error) {
	var ref struct {
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(output, &ref); err != nil {
		return nil, err
	}
	if ref.ProjectID == "" {
		return nil, ErrToolResultInvalid
	}
	return json.Marshal(ref)
}

func refreshProjectReplay(ctx context.Context, replay []json.RawMessage, lookup func(context.Context, ToolCall) (json.RawMessage, error)) ([]json.RawMessage, error) {
	calls := map[string]ToolCall{}
	var result []json.RawMessage
	for i, raw := range replay {
		var item struct {
			Type      string          `json:"type"`
			Name      string          `json:"name"`
			CallID    string          `json:"call_id"`
			Arguments json.RawMessage `json:"arguments"`
			Output    string          `json:"output"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		if item.Type == "function_call" && item.Name == "search_project_notes" {
			calls[item.CallID] = ToolCall{CallID: item.CallID, Name: item.Name, Arguments: replayToolArguments(item.Arguments)}
			continue
		}
		call, ok := calls[item.CallID]
		if !ok || item.Type != "function_call_output" {
			continue
		}
		// Also replace full search results saved in an older checkpoint.
		message := json.RawMessage(`{"notes":[],"status":"unavailable"}`)
		expected, err := projectSearchReceipt(json.RawMessage(item.Output))
		if err == nil && lookup != nil {
			fresh, lookupErr := lookup(ctx, call)
			if lookupErr == nil && len(fresh) > 0 {
				now, err := projectSearchReceipt(fresh)
				if err == nil && string(now) == string(expected) {
					message = fresh
				}
			}
		}
		output, err := BuildResponsesToolOutput(call.CallID, message)
		if err != nil {
			return nil, err
		}
		if result == nil {
			result = append([]json.RawMessage(nil), replay...)
		}
		result[i] = output
	}
	if result == nil {
		return replay, nil
	}
	return result, nil
}
