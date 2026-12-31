package agent

import (
	"context"
	"errors"
	"log"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"service/model"
)

// DocumentStore reads a conversation's recent documents and the immutable
// document published by one run. It is optional before M3 is wired.
type DocumentStore interface {
	ListOwned(context.Context, int64, int64) ([]model.AgentDocument, error)
	ListOwnedBooklets(context.Context, int64, int64) ([]model.AgentDocument, error)
	FindByRun(context.Context, int64, int64, int64) (*model.AgentDocument, error)
}

type QueryService struct {
	// Advertise review actions only alongside the design-plan API.
	PlanReviewEnabled bool
	PageBooks         *PageBookService
	Sources           *RunSourceService
	spatialPrice      spatialPrice
	repo              QueryRepository
	attachments       QueryPreviewSigner
	artifacts         QueryPreviewSigner
	steps             StepNamer
	documents         DocumentStore
}

// Historical tool steps remain readable when their runtimes are unavailable.
func NewQueryService(repo QueryRepository, attachments, artifacts QueryPreviewSigner, steps StepNamer) *QueryService {
	return &QueryService{repo: repo, attachments: attachments, artifacts: artifacts, steps: steps}
}

// SetDocuments attaches the document store; called once during wiring.
func (s *QueryService) SetDocuments(store DocumentStore) { s.documents = store }

// documentView builds the public handle from a trusted stored record.
func documentView(ctx context.Context, signer QueryPreviewSigner, userID, conversationID int64, doc model.AgentDocument) (QueryDocumentView, error) {
	if doc.UserID != userID || doc.ConversationID != conversationID || doc.RunID <= 0 || doc.VersionNo < 1 || doc.Title == "" || doc.ObjectKey == "" || doc.CoverObjectKey == "" {
		return QueryDocumentView{}, ErrQueryUnavailable
	}
	if signer == nil {
		return QueryDocumentView{}, ErrQueryUnavailable
	}
	var cover string
	name := path.Base(doc.CoverObjectKey)
	if name != placeholderCoverName && isDocumentCoverKey(doc.CoverObjectKey) &&
		doc.CoverObjectKey == proposalObjectPrefix(userID, conversationID, doc.RunID)+name {
		cover = queryPreview(ctx, signer, doc.CoverObjectKey)
	}
	return QueryDocumentView{DocumentNo: doc.DocumentNo, ParentDocumentNo: doc.ParentDocumentNo,
		RunID: doc.RunID, VersionNo: doc.VersionNo, Title: doc.Title,
		CoverURL: cover, CoverUnavailable: cover == "",
		DownloadURL: "/api/v1/miniprogram/agent/task/download-document-file?document_no=" + url.QueryEscape(doc.DocumentNo)}, nil
}

var queryChildTaskID = regexp.MustCompile(`^agt_[0-9a-f]{28}$`)

func queryFailure(err error) error {
	for _, known := range []error{model.ErrAgentRunNotFound, model.ErrAgentRunInvalid, model.ErrAgentQueryResetRequired} {
		if errors.Is(err, known) {
			return known
		}
	}
	return ErrQueryUnavailable
}

func (s *QueryService) ready(ctx context.Context, userID int64) error {
	if ctx == nil || userID <= 0 {
		return model.ErrAgentRunInvalid
	}
	if s == nil || s.repo == nil || ctx.Err() != nil {
		return ErrQueryUnavailable
	}
	return nil
}

