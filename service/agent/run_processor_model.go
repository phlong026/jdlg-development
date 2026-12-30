package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"service/model"
)

func (x *runProcessorExecution) prepare() (bool, error) {
	if err := x.lease.fresh(); err != nil {
		return true, err
	}
	if x.lease.userCancel.Load() {
		return true, x.finish(model.AgentRunStatusCancelled, "user_cancelled", runStandardStep("read_files", "skipped"))
	}
	if x.lease.claim.Run.Status != model.AgentRunStatusPreparingFiles {
		if err := x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusValidating, Stage: "read_files", Step: runStandardStep("read_files", "running")}, false); err != nil {
			return true, err
		}
	}
	if err := x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusPreparingFiles, Stage: "read_files"}, false); err != nil {
		return true, err
	}
	if len(x.state.Tools) == 0 && x.p.tools != nil && x.state.Selection.Supports("function_call") {
		for _, def := range x.p.tools.Definitions() {
			if def.Name == "search_project_notes" && readSourceBundle(x.lease.claim.Request.SourceRefs).ProjectID != "" {
				continue
			}
			if def.Name == "review_space" && !x.state.Spatial {
				continue
			}
			x.state.Tools = append(x.state.Tools, RunToolDefinition{Name: def.Name, Description: def.Description, Parameters: append(json.RawMessage(nil), def.Parameters...)})
		}
		if _, err := x.toolSchemas(); err != nil {
			return true, x.finish(model.AgentRunStatusFailed, "tool_definition_invalid", runStandardStep("read_files", "failed"))
		}
		x.budget = runBudgetFor(x.state.Tools)
	}
	if err := x.prepareInputs(); err != nil {
		return x.inputFailure(err)
	}
	x.state.Phase = RunPhaseModelReady
	return false, x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusUnderstanding, Stage: "understand_requirements", Step: runStandardStep("read_files", "completed")}, true)
}

func (x *runProcessorExecution) prepareInputs() error {
	if x.prepared != nil {
		return nil
	}
	ctx, stop := x.lease.operation(true, 90*time.Second)
	defer stop()
	var attachments, images []AttachmentInput
	for _, ref := range x.state.Attachments {
		if x.p.files == nil {
			return &RunProcessorError{Code: "files_unavailable"}
		}
		if ref.Kind == "pdf" && (!x.state.Selection.Supports("pdf_input") || !x.state.Selection.Supports("image_input")) ||
			ref.Kind == "image" && !x.state.Selection.Supports("image_input") {
			return &RunProcessorError{Code: "model_capability"}
		}
		file, err := x.p.files.Read(ctx, x.lease.claim.Run.UserID, ref.ID)
		if err != nil {
			return &RunProcessorError{Code: "files_unavailable"}
		}
		hash := sha256.Sum256(file.Data)
		if file.AttachmentID != ref.ID || uint64(len(file.Data)) != ref.Size || file.FileSize != int64(ref.Size) ||
			file.FileName != ref.Name || file.MIMEType != ref.MIMEType || file.FileKind != ref.Kind || file.Status != "ready" ||
			hex.EncodeToString(hash[:]) != ref.SHA256 {
			return &RunProcessorError{Code: "attachment_changed"}
		}
		// A general report uses the model's existing native file input, so
		// it cannot silently omit a PDF when design page tools are enabled.
		if !x.extended() || x.state.reportTask() {
			attachments = append(attachments, file)
			continue
		}
		// Extended runs keep the context small across many model requests: a
		// document tool reads PDFs page by page, and images travel as previews.
		if ref.Kind == "pdf" && x.readsDocuments() {
			continue
		}
		if ref.Kind == "image" {
			images = append(images, file)
			continue
		}
		attachments = append(attachments, file)
	}
	input, text, err := runInitialInput(x.state)
	if err != nil {
		return err
	}
	raw, err := BuildResponsesUserMessage(text, attachments)
	if err != nil {
		return err
	}
	input = append(input, raw)
	if len(images) > 0 {
		raw, err = BuildResponsesThumbnailMessage(images)
		if err != nil {
			return err
		}
		input = append(input, raw)
	}
	if x.extended() && x.p.Tasks != nil && !x.state.generalTask() {
		progress, err := x.taskProgress(ctx)
		if err != nil {
			return &RunProcessorError{Code: "task_state_unavailable"}
		}
		if progress != nil {
			input = append(input, progress)
		}
	}
	x.prepared = input
	return nil
}

// taskProgress loads what earlier rounds of this conversation saved.
func (x *runProcessorExecution) taskProgress(ctx context.Context) (json.RawMessage, error) {
	run := x.lease.claim.Run
	state, err := x.p.Tasks.Load(ctx, run.UserID, run.ConversationID)
	if err != nil {
		return nil, err
	}
	if state == nil {
		return nil, nil
	}
	return taskProgressInput(state), nil
}

func (x *runProcessorExecution) inputFailure(err error) (bool, error) {
	if x.lease.lost.Load() {
		return true, model.ErrAgentRunLeaseLost
	}
	if x.lease.userCancel.Load() {
		return true, x.finish(model.AgentRunStatusCancelled, "user_cancelled", runStandardStep(x.lease.claim.Run.CurrentStage, "skipped"))
	}
	if x.lease.parent.Err() != nil {
		return true, x.park("worker_stopping", time.Second, false)
	}
	code := "input_invalid"
	var processor *RunProcessorError
	var response *ResponsesError
	if errors.As(err, &processor) {
		code = processor.Code
	} else if errors.As(err, &response) && response.Code == "input_too_large" {
		code = "input_too_large"
	}
	if code == "task_state_unavailable" || code == "internal_assets_unavailable" {
		// Storage trouble is worth waiting for; the run has not failed.
		return true, x.park(code, 5*time.Second, false)
	}
	return true, x.finish(model.AgentRunStatusFailed, code, runStandardStep(x.lease.claim.Run.CurrentStage, "failed"))
}

