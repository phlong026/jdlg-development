package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
)

type AgentQueryModel struct{ DB *sql.DB }

func NewAgentQueryModel(db *sql.DB) *AgentQueryModel { return &AgentQueryModel{DB: db} }

var errAgentQueryData = errors.New("invalid persisted agent query data")

// This projection intentionally never reads execution ciphertext, provider
// model IDs, endpoints, API keys, or complete internal tool arguments.
const agentQueryRunColumns = `r.id,r.user_id,r.conversation_id,r.task_no,c.conversation_no,c.title,r.model_code,
	r.status,r.current_stage,r.error_code,r.cancel_requested,r.input_tokens,r.output_tokens,
	EXISTS(SELECT 1 FROM agent_model_usage u WHERE u.run_id=r.id AND u.user_id=r.user_id AND u.request_status='usage_unknown'),
	CASE WHEN OCTET_LENGTH(COALESCE(r.design_brief_json,''))<=8192 THEN COALESCE(r.design_brief_json,'') ELSE '' END,
	r.created_at,r.updated_at,r.started_at,r.completed_at,COALESCE(c.last_run_id=r.id AND c.status='active',0)`

const agentQueryRunJoin = ` FROM agent_runs r JOIN agent_conversations c ON c.id=r.conversation_id AND c.user_id=r.user_id `

// Retain the shared scanner order without reading transient provider file IDs.
const agentQueryAttachmentColumns = `a.id,a.attachment_no,a.user_id,a.conversation_id,a.run_id,
	a.oss_file_id,a.file_name,a.mime_type,a.file_size,a.sha256,a.file_kind,a.parse_status,'',NULL,
	a.created_at,a.deleted_at,o.object_key`

// Persisted JSON is bounded in SQL as well as in the shared artifact decoder.
const agentQueryArtifactColumns = `a.id,a.artifact_no,a.conversation_id,a.run_id,a.user_id,a.parent_artifact_id,a.artifact_type,a.version_no,
	a.oss_file_id,a.object_key,a.child_ai_task_no,a.title,SUBSTRING(COALESCE(a.description,''),1,4097),
	SUBSTRING(COALESCE(a.metadata_json,''),1,16385),a.status,a.created_at,
	COALESCE((SELECT p.artifact_no FROM agent_artifacts p WHERE p.id=a.parent_artifact_id AND p.user_id=a.user_id AND p.conversation_id=a.conversation_id),'')`

func (m *AgentQueryModel) readTx(ctx context.Context) (*sql.Tx, error) {
	if m == nil || m.DB == nil {
		return nil, errors.New("agent query database unavailable")
	}
	if ctx == nil {
		return nil, ErrAgentRunInvalid
	}
	return m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
}

func scanAgentQueryRun(row aiAPIConfigScanner) (AgentQueryRun, error) {
	var run AgentQueryRun
	err := row.Scan(&run.ID, &run.UserID, &run.ConversationID, &run.TaskNo, &run.ConversationNo, &run.Title, &run.ModelCode,
		&run.Status, &run.CurrentStage, &run.ErrorCode, &run.CancelRequested, &run.InputTokens, &run.OutputTokens, &run.UsageUnknown,
		&run.DesignBriefJSON,
		&run.CreatedAt, &run.UpdatedAt, &run.StartedAt, &run.CompletedAt, &run.IsCurrent)
	if errors.Is(err, sql.ErrNoRows) {
		return run, ErrAgentRunNotFound
	}
	if err != nil {
		return run, err
	}
	if run.ID <= 0 || run.UserID <= 0 || run.ConversationID <= 0 || !agentRunNoPattern.MatchString(run.TaskNo) || !agentConversationNo.MatchString(run.ConversationNo) ||
		!validAgentRunStatus(run.Status) || !validAgentRunText(run.Title, 512) || !validAgentRunText(run.CurrentStage, 64) || !validAgentRunText(run.ErrorCode, 64) {
		return run, errAgentQueryData
	}
	return run, nil
}