func queryText(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

func queryRunStatus(value string) bool {
	switch value {
	case model.AgentRunStatusQueued, model.AgentRunStatusValidating, model.AgentRunStatusPreparingFiles, model.AgentRunStatusUnderstanding, model.AgentRunStatusWaitingTool, model.AgentRunStatusExecutingTool, model.AgentRunStatusWaitingChildTask, model.AgentRunStatusFinalizing, model.AgentRunStatusRetryWaiting, model.AgentRunStatusCompleted, model.AgentRunStatusFailed, model.AgentRunStatusCancelRequested, model.AgentRunStatusCancelled:
		return true
	}
	return false
}

// Use the live registry when present, otherwise only display known historical
// labels. Querying old tasks must never register tools or trust saved labels.
func (s *QueryService) stepName(code string) string {
	switch code {
	case "read_files":
		return "读取资料"
	case "understand_requirements":
		return "理解需求"
	case "finalize_result":
		return "整理最终结果"
	}
	tool, _, ok := parseRunToolStep(code)
	if !ok {
		return ""
	}
	if s != nil && s.steps != nil {
		if name := s.steps.StepName(code); name != "" {
			return name
		}
	}
	switch tool {
	case "generate_image":
		return ImageToolSpec().Label
	case "read_document":
		return ReadDocumentToolSpec().Label
	case "analyze_plan":
		return AnalyzePlanToolSpec().Label
	case "create_style":
		return CreateStyleToolSpec().Label
	case "save_section":
		return SaveSectionToolSpec().Label
	case "build_document":
		return BuildDocumentToolSpec().Label
	case "build_report":
		return BuildReportToolSpec().Label
	case "search_templates":
		return SearchTemplatesToolSpec().Label
	case "search_project_notes":
		return SearchProjectNotesToolSpec().Label
	}
	return ""
}

func (s *QueryService) validStage(stage string) bool {
	return stage == "" || stage == "queued" || stage == model.AgentRunStagePlanNext || s.stepName(stage) != ""
}
func queryStepStatus(status string) bool {
	switch status {
	case "pending", "running", "completed", "failed", "skipped":
		return true
	}
	return false
}

// Error details come from a stable business mapping, never a saved provider
// response or a raw SQL/storage error. Unknown codes are not echoed.
func queryError(code string) (string, string) {
	if code == "" {
		return "", ""
	}
	if runResponseErrorCode(code) == code {
		return code, runProcessorMessage(code)
	}
	switch code {
	case "model_unavailable", "user_cancelled", "context_key_unavailable", "context_invalid", "attachment_changed", "files_unavailable", "tool_limit", "model_call_limit", "tool_pending_retry", "tool_runtime_unavailable", "tool_result_invalid", "tool_failed", "tool_cancelled", "insufficient_stones", "image_limit_exceeded", "room_plan_unclear", "image_reference_unavailable", "image_arguments_invalid", "drawing_unavailable", "image_generation_failed", "usage_unavailable", "usage_missing", "model_capability", "tool_definition_invalid", "visible_text_invalid", "task_state_unavailable", "internal_assets_unavailable":
		return code, runProcessorMessage(code)
	case model.AgentImageConfirmationRequired, "image_confirmation_expired", "plan_request_rejected", "intent_invalid", "intent_tool_forbidden", "workflow_unavailable", "drawing_price_changed", "design_incomplete", "document_unavailable", "report_arguments_invalid", "section_too_large", "section_text_missing", "project_not_bound":
		return code, runProcessorMessage(code)
	}
	return "task_unavailable", runProcessorMessage("task_unavailable")
}

// Older runs have no HTTP status. Name the failed service without inferring
// whether the provider rejected the request or processed it.
func queryStageError(code, stage string) (string, string) {
	if tool, _, ok := parseRunToolStep(stage); ok && tool == "analyze_plan" && code == "provider_error" {
		return code, "平面图识别服务未能完成本次识别。请保留原任务并联系平台核查。"
	}
	return queryError(code)
}

func (s *QueryService) queryRun(record model.AgentQueryRun, userID int64) (QueryRunView, error) {
	if record.UserID != userID {
		return QueryRunView{}, model.ErrAgentRunNotFound
	}
	if record.ID <= 0 || record.ConversationID <= 0 || !runTaskID.MatchString(record.TaskNo) || !runConversationID.MatchString(record.ConversationNo) || !queryRunStatus(record.Status) || !s.validStage(record.CurrentStage) || !queryText(record.Title, 1024) || !modelCodePattern.MatchString(record.ModelCode) {
		return QueryRunView{}, ErrQueryUnavailable
	}
	code, message := queryStageError(record.ErrorCode, record.CurrentStage)
	retryable := false
	preflight := record.CurrentStage == "read_files" || record.CurrentStage == "understand_requirements"
	if preflight && record.Status == model.AgentRunStatusFailed && !record.CancelRequested && !record.UsageUnknown {
		switch code {
		case "rate_limited", "files_unavailable":
			retryable = true
		}
	}
	// Legacy rows may have no intent or a pre-contract design brief. Only the
	// validated projection is public; invalid historical JSON stays private and
	// must not make an otherwise readable task unavailable.
	intent, _ := model.ParseAgentIntentRecord(record.DesignBriefJSON)
	// A failed execution may already own paid results. Never encourage a
	// fresh run as a substitute for reconciling that original order.
	if record.DesignBriefJSON != "" && (intent == nil || intent.Decision == "execute") {
		retryable = false
	}
	if code == "document_unavailable" && record.Status == model.AgentRunStatusFailed && !record.UsageUnknown &&
		intent != nil && intent.Plan.Workflow == "general_document" {
		retryable = true
	}
	return QueryRunView{ConversationID: record.ConversationNo, TaskNo: record.TaskNo, Title: record.Title, ModelCode: record.ModelCode, Status: record.Status, CurrentStage: record.CurrentStage, CancelRequested: record.CancelRequested, ArtifactsTruncated: record.ArtifactsTruncated, ErrorCode: code, ErrorMessage: message, Retryable: retryable, Intent: intent, Usage: QueryUsageView{InputTokens: record.InputTokens, OutputTokens: record.OutputTokens, Unknown: record.UsageUnknown}, CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt, StartedAt: record.StartedAt, CompletedAt: record.CompletedAt}, nil
}

func queryMessage(record model.AgentQueryMessage, runStatus string) (QueryMessageView, error) {
	limit := 256 << 10
	if record.Role == "user" {
		limit = 8 << 10
	}
	if !runTaskID.MatchString(record.TaskNo) || (record.Role != "user" && record.Role != "assistant") || record.SequenceNo == 0 || !queryText(record.ContentText, limit) || (record.MessageType != "" && record.MessageType != "text") {
		return QueryMessageView{}, ErrQueryUnavailable
	}
	// Suppress only the fixed in-progress placeholder. Keep real partial
	// answers, user input and the durable message/event history intact.
	if record.Role == "assistant" && (runStatus == model.AgentRunStatusFailed || runStatus == model.AgentRunStatusCancelled) &&
		strings.TrimSpace(record.ContentText) == "我先核对楼层和房间，再列出出图清单和费用。" {
		record.ContentText = ""
	}
	return QueryMessageView{TaskNo: record.TaskNo, Role: record.Role, MessageType: "text", ContentText: record.ContentText, SequenceNo: strconv.FormatUint(record.SequenceNo, 10), CreatedAt: record.CreatedAt}, nil
}

// agt_ child IDs identify billed drawing tasks only.
func validQueryStepChild(step, child string) bool {
	if child == "" {
		return true
	}
	owner, _, ok := parseRunToolStep(step)
	return ok && owner == "generate_image" && queryChildTaskID.MatchString(child)
}

func (s *QueryService) queryStep(record model.AgentQueryStep) (QueryStepView, error) {
	name := s.stepName(record.StepCode)
	tool, _, isToolStep := parseRunToolStep(record.StepCode)
	if name == "" || !queryStepStatus(record.Status) || record.Progress > 100 ||
		(record.ToolName != "" && (!isToolStep || record.ToolName != tool)) ||
		(record.ChildTaskNo != "" && record.ToolName == "") || !validQueryStepChild(record.StepCode, record.ChildTaskNo) {
		return QueryStepView{}, ErrQueryUnavailable
	}
	code, message := queryStageError(record.ErrorCode, record.StepCode)
	return QueryStepView{StepCode: record.StepCode, StepName: name, StepOrder: record.StepOrder, Status: record.Status, Progress: record.Progress, ToolName: record.ToolName, ToolResultSummary: queryStepSummary(record.ToolResultSummary), ChildTaskNo: record.ChildTaskNo, ErrorCode: code, ErrorMessage: message, StartedAt: record.StartedAt, CompletedAt: record.CompletedAt}, nil
}

func queryPreview(ctx context.Context, signer QueryPreviewSigner, key string) string {
	if signer == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	signed, err := signer.PreviewURL(ctx, key)
	if err != nil || len(signed) > 8192 || strings.ContainsAny(signed, "\r\n") {
		return ""
	}
	u, err := url.Parse(signed)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return ""
	}
	return signed
}