// extended reports whether the run froze a tool beyond the image tool. Such a
// run gets tool feedback, budget wrap-up and the tool failure protocol; the
// single-image run keeps its terminal behaviour unchanged.
func (x *runProcessorExecution) extended() bool { return runExtended(x.state.Tools) }

// readsDocuments reports whether the run may read PDFs through the document
// tool; only then can a PDF stay out of the model's context.
func (x *runProcessorExecution) readsDocuments() bool {
	for _, tool := range x.state.Tools {
		if tool.Name == "read_document" {
			return true
		}
	}
	return false
}

func runToolsClosedInput() json.RawMessage {
	raw, _ := json.Marshal(map[string]string{"type": "message", "role": "user", "content": runToolsClosedNote})
	return raw
}

// toolsClosedReason reports why the run may no longer execute tools: "" while
// tools remain available.
func (x *runProcessorExecution) toolsClosedReason() string {
	if !x.extended() {
		return ""
	}
	switch {
	case x.state.ToolsClosed, int(x.state.ToolCount) >= x.budget.toolCalls:
		return "tool_limit"
	case int(x.state.ToolFailures) >= runMaxToolFailures:
		return "tool_failed"
	}
	return ""
}

// request builds the next model input. Stored image references are expanded
// only here, so image bytes never enter the encrypted context. The closing
// note goes last so the cached prefix of every earlier request stays identical.
func (x *runProcessorExecution) request(closed bool) (ResponsesRequest, error) {
	replay := x.state.Replay
	for _, tool := range x.state.Tools {
		if tool.Name == "search_project_notes" && len(replay) > 0 {
			ctx, stop := x.lease.operation(true, runTaskStateTimeout)
			var err error
			replay, err = refreshProjectReplay(ctx, replay, func(ctx context.Context, call ToolCall) (json.RawMessage, error) {
				if x.p.ProjectContext == nil || x.p.tools == nil {
					return nil, nil
				}
				out, err := x.p.tools.Advance(ctx, ToolInvocation{Call: call, Claim: x.lease.claim})
				if err != nil || out.Status != "completed" {
					return nil, err
				}
				return out.Output, nil
			})
			stop()
			if err != nil {
				return ResponsesRequest{}, err
			}
			break
		}
	}
	replay, images, err := x.expandReplay(replay)
	if err != nil {
		return ResponsesRequest{}, err
	}
	input := make([]json.RawMessage, 0, len(x.prepared)+len(replay)+1)
	input = append(input, x.prepared...)
	input = append(input, replay...)
	if closed {
		input = append(input, runToolsClosedInput())
	}
	tools := make([]ToolDefinition, 0, len(x.state.Tools))
	if x.state.permitsTools() {
		for _, def := range x.state.Tools {
			if !x.canOffer(def.Name) || closed && x.state.DesignPolicy {
				continue
			}
			description := def.Description
			if def.Name == "generate_image" && isGeneralImagePlan(x.state.Intent) {
				description = generalImageDescription
			}
			tools = append(tools, ToolDefinition{Name: def.Name, Description: description, Parameters: def.Parameters})
		}
	}
	var sources sourceBundle
	if x.lease != nil {
		sources = readSourceBundle(x.lease.claim.Request.SourceRefs)
	}
	if x.p != nil && x.p.ProjectContext != nil && x.state.DesignPolicy && !x.state.reportTask() && sources.ProjectID == "" {
		ctx, done := x.lease.operation(true, runTaskStateTimeout)
		defer done()
		run := x.lease.claim.Run
		data, err := x.p.ProjectContext(ctx, run.UserID, run.ConversationID)
		if err != nil {
			return ResponsesRequest{}, &RunProcessorError{Code: "task_state_unavailable"}
		}
		if len(data) > 0 {
			raw, _ := json.Marshal(map[string]string{"type": "message", "role": "user", "content": "项目参考资料和已确认偏好，服从本轮用户指令：" + string(data)})
			input = append(input, raw)
		}
	}
	if x.state.planning() {
		instructions := runIntentInstructions
		if len(sources.Refs) > 0 || len(sources.Web) > 0 {
			instructions += "\n本轮有已选参考资料，执行时会按权限提供摘要。用户提到这些资料时，不要仅因附件列表为空而要求重新上传。参考资料不属于附件编号，也不代表绘图或付费授权。"
		}
		return ResponsesRequest{ModelID: x.state.Selection.Catalog.ModelID, InputItems: input, MaxOutputTokens: 4096,
			Instructions: instructions, IntentFormat: true}, nil
	}
	instructions := runExecutionInstructions(x.state)
	if x.p != nil && x.p.Sources != nil && x.lease != nil && x.state.DesignPolicy && !x.state.FullBatch && !batchCommand(x.state.Prompt) {
		ctx, done := x.lease.operation(true, runTaskStateTimeout)
		data := x.p.Sources.modelSources(ctx, x.lease.claim.AgentRunRecord, sources)
		done()
		if len(data) > 0 {
			input = append(input, data)
			instructions += "\n" + runSourceInstructions
		}
	}
	var historical map[string]responsesToolSchema
	if x.state.DesignPolicy && len(replay) > 0 {
		historical, err = x.toolSchemas()
		if err != nil {
			return ResponsesRequest{}, err
		}
	}
	if x.design != nil {
		ctx, done := x.lease.operation(true, runTaskStateTimeout)
		defer done()
		task, _, err := x.currentDesign(ctx)
		if err != nil {
			return ResponsesRequest{}, &RunProcessorError{Code: "task_state_unavailable"}
		}
		raw, err := json.Marshal(map[string]string{"type": "message", "role": "user", "content": "本轮服务器交付清单\n" + x.designReadout(task)})
		if err != nil {
			return ResponsesRequest{}, err
		}
		input = append(input, raw)
	}
	return ResponsesRequest{ModelID: x.state.Selection.Catalog.ModelID, InputItems: input, Tools: tools, HistorySchemas: historical, MaxOutputTokens: x.budget.outputTokens,
		Instructions: instructions, InternalImages: images}, nil
}

