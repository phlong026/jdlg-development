package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"service/model"
)

func (x *runProcessorExecution) toolRuntimeMatches() bool {
	if runtime, ok := x.p.tools.(*ImageToolRuntime); ok && (runtime == nil || runtime.draw == nil || runtime.artifacts == nil) {
		return false
	}
	if x.p.tools == nil || len(x.state.Tools) != 1 {
		return false
	}
	current := x.p.tools.Definitions()
	if len(current) != 1 || current[0].Name != x.state.Tools[0].Name || current[0].Name != "generate_image" {
		return false
	}
	old, err := responsesJSONObject(x.state.Tools[0].Parameters, 16<<10)
	if err != nil {
		return false
	}
	next, err := responsesJSONObject(current[0].Parameters, 16<<10)
	if err != nil {
		return false
	}
	a, _ := json.Marshal(old)
	b, _ := json.Marshal(next)
	return bytes.Equal(a, b)
}

func (x *runProcessorExecution) toolSchemas() (map[string]responsesToolSchema, error) {
	defs := make([]ToolDefinition, 0, len(x.state.Tools))
	for _, def := range x.state.Tools {
		defs = append(defs, ToolDefinition{Name: def.Name, Description: def.Description, Parameters: def.Parameters})
	}
	_, schemas, err := buildResponsesParams(ResponsesRequest{ModelID: x.state.Selection.Catalog.ModelID,
		InputItems: []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"validate tool definition"}`)}, Tools: defs})
	return schemas, err
}

func (x *runProcessorExecution) validNewToolCalls() bool {
	schemas, err := x.toolSchemas()
	if err != nil || x.state.Pending == nil {
		return false
	}
	seen := make(map[string]bool)
	frozenRequested := int64(0)
	allowed := x.stateAttachmentIDs()
	referenceSubset := frozenReferenceSubset(x.state.Intent, allowed)
	for _, raw := range x.state.Replay {
		var item struct {
			Type      string          `json:"type"`
			CallID    string          `json:"call_id"`
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(raw, &item) != nil {
			return false
		}
		if item.Type == "function_call" {
			seen[item.CallID] = true
			if x.state.Version == 2 && item.Name == "generate_image" {
				arguments := replayToolArguments(item.Arguments)
				args, err := parseImageToolArguments(arguments, ToolInvocation{AttachmentIDs: allowed, SourceArtifactID: x.state.SourceArtifactID})
				if err != nil || !args.matchesFrozenTarget(x.state.Intent, referenceSubset) {
					return false
				}
				frozenRequested += args.GenerateCount
			}
		}
	}
	for _, call := range x.state.Pending.ToolCalls {
		schema, exists := schemas[call.Name]
		if !exists || call.Name != "generate_image" || !responsesSafeID(call.CallID) || !responsesSafeID(call.OutputItemID) ||
			seen[call.CallID] || call.Started || call.ChildTaskNo != "" || !responsesValidArguments(string(call.Arguments), schema) {
			return false
		}
		if x.state.Version == 2 {
			args, err := parseImageToolArguments(call.Arguments, ToolInvocation{AttachmentIDs: allowed, SourceArtifactID: x.state.SourceArtifactID})
			if err != nil {
				return false
			}
			if !args.matchesFrozenTarget(x.state.Intent, referenceSubset) {
				return false
			}
			frozenRequested += args.GenerateCount
		}
		seen[call.CallID] = true
	}
	if x.state.Version == 2 {
		if x.state.Intent == nil || x.state.Intent.Plan.ExpectedCount == nil || frozenRequested > *x.state.Intent.Plan.ExpectedCount {
			return false
		}
	}
	return true
}

// Responses stores function_call.arguments as a JSON-encoded string. Tool
// arguments are an object, so decode that one transport layer before applying
// the same strict parser used for new calls. Object-shaped legacy replay data
// remains valid for already persisted checkpoints.
func replayToolArguments(raw json.RawMessage) json.RawMessage {
	var encoded string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &encoded) != nil || encoded == "" {
		return raw
	}
	return json.RawMessage(encoded)
}

func (x *runProcessorExecution) stateAttachmentIDs() []string {
	ids := make([]string, 0, len(x.state.Attachments))
	for _, ref := range x.state.Attachments {
		ids = append(ids, ref.ID)
	}
	return ids
}

// Provider call IDs never become public step keys or idempotency keys. The
// internal identity is stable across lease owners, retries and process restarts.
func runToolExecutionID(runID int64, callID string) string {
	hash := sha256.Sum256([]byte(strconv.FormatInt(runID, 10) + "\x00" + callID))
	return "tool_" + hex.EncodeToString(hash[:])
}

func (x *runProcessorExecution) toolStep(status string) *model.AgentRunStep {
	call := x.state.Pending.ToolCalls[x.state.ToolIndex]
	id := runToolExecutionID(x.lease.claim.Run.ID, call.CallID)
	step := &model.AgentRunStep{StepCode: "generate_image_" + strconv.FormatUint(uint64(x.state.ToolCount), 10),
		StepName: "生成效果图", StepOrder: 99 + x.state.ToolCount, Status: status,
		ToolName: "generate_image", ToolCallID: &id, ChildTaskNo: call.ChildTaskNo}
	if status == "completed" {
		step.Progress = 100
	}
	return step
}

func runToolEvent(kind string, step *model.AgentRunStep) model.AgentEventInput {
	value := map[string]any{"step": step.StepCode, "tool": step.ToolName, "status": step.Status, "execution_id": *step.ToolCallID}
	if step.ChildTaskNo != "" {
		value["child_task_no"] = step.ChildTaskNo
	}
	raw, _ := json.Marshal(value)
	return model.AgentEventInput{Type: kind, Payload: raw}
}

func (x *runProcessorExecution) advanceTool() (bool, error) {
	if x.state.Pending == nil || x.state.ToolIndex < 0 || x.state.ToolIndex >= len(x.state.Pending.ToolCalls) ||
		x.state.ToolCount < 1 || x.state.ToolCount > runProcessorMaxTools {
		return true, x.park("context_invalid", time.Minute, false)
	}
	if err := x.lease.fresh(); err != nil {
		return true, err
	}
	call := &x.state.Pending.ToolCalls[x.state.ToolIndex]
	if x.lease.userCancel.Load() && !call.Started && call.ChildTaskNo == "" {
		return true, x.finish(model.AgentRunStatusCancelled, "user_cancelled", x.toolStep("skipped"))
	}
	if !x.toolRuntimeMatches() {
		if !call.Started && call.ChildTaskNo == "" {
			return true, x.finish(model.AgentRunStatusFailed, "tool_runtime_unavailable", x.toolStep("failed"))
		}
		// A child may have committed. Keep its execution ID for reconciliation.
		return true, x.park("tool_runtime_unavailable", time.Minute, false)
	}
	schemas, err := x.toolSchemas()
	schema, known := schemas[call.Name]
	if err != nil || !known || !responsesSafeID(call.CallID) || !responsesSafeID(call.OutputItemID) ||
		!responsesValidArguments(string(call.Arguments), schema) || (call.ChildTaskNo != "" && !validRunChildTaskNo(call.ChildTaskNo)) {
		return true, x.park("context_invalid", time.Minute, false)
	}
	first := !call.Started
	call.Started = true
	step := x.toolStep("running")
	cp := model.AgentRunCheckpoint{Status: model.AgentRunStatusExecutingTool, Stage: step.StepCode, Step: step}
	if first {
		cp.Events = []model.AgentEventInput{runToolEvent("tool.started", step)}
	}
	// Started is durable before Advance. An accepted request with a lost reply
	// is reconciled by the same ExecutionID even before a child number is known.
	if err := x.save(cp, true); err != nil {
		if errors.Is(err, ErrRunContextInvalid) {
			return true, x.park("context_invalid", time.Minute, false)
		}
		return true, err
	}
	if err := x.lease.fresh(); err != nil {
		return true, err
	}
	ids := make([]string, 0, len(x.state.Attachments))
	for _, ref := range x.state.Attachments {
		ids = append(ids, ref.ID)
	}
	claim := x.lease.claim
	claim.Run.ContextCiphertext = ""
	invocation := ToolInvocation{Claim: claim, ExecutionID: *step.ToolCallID,
		Call:        ToolCall{CallID: call.CallID, Name: call.Name, OutputItemID: call.OutputItemID, Arguments: append(json.RawMessage(nil), call.Arguments...)},
		ChildTaskNo: call.ChildTaskNo, AttachmentIDs: ids, SourceArtifactID: x.state.SourceArtifactID,
		FrozenTarget: x.state.Intent, FrozenExecution: x.state.Version == 2, CancelRequested: x.lease.userCancel.Load()}
	// Once cancellation is already known, allow the runtime to reconcile/cancel
	// its actual child. Cancelling this operation immediately would strand it.
	ctx, stop := x.lease.operation(!invocation.CancelRequested, 30*time.Second)
	outcome, err := x.p.tools.Advance(ctx, invocation)
	stop()
	if x.lease.lost.Load() {
		return true, model.ErrAgentRunLeaseLost
	}
	if err != nil {
		// A start/poll timeout does not prove the child failed or was cancelled.
		return true, x.park("tool_pending_retry", 2*time.Second, false)
	}
	if outcome.ChildTaskNo != "" && (!validRunChildTaskNo(outcome.ChildTaskNo) || call.ChildTaskNo != "" && outcome.ChildTaskNo != call.ChildTaskNo) {
		return true, x.park("tool_result_invalid", time.Minute, false)
	}
	if outcome.ChildTaskNo != "" {
		call.ChildTaskNo = outcome.ChildTaskNo
	}
	if err := x.lease.fresh(); err != nil {
		return true, err
	}
	if outcome.Status == "pending" {
		step = x.toolStep("running")
		err := x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusWaitingChildTask, Stage: step.StepCode, Step: step,
			Release: true, RetryAfter: 2 * time.Second}, true)
		if errors.Is(err, ErrRunContextInvalid) {
			return true, x.park("context_invalid", time.Minute, false)
		}
		return true, err
	}
	var stepStatus, failure string
	switch outcome.Status {
	case "completed":
		if call.ChildTaskNo == "" {
			return true, x.park("tool_result_invalid", time.Minute, false)
		}
		stepStatus = "completed"
	case "failed":
		stepStatus, failure = "failed", "tool_failed"
		// Only our fixed business codes may become public. Upstream/runtime
		// messages are never copied into a Run or persisted event.
		switch outcome.ErrorCode {
		case "image_confirmation_expired", "insufficient_stones", "image_limit_exceeded", "image_reference_unavailable", "image_arguments_invalid", "drawing_unavailable", "image_generation_failed":
			failure = outcome.ErrorCode
		}
	case "cancelled":
		stepStatus, failure = "skipped", "tool_cancelled"
	default:
		return true, x.park("tool_result_invalid", time.Minute, false)
	}
	step = x.toolStep(stepStatus)
	event := runToolEvent("tool.completed", step)
	if x.lease.userCancel.Load() {
		return true, x.toolTerminal(model.AgentRunStatusCancelled, "user_cancelled", step, event)
	}
	if failure != "" {
		return true, x.toolTerminal(model.AgentRunStatusFailed, failure, step, event)
	}
	output, err := BuildResponsesToolOutput(call.CallID, outcome.Output)
	if err != nil {
		return true, x.toolTerminal(model.AgentRunStatusFailed, "tool_result_invalid", step, event)
	}
	x.state.Replay = append(x.state.Replay, output)
	if x.state.ToolIndex+1 < len(x.state.Pending.ToolCalls) {
		x.state.ToolIndex++
		x.state.ToolCount++
		cp = model.AgentRunCheckpoint{Status: model.AgentRunStatusWaitingTool, Stage: x.toolStep("pending").StepCode, Step: step, Events: []model.AgentEventInput{event}}
	} else {
		x.state.Phase, x.state.Pending, x.state.ToolIndex = RunPhaseModelReady, nil, 0
		cp = model.AgentRunCheckpoint{Status: model.AgentRunStatusFinalizing, Stage: "finalize_result", Step: step, Events: []model.AgentEventInput{event}}
	}
	if err := x.save(cp, true); err != nil {
		if errors.Is(err, ErrRunContextInvalid) {
			// The current child has a verified terminal result, and later calls
			// have not started. It is now safe to stop without losing live work.
			return true, x.toolTerminal(model.AgentRunStatusFailed, "context_limit", step, event)
		}
		return true, err
	}
	return false, nil
}

func validRunChildTaskNo(value string) bool { return len(value) <= 40 && responsesSafeID(value) }

func (x *runProcessorExecution) toolTerminal(status, code string, step *model.AgentRunStep, event model.AgentEventInput) error {
	return x.save(model.AgentRunCheckpoint{Status: status, Stage: step.StepCode, Step: step, ErrorCode: code,
		ErrorMessage: runProcessorMessage(code), Events: []model.AgentEventInput{event}}, false)
}