func (s *QueryService) attachment(ctx context.Context, userID, conversationID int64, record model.AgentAttachmentRecord) (QueryAttachmentView, error) {
	if record.UserID != userID || record.ConversationID == nil || *record.ConversationID != conversationID {
		return QueryAttachmentView{}, model.ErrAgentRunNotFound
	}
	if !runAttachmentID.MatchString(record.AttachmentNo) || !ownedAttachmentKey(record.ObjectKey, userID, record.AttachmentNo) || record.FileSize == 0 || record.FileSize > 20<<20 || !queryText(record.FileName, 1024) || !queryText(record.MIMEType, 100) {
		return QueryAttachmentView{}, ErrQueryUnavailable
	}
	status := record.ParseStatus
	switch status {
	case "pending", "uploading", "ready", "failed", "deleted", "deleting":
	default:
		return QueryAttachmentView{}, ErrQueryUnavailable
	}
	if record.FileKind != "pdf" && record.FileKind != "image" && record.FileKind != "text" {
		return QueryAttachmentView{}, ErrQueryUnavailable
	}
	preview := ""
	if status == "ready" && record.DeletedAt == nil {
		preview = queryPreview(ctx, s.attachments, record.ObjectKey)
	}
	return QueryAttachmentView{AttachmentView: AttachmentView{AttachmentID: record.AttachmentNo, FileName: record.FileName, MIMEType: record.MIMEType, FileSize: int64(record.FileSize), FileKind: record.FileKind, Status: status, PreviewURL: preview}, PreviewUnavailable: preview == ""}, nil
}