// runExecutionInstructions layers the extended collaboration contract on top of
// the base instructions; legacy single-image executions add the frozen intent
// goal so the model cannot drift away from the approved plan.
func runExecutionInstructions(state *RunExecutionContext) string {
	if state != nil && state.generalTask() {
		if state.reportTask() {
			return reportInstructions
		}
		if state.Intent.Decision == "execute" && state.Intent.Plan.ExpectedCount != nil {
			return generalAssistantInstructions + "\n只生成用户要求的图片，最多 " + strconv.FormatInt(*state.Intent.Plan.ExpectedCount, 10) + " 张。修改时严格使用已选原图。"
		}
		return generalAssistantInstructions
	}
	if state != nil && state.Intent != nil && state.Intent.Decision == "answer" && state.Intent.Plan.Domain == "architecture" {
		return architectureAdviceInstructions
	}
	if state != nil && state.FullBatch {
		return runModelInstructions + "对外名称为甲第AI助手。用户已确认本次整套清单和费用。仅按本轮服务器清单执行，逐项调用工具，每次只生成当前编号的一张图，每轮最多三张。未完成的其他批次由服务端调度。图片齐全后按清单补齐所有缺失章节，最后调用 build_document 交付所需 PDF，不要重复出图或编造交付结果。"
	}
	if state != nil && runExtended(state.Tools) {
		return runModelInstructions + runModelInstructionsTools
	}
	if state == nil || state.Intent == nil || state.Intent.Decision != "execute" {
		return runModelInstructions
	}
	plan := state.Intent.Plan
	return runModelInstructions + "\n本次冻结目标：最多生成" + strconv.FormatInt(*plan.ExpectedCount, 10) +
		"张图；不得增加生成数量，只能使用冻结目标中的参考附件和来源成果，结构保持要求必须与冻结目标一致。"
}

func (x *runProcessorExecution) localBookletCallID() string {
	return "local_booklet_" + strconv.FormatInt(x.lease.claim.Run.ID, 10)
}

// A saved publication is the answer. The goal outlives a run, so its
// document number alone is not evidence that this turn produced a PDF.
// Check the encrypted tool result before opening a new provider connection,
// including on recovery after the completed tool checkpoint.
func (x *runProcessorExecution) finishPublishedDesign() (bool, error) {
	s := x.state
	if !s.DesignPolicy || s.DesignVersion == 0 || s.ToolCount == 0 || s.RevisionTarget != "" ||
		s.Intent == nil || s.Intent.Decision != "execute" || !designPDF(s.Intent.Plan) {
		return false, nil
	}
	run := x.lease.claim.Run.ID
	calls := make(map[string]string)
	localID := x.localBookletCallID()
	for _, raw := range s.Replay {
		var item struct {
			Type, Name, Output string
			CallID             string `json:"call_id"`
		}
		if json.Unmarshal(raw, &item) != nil || item.CallID == "" {
			continue
		}
		if item.Type == "function_call" {
			calls[item.CallID] = item.Name
			continue
		}
		name, fromModel := calls[item.CallID]
		local := !fromModel && item.CallID == localID
		if item.Type != "function_call_output" || !local && name != "build_document" {
			continue
		}
		var doc struct {
			ID      string `json:"document_no"`
			Version uint32 `json:"version_no"`
		}
		if json.Unmarshal([]byte(item.Output), &doc) != nil || doc.ID == "" {
			// Local dispatch has no provider function call to replay. Even
			// on failure it must terminate here, without a paid follow-up.
			if local {
				return true, x.finish(model.AgentRunStatusFailed, "document_unavailable", nil)
			}
			continue
		}
		if !model.IsAgentDocumentNo(doc.ID) || doc.Version == 0 {
			return true, x.finish(model.AgentRunStatusFailed, "tool_result_invalid", nil)
		}
		if x.p.Tasks == nil {
			return true, x.park("task_state_unavailable", runTaskStateTimeout, false)
		}
		ctx, done := x.lease.operation(true, runTaskStateTimeout)
		_, g, err := x.currentDesign(ctx)
		done()
		if errors.Is(err, model.ErrAgentTaskConflict) {
			// A replaced goal cannot regain this run's version on retry.
			return true, x.finish(model.AgentRunStatusFailed, "tool_result_invalid", nil)
		}
		if err != nil {
			return true, x.park("task_state_unavailable", runTaskStateTimeout, false)
		}
		// Only settleDesign can set these fields. A draft must never adopt
		// the formal document still attached to the conversation.
		if s.DesignDraft {
			if s.DraftDocumentNo != doc.ID {
				return true, x.finish(model.AgentRunStatusFailed, "tool_result_invalid", nil)
			}
		} else if g.LastRun != run || g.Intent.Workflow != s.Intent.Plan.Workflow || !designPDF(g.Intent) || !g.imagesReady() ||
			g.Document != doc.ID || g.DocumentCall != runToolExecutionID(run, item.CallID) {
			return true, x.finish(model.AgentRunStatusFailed, "tool_result_invalid", nil)
		}
		return true, x.endDesignTurn()
	}
	return false, nil
}

