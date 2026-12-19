package agent

import (
	"context"
	"encoding/json"
	"math"
	"strings"

	"service/model"
)

func queryEventString(fields map[string]json.RawMessage, key string, required bool, limit int) (string, bool) {
	raw, exists := fields[key]
	if !exists {
		return "", !required
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || !queryText(value, limit) || required && value == "" {
		return "", false
	}
	return value, true
}

func queryEventNumber(fields map[string]json.RawMessage, key string, required bool, max uint64) (uint64, bool) {
	raw, exists := fields[key]
	if !exists {
		return 0, !required
	}
	var value uint64
	if string(raw) == "null" || json.Unmarshal(raw, &value) != nil || value > max {
		return 0, false
	}
	return value, true
}

// Each supported event has a fresh display-only payload. Unknown event types
// and malformed required fields force a snapshot reset instead of skipping a
// durable sequence number or forwarding unreviewed fields.
func (s *QueryService) queryEventPayload(taskNo string, event model.AgentQueryEvent) (json.RawMessage, error) {
	bad := func() (json.RawMessage, error) { return nil, model.ErrAgentQueryResetRequired }
	if len(event.PayloadJSON) == 0 || !queryText(event.PayloadJSON, 32<<10) {
		return bad()
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(event.PayloadJSON), &fields) != nil || fields == nil {
		return bad()
	}
	if value, ok := queryEventString(fields, "task_no", false, 64); !ok || value != "" && value != taskNo {
		return bad()
	}
	result := map[string]any{}
	switch event.Type {
	case "run.status":
		status, ok := queryEventString(fields, "status", true, 32)
		if !ok || !queryRunStatus(status) {
			return bad()
		}
		stage, ok := queryEventString(fields, "stage", false, 64)
		if !ok || !s.validStage(stage) {
			return bad()
		}
		result = map[string]any{"task_no": taskNo, "status": status, "stage": stage}
	case "step.updated":
		step, ok := queryEventString(fields, "step", true, 64)
		if !ok || s.stepName(step) == "" {
			return bad()
		}
		status, ok := queryEventString(fields, "status", true, 24)
		if !ok || !queryStepStatus(status) {
			return bad()
		}
		progress, ok := queryEventNumber(fields, "progress", false, 100)
		if !ok {
			return bad()
		}
		child, ok := queryEventString(fields, "child_task_no", false, 64)
		if !ok || child != "" && !queryChildTaskID.MatchString(child) {
			return bad()
		}
		result = map[string]any{"step": step, "status": status, "label": s.stepName(step), "progress": progress}
		if child != "" {
			result["child_task_no"] = child
		}
	case "message.delta":
		delta, ok := queryEventString(fields, "delta", true, 16<<10)
		if !ok {
			return bad()
		}
		result = map[string]any{"task_no": taskNo, "delta": delta}
	case "tool.started", "tool.completed":
		step, ok := queryEventString(fields, "step", true, 64)
		// The event's tool must be the one that owns the step code.
		owner, _, isToolStep := parseRunToolStep(step)
		if !ok || !isToolStep || s.stepName(step) == "" {
			return bad()
		}
		tool, ok := queryEventString(fields, "tool", true, 64)
		if !ok || tool != owner {
			return bad()
		}
		status, ok := queryEventString(fields, "status", true, 24)
		if !ok || !queryStepStatus(status) {
			return bad()
		}
		if event.Type == "tool.started" && status != "running" || event.Type == "tool.completed" && status != "completed" && status != "failed" && status != "skipped" {
			return bad()
		}
		child, ok := queryEventString(fields, "child_task_no", false, 64)
		if !ok || child != "" && !queryChildTaskID.MatchString(child) {
			return bad()
		}
		result = map[string]any{"step": step, "tool": tool, "status": status}
		if child != "" {
			result["child_task_no"] = child
		}
	case "artifact.created":
		id, ok := queryEventString(fields, "artifact_id", true, 64)
		if !ok || !runArtifactID.MatchString(id) {
			return bad()
		}
		parent, ok := queryEventString(fields, "parent_artifact_id", false, 64)
		if !ok || parent != "" && !runArtifactID.MatchString(parent) {
			return bad()
		}
		kind, ok := queryEventString(fields, "artifact_type", true, 32)
		if !ok || kind != "image" {
			return bad()
		}
		version, ok := queryEventNumber(fields, "version_no", true, math.MaxUint32)
		if !ok || version == 0 {
			return bad()
		}
		index, ok := queryEventNumber(fields, "image_index", true, 2)
		if !ok {
			return bad()
		}
		child, ok := queryEventString(fields, "child_task_no", true, 64)
		if !ok || !queryChildTaskID.MatchString(child) {
			return bad()
		}
		title, ok := queryEventString(fields, "title", true, 1024)
		if !ok {
			return bad()
		}
		description, ok := queryEventString(fields, "description", false, 4096)
		if !ok {
			return bad()
		}
		result = map[string]any{"artifact_id": id, "artifact_type": kind, "version_no": version, "image_index": index, "child_task_no": child, "title": title}
		if parent != "" {
			result["parent_artifact_id"] = parent
		}
		if description != "" {
			result["description"] = description
		}
	case "document.created":
		no, ok := queryEventString(fields, "document_no", true, 64)
		if !ok || !model.IsAgentDocumentNo(no) {
			return bad()
		}
		version, ok := queryEventNumber(fields, "version_no", true, math.MaxUint32)
		if !ok || version == 0 {
			return bad()
		}
		title, ok := queryEventString(fields, "title", true, 255)
		if !ok || strings.TrimSpace(title) == "" {
			return bad()
		}
		result = map[string]any{"document_no": no, "version_no": version, "title": title}
	case "attachment.processed":
		id, ok := queryEventString(fields, "attachment_id", true, 64)
		if !ok || !runAttachmentID.MatchString(id) {
			return bad()
		}
		status, ok := queryEventString(fields, "status", true, 24)
		if !ok || (status != "ready" && status != "failed") {
			return bad()
		}
		result = map[string]any{"attachment_id": id, "status": status}
	case "run.completed", "run.failed", "run.cancelled":
		status, ok := queryEventString(fields, "status", true, 32)
		if !ok || event.Type != "run."+status {
			return bad()
		}
		code, ok := queryEventString(fields, "error_code", false, 256)
		if !ok {
			return bad()
		}
		code, message := queryError(code)
		result = map[string]any{"task_no": taskNo, "status": status}
		if code != "" {
			result["error_code"], result["error_message"] = code, message
		}
	default:
		return bad()
	}
	encoded, err := json.Marshal(result)
	if err != nil || len(encoded) > 32<<10 {
		return bad()
	}
	return encoded, nil
}

// WatchRunEvents is optional. Repositories without local event signals keep
// the existing polling path and the same authorized RunEvents query.
func (s *QueryService) WatchRunEvents(userID int64, no string) (<-chan struct{}, func()) {
	if s == nil {
		return nil, nil
	}
	if source, ok := s.repo.(model.AgentRunEventSource); ok {
		return source.WatchRunEvents(userID, no)
	}
	return nil, nil
}

func (s *QueryService) RunEvents(ctx context.Context, userID int64, no string, after uint64, limit int) (RunEventPageView, error) {
	if err := s.ready(ctx, userID); err != nil {
		return RunEventPageView{}, err
	}
	if !runTaskID.MatchString(no) {
		return RunEventPageView{}, model.ErrAgentRunInvalid
	}
	limit, err := queryPageLimit("", limit, 100, 100)
	if err != nil {
		return RunEventPageView{}, err
	}
	page, err := s.repo.OwnedRunEvents(ctx, userID, no, after, limit)
	if err != nil {
		return RunEventPageView{}, queryFailure(err)
	}
	if page == nil {
		return RunEventPageView{}, ErrQueryUnavailable
	}
	if page.Run.TaskNo != no {
		return RunEventPageView{}, model.ErrAgentRunNotFound
	}
	if _, err := s.queryRun(page.Run, userID); err != nil {
		return RunEventPageView{}, err
	}
	if len(page.Events) > limit || page.LastEventID < after || page.NextAfterSeq < after || page.NextAfterSeq > page.LastEventID || page.HasMore != (page.NextAfterSeq < page.LastEventID) {
		return RunEventPageView{}, model.ErrAgentQueryResetRequired
	}
	result := RunEventPageView{
		ImageConfirmationPending: page.Run.Status == model.AgentRunStatusRetryWaiting && page.Run.ErrorCode == model.AgentImageConfirmationRequired && !page.Run.CancelRequested,
		Status:                   page.Run.Status,
		Events:                   []RunEventView{},
		LastEventID:              page.LastEventID,
		NextAfterSeq:             page.NextAfterSeq,
		HasMore:                  page.HasMore,
	}
	last := after
	for _, event := range page.Events {
		if last == math.MaxUint64 || event.Seq != last+1 || event.Seq > page.LastEventID {
			return RunEventPageView{}, model.ErrAgentQueryResetRequired
		}
		payload, err := s.queryEventPayload(no, event)
		if err != nil {
			return RunEventPageView{}, err
		}
		result.Events = append(result.Events, RunEventView{Seq: event.Seq, Type: event.Type, Payload: payload})
		last = event.Seq
	}
	if last != page.NextAfterSeq || len(page.Events) == 0 && page.HasMore {
		return RunEventPageView{}, model.ErrAgentQueryResetRequired
	}
	return result, nil
}