func (s *QueryService) artifact(ctx context.Context, userID, conversationID, runID int64, record model.AgentQueryArtifact) (QueryArtifactView, error) {
	a, meta := record.Record.Artifact, record.Record.Metadata
	if a.UserID != userID || a.ConversationID != conversationID || (runID > 0 && a.RunID != runID) {
		return QueryArtifactView{}, model.ErrAgentRunNotFound
	}
	if a.ID <= 0 || a.RunID <= 0 || !runArtifactID.MatchString(a.ArtifactNo) || !runTaskID.MatchString(record.TaskNo) || !queryChildTaskID.MatchString(a.ChildAITaskNo) || a.ArtifactType != "image" || a.Status != "ready" || a.VersionNo < 1 || meta.Version != 1 || meta.ImageIndex < 0 || meta.ImageIndex > 2 || record.DownloadImageIndex < 0 || record.DownloadImageIndex > meta.ImageIndex || !queryText(a.Title, 1024) || !queryText(a.Description, 4096) {
		return QueryArtifactView{}, ErrQueryUnavailable
	}
	parent := record.Record.ParentArtifactNo
	if (a.ParentArtifactID != nil) != (parent != "") || (parent != "" && !runArtifactID.MatchString(parent)) {
		return QueryArtifactView{}, ErrQueryUnavailable
	}
	if a.ObjectKey != meta.Raw.ObjectKey || model.ValidateAgentStoredObject(meta.Raw, userID, a.ChildAITaskNo, "raw") != nil || model.ValidateAgentStoredObject(meta.Preview, userID, a.ChildAITaskNo, "preview") != nil || path.Dir(meta.Raw.ObjectKey) != path.Dir(meta.Preview.ObjectKey) {
		return QueryArtifactView{}, ErrQueryUnavailable
	}
	if meta.Thumbnail != nil && (model.ValidateAgentStoredObject(*meta.Thumbnail, userID, a.ChildAITaskNo, "thumbnail") != nil || path.Dir(meta.Raw.ObjectKey) != path.Dir(meta.Thumbnail.ObjectKey)) {
		return QueryArtifactView{}, ErrQueryUnavailable
	}
	preview := queryPreview(ctx, s.artifacts, meta.Preview.ObjectKey)
	thumbnail := preview
	if preview != "" && meta.Thumbnail != nil {
		if signed := queryPreview(ctx, s.artifacts, meta.Thumbnail.ObjectKey); signed != "" {
			thumbnail = signed
		}
	}
	return QueryArtifactView{ArtifactID: a.ArtifactNo, ParentArtifactID: parent, TaskNo: record.TaskNo, ChildTaskNo: a.ChildAITaskNo, ArtifactType: a.ArtifactType, VersionNo: a.VersionNo, ImageIndex: meta.ImageIndex, DownloadImageIndex: record.DownloadImageIndex, Title: a.Title, Description: a.Description, Status: a.Status, PreviewURL: preview, ThumbnailURL: thumbnail, PreviewUnavailable: preview == "", CreatedAt: a.CreatedAt}, nil
}