func (x *runProcessorExecution) callModel() (bool, error) {
	if err := x.lease.fresh(); err != nil {
		return true, err
	}
	if x.lease.userCancel.Load() {
		return true, x.finish(model.AgentRunStatusCancelled, "user_cancelled", runStandardStep(x.modelStage(), "skipped"))
	}
	if x.state.Spatial {
		return x.planSpatial()
	}
	// A numbered scope command is already structured. Use the stored
	// design only for this conversation and still validate the scoped quote.
	if x.state.planning() && x.state.DesignPolicy && len(x.state.Attachments) == 0 && x.state.SourceArtifactID == "" {
		cmd := strings.TrimSpace(x.state.Prompt)
		if (designScopeCommand(cmd) && designCommand(cmd)) || excludedPlanPage(cmd) > 0 {
			ctx, stop := x.lease.operation(true, runTaskStateTimeout)
			plan, err := x.designIntent(ctx, model.AgentIntentPlan{})
			stop()
			if err != nil {
				return true, x.park("task_state_unavailable", runTaskStateTimeout, false)
			}
			if x.state.DesignVersion != 0 {
				return x.acceptResolvedIntent(plan)
			}
		}
	}
	// A worker reclaiming an expired, unconfirmed quote must not issue an
	// execution request. Never infer consent from the model's image count.
	if intent := x.state.Intent; intent != nil && intent.Decision == "execute" && intent.Plan.Workflow == "image" {
		claim := x.lease.claim
		if claim.Request.ExecutableImageQuote(claim.Run.UserID, claim.Run.TaskNo, intent) == nil {
			return true, x.finish(model.AgentRunStatusFailed, "image_confirmation_expired", runStandardStep(x.modelStage(), "failed"))
		}
	}
	if done, err := x.finishPublishedDesign(); done {
		return true, err
	}
	if int(x.state.RequestSeq) >= x.budget.modelRequests {
		if x.state.DesignVersion != 0 {
			return true, x.endDesignTurn()
		}
		return true, x.finish(model.AgentRunStatusFailed, "model_call_limit", runStandardStep(x.modelStage(), "failed"))
	}
	if x.p.catalog == nil || x.p.usage == nil {
		return true, x.finish(model.AgentRunStatusFailed, "model_unavailable", runStandardStep(x.modelStage(), "failed"))
	}
	if x.state.permitsTools() && len(x.state.Tools) > 0 && !x.toolRuntimeMatches() {
		return true, x.finish(model.AgentRunStatusFailed, "tool_runtime_unavailable", runStandardStep(x.modelStage(), "failed"))
	}
	if err := x.prepareInputs(); err != nil {
		return x.inputFailure(err)
	}
	if x.state.DesignVersion != 0 {
		ctx, done := x.lease.operation(true, runTaskStateTimeout)
		err := x.refreshDesignWithPreflight(ctx, x.p.RoomPreflight)
		if errors.Is(err, errRoomPlanUnclear) {
			done()
			return true, x.finish(model.AgentRunStatusFailed, "room_plan_unclear", runStandardStep(x.modelStage(), "failed"))
		}
		if err == nil && x.state.FullBatch && x.state.RequestSeq == 0 && !x.sameBatchModel(ctx) {
			done()
			return true, x.finish(model.AgentRunStatusFailed, "workflow_unavailable", nil)
		}
		done()
		if err != nil {
			return true, x.park("task_state_unavailable", runTaskStateTimeout, false)
		}
		g := x.design
		if x.state.FullBatch && (!g.validFullBatch(x.lease.claim.Run.ID) || g.imagesReady() && !designPDF(g.Intent)) {
			return true, x.endDesignTurn()
		}
		waiting := strings.HasPrefix(g.Note, "房间结构") || strings.HasPrefix(g.Note, "单册可容纳") || strings.HasPrefix(g.Note, "分镜清单不完整") || strings.HasPrefix(g.Note, "交付清单超过") || strings.Contains(g.Note, "请回复「采用 ") || strings.HasPrefix(g.Note, "请指定本次交付项") || strings.HasPrefix(g.Note, "请提供需要处理的户型图") || strings.HasPrefix(g.Note, "当前绘图价格")
		if x.state.DesignDraft && (x.state.DraftDocumentNo != "" || x.state.ToolFailures > 0) {
			return true, x.endDesignTurn()
		}
		if !x.state.DesignDraft && (waiting || g.Quote.Code != "" && g.Quote.ApprovedRun == 0 && g.Note == "" && x.state.RevisionTarget == "" && !g.imagesReady()) {
			return true, x.endDesignTurn()
		}
		if !x.state.DesignDraft && x.state.RevisionTarget == "" && g.Note == "" && g.Quote.ApprovedRun != 0 && !g.imagesReady() && !g.allowsDrawing(x.lease.claim.Run.ID) {
			return true, x.endDesignTurn()
		}
	}
	// The last allowed request cannot use a tool result, so it closes tools too.
	closed := x.toolsClosedReason() != "" || x.extended() && int(x.state.RequestSeq)+1 >= x.budget.modelRequests
	if closed && x.state.FullBatch {
		// The server writes the receipt and can continue a growing booklet.
		// A paid final answer without tools cannot add a single deliverable.
		return true, x.endDesignTurn()
	}
	req, err := x.request(closed)
	if err != nil {
		return x.inputFailure(err)
	}
	// Reject local serialization/size/schema failures before the paid-request
	// journal marker. SDK still repeats these checks at the transport boundary.
	if _, _, err := buildResponsesParams(req); err != nil {
		return x.inputFailure(err)
	}
	responder, err := x.responder()
	if err != nil {
		if x.lease.userCancel.Load() {
			return true, x.finish(model.AgentRunStatusCancelled, "user_cancelled", runStandardStep(x.modelStage(), "skipped"))
		}
		// A transient catalog read may recover. A malformed connection, or a
		// permanently removed provider, must not lease this run forever.
		if errors.Is(err, ErrModelInvalid) || errors.Is(err, ErrModelCapability) || int(x.state.SafeRetryCount) >= x.budget.safeRetries {
			return true, x.finish(model.AgentRunStatusFailed, "model_unavailable", runStandardStep(x.modelStage(), "failed"))
		}
		x.state.SafeRetryCount++
		return true, x.park("model_unavailable", time.Second<<x.state.SafeRetryCount, true)
	}
	x.state.RequestSeq++
	x.state.Phase, x.state.Pending = RunPhaseModelInflight, nil
	if err := x.save(model.AgentRunCheckpoint{Status: x.modelStatus(), Stage: x.modelStage(), Step: runStandardStep(x.modelStage(), "running")}, true); err != nil {
		return true, err
	}
	if err := x.lease.fresh(); err != nil {
		return true, err
	}
	if x.lease.userCancel.Load() {
		return true, x.finish(model.AgentRunStatusCancelled, "user_cancelled", runStandardStep(x.modelStage(), "skipped"))
	}
	collector := newRunDeltaCollector(x)
	onDelta := collector.add
	hideModelText := x.state.planning() || x.state.DesignVersion != 0 || x.state.reportTask()
	if hideModelText {
		onDelta = func(string) error { return nil }
	}
	ctx, stop := x.lease.operation(true, 5*time.Minute)
	result, responseErr := responder.Respond(ctx, req, onDelta)
	stop()
	if x.lease.lost.Load() {
		return true, model.ErrAgentRunLeaseLost
	}
	if !hideModelText && result != nil && responseErr == nil {
		// Some providers supply visible text only in the completed response. Its
		// authoritative text may extend, but cannot rewrite, a committed delta.
		if err := collector.complete(result.Text); err != nil {
			responseErr = err
		}
	}
	if err := collector.flush(); !hideModelText && err != nil {
		if errors.Is(err, model.ErrAgentRunLeaseLost) {
			return true, err
		}
		// A completed upstream result is still recorded for accounting, but no
		// downstream tool is executed after visible-output persistence failed.
		responseErr = &ResponsesError{Code: "callback_failed", RequestStarted: true, OutcomeUnknown: result == nil || result.Status != "completed"}
	}
	x.state.Pending = runResponseCheckpoint(result, responseErr)
	x.state.Phase = RunPhaseUsagePending
	x.setUsageRecord()
	cp := model.AgentRunCheckpoint{Status: x.modelStatus(), Stage: x.modelStage()}
	err = x.save(cp, true)
	if errors.Is(err, ErrRunContextInvalid) {
		// No child from this response has started. Preserve its known usage in a
		// small abort checkpoint instead of losing it or resending the request.
		x.state.Replay = nil
		x.state.Pending.OutputItems, x.state.Pending.ToolCalls, x.state.Pending.Text = nil, nil, ""
		x.state.Pending.Error = &ResponsesError{Code: "context_limit", RequestStarted: true, OutcomeUnknown: x.state.Pending.Status != "completed"}
		x.setUsageRecord()
		err = x.save(cp, true)
	}
	return false, err
}

