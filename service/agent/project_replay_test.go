package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSearchProjectReplayRechecksAccessAndKeepsCallPair(t *testing.T) {
	const secret = "已经移除的客房笔记"
	full := json.RawMessage(`{"project_id":"p-old","notes":[{"note_id":"abc","body":"已经移除的客房笔记"}]}`)
	call := json.RawMessage(`{"type":"function_call","name":"search_project_notes","call_id":"call_private","arguments":"{\"query\":\"客房\",\"limit\":1}"}`)
	saved, err := projectSearchReceipt(full)
	if err != nil || strings.Contains(string(saved), secret) {
		t.Fatalf("private checkpoint: %s %v", saved, err)
	}
	for _, tc := range []struct {
		name    string
		out     json.RawMessage
		visible bool
	}{{"visible", full, true}, {"deleted", json.RawMessage(`{"project_id":"p-old","notes":[]}`), false}, {"changed project", json.RawMessage(`{"project_id":"p-new","notes":[{"body":"已经移除的客房笔记"}]}`), false}, {"revoked", nil, false}} {
		t.Run(tc.name, func(t *testing.T) {
			old, _ := BuildResponsesToolOutput("call_private", full)
			replay, err := refreshProjectReplay(context.Background(), []json.RawMessage{call, old}, func(context.Context, ToolCall) (json.RawMessage, error) { return tc.out, nil })
			if err != nil || len(replay) != 2 || !strings.Contains(string(replay[1]), "call_private") || strings.Contains(string(replay[1]), secret) != tc.visible {
				t.Fatalf("replay=%s err=%v", replay, err)
			}
		})
	}
}