// documentViews lists the conversation's assembled documents. A missing
// document store or a store error leaves the rest of the snapshot readable:
// documents are additive and the schema may not be migrated yet.
func (s *QueryService) documentViews(ctx context.Context, userID, conversationID, runID int64) []QueryDocumentView {
	if s == nil || s.documents == nil || userID <= 0 || conversationID <= 0 {
		return nil
	}
	list := s.documents.ListOwned
	if runID > 0 {
		list = s.documents.ListOwnedBooklets
	}
	docs, err := list(ctx, userID, conversationID)
	if err != nil {
		log.Printf("[甲第助手] 查询近期方案册失败 type=%T", err)
		docs = nil
	}
	if len(docs) > model.AgentDocumentListLimit {
		docs = docs[:model.AgentDocumentListLimit]
	}
	out := make([]QueryDocumentView, 0, model.AgentDocumentListLimit)
	seen := map[string]bool{}
	appendDocument := func(doc model.AgentDocument) {
		if len(out) >= model.AgentDocumentListLimit || seen[doc.DocumentNo] {
			return
		}
		view, err := documentView(ctx, s.artifacts, userID, conversationID, doc)
		if err == nil {
			view.CurrentRun = runID > 0 && doc.RunID == runID
			out = append(out, view)
			seen[doc.DocumentNo] = true
		}
	}
	// A snapshot opened by its original task keeps that task's immutable
	// publication visible even after newer versions push it out of the recent
	// six. FindByRun applies the same user and conversation ownership filters.
	if runID > 0 {
		for _, doc := range docs {
			if doc.RunID == runID {
				appendDocument(doc)
				break
			}
		}
		if len(out) == 0 && (err != nil || len(docs) == model.AgentDocumentListLimit) {
			doc, findErr := s.documents.FindByRun(ctx, userID, conversationID, runID)
			if findErr != nil && !errors.Is(findErr, model.ErrAgentDocumentNotFound) {
				log.Printf("[甲第助手] 按原任务查询方案册失败 type=%T", findErr)
			} else if findErr == nil && doc != nil && doc.RunID == runID {
				appendDocument(*doc)
			}
		}
	}
	for _, doc := range docs {
		appendDocument(doc)
	}
	return out
}