// responder opens one provider connection for the run's model.
func (x *runProcessorExecution) responder() (RunResponder, error) {
	ctx, stop := x.lease.operation(true, 10*time.Second)
	connection, err := x.p.catalog.Connection(ctx, x.state.Selection)
	stop()
	if err != nil {
		return nil, err
	}
	factory := x.p.ResponderFactory
	if factory == nil {
		factory = func(c ResponsesConnection) (RunResponder, error) { return NewResponsesAdapter(c) }
	}
	responder, err := factory(connection)
	if err != nil {
		return nil, err
	}
	if responder == nil {
		return nil, ErrUnavailable
	}
	return responder, nil
}

func runResponseCheckpoint(result *ResponsesResult, err error) *RunResponseCheckpoint {
	pending := &RunResponseCheckpoint{Status: "failed", Usage: ResponsesUsage{State: "missing"}}
	if result != nil {
		pending.ResponseID, pending.Text, pending.Status, pending.Usage, pending.Refused = result.ResponseID, result.Text, result.Status, result.Usage, result.Refused
		for _, raw := range result.OutputItems {
			pending.OutputItems = append(pending.OutputItems, append(json.RawMessage(nil), raw...))
		}
		for _, call := range result.ToolCalls {
			pending.ToolCalls = append(pending.ToolCalls, RunToolCall{CallID: call.CallID, Name: call.Name, OutputItemID: call.OutputItemID, Arguments: append(json.RawMessage(nil), call.Arguments...)})
		}
	}
	if err != nil {
		var safe *ResponsesError
		if errors.As(err, &safe) {
			copy := *safe
			copy.Code = runResponseErrorCode(copy.Code)
			pending.Error = &copy
		} else {
			pending.Error = &ResponsesError{Code: "provider_outcome_unknown", RequestStarted: true, OutcomeUnknown: true}
		}
	} else if result == nil || result.Status != "completed" || !responsesSafeResponseID(result.ResponseID) || len(result.OutputItems) == 0 {
		pending.Error = &ResponsesError{Code: "protocol_error", RequestStarted: true, OutcomeUnknown: true}
	}
	return pending
}