func agentQueryOwnedRun(ctx context.Context, tx *sql.Tx, userID int64, no string) (AgentQueryRun, error) {
	return scanAgentQueryRun(tx.QueryRowContext(ctx, "SELECT "+agentQueryRunColumns+agentQueryRunJoin+
		"WHERE r.user_id=? AND r.task_no=? AND c.status IN ('active','archived')", userID, no))
}

// OwnedPageBookRun rechecks the conversation on every preview request.
// Polling a page must not load all messages, images and provider receipts.
func (m *AgentQueryModel) OwnedPageBookRun(ctx context.Context, userID int64, taskNo string) (AgentQueryRun, error) {
	if m == nil || m.DB == nil || userID <= 0 || !agentRunNoPattern.MatchString(taskNo) {
		return AgentQueryRun{}, ErrAgentRunInvalid
	}
	return scanAgentQueryRun(m.DB.QueryRowContext(ctx, "SELECT "+agentQueryRunColumns+agentQueryRunJoin+
		"WHERE r.user_id=? AND r.task_no=? AND c.status IN ('active','archived')", userID, taskNo))
}

func agentQueryMessages(ctx context.Context, tx *sql.Tx, run AgentQueryRun) ([]AgentQueryMessage, AgentRunRequestMeta, error) {
	// The writer stores exactly one user message and one mutable assistant
	// message per Run. The extra row detects corruption instead of truncating.
	rows, err := tx.QueryContext(ctx, `SELECT r.task_no,m.role,m.message_type,SUBSTRING(COALESCE(m.content_text,''),1,262145),
		m.sequence_no,m.created_at,IF(m.role='user',SUBSTRING(COALESCE(m.content_json,''),1,8193),'')
		FROM agent_messages m JOIN agent_runs r ON r.id=m.run_id AND r.user_id=m.user_id AND r.conversation_id=m.conversation_id
		WHERE m.user_id=? AND m.conversation_id=? AND m.run_id=? AND m.role IN ('user','assistant') ORDER BY m.sequence_no LIMIT 3`, run.UserID, run.ConversationID, run.ID)
	if err != nil {
		return nil, AgentRunRequestMeta{}, err
	}
	defer rows.Close()
	messages := []AgentQueryMessage{}
	request := AgentRunRequestMeta{}
	seen := map[string]bool{}
	for rows.Next() {
		var message AgentQueryMessage
		var raw string
		if err := rows.Scan(&message.TaskNo, &message.Role, &message.MessageType, &message.ContentText, &message.SequenceNo, &message.CreatedAt, &raw); err != nil {
			return nil, request, err
		}
		limit := agentRunVisibleLimit
		if message.Role == "user" {
			limit = 8 << 10
			if len(raw) > 8192 || json.Unmarshal([]byte(raw), &request) != nil || !agentRunDigestPattern.MatchString(request.RequestDigest) ||
				len(request.AttachmentIDs) > 5 || (request.RequestedConversationNo != "" && request.RequestedConversationNo != run.ConversationNo) ||
				(request.SourceArtifactID != "" && !agentArtifactNoPattern.MatchString(request.SourceArtifactID)) {
				return nil, request, errAgentQueryData
			}
			attachments := map[string]bool{}
			for _, no := range request.AttachmentIDs {
				if !aiDrawAttachmentPattern.MatchString(no) || attachments[no] {
					return nil, request, errAgentQueryData
				}
				attachments[no] = true
			}
		}
		if seen[message.Role] || message.TaskNo != run.TaskNo || message.SequenceNo == 0 || !validAgentRunText(message.ContentText, limit) || !validAgentRunText(message.MessageType, 24) {
			return nil, request, errAgentQueryData
		}
		seen[message.Role] = true
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, request, err
	}
	if len(messages) != 2 || !seen["user"] || !seen["assistant"] {
		return nil, request, errAgentQueryData
	}
	return messages, request, nil
}