func (s *QueryService) RunSnapshot(ctx context.Context, userID int64, no string) (RunSnapshotView, error) {
	if err := s.ready(ctx, userID); err != nil {
		return RunSnapshotView{}, err
	}
	if !runTaskID.MatchString(no) {
		return RunSnapshotView{}, model.ErrAgentRunInvalid
	}
	record, err := s.repo.OwnedRunSnapshot(ctx, userID, no)
	if err != nil {
		return RunSnapshotView{}, queryFailure(err)
	}
	if record == nil {
		return RunSnapshotView{}, ErrQueryUnavailable
	}
	if record.Run.TaskNo != no {
		return RunSnapshotView{}, model.ErrAgentRunNotFound
	}
	run, err := s.queryRun(record.Run, userID)
	if err != nil {
		return RunSnapshotView{}, err
	}
	result := RunSnapshotView{QueryRunView: run, LastEventID: strconv.FormatUint(record.LastEventID, 10), Attachments: []QueryAttachmentView{}, Steps: []QueryStepView{}, Artifacts: []QueryArtifactView{}}
	if record.NextBatchTaskNo != "" {
		if record.Run.Status != model.AgentRunStatusCompleted || record.NextBatchTaskNo == no || !runTaskID.MatchString(record.NextBatchTaskNo) {
			return RunSnapshotView{}, ErrQueryUnavailable
		}
		result.NextBatchTaskNo = record.NextBatchTaskNo
	}
	if len(record.Messages) != 2 || len(record.Attachments) != len(record.Request.AttachmentIDs) || len(record.Attachments) > ResponsesMaxAttachments || len(record.Steps) > 16 || len(record.Artifacts) > model.AgentResultReadWindow {
		return RunSnapshotView{}, ErrQueryUnavailable
	}
	// Some legacy runs have no intent record. A paid child, approved
	// request or generated result still rules out a resubmit shortcut.
	if record.Request.ImageApproval != nil || len(record.Artifacts) > 0 {
		result.Retryable = false
	}
	roles := map[string]bool{}
	for _, message := range record.Messages {
		if message.TaskNo != no || roles[message.Role] {
			return RunSnapshotView{}, ErrQueryUnavailable
		}
		value, err := queryMessage(message, run.Status)
		if err != nil {
			return RunSnapshotView{}, err
		}
		roles[message.Role] = true
		if value.Role == "user" {
			result.UserMessage = value
		} else {
			result.AssistantMessage = value
		}
	}
	if !roles["user"] || !roles["assistant"] || result.UserMessage.SequenceNo == result.AssistantMessage.SequenceNo {
		return RunSnapshotView{}, ErrQueryUnavailable
	}
	seenAttachments := map[string]bool{}
	for i, attachment := range record.Attachments {
		if attachment.AttachmentNo != record.Request.AttachmentIDs[i] || seenAttachments[attachment.AttachmentNo] {
			return RunSnapshotView{}, ErrQueryUnavailable
		}
		seenAttachments[attachment.AttachmentNo] = true
		value, err := s.attachment(ctx, userID, record.Run.ConversationID, attachment)
		if err != nil {
			return RunSnapshotView{}, err
		}
		result.Attachments = append(result.Attachments, value)
	}
	seenSteps := map[string]bool{}
	for _, step := range record.Steps {
		if seenSteps[step.StepCode] {
			return RunSnapshotView{}, ErrQueryUnavailable
		}
		seenSteps[step.StepCode] = true
		value, err := s.queryStep(step)
		if err != nil {
			return RunSnapshotView{}, err
		}
		reportStep := step.ToolName == "build_report" && result.Intent != nil && result.Intent.Plan.Workflow == "general_document"
		if step.ToolName != "" && !reportStep || step.ChildTaskNo != "" || strings.HasPrefix(step.StepCode, "generate_image_") {
			result.Retryable = false
		}
		// Old workers used finalization during tool selection. Do not advance
		// its timer during a later tool or after this run has stopped.
		if model.AgentRunTerminal(run.Status) && (value.Status == "running" || value.Status == "pending") {
			value.Status, value.CompletedAt = "skipped", run.CompletedAt
		}
		if value.StepCode == "finalize_result" && value.Status == "running" && run.CurrentStage != "finalize_result" {
			value.Status, value.StartedAt, value.CompletedAt = "pending", nil, nil
		}
		if value.StepCode == "finalize_result" && value.Status == "skipped" {
			value.StartedAt = nil
		}
		result.Steps = append(result.Steps, value)
	}
	s.addSourceViews(ctx, record, &result)
	sort.SliceStable(result.Steps, func(i, j int) bool { return result.Steps[i].StepOrder < result.Steps[j].StepOrder })
	spatialImages := spatialArtifactVisibility(record.DesignGoal, record.Run.ID)
	spatialToken, _, _ := parseSpatial(result.UserMessage.ContentText)
	seenArtifacts := map[string]bool{}
	for _, artifact := range record.Artifacts {
		if artifact.TaskNo != no || seenArtifacts[artifact.Record.Artifact.ArtifactNo] {
			return RunSnapshotView{}, ErrQueryUnavailable
		}
		seenArtifacts[artifact.Record.Artifact.ArtifactNo] = true
		if !spatialImages.permits(artifact, spatialToken != "") {
			continue
		}
		value, err := s.artifact(ctx, userID, record.Run.ConversationID, record.Run.ID, artifact)
		if err != nil {
			return RunSnapshotView{}, err
		}
		result.Artifacts = append(result.Artifacts, value)
	}
	if record.Request.SourceArtifactID != "" {
		if record.SourceArtifact == nil || record.SourceArtifact.Record.Artifact.ArtifactNo != record.Request.SourceArtifactID {
			return RunSnapshotView{}, ErrQueryUnavailable
		}
		value, err := s.artifact(ctx, userID, record.Run.ConversationID, 0, *record.SourceArtifact)
		if err != nil {
			return RunSnapshotView{}, err
		}
		result.SourceArtifact = &value
	} else if record.SourceArtifact != nil {
		return RunSnapshotView{}, ErrQueryUnavailable
	}
	result.DesignProgress = s.designProgress(ctx, record, &result)
	// Reports and floor comparisons belong to a single turn. Never substitute another
	// publication in the conversation, even if the report hasn't arrived yet.
	if result.Intent != nil && (result.Intent.Plan.Workflow == "general_document" || floorComparison(result.Intent.Plan)) && result.Intent.Decision == "execute" {
		if s.documents != nil {
			doc, err := s.documents.FindByRun(ctx, userID, record.Run.ConversationID, record.Run.ID)
			if err != nil && !errors.Is(err, model.ErrAgentDocumentNotFound) {
				log.Printf("[甲第助手] 查询本轮报告失败 type=%T", err)
			} else if err == nil && doc != nil && doc.RunID == record.Run.ID {
				if view, err := documentView(ctx, s.artifacts, userID, record.Run.ConversationID, *doc); err == nil {
					view.CurrentRun = true
					result.Documents = []QueryDocumentView{view}
				}
			}
		}
	} else if result.Intent == nil || result.Intent.Plan.Domain == "" ||
		result.Intent.Plan.Workflow == "design_document" && result.Intent.Decision == "execute" {
		result.Documents = s.documentViews(ctx, userID, record.Run.ConversationID, record.Run.ID)
	}
	return result, nil
}

