package agent

import (
	"encoding/json"
)

// The reply only lives in the encrypted execution checkpoint until its
// validated projection reaches the task store. It never enters model history.
const maxRoomReply = 16 << 10

func (s *RunExecutionContext) roomTool() *RunToolCall {
	if !s.RoomChecks || s.Pending == nil || s.ToolIndex < 0 || s.ToolIndex >= len(s.Pending.ToolCalls) {
		return nil
	}
	tool := &s.Pending.ToolCalls[s.ToolIndex]
	if tool.RoomPhase == "" || tool.Name != "generate_image" {
		return nil
	}
	return tool
}

func (t *RunToolCall) validRoomCheckpoint(enabled bool) bool {
	switch t.RoomPhase {
	case "":
		return len(t.RoomReply) == 0 && t.RoomInput == ""
	case "planned", "ready":
		if len(t.RoomReply) > 0 {
			return false
		}
	case "brief", "review":
	default:
		return false
	}
	if !enabled || !t.Started || t.Name != "generate_image" {
		return false
	}
	if len(t.RoomReply) == 0 {
		return t.RoomInput == ""
	}
	return len(t.RoomInput) == 64 && len(t.RoomReply) <= maxRoomReply && json.Valid(t.RoomReply)
}

func roomCallInput(call ModelJSONCall) string {
	raw, _ := json.Marshal([]any{call.SchemaName, call.Instructions, call.Schema, call.UserContent})
	return bookHash(raw)
}

func (t *RunToolCall) cacheRoomReply(call ModelJSONCall, text string) {
	if len(text) > 0 && len(text) <= maxRoomReply && json.Valid([]byte(text)) {
		t.RoomInput = roomCallInput(call)
		t.RoomReply = json.RawMessage(text)
	}
}

func (t *RunToolCall) roomReady() {
	t.RoomInput, t.RoomReply, t.RoomPhase = "", nil, "ready"
}

// Only an explicit known rejection may be retried after an interruption.
// Missing usage on its own says nothing about whether the request was accepted.
func (s *RunExecutionContext) roomBackoffPending() bool {
	t, j := s.roomTool(), s.ToolModelCall
	if t == nil || j == nil || !j.Done || !j.RoomRetryable || j.Fact.RequestStatus == "success" || len(t.RoomReply) > 0 {
		return false
	}
	return t.RoomPhase == "planned" && j.Purpose == "analyze_plan" || t.RoomPhase == "ready" && j.Purpose == "review_spatial"
}