func agentQueryAttachments(ctx context.Context, tx *sql.Tx, run AgentQueryRun, request AgentRunRequestMeta) ([]AgentAttachmentRecord, error) {
	attachments := make([]AgentAttachmentRecord, 0, len(request.AttachmentIDs))
	for _, no := range request.AttachmentIDs {
		// Reused inputs keep the first binding's RunID. The current immutable
		// request is the membership authority; owner and conversation still match.
		attachment, err := scanAgentAttachment(tx.QueryRowContext(ctx, "SELECT "+agentQueryAttachmentColumns+
			" FROM agent_attachments a JOIN oss_files o ON o.id=a.oss_file_id AND o.source_id=a.user_id AND o.source_type='agent_input' WHERE a.attachment_no=? AND a.user_id=? AND a.conversation_id=? AND a.run_id IS NOT NULL AND a.parse_status='ready' AND a.deleted_at IS NULL", no, run.UserID, run.ConversationID))
		if errors.Is(err, ErrAgentAttachmentNotFound) {
			return nil, ErrAgentRunNotFound
		}
		if err != nil {
			return nil, err
		}
		if attachment.AttachmentNo != no || attachment.RunID == nil || *attachment.RunID <= 0 || attachment.ConversationID == nil || *attachment.ConversationID != run.ConversationID || attachment.UserID != run.UserID ||
			(attachment.FileKind != "image" && attachment.FileKind != "pdf" && attachment.FileKind != "text") || !validAgentRunText(attachment.FileName, 1020) || attachment.FileSize > 20<<20 {
			return nil, errAgentQueryData
		}
		// OpenAI temporary file identity is unnecessary for a user query.
		attachment.OpenAIFileID, attachment.OpenAIFileDeletedAt = "", nil
		attachments = append(attachments, *attachment)
	}
	return attachments, nil
}