func (s *QueryService) conversationView(ctx context.Context, userID int64, item model.AgentConversationListItem) (ConversationListView, error) {
	if item.UserID != userID {
		return ConversationListView{}, model.ErrAgentRunNotFound
	}
	if item.ID <= 0 || !runConversationID.MatchString(item.ConversationNo) || !queryText(item.Title, 1024) || (item.Status != "active" && item.Status != "archived") || !runTaskID.MatchString(item.LastRunTaskNo) || !queryRunStatus(item.LastRunStatus) {
		return ConversationListView{}, ErrQueryUnavailable
	}
	result := ConversationListView{ConversationID: item.ConversationNo, Title: item.Title, Status: item.Status, LastRunTaskNo: item.LastRunTaskNo, LastRunStatus: item.LastRunStatus,
		ImageConfirmationPending: item.Status == "active" && item.LastRunStatus == model.AgentRunStatusRetryWaiting && item.ImageConfirmationPending,
		LastMessageAt:            item.LastMessageAt, CreatedAt: item.CreatedAt}
	result.TaskSummary = SummarizeTask(item.LastRunID, item.LastRunStatus, item.LastError, item.DesignGoal)
	result.HasDeliverable = item.HasDocument || result.DesignCompleted > 0
	if item.CoverArtifact != nil && spatialArtifactVisibility(item.DesignGoal, 0).permits(*item.CoverArtifact, false) {
		value, err := s.artifact(ctx, userID, item.ID, 0, *item.CoverArtifact)
		if err != nil {
			return result, err
		}
		result.CoverArtifact = &value
		result.HasDeliverable = result.HasDeliverable || value.TaskNo == item.LastRunTaskNo
	}
	return result, nil
}

func queryPageLimit(cursor string, limit, def, max int) (int, error) {
	if !queryText(cursor, 2048) || limit < 0 || limit > max {
		return 0, model.ErrAgentRunInvalid
	}
	if limit == 0 {
		limit = def
	}
	return limit, nil
}

func (s *QueryService) Conversations(ctx context.Context, userID int64, cursor string, limit int) (ConversationPageView, error) {
	if err := s.ready(ctx, userID); err != nil {
		return ConversationPageView{}, err
	}
	limit, err := queryPageLimit(cursor, limit, 20, 50)
	if err != nil {
		return ConversationPageView{}, err
	}
	page, err := s.repo.ListOwnedConversations(ctx, userID, cursor, limit)
	if err != nil {
		return ConversationPageView{}, queryFailure(err)
	}
	if page == nil || len(page.Items) > limit || !queryText(page.NextCursor, 2048) || page.HasMore && page.NextCursor == "" {
		return ConversationPageView{}, ErrQueryUnavailable
	}
	result := ConversationPageView{Items: []ConversationListView{}, NextCursor: page.NextCursor, HasMore: page.HasMore}
	seen := map[string]bool{}
	for _, item := range page.Items {
		if seen[item.ConversationNo] {
			return ConversationPageView{}, ErrQueryUnavailable
		}
		seen[item.ConversationNo] = true
		value, err := s.conversationView(ctx, userID, item)
		if err != nil {
			return ConversationPageView{}, err
		}
		result.Items = append(result.Items, value)
	}
	return result, nil
}