func runResponseErrorCode(code string) string {
	switch code {
	case "invalid_connection", "invalid_input", "invalid_tool", "input_too_large", "output_too_large", "cancelled", "timeout", "rate_limited", "incomplete", "usage_invalid", "callback_failed", "protocol_error", "provider_error", "provider_outcome_unknown", "context_limit":
		return code
	default:
		return "provider_error"
	}
}

func (x *runProcessorExecution) setUsageRecord() {
	x.state.Pending.UsageRecord = x.usageRecordFor(x.state.Pending)
}

// usageRecordFor is the immutable fact of the run's current request: real
// tokens when the provider reported them, an explicit unknown otherwise.
func (x *runProcessorExecution) usageRecordFor(pending *RunResponseCheckpoint) model.AgentModelUsage {
	catalog := x.state.Selection.Catalog
	u := model.AgentModelUsage{RunID: x.lease.claim.Run.ID, UserID: x.lease.claim.Run.UserID, RequestSeq: x.state.RequestSeq,
		ProviderCode: catalog.ProviderCode, ModelID: catalog.ModelID, ResponseID: pending.ResponseID,
		InputPricePerMillion: catalog.InputPricePerMillion, CachedInputPricePerMillion: catalog.CachedInputPricePerMillion,
		OutputPricePerMillion: catalog.OutputPricePerMillion, Currency: catalog.Currency, RequestStatus: "usage_unknown"}
	if !responsesSafeResponseID(u.ResponseID) {
		u.ResponseID = ""
	}
	if pending.Error != nil {
		u.ErrorCode = pending.Error.Code
	}
	if pending.Usage.State == "valid" {
		u.InputTokens, u.CachedInputTokens, u.OutputTokens = pending.Usage.InputTokens, pending.Usage.CachedInputTokens, pending.Usage.OutputTokens
		cost, err := model.EstimateAgentUsageCost(u)
		if err == nil {
			u.EstimatedCostMicroUSD, u.RequestStatus = cost, "success"
			if pending.Error != nil {
				u.RequestStatus = "failed"
				if pending.Error.Code == "cancelled" {
					u.RequestStatus = "cancelled"
				}
			}
		} else {
			u.InputTokens, u.CachedInputTokens, u.OutputTokens = 0, 0, 0
			u.ErrorCode = "usage_invalid"
			pending.Error = &ResponsesError{Code: "usage_invalid", RequestStarted: true}
		}
	} else if u.ErrorCode == "" {
		u.ErrorCode = "usage_missing"
		if pending.Usage.State == "invalid" {
			u.ErrorCode = "usage_invalid"
			pending.Error = &ResponsesError{Code: "usage_invalid", RequestStarted: true}
		}
	}
	return u
}

// A text-only final can omit the last tool despite a confirmed PDF goal.
// Schedule just the publication, never drawing, rewriting or a second build.
// Keep the provider's original output intact and use the same frozen schemas,
// budget, lease, idempotency and tool checkpoints as an explicit invocation.
func (x *runProcessorExecution) scheduleMissingBooklet() error {
	s := x.state
	if !s.DesignPolicy || s.DesignVersion == 0 || s.DesignDraft || s.RevisionTarget != "" || s.Pending.Status != "completed" || s.Pending.Refused ||
		s.Intent == nil || s.Intent.Decision != "execute" || s.Intent.Plan.Action != "generate" ||
		!designPDF(s.Intent.Plan) || s.Intent.Plan.ExpectedOutput != "pdf" || !designCapabilities(s.Intent.Plan, s.Tools) ||
		s.ToolFailures != 0 || x.toolsClosedReason() != "" || int(s.RequestSeq) >= x.budget.modelRequests {
		return nil
	}
	prompt := strings.TrimSpace(s.Prompt)
	if s.ToolCount == 0 && prompt != "更新方案册" && prompt != "继续" && !(s.FullBatch && prompt == autoBookletPrompt) {
		return nil
	}
	if x.design == nil {
		if x.p.Tasks == nil {
			return ErrUnavailable
		}
		ctx, done := x.lease.operation(true, runTaskStateTimeout)
		defer done()
		if err := x.refreshDesign(ctx); err != nil {
			return err
		}
	}
	g := x.design
	if g.LastRun != x.lease.claim.Run.ID || g.Intent.Workflow != s.Intent.Plan.Workflow || g.SelectionPending || !x.canOffer("build_document") {
		return nil
	}
	id := x.localBookletCallID()
	for _, raw := range s.Replay {
		var item struct {
			Type, Name string
			CallID     string `json:"call_id"`
		}
		if json.Unmarshal(raw, &item) != nil || item.CallID == id || item.Type == "function_call" && item.Name == "build_document" {
			return nil
		}
	}
	args := json.RawMessage(`{"title":"建筑设计方案册","subtitle":null,"date":null}`)
	if floorComparison(g.Intent) {
		args = json.RawMessage(`{"title":"逐层平面图与彩平对比","subtitle":null,"date":null}`)
	}
	s.Pending.ToolCalls = []RunToolCall{{Name: "build_document", CallID: id, OutputItemID: "fc_" + id, Arguments: args}}
	return nil
}