func agentQuerySteps(ctx context.Context, tx *sql.Tx, run AgentQueryRun) ([]AgentQueryStep, error) {
	rows, err := tx.QueryContext(ctx, `SELECT s.step_code,s.step_name,s.status,s.tool_name,COALESCE(s.tool_result_summary,''),s.child_task_no,s.error_code,s.step_order,s.progress,s.started_at,s.completed_at
		FROM agent_run_steps s JOIN agent_runs r ON r.id=s.run_id WHERE s.run_id=? AND r.user_id=? AND r.conversation_id=? ORDER BY s.step_order,s.id LIMIT 17`, run.ID, run.UserID, run.ConversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	steps := []AgentQueryStep{}
	seen := map[string]bool{}
	for rows.Next() {
		var step AgentQueryStep
		if err := rows.Scan(&step.StepCode, &step.StepName, &step.Status, &step.ToolName, &step.ToolResultSummary, &step.ChildTaskNo, &step.ErrorCode, &step.StepOrder, &step.Progress, &step.StartedAt, &step.CompletedAt); err != nil {
			return nil, err
		}
		if len(steps) == 16 || seen[step.StepCode] || !agentRunIdentifier.MatchString(step.StepCode) || len(step.StepCode) > 64 || !validAgentRunText(step.StepName, 512) || step.Progress > 100 ||
			!validAgentRunText(step.ToolName, 64) || !validAgentRunText(step.ToolResultSummary, 32<<10) || !validAgentRunText(step.ChildTaskNo, 40) || !validAgentRunText(step.ErrorCode, 64) {
			return nil, errAgentQueryData
		}
		switch step.Status {
		case "pending", "running", "completed", "failed", "skipped":
		default:
			return nil, errAgentQueryData
		}
		seen[step.StepCode] = true
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

func agentQueryEventHead(ctx context.Context, tx *sql.Tx, run AgentQueryRun) (uint64, error) {
	var head uint64
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(e.event_seq),0) FROM agent_run_events e JOIN agent_runs r ON r.id=e.run_id
		WHERE e.run_id=? AND r.user_id=? AND r.conversation_id=?`, run.ID, run.UserID, run.ConversationID).Scan(&head)
	return head, err
}

func (m *AgentQueryModel) OwnedRunSnapshot(ctx context.Context, userID int64, taskNo string) (*AgentRunSnapshotRecord, error) {
	if userID <= 0 || !agentRunNoPattern.MatchString(taskNo) {
		return nil, ErrAgentRunInvalid
	}
	tx, err := m.readTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	run, err := agentQueryOwnedRun(ctx, tx, userID, taskNo)
	if err != nil {
		return nil, err
	}
	snapshot := &AgentRunSnapshotRecord{Run: run}
	if run.Status == AgentRunStatusCompleted && !run.IsCurrent {
		snapshot.NextBatchTaskNo, err = AutoBatchTail(ctx, tx, userID, run.ConversationID, run.ID, run.TaskNo)
		if err != nil {
			return nil, err
		}
	}
	snapshot.Messages, snapshot.Request, err = agentQueryMessages(ctx, tx, run)
	if err != nil {
		return nil, err
	}
	snapshot.Attachments, err = agentQueryAttachments(ctx, tx, run, snapshot.Request)
	if err != nil {
		return nil, err
	}
	snapshot.Steps, err = agentQuerySteps(ctx, tx, run)
	if err != nil {
		return nil, err
	}
	snapshot.Artifacts, err = agentQueryRunArtifacts(ctx, tx, &snapshot.Run)
	if err != nil {
		return nil, err
	}
	if snapshot.Request.SourceArtifactID != "" {
		snapshot.SourceArtifact, err = agentQueryArtifactByNo(ctx, tx, userID, run.ConversationID, snapshot.Request.SourceArtifactID)
		if err != nil {
			return nil, err
		}
	}
	if err := agentQueryDesign(ctx, tx, snapshot); err != nil {
		return nil, err
	}
	snapshot.LastEventID, err = agentQueryEventHead(ctx, tx, run)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func agentQueryLimit(value, fallback, maximum int) (int, error) {
	if value == 0 {
		return fallback, nil
	}
	if value < 1 || value > maximum {
		return 0, ErrAgentRunInvalid
	}
	return value, nil
}

func (m *AgentQueryModel) OwnedRunEvents(ctx context.Context, userID int64, taskNo string, afterSeq uint64, limit int) (*AgentRunEventPage, error) {
	if userID <= 0 || !agentRunNoPattern.MatchString(taskNo) {
		return nil, ErrAgentRunInvalid
	}
	limit, err := agentQueryLimit(limit, 100, 100)
	if err != nil {
		return nil, err
	}
	tx, err := m.readTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	run, err := agentQueryOwnedRun(ctx, tx, userID, taskNo)
	if err != nil {
		return nil, err
	}
	head, err := agentQueryEventHead(ctx, tx, run)
	if err != nil {
		return nil, err
	}
	if afterSeq > head {
		return nil, ErrAgentQueryResetRequired
	}
	page := &AgentRunEventPage{Run: run, Events: []AgentQueryEvent{}, LastEventID: head, NextAfterSeq: afterSeq}
	rows, err := tx.QueryContext(ctx, `SELECT e.event_seq,e.event_type,SUBSTRING(e.payload_json,1,32769),e.created_at
		FROM agent_run_events e JOIN agent_runs r ON r.id=e.run_id
		WHERE e.run_id=? AND r.user_id=? AND r.conversation_id=? AND e.event_seq>? AND e.event_seq<=? ORDER BY e.event_seq LIMIT ?`, run.ID, userID, run.ConversationID, afterSeq, head, limit)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var event AgentQueryEvent
		if err := rows.Scan(&event.Seq, &event.Type, &event.PayloadJSON, &event.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		if page.NextAfterSeq == math.MaxUint64 || event.Seq != page.NextAfterSeq+1 {
			rows.Close()
			return nil, ErrAgentQueryResetRequired
		}
		payload := strings.TrimSpace(event.PayloadJSON)
		if !validAgentRunText(event.Type, 64) || len(payload) == 0 || payload[0] != '{' || !validAgentRunText(payload, 32<<10) || !json.Valid([]byte(payload)) {
			rows.Close()
			return nil, errAgentQueryData
		}
		page.Events = append(page.Events, event)
		page.NextAfterSeq = event.Seq
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if len(page.Events) < limit && page.NextAfterSeq != head {
		return nil, ErrAgentQueryResetRequired
	}
	page.HasMore = page.NextAfterSeq < head
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return page, nil
}

// Project origin alongside existing child lookups. A manually typed continuation
// must not hide an ordinary image. Match the server-owned parent by primary key,
// account, conversation and exact idempotency key before using its frozen plan.
const agentQuerySpatialColumns = `,
    CASE WHEN r.user_prompt LIKE '空间核验 %' THEN LEFT(r.user_prompt,65) ELSE '' END,
    CASE WHEN r.parent_run_id IS NOT NULL AND r.user_prompt IN ('继续核验空间','重新编排方案册')
        AND OCTET_LENGTH(r.design_brief_json) BETWEEN 1 AND 8192 AND EXISTS (
        SELECT 1 FROM agent_runs p WHERE p.id=r.parent_run_id AND p.id<r.id
            AND p.conversation_id=r.conversation_id AND p.user_id=r.user_id
            AND BINARY r.idempotency_key=BINARY CONCAT('` + autoBatchPrefix + `',p.task_no)
    ) THEN r.design_brief_json ELSE '' END`

type agentQueryChild struct {
	spatialCommand, continuationBrief  string
	taskNo, execution, status, payload string
	owner, conversationID, runID       int64
}

// Columns are in the same order as the existing owned-artifact lookup. The
// batch read may not find a child; runID=0 stands for that missing edge.
func (c *agentQueryChild) columns() []any {
	return []any{&c.taskNo, &c.owner, &c.conversationID, &c.runID, &c.execution, &c.status, &c.payload, &c.spatialCommand, &c.continuationBrief}
}

func agentQueryArtifactChild(ctx context.Context, tx *sql.Tx, record AgentArtifactRecord) (AgentQueryArtifact, error) {
	a := record.Artifact
	var child agentQueryChild
	err := tx.QueryRowContext(ctx, `SELECT r.task_no,r.user_id,r.conversation_id,t.agent_run_id,t.agent_tool_call_id,t.status,SUBSTRING(COALESCE(t.result_payload,''),1,262145)`+agentQuerySpatialColumns+`
		FROM ai_tasks t JOIN agent_runs r ON r.id=t.agent_run_id AND r.user_id=t.user_id
		WHERE t.task_no=? AND t.user_id=? AND r.conversation_id=? AND r.id=?`, a.ChildAITaskNo, a.UserID, a.ConversationID, a.RunID).Scan(child.columns()...)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentQueryArtifact{}, ErrAgentRunNotFound
	}
	if err != nil {
		return AgentQueryArtifact{}, err
	}
	return child.artifact(record)
}

func (c agentQueryChild) artifact(record AgentArtifactRecord) (AgentQueryArtifact, error) {
	a := record.Artifact
	if c.runID == 0 {
		return AgentQueryArtifact{}, ErrAgentRunNotFound
	}
	if c.owner != a.UserID || c.conversationID != a.ConversationID || c.runID != a.RunID {
		return AgentQueryArtifact{}, errAgentQueryData
	}
	artifact, err := agentQueryVerifiedChild(record, c.taskNo, c.execution, c.status, c.payload)
	if err != nil {
		return AgentQueryArtifact{}, err
	}
	artifact.SpatialCommand = c.spatialCommand
	if c.continuationBrief != "" {
		intent, _ := ParseAgentIntentRecord(c.continuationBrief)
		artifact.SpatialContinuation = intent != nil && intent.Decision == "execute" && intent.Plan.Domain == "architecture" && intent.Plan.Workflow == "design_document"
	}
	return artifact, nil
}

func agentQueryVerifiedChild(record AgentArtifactRecord, taskNo, execution, status, payload string) (AgentQueryArtifact, error) {
	a := record.Artifact
	if status != "success" || !agentRunNoPattern.MatchString(taskNo) ||
		!aiDrawExecutionPattern.MatchString(execution) || AgentDrawTaskNo(execution) != a.ChildAITaskNo ||
		(a.ParentArtifactID != nil && !agentArtifactNoPattern.MatchString(record.ParentArtifactNo)) {
		return AgentQueryArtifact{}, errAgentQueryData
	}
	images, err := AgentCompleteImages(payload, a.UserID, a.ChildAITaskNo)
	if err != nil {
		return AgentQueryArtifact{}, err
	}
	for index, image := range images {
		if image.Index == record.Metadata.ImageIndex && image.Raw == record.Metadata.Raw && *image.Preview == record.Metadata.Preview &&
			agentQuerySameObject(image.Thumbnail, record.Metadata.Thumbnail) {
			return AgentQueryArtifact{Record: record, TaskNo: taskNo, DownloadImageIndex: index}, nil
		}
	}
	return AgentQueryArtifact{}, errAgentQueryData
}

func agentQuerySameObject(left, right *AgentStoredObject) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func agentQueryArtifactByNo(ctx context.Context, tx *sql.Tx, userID, conversationID int64, no string) (*AgentQueryArtifact, error) {
	record, err := scanAgentArtifact(tx.QueryRowContext(ctx, "SELECT "+agentQueryArtifactColumns+
		" FROM agent_artifacts a JOIN agent_runs r ON r.id=a.run_id AND r.user_id=a.user_id AND r.conversation_id=a.conversation_id WHERE a.user_id=? AND a.conversation_id=? AND a.artifact_no=? AND a.status='ready'", userID, conversationID, no))
	if errors.Is(err, ErrAgentArtifactNotFound) {
		return nil, ErrAgentRunNotFound
	}
	if err != nil {
		return nil, err
	}
	if record.Artifact.ArtifactNo != no {
		return nil, errAgentQueryData
	}
	result, err := agentQueryArtifactChild(ctx, tx, *record)
	return &result, err
}

func agentQueryRunArtifacts(ctx context.Context, tx *sql.Tx, run *AgentQueryRun) ([]AgentQueryArtifact, error) {
	rows, err := tx.QueryContext(ctx, "SELECT "+agentQueryArtifactColumns+
		" FROM agent_artifacts a JOIN agent_runs r ON r.id=a.run_id AND r.user_id=a.user_id AND r.conversation_id=a.conversation_id WHERE a.user_id=? AND a.conversation_id=? AND a.run_id=? AND a.status='ready' ORDER BY a.version_no,a.created_at,a.id LIMIT ?", run.UserID, run.ConversationID, run.ID, AgentResultReadWindow+1)
	if err != nil {
		return nil, err
	}
	var records []AgentArtifactRecord
	for rows.Next() {
		// The extra row is only a presence signal. Do not parse or sign it.
		if len(records) == AgentResultReadWindow {
			run.ArtifactsTruncated = true
			break
		}
		record, err := scanAgentArtifact(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		records = append(records, *record)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	artifacts := make([]AgentQueryArtifact, 0, len(records))
	if len(records) == 0 {
		return artifacts, nil
	}

	// One bound read for all child manifests in this run. Parameter matching
	// avoids joining text columns across different legacy MySQL collations.
	args := []any{run.UserID, run.ConversationID, run.ID}
	for _, record := range records {
		args = append(args, record.Artifact.ChildAITaskNo)
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(records)), ",")
	children, err := tx.QueryContext(ctx, `SELECT t.task_no,r.task_no,r.user_id,r.conversation_id,t.agent_run_id,COALESCE(t.agent_tool_call_id,''),t.status,SUBSTRING(COALESCE(t.result_payload,''),1,262145)`+agentQuerySpatialColumns+`
        FROM ai_tasks t JOIN agent_runs r ON r.id=t.agent_run_id AND r.user_id=t.user_id
        WHERE t.user_id=? AND r.conversation_id=? AND t.agent_run_id=? AND t.task_no IN (`+marks+")", args...)
	if err != nil {
		return nil, err
	}
	defer children.Close()
	byTask := make(map[string]agentQueryChild, len(records))
	for children.Next() {
		var no string
		var child agentQueryChild
		if err := children.Scan(append([]any{&no}, child.columns()...)...); err != nil {
			return nil, err
		}
		if _, duplicate := byTask[no]; duplicate {
			return nil, errAgentQueryData
		}
		byTask[no] = child
	}
	if err := children.Err(); err != nil {
		return nil, err
	}
	// Preserve version order and each child's own completed-image index.
	for _, record := range records {
		artifact, err := byTask[record.Artifact.ChildAITaskNo].artifact(record)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, nil
}