func (s *QueryService) Conversation(ctx context.Context, userID int64, no, cursor string, limit int) (ConversationDetailView, error) {
	if err := s.ready(ctx, userID); err != nil {
		return ConversationDetailView{}, err
	}
	if !runConversationID.MatchString(no) {
		return ConversationDetailView{}, model.ErrAgentRunInvalid
	}
	limit, err := queryPageLimit(cursor, limit, 3, 5)
	if err != nil {
		return ConversationDetailView{}, err
	}
	record, err := s.repo.OwnedConversationDetail(ctx, userID, no, cursor, limit)
	if err != nil {
		return ConversationDetailView{}, queryFailure(err)
	}
	if record == nil || len(record.Runs) > limit || len(record.Messages) > 2*limit || len(record.Artifacts) > model.AgentResultReadWindow*limit || !queryText(record.NextCursor, 2048) || record.HasMore && record.NextCursor == "" {
		return ConversationDetailView{}, ErrQueryUnavailable
	}
	if record.Conversation.ConversationNo != no {
		return ConversationDetailView{}, model.ErrAgentRunNotFound
	}
	conv, err := s.conversationView(ctx, userID, record.Conversation)
	if err != nil {
		return ConversationDetailView{}, err
	}
	result := ConversationDetailView{Conversation: conv, Runs: []QueryRunView{}, Messages: []QueryMessageView{}, Artifacts: []QueryArtifactView{}, NextCursor: record.NextCursor, HasMore: record.HasMore}
	runs := map[string]model.AgentQueryRun{}
	for _, run := range record.Runs {
		if run.ConversationID != record.Conversation.ID || run.ConversationNo != no {
			return ConversationDetailView{}, model.ErrAgentRunNotFound
		}
		if _, seen := runs[run.TaskNo]; seen {
			return ConversationDetailView{}, ErrQueryUnavailable
		}
		value, err := s.queryRun(run, userID)
		if err != nil {
			return ConversationDetailView{}, err
		}
		runs[run.TaskNo] = run
		result.Runs = append(result.Runs, value)
	}
	spatialRuns := map[string]bool{}
	messageRoles := map[string]bool{}
	sequences := map[uint64]bool{}
	for _, message := range record.Messages {
		key := message.TaskNo + ":" + message.Role
		if runs[message.TaskNo].ID == 0 || messageRoles[key] || sequences[message.SequenceNo] {
			return ConversationDetailView{}, ErrQueryUnavailable
		}
		messageRoles[key] = true
		sequences[message.SequenceNo] = true
		value, err := queryMessage(message, runs[message.TaskNo].Status)
		if err != nil {
			return ConversationDetailView{}, err
		}
		if value.Role == "user" {
			token, _, _ := parseSpatial(value.ContentText)
			spatialRuns[message.TaskNo] = token != ""
		}
		result.Messages = append(result.Messages, value)
	}
	for no := range runs {
		if !messageRoles[no+":user"] || !messageRoles[no+":assistant"] {
			return ConversationDetailView{}, ErrQueryUnavailable
		}
	}
	seenArtifacts := map[string]bool{}
	counts := map[string]int{}
	spatialImages := spatialArtifactVisibility(record.Conversation.DesignGoal, 0)
	for _, artifact := range record.Artifacts {
		counts[artifact.TaskNo]++
		id := artifact.Record.Artifact.ArtifactNo
		if runs[artifact.TaskNo].ID == 0 || seenArtifacts[id] || counts[artifact.TaskNo] > model.AgentResultReadWindow {
			return ConversationDetailView{}, ErrQueryUnavailable
		}
		seenArtifacts[id] = true
		if !spatialImages.permits(artifact, spatialRuns[artifact.TaskNo]) {
			continue
		}
		value, err := s.artifact(ctx, userID, record.Conversation.ID, runs[artifact.TaskNo].ID, artifact)
		if err != nil {
			return ConversationDetailView{}, err
		}
		result.Artifacts = append(result.Artifacts, value)
	}
	result.Documents = s.documentViews(ctx, userID, record.Conversation.ID, 0)
	return result, nil
}

// queryStepSummary keeps one step's tool outcome bounded and single-line so a
// detail row stays cheap to render on a phone.
func queryStepSummary(raw string) string {
	if strings.HasPrefix(raw, sourceSummaryPrefix) {
		return ""
	}
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > 200 {
		text = string(runes[:200]) + "…"
	}
	return text
}
