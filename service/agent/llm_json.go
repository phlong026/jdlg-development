package agent

import (
	"context"
	"encoding/json"
	"errors"

	"service/model"
)

var (
	// ErrModelCallLimit means the run's request budget is spent; nothing was sent.
	ErrModelCallLimit = errors.New("agent run model request limit reached")
	// ErrModelCallInvalid means the result or its recovery record could not be used.
	ErrModelCallInvalid = errors.New("agent model call invalid")
)

// runModelCaller is the ModelCaller handed to tools. Each request is journaled
// around the provider call: an unknown-usage fact before it is sent and the
// real fact once it returns, so a crash can only backfill one of them.
type runModelCaller struct{ x *runProcessorExecution }

func (c *runModelCaller) JSON(ctx context.Context, call ModelJSONCall) (json.RawMessage, error) {
	x := c.x
	if x.lease.lost.Load() {
		return nil, model.ErrAgentRunLeaseLost
	}
	if x.lease.userCancel.Load() {
		return nil, context.Canceled
	}
	room := x.state.roomTool()
	if room != nil && len(room.RoomReply) > 0 {
		if room.RoomInput != roomCallInput(call) {
			return nil, ErrModelCallInvalid
		}
		return room.RoomReply, nil
	}
	if x.state.ToolModelCall != nil || int(x.state.RequestSeq) >= x.budget.modelRequests {
		return nil, ErrModelCallLimit
	}
	tokens := call.MaxOutputTokens
	if tokens <= 0 {
		tokens = x.budget.outputTokens
	}
	userMessage, err := json.Marshal(map[string]any{"type": "message", "role": "user", "content": call.UserContent})
	if err != nil {
		return nil, &ResponsesError{Code: "invalid_input"}
	}
	req := ResponsesRequest{ModelID: x.state.Selection.Catalog.ModelID, ReasoningEffort: x.state.Selection.ReasoningEffort, Instructions: call.Instructions, InputItems: []json.RawMessage{userMessage},
		MaxOutputTokens: tokens, OutputSchema: call.Schema, SchemaName: call.SchemaName}
	// Refuse a malformed request before it consumes a request sequence.
	if _, _, err := buildResponsesParams(req); err != nil {
		return nil, err
	}
	responder, err := x.responder()
	if err != nil {
		return nil, err
	}
	if room != nil {
		switch call.SchemaName {
		case "room_brief":
			room.RoomPhase = "brief"
		case "spatial_check":
			room.RoomPhase = "review"
		default:
			return nil, ErrModelCallInvalid
		}
	}
	x.state.RequestSeq++
	x.state.ToolModelCall = &RunToolModelCall{Purpose: call.Purpose, Fact: x.usageRecordFor(&RunResponseCheckpoint{Status: "failed", Usage: ResponsesUsage{State: "missing"}})}
	if err := x.saveToolModelCall(); err != nil {
		// Nothing was sent: give the sequence back.
		x.state.RequestSeq--
		x.state.ToolModelCall = nil
		return nil, err
	}
	result, responseErr := responder.Respond(ctx, req, nil)
	if x.lease.lost.Load() {
		return nil, model.ErrAgentRunLeaseLost
	}
	pending := runResponseCheckpoint(result, responseErr)
	x.state.ToolModelCall = &RunToolModelCall{Purpose: call.Purpose, Fact: x.usageRecordFor(pending), Done: true}
	if room != nil {
		if pending.Error == nil && x.state.ToolModelCall.Fact.RequestStatus == "success" && !result.Refused && len(result.ToolCalls) == 0 {
			room.cacheRoomReply(call, result.Text)
		} else if failure := pending.Error; failure != nil && !failure.OutcomeUnknown && failure.Retryable {
			x.state.ToolModelCall.RoomRetryable = true
			room.roomReady()
			if call.SchemaName == "room_brief" {
				room.RoomPhase = "planned"
			}
		}
	}
	// The result is durable before it is journaled, so a retry rewrites the same fact.
	if err := x.saveToolModelCall(); err != nil {
		return nil, err
	}
	unknown := x.state.ToolModelCall.Fact.RequestStatus == "usage_unknown"
	if done, err := x.recordUsage(x.state.ToolModelCall.Fact); done {
		return nil, err
	}
	x.state.ToolModelCall = nil
	if err := x.saveToolModelCall(); err != nil {
		return nil, err
	}
	if room != nil && pending.Error != nil && pending.Error.Retryable && !pending.Error.OutcomeUnknown {
		return nil, pending.Error
	}
	if unknown && room != nil {
		return nil, &ResponsesError{Code: "provider_outcome_unknown", RequestStarted: true, OutcomeUnknown: true}
	}
	if responseErr != nil {
		return nil, responseErr
	}
	if pending := runResponseCheckpoint(result, nil); pending.Error != nil {
		return nil, pending.Error
	}
	if !json.Valid([]byte(result.Text)) || result.Refused || len(result.ToolCalls) > 0 {
		return nil, ErrModelCallInvalid
	}
	return json.RawMessage(result.Text), nil
}

// saveToolModelCall persists the tool model call journal under the running step.
func (x *runProcessorExecution) saveToolModelCall() error {
	err := x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusExecutingTool, Stage: x.lease.claim.Run.CurrentStage}, true)
	if errors.Is(err, ErrRunContextInvalid) {
		return ErrModelCallInvalid
	}
	return err
}

// settleToolModelCall records a recovered request. The journal does not contain
// the model's result for legacy tools. A sealed room reply, however, can
// complete the original request without calling the provider again.
func (x *runProcessorExecution) settleToolModelCall() (bool, error) {
	call := x.state.ToolModelCall
	if call == nil {
		return false, nil
	}
	if done, err := x.recordUsage(call.Fact); done {
		return true, err
	}
	if err := x.lease.fresh(); err != nil {
		return true, err
	}
	if x.state.roomBackoffPending() {
		x.state.ToolModelCall = nil
		return true, x.park("tool_pending_retry", x.toolRetryDelay(), true)
	}
	if room := x.state.roomTool(); room != nil && call.Done && call.Fact.RequestStatus == "success" && len(room.RoomReply) > 0 {
		x.state.ToolModelCall = nil
		if err := x.saveToolModelCall(); err != nil {
			return true, err
		}
		return false, nil
	}
	const code = "provider_outcome_unknown"
	status, stepStatus := model.AgentRunStatusFailed, "failed"
	if x.lease.userCancel.Load() {
		status, stepStatus = model.AgentRunStatusCancelled, "skipped"
	}
	step := x.toolStep(stepStatus)
	step.ErrorCode, step.ErrorMessage = code, runProcessorMessage(code)
	return true, x.toolTerminal(status, code, step, runToolEvent("tool.completed", step))
}