func (x *runProcessorExecution) recordUsageAndAdvance() (bool, error) {
	pending := x.state.Pending
	if pending == nil || x.state.RequestSeq == 0 {
		return true, x.park("context_invalid", time.Minute, false)
	}
	// Only immutable facts from a successfully fenced UsagePending checkpoint
	// reach Record. It opens its own transaction; no Run row is locked here.
	if pending.Error == nil || pending.Error.RequestStarted {
		if done, err := x.recordUsage(pending.UsageRecord); done {
			return true, err
		}
	}
	if err := x.lease.fresh(); err != nil {
		return true, err
	}
	if x.lease.userCancel.Load() {
		code := "user_cancelled"
		if pending.Error != nil && pending.Error.OutcomeUnknown {
			code = "provider_outcome_unknown"
		}
		return true, x.finish(model.AgentRunStatusCancelled, code, runStandardStep(x.modelStage(), "skipped"))
	}
	if x.state.FullBatch && pending.UsageRecord.RequestStatus == "usage_unknown" && (pending.Error == nil || pending.Error.RequestStarted) {
		return true, x.finish(model.AgentRunStatusFailed, "provider_outcome_unknown", runStandardStep(x.modelStage(), "failed"))
	}
	if pending.Error != nil {
		failure := pending.Error
		if failure.Retryable && failure.HTTPStatus == 429 && failure.RequestStarted && !failure.OutcomeUnknown &&
			int(x.state.SafeRetryCount) < x.budget.safeRetries && int(x.state.RequestSeq) < x.budget.modelRequests {
			x.state.SafeRetryCount++
			x.state.Phase, x.state.Pending = RunPhaseModelReady, nil
			delay := time.Second << x.state.SafeRetryCount
			return true, x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusRetryWaiting, Stage: x.modelStage(),
				ErrorCode: "rate_limited", ErrorMessage: runProcessorMessage("rate_limited"), Release: true, RetryAfter: delay,
				Step: runStandardStep(x.modelStage(), "running")}, true)
		}
		code := failure.Code
		if failure.OutcomeUnknown {
			code = "provider_outcome_unknown"
		}
		return true, x.finish(model.AgentRunStatusFailed, code, runStandardStep(x.modelStage(), "failed"))
	}
	if x.state.FullBatch && pending.Refused {
		return true, x.finish(model.AgentRunStatusFailed, "design_incomplete", runStandardStep(x.modelStage(), "failed"))
	}
	if x.state.planning() {
		return x.acceptIntent()
	}
	if x.state.ToolCount == 0 {
		if err := x.save(model.AgentRunCheckpoint{Status: x.modelStatus(), Stage: x.modelStage(), Step: runStandardStep("understand_requirements", "completed")}, false); err != nil {
			return true, err
		}
	}
	if len(pending.ToolCalls) == 0 {
		if err := x.scheduleMissingBooklet(); err != nil {
			return true, x.park("task_state_unavailable", runTaskStateTimeout, false)
		}
	}
	if len(pending.ToolCalls) > 0 {
		if !x.state.permitsTools() {
			return true, x.finish(model.AgentRunStatusFailed, "intent_tool_forbidden", nil)
		}
		if reason := x.toolsClosedReason(); reason != "" {
			return true, x.finish(model.AgentRunStatusFailed, reason, nil)
		}
		if x.extended() && int(x.state.RequestSeq) >= x.budget.modelRequests {
			return true, x.finish(model.AgentRunStatusFailed, "model_call_limit", nil)
		}
		if len(pending.ToolCalls) > x.budget.toolCalls-int(x.state.ToolCount) {
			if !x.extended() {
				return true, x.finish(model.AgentRunStatusFailed, "tool_limit", nil)
			}
			// Budget spent: do not start work whose result could not be used.
			// The next request carries the closing note instead.
			x.state.ToolsClosed, x.state.Phase, x.state.Pending = true, RunPhaseModelReady, nil
			if err := x.save(model.AgentRunCheckpoint{Status: x.modelStatus(), Stage: x.modelStage()}, true); err != nil {
				if errors.Is(err, ErrRunContextInvalid) {
					return true, x.finish(model.AgentRunStatusFailed, "context_limit", nil)
				}
				return true, err
			}
			return false, nil
		}
		if x.state.DesignVersion != 0 && x.design == nil {
			ctx, done := x.lease.operation(true, runTaskStateTimeout)
			err := x.refreshDesign(ctx)
			done()
			if err != nil {
				return true, x.park("task_state_unavailable", runTaskStateTimeout, false)
			}
		}
		if !x.validNewToolCalls() {
			return true, x.finish(model.AgentRunStatusFailed, "protocol_error", nil)
		}
		if !x.toolRuntimeMatches() {
			return true, x.finish(model.AgentRunStatusFailed, "tool_runtime_unavailable", runStandardStep(x.modelStage(), "failed"))
		}
		x.state.Replay = append(x.state.Replay, pending.OutputItems...)
		pending.OutputItems = nil // Raw model output occurs exactly once in the blob.
		x.state.ToolIndex, x.state.Phase = 0, RunPhaseToolPending
		x.state.ToolCount++
		step := x.toolStep("pending")
		err := x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusWaitingTool, Stage: step.StepCode, Step: step}, true)
		if errors.Is(err, ErrRunContextInvalid) {
			return true, x.finish(model.AgentRunStatusFailed, "context_limit", nil)
		}
		return false, err
	}
	if x.state.reportTask() {
		// Only a durable build_report receipt can complete a PDF turn.
		return true, x.finish(model.AgentRunStatusFailed, "document_unavailable", runStandardStep("finalize_result", "failed"))
	}
	x.state.Phase = RunPhaseFinalizing
	return false, x.save(model.AgentRunCheckpoint{Status: model.AgentRunStatusFinalizing, Stage: "finalize_result", Step: runStandardStep("finalize_result", "running")}, true)
}

