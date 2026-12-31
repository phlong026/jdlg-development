package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"strconv"
	"time"

	"service/model"
)

// Transient tool failures keep the same execution identity for safe
// reconciliation. Persisted capped backoff prevents a dependency outage from
// turning that recovery loop into a request storm.
const runMaxToolRetryBackoff uint32 = 6

func (x *runProcessorExecution) toolRetryDelay() time.Duration {
	if x.state.ToolRetryCount < runMaxToolRetryBackoff {
		x.state.ToolRetryCount++
	}
	delay := 2 * time.Second << (x.state.ToolRetryCount - 1)
	if delay > time.Minute {
		return time.Minute
	}
	return delay
}

func (x *runProcessorExecution) parkToolRetry() (bool, error) {
	// A tool may have changed the in-memory context just before its checkpoint
	// failed. Reopen the last fenced record so recovery never promotes those
	// uncommitted facts merely to persist its backoff counter.
	durable, err := x.p.cipher.Open(x.lease.claim.AgentRunRecord)
	if err != nil {
		return true, x.park("context_invalid", time.Minute, false)
	}
	x.state = durable
	return true, x.park("tool_pending_retry", x.toolRetryDelay(), true)
}

// A run keeps the tools it froze at start, even after they were disabled for
// new runs; only a missing or changed definition parks it.
func (x *runProcessorExecution) toolRuntimeMatches() bool {
	return x.p.tools != nil && x.p.tools.Serves(x.state.Tools)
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
	if x.state.reportTask() && len(x.state.Pending.ToolCalls) != 1 {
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
				args, err := parseImageToolArguments(arguments, ToolInvocation{Claim: x.lease.claim, AttachmentIDs: allowed, SourceArtifactID: x.state.SourceArtifactID, SkipInternalReferenceLookup: true})
				if err != nil || !args.matchesFrozenTarget(x.state.Intent, referenceSubset) {
					return false
				}
				frozenRequested += args.GenerateCount
			}
		}
	}
	extended := runExtended(x.state.Tools)
	for _, call := range x.state.Pending.ToolCalls {
		if x.state.FullBatch && call.Name == "generate_image" && len(x.state.Pending.ToolCalls) != 1 {
			return false
		}
		schema, exists := schemas[call.Name]
		if x.state.DesignPolicy && !x.canOffer(call.Name) {
			return false
		}
		if !exists || !responsesSafeID(call.CallID) || !responsesSafeID(call.OutputItemID) ||
			seen[call.CallID] || call.Started || call.ChildTaskNo != "" || !responsesValidArguments(string(call.Arguments), schema) {
			return false
		}
		if x.state.Version == 2 {
			if call.Name == "generate_image" {
				args, err := parseImageToolArguments(call.Arguments, ToolInvocation{Claim: x.lease.claim, AttachmentIDs: allowed, SourceArtifactID: x.state.SourceArtifactID, SkipInternalReferenceLookup: true})
				if err != nil {
					return false
				}
				if !args.matchesFrozenTarget(x.state.Intent, referenceSubset) {
					return false
				}
				frozenRequested += args.GenerateCount
			} else if !extended {
				// A legacy single-image execution must not invent other tools.
				return false
			}
		}
		seen[call.CallID] = true
	}
	if x.state.Version == 2 {
		if x.state.Intent == nil || (!extended || x.state.DesignPolicy && x.state.Intent.Decision == "execute" && x.state.Intent.Plan.Workflow == "image") && (x.state.Intent.Plan.ExpectedCount == nil || frozenRequested > *x.state.Intent.Plan.ExpectedCount) {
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
	// The sequence is the run-wide call count, so a retried step keeps its own
	// place in progress instead of overwriting the failed attempt.
	code := call.Name + "_" + strconv.FormatUint(uint64(x.state.ToolCount), 10)
	step := &model.AgentRunStep{StepCode: code, StepName: x.p.tools.StepName(code), StepOrder: 99 + x.state.ToolCount, Status: status,
		ToolName: call.Name, ToolCallID: &id, ChildTaskNo: call.ChildTaskNo}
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
		x.state.ToolCount < 1 || int(x.state.ToolCount) > x.budget.toolCalls {
		return true, x.park("context_invalid", time.Minute, false)
	}
	if err := x.lease.fresh(); err != nil {
		return true, err
	}
	// A tool that was interrupted mid model call has its request journaled first.
	if done, err := x.settleToolModelCall(); done {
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
	if first && x.state.RoomChecks && x.state.DesignVersion != 0 && !x.state.Spatial && !x.state.DesignDraft && call.Name == "generate_image" && x.state.Selection.Supports("image_input") {
		call.RoomPhase = "planned"
	}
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
		FrozenTarget: x.state.Intent, FrozenExecution: x.state.Version == 2, CancelRequested: x.lease.userCancel.Load(),
		Model: &runModelCaller{x: x}, Tasks: x.p.Tasks, Assets: x.p.Assets,
		TaskClaim: model.AgentTaskUpdate{RunID: x.lease.claim.Run.ID, UserID: x.lease.claim.Run.UserID, ConversationID: x.lease.claim.Run.ConversationID, LeaseOwner: x.lease.claim.Run.LeaseOwner}}
	if x.state.generalTask() {
		// A regular PDF may be read without adding pages to the design brief.
		invocation.Tasks = nil
	}
	if x.state.DesignDraft {
		invocation.DraftGoalVersion = x.state.DesignVersion
	}
	// Once cancellation is already known, allow the runtime to reconcile/cancel
	// its actual child. Cancelling this operation immediately would strand it.
	timeout := x.p.tools.Timeout(call.Name)
	if timeout <= 0 {
		timeout = toolDefaultTimeout
	}
	if call.RoomPhase != "" {
		timeout += 2 * SpatialReviewToolSpec().Timeout
	}
	ctx, stop := x.lease.operation(!invocation.CancelRequested, timeout)
	var outcome ToolOutcome
	replaySpatial := false
	if x.state.Spatial {
		replaySpatial, err = x.bindSpatial(ctx, &invocation)
		if err == nil && !replaySpatial && call.Name == "review_space" && !first && x.state.RequestSeq > x.state.Pending.UsageRecord.RequestSeq {
			stop()
			return true, x.toolTerminal(model.AgentRunStatusFailed, "provider_outcome_unknown", x.toolStep("failed"), runToolEvent("tool.completed", x.toolStep("failed")))
		}
	} else if x.state.DesignVersion != 0 {
		if call.Name == "generate_image" {
			invocation.DesignTarget, err = x.claimDesignTarget(ctx, &invocation)
		} else {
			err = x.refreshDesign(ctx)
			if err == nil && call.Name == "read_document" {
				invocation.AttachmentIDs = x.design.Sources
			}
			if err == nil && call.Name == "create_style" && len(x.design.StyleRefs) > 0 {
				invocation.RequiredStyleRefs = x.design.StyleRefs
			}
		}
	}
	replayDocument := err == nil && !first && call.Name == "build_document" && x.design != nil && x.design.Document != "" && x.design.DocumentCall == invocation.ExecutionID
	if err == nil && x.state.DesignPolicy && !x.state.Spatial && !replayDocument && !x.canOffer(call.Name) && !(call.Name == "generate_image" && invocation.DesignTarget != nil) {
		err = errDesignNotAllowed
	}
	inline := call.RoomPhase != "" && invocation.DesignTarget != nil && invocation.DesignTarget.Kind == "room_render" && !x.state.Spatial && !invocation.CancelRequested
	var checkFailure string
	if errors.Is(err, errRoomPlanUnclear) {
		checkFailure, err = "room_plan_unclear", nil
	}
	// For a previously claimed room with stale evidence the image runtime
	// must check for a committed child before deciding whether to reject.
	if err == nil && inline && (!invocation.DesignTarget.roomGuidanceRequired || invocation.DesignTarget.roomGuidance != "") {
		err = bindRoomGuidance(ctx, invocation, call)
		if code := roomModelFailure(err); code != "" {
			// The validated extraction failed before a new child was submitted.
			checkFailure = code
			err = x.settleDesign(ctx, invocation, ToolOutcome{Status: "failed"})
		}
	}
	if checkFailure != "" {
		outcome.Status = "failed"
	} else if replaySpatial {
		outcome.Status = "completed"
	} else if err == nil {
		outcome, err = x.p.tools.Advance(ctx, invocation)
	}
	if errors.Is(err, errDesignPrice) {
		outcome, err = ToolOutcome{Status: "failed", ErrorCode: "drawing_unavailable"}, nil
	}
	if errors.Is(err, errDesignNotAllowed) {
		outcome, err = ToolOutcome{Status: "failed", ErrorCode: "image_arguments_invalid"}, nil
	}
	if err == nil && x.state.Spatial {
		if !replaySpatial {
			err = x.settleSpatial(ctx, invocation, outcome)
		}
		if errors.Is(err, errDesignNotAllowed) {
			err = ErrImageToolInvalid
		}
	} else if err == nil && x.state.DesignVersion != 0 && checkFailure == "" {
		err = x.settleDesign(ctx, invocation, outcome)
		if outcome.ErrorCode == "room_plan_unclear" {
			checkFailure = outcome.ErrorCode
		}
		if err == nil && inline && outcome.Status == "completed" && !x.lease.userCancel.Load() {
			err = x.inspectRoom(ctx, invocation, call)
			if err == nil {
				call.roomReady()
			}
			if checkFailure = roomModelFailure(err); checkFailure != "" {
				err = nil
			}
		}
	}
	stop()
	if x.lease.lost.Load() {
		return true, model.ErrAgentRunLeaseLost
	}
	if err == nil && checkFailure != "" {
		step = x.toolStep("failed")
		step.ErrorCode, step.ErrorMessage = checkFailure, runProcessorMessage(checkFailure)
		return true, x.toolTerminal(model.AgentRunStatusFailed, checkFailure, step, runToolEvent("tool.completed", step))
	}
	if errors.Is(err, ErrToolResultInvalid) {
		return true, x.park("tool_result_invalid", time.Minute, false)
	}
	if errors.Is(err, model.ErrAIDrawConflict) || errors.Is(err, model.ErrAgentIntentInvalid) || errors.Is(err, ErrImageToolInvalid) {
		status, code, stepStatus := model.AgentRunStatusFailed, "tool_result_invalid", "failed"
		if x.lease.userCancel.Load() {
			status, code, stepStatus = model.AgentRunStatusCancelled, "user_cancelled", "skipped"
		}
		step = x.toolStep(stepStatus)
		step.ErrorCode, step.ErrorMessage = code, runProcessorMessage(code)
		return true, x.toolTerminal(status, code, step, runToolEvent("tool.completed", step))
	}
	if err != nil {
		var rejected *ResponsesError
		if call.ChildTaskNo == "" && errors.As(err, &rejected) && (rejected.OutcomeUnknown ||
			!rejected.Retryable && (rejected.RequestStarted || rejected.Code == "invalid_input" || rejected.Code == "input_too_large")) {
			// Model usage is recorded before the error reaches this path. An
			// unconfirmed response cannot safely start another billable request.
			code := runResponseErrorCode(rejected.Code)
			if rejected.OutcomeUnknown {
				code = "provider_outcome_unknown"
			} else if call.Name == "analyze_plan" && code == "provider_error" && rejected.HTTPStatus >= 400 && rejected.HTTPStatus < 500 {
				code = "plan_request_rejected"
			}
			log.Printf("[AgentRunProcessor] tool model request ended: run=%d tool=%s code=%s http=%d", x.lease.claim.Run.ID, call.Name, code, rejected.HTTPStatus)
			if x.lease.userCancel.Load() {
				step = x.toolStep("skipped")
				if !rejected.OutcomeUnknown {
					code = "user_cancelled"
				}
				return true, x.toolTerminal(model.AgentRunStatusCancelled, code, step, runToolEvent("tool.completed", step))
			}
			step = x.toolStep("failed")
			step.ErrorCode, step.ErrorMessage = code, runProcessorMessage(code)
			return true, x.toolTerminal(model.AgentRunStatusFailed, code, step, runToolEvent("tool.completed", step))
		}
		// A start/poll timeout does not prove the child failed or was cancelled.
		return x.parkToolRetry()
	}
	if outcome.ChildTaskNo != "" && (!validRunChildTaskNo(outcome.ChildTaskNo) || call.ChildTaskNo != "" && outcome.ChildTaskNo != call.ChildTaskNo) {
		return true, x.park("tool_result_invalid", time.Minute, false)
	}
	if outcome.ChildTaskNo != "" {
		call.ChildTaskNo = outcome.ChildTaskNo
	}
	x.state.ToolRetryCount = 0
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
		// Child-task tools must bring back their task number; the registry
		// enforces that per tool before the outcome reaches here.
		stepStatus = "completed"
	case "failed":
		stepStatus, failure = "failed", "tool_failed"
		// Only our fixed business codes may become public. Upstream/runtime
		// messages are never copied into a Run or persisted event.
		switch outcome.ErrorCode {
		case "provider_outcome_unknown":
			if x.state.Spatial {
				failure = outcome.ErrorCode
			}
		case "image_confirmation_expired", "insufficient_stones", "image_limit_exceeded", "room_plan_unclear", "image_reference_unavailable", "image_arguments_invalid", "drawing_unavailable", "image_generation_failed", "drawing_price_changed", "document_unavailable", "report_arguments_invalid", "section_too_large", "section_text_missing", "project_not_bound":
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
		code := "user_cancelled"
		if failure == "provider_outcome_unknown" {
			code = failure
		}
		return true, x.toolTerminal(model.AgentRunStatusCancelled, code, step, event)
	}
	if (x.state.FullBatch || x.state.Spatial) && failure != "" {
		step.ErrorCode, step.ErrorMessage = failure, runProcessorMessage(failure)
		return true, x.toolTerminal(model.AgentRunStatusFailed, failure, step, event)
	}
	if x.state.Spatial {
		x.state.Phase, x.state.Pending, x.state.ToolIndex = RunPhaseModelReady, nil, 0
		return false, x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusWaitingTool, Stage: model.AgentRunStagePlanNext, Step: step, Events: []model.AgentEventInput{event}}, true)
	}
	if x.state.reportTask() {
		if failure == "" {
			return x.completeReport(outcome.Output, step, event)
		}
		// Only malformed input benefits from asking the model to correct the
		// report. A render/storage failure must never become a text-only win.
		if failure != "report_arguments_invalid" || x.state.ToolFailures > 0 ||
			int(x.state.ToolCount) >= x.budget.toolCalls || int(x.state.RequestSeq)+1 >= x.budget.modelRequests {
			step.ErrorCode, step.ErrorMessage = failure, runProcessorMessage(failure)
			return true, x.toolTerminal(model.AgentRunStatusFailed, failure, step, event)
		}
	}
	var output json.RawMessage
	if failure == "" {
		x.state.ToolFailures = 0
		recordSearchSources(step, outcome.Output)
		if call.Name == "search_project_notes" {
			outcome.Output, err = projectSearchReceipt(outcome.Output)
		}
		if err == nil {
			output, err = BuildResponsesToolOutput(call.CallID, outcome.Output)
		}
	} else if !x.extended() {
		return true, x.toolTerminal(model.AgentRunStatusFailed, failure, step, event)
	} else {
		// Hand the failure back so the model can correct its arguments or
		// explain. Progress keeps the failed attempt with its business reason.
		x.state.ToolFailures++
		step.ErrorCode, step.ErrorMessage = failure, runProcessorMessage(failure)
		output, err = buildToolFailureOutput(call.CallID, failure)
	}
	if err != nil {
		return true, x.toolTerminal(model.AgentRunStatusFailed, "tool_result_invalid", step, event)
	}
	// Images a completed tool stored follow its output, as references only.
	var images json.RawMessage
	if failure == "" && len(outcome.Images) > 0 {
		var err error
		if images, err = toolImageMessage(call.Name, outcome.Images, x.lease.claim.Run.UserID, x.lease.claim.Run.ConversationID); err != nil {
			return true, x.park("tool_result_invalid", time.Minute, false)
		}
	}
	x.state.Replay = append(x.state.Replay, output)
	if images != nil {
		x.state.Replay = append(x.state.Replay, images)
	}
	if x.state.ToolIndex+1 < len(x.state.Pending.ToolCalls) {
		x.state.ToolIndex++
		x.state.ToolCount++
		cp = model.AgentRunCheckpoint{Status: model.AgentRunStatusWaitingTool, Stage: x.toolStep("pending").StepCode, Step: step, Events: []model.AgentEventInput{event}}
	} else {
		x.state.Phase, x.state.Pending, x.state.ToolIndex = RunPhaseModelReady, nil, 0
		cp = model.AgentRunCheckpoint{Status: x.modelStatus(), Stage: x.modelStage(), Step: step, Events: []model.AgentEventInput{event}}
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

// The publication receipt is the answer. Commit it and the completed tool
// together. Recovery can finalize without spending another model request.
func (x *runProcessorExecution) completeReport(raw json.RawMessage, step *model.AgentRunStep, event model.AgentEventInput) (bool, error) {
	var doc struct {
		ID      string `json:"document_no"`
		Title   string `json:"title"`
		Version uint32 `json:"version_no"`
	}
	if json.Unmarshal(raw, &doc) != nil || !model.IsAgentDocumentNo(doc.ID) || !validReportText(doc.Title, 80, false) || doc.Version == 0 {
		step = x.toolStep("failed")
		return true, x.toolTerminal(model.AgentRunStatusFailed, "tool_result_invalid", step, runToolEvent("tool.completed", step))
	}
	text := "已生成《" + doc.Title + reportReceiptSuffix
	x.state.VisibleText, x.state.Phase = text, RunPhaseFinalizing
	x.state.Pending.ToolCalls, x.state.Pending.Text, x.state.Replay = nil, "", nil
	return false, x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusFinalizing, Stage: "finalize_result", Step: step,
		VisibleText: &text, MessageDelta: text, Events: []model.AgentEventInput{event}}, true)
}

// buildToolFailureOutput hands a failed tool back to the model with fixed
// business wording only; upstream messages never enter the context.
func buildToolFailureOutput(callID, code string) (json.RawMessage, error) {
	retryable := code == "image_arguments_invalid" || code == "drawing_unavailable" || code == "image_generation_failed" || code == "section_too_large" || code == "section_text_missing" || code == "report_arguments_invalid"
	payload, err := json.Marshal(struct {
		Status    string `json:"status"`
		ErrorCode string `json:"error_code"`
		Message   string `json:"message"`
		Retryable bool   `json:"retryable"`
	}{Status: "failed", ErrorCode: code, Message: runProcessorMessage(code), Retryable: retryable})
	if err != nil {
		return nil, err
	}
	return BuildResponsesToolOutput(callID, payload)
}

func (x *runProcessorExecution) toolTerminal(status, code string, step *model.AgentRunStep, event model.AgentEventInput) error {
	return x.save(model.AgentRunCheckpoint{Status: status, Stage: step.StepCode, Step: step, ErrorCode: code,
		ErrorMessage: runProcessorMessage(code), Events: []model.AgentEventInput{event}}, false)
}