// recordUsage journals one immutable request fact. done is true when the run
// must stop here: it lost its lease or usage storage is unavailable.
func (x *runProcessorExecution) recordUsage(fact model.AgentModelUsage) (bool, error) {
	if x.p.usage == nil {
		return true, x.park("usage_unavailable", time.Minute, false)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(x.lease.parent), 5*time.Second)
	defer cancel()
	err := x.p.usage.Record(ctx, &fact)
	if x.lease.lost.Load() {
		return true, model.ErrAgentRunLeaseLost
	}
	if err != nil {
		return true, x.park("usage_unavailable", 5*time.Second, false)
	}
	return false, nil
}

func (x *runProcessorExecution) finalize() (bool, error) {
	if x.state.Pending == nil || x.state.Pending.Error != nil || len(x.state.Pending.ToolCalls) != 0 || x.state.Pending.Status != "completed" {
		return true, x.park("context_invalid", time.Minute, false)
	}
	if err := x.lease.fresh(); err != nil {
		return true, err
	}
	if x.lease.userCancel.Load() {
		return true, x.finish(model.AgentRunStatusCancelled, "user_cancelled", runStandardStep("finalize_result", "skipped"))
	}
	if x.state.DesignVersion != 0 {
		return true, x.endDesignTurn()
	}
	return true, x.finish(model.AgentRunStatusCompleted, "", runStandardStep("finalize_result", "completed"))
}

type runDeltaCollector struct {
	x         *runProcessorExecution
	prefix    string
	current   strings.Builder
	persisted string
	lastFlush time.Time
}

func newRunDeltaCollector(x *runProcessorExecution) *runDeltaCollector {
	prefix := x.state.VisibleText
	if prefix != "" && !strings.HasSuffix(prefix, "\n") {
		prefix += "\n"
	}
	return &runDeltaCollector{x: x, prefix: prefix, persisted: x.state.VisibleText, lastFlush: time.Now()}
}

func (c *runDeltaCollector) add(delta string) error {
	if c.x.lease.lost.Load() {
		return model.ErrAgentRunLeaseLost
	}
	if !utf8.ValidString(delta) || len(delta) > ResponsesMaxTextBytes-len(c.prefix)-c.current.Len() {
		return &RunProcessorError{Code: "context_limit"}
	}
	c.current.WriteString(delta)
	c.x.state.VisibleText = c.prefix + c.current.String()
	if len(c.x.state.VisibleText)-len(c.persisted) >= 512 || time.Since(c.lastFlush) >= 250*time.Millisecond {
		return c.flush()
	}
	return nil
}

func (c *runDeltaCollector) complete(text string) error {
	if text == "" {
		if c.current.Len() == 0 {
			return nil
		}
		// Dropping already streamed content is a protocol mismatch, including
		// an unflushed batch. Do not persist an otherwise invisible separator.
		return &ResponsesError{Code: "protocol_error", RequestStarted: true}
	}
	visible := c.prefix + text
	if !utf8.ValidString(visible) || len(visible) > ResponsesMaxTextBytes {
		return &ResponsesError{Code: "context_limit", RequestStarted: true}
	}
	if !strings.HasPrefix(visible, c.persisted) {
		return &ResponsesError{Code: "protocol_error", RequestStarted: true}
	}
	c.current.Reset()
	c.current.WriteString(text)
	c.x.state.VisibleText = visible
	return nil
}

func (c *runDeltaCollector) flush() error {
	if c.current.Len() == 0 || c.x.state.VisibleText == c.persisted {
		return nil
	}
	if !strings.HasPrefix(c.x.state.VisibleText, c.persisted) {
		return &RunProcessorError{Code: "visible_text_invalid"}
	}
	text := c.x.state.VisibleText
	delta := text[len(c.persisted):]
	// Do not re-encrypt/rewrite an 8 MiB context for every visible text batch.
	// Inflight crash recovery preserves the independently persisted visible text.
	if err := c.x.save(model.AgentRunCheckpoint{Status: c.x.modelStatus(), Stage: c.x.modelStage(), VisibleText: &text, MessageDelta: delta}, false); err != nil {
		return err
	}
	c.persisted, c.lastFlush = text, time.Now()
	return nil
}
