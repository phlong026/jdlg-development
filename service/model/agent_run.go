package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	mysql "github.com/go-sql-driver/mysql"
)

// AgentRunModel owns admission and the durable worker queue. It never creates
// schema. All writers that need both rows lock conversation before Run; new
// requests additionally lock the user first to serialize admission quotas.
type AgentRunModel struct{ DB *sql.DB }

func NewAgentRunModel(db *sql.DB) *AgentRunModel { return &AgentRunModel{DB: db} }

var _ AgentRunRepository = (*AgentRunModel)(nil)

var (
	agentRunNoPattern      = regexp.MustCompile(`^run_[0-9a-f]{32}$`)
	agentConversationNo    = regexp.MustCompile(`^conv_[0-9a-f]{32}$`)
	agentRunIdempotencyKey = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	agentRunDigestPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	agentRunIdentifier     = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

const (
	agentRunContextLimit = 12 << 20
	agentRunVisibleLimit = 256 << 10
	agentRunHistoryLimit = 32 << 10
)

const agentRunColumns = `r.id,r.task_no,r.conversation_id,r.user_id,r.parent_run_id,
	r.model_code,r.provider_code,r.model_id,r.status,r.current_stage,r.user_prompt,
	COALESCE(r.design_brief_json,''),COALESCE(r.context_ciphertext,''),r.idempotency_key,
	r.attempt_count,r.lease_owner,r.lease_until,r.heartbeat_at,r.next_retry_at,r.cancel_requested,
	r.input_tokens,r.output_tokens,r.estimated_cost_microusd,r.error_code,r.error_message,
	r.started_at,r.completed_at,r.created_at,r.updated_at,c.conversation_no,
	COALESCE((SELECT m.content_json FROM agent_messages m WHERE m.run_id=r.id AND m.role='user' ORDER BY m.id LIMIT 1),'')`

type agentRunQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func scanAgentRun(row aiAPIConfigScanner) (*AgentRunRecord, error) {
	record := &AgentRunRecord{}
	r := &record.Run
	var requestJSON string
	err := row.Scan(&r.ID, &r.TaskNo, &r.ConversationID, &r.UserID, &r.ParentRunID,
		&r.ModelCode, &r.ProviderCode, &r.ModelID, &r.Status, &r.CurrentStage, &r.UserPrompt,
		&r.DesignBriefJSON, &r.ContextCiphertext, &r.IdempotencyKey, &r.AttemptCount,
		&r.LeaseOwner, &r.LeaseUntil, &r.HeartbeatAt, &r.NextRetryAt, &r.CancelRequested,
		&r.InputTokens, &r.OutputTokens, &r.EstimatedCostMicroUSD, &r.ErrorCode, &r.ErrorMessage,
		&r.StartedAt, &r.CompletedAt, &r.CreatedAt, &r.UpdatedAt, &record.ConversationNo, &requestJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentRunNotFound
	}
	if err != nil {
		return nil, err
	}
	if len(requestJSON) > 8192 || json.Unmarshal([]byte(requestJSON), &record.Request) != nil || !agentRunDigestPattern.MatchString(record.Request.RequestDigest) {
		return nil, ErrAgentRunInvalid
	}
	return record, nil
}

func queryAgentRun(ctx context.Context, q agentRunQuerier, suffix string, args ...any) (*AgentRunRecord, error) {
	return scanAgentRun(q.QueryRowContext(ctx, "SELECT "+agentRunColumns+" FROM agent_runs r JOIN agent_conversations c ON c.id=r.conversation_id "+suffix, args...))
}

func (m *AgentRunModel) ByIdempotency(ctx context.Context, userID int64, key string) (*AgentRunRecord, error) {
	if m == nil || m.DB == nil || userID <= 0 || !agentRunIdempotencyKey.MatchString(key) {
		return nil, ErrAgentRunInvalid
	}
	record, err := queryAgentRun(ctx, m.DB, "WHERE r.user_id=? AND r.idempotency_key=?", userID, key)
	if err == nil && record.Run.IdempotencyKey != key {
		// The table's unique index uses its original case-insensitive collation.
		// Never silently replay a differently cased client idempotency key.
		return nil, ErrAgentRunConflict
	}
	return record, err
}

func (m *AgentRunModel) Find(ctx context.Context, userID int64, no string) (*AgentRunRecord, error) {
	if m == nil || m.DB == nil || userID <= 0 || !agentRunNoPattern.MatchString(no) {
		return nil, ErrAgentRunNotFound
	}
	r, err := queryAgentRun(ctx, m.DB, "WHERE r.user_id=? AND r.task_no=?", userID, no)
	if err == nil && r.Run.TaskNo != no {
		return nil, ErrAgentRunNotFound
	}
	return r, err
}

func validAgentRunText(text string, maxBytes int) bool {
	return len(text) <= maxBytes && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

func validateAgentRunCreate(spec AgentRunCreateSpec) error {
	r := spec.Run
	if !agentRunNoPattern.MatchString(r.TaskNo) || !agentCatalogCode.MatchString(r.ModelCode) || !agentProviderCode.MatchString(r.ProviderCode) ||
		!validAgentCatalogText(r.ModelID, 128) ||
		!validAgentRunText(r.UserPrompt, 8<<10) || strings.TrimSpace(r.UserPrompt) == "" ||
		!validAgentRunText(spec.Title, 512) || utf8.RuneCountInString(spec.Title) > 128 || len(spec.Request.AttachmentIDs) > 5 ||
		spec.MaxActivePerUser < 0 || spec.MaxRunsPerUserDay < 0 || spec.MaxActivePerUser > 100 || spec.MaxRunsPerUserDay > 100000 {
		return ErrAgentRunInvalid
	}
	if spec.Request.RequestedConversationNo == "" {
		if !agentConversationNo.MatchString(spec.NewConversationNo) {
			return ErrAgentRunInvalid
		}
	} else if !agentConversationNo.MatchString(spec.Request.RequestedConversationNo) {
		return ErrAgentRunInvalid
	}
	if spec.ProjectContext != nil {
		p := spec.ProjectContext
		if spec.Request.RequestedConversationNo != "" || strings.TrimSpace(p.ProjectID) == "" || len(p.ProjectID) > 128 || p.Source != "project_notes" || !validAgentProjectContextJSON(p.Project, 16<<10) || !validAgentProjectContextJSON(p.Notes, 48<<10) {
			return ErrAgentRunInvalid
		}
	}
	seen := make(map[string]bool, len(spec.Request.AttachmentIDs))
	for _, no := range spec.Request.AttachmentIDs {
		if len(no) > 40 || !strings.HasPrefix(no, "att_") || !agentRunIdentifier.MatchString(no) || seen[no] {
			return ErrAgentRunInvalid
		}
		seen[no] = true
	}
	if no := spec.Request.SourceArtifactID; no != "" && (len(no) > 40 || !agentRunIdentifier.MatchString(no)) {
		return ErrAgentRunInvalid
	}
	return nil
}

func agentRunWriteError(err error) error {
	var dbErr *mysql.MySQLError
	if errors.As(err, &dbErr) && dbErr.Number == 1062 {
		return ErrAgentRunConflict
	}
	return err
}

// Create rechecks replay after acquiring the user lock, before checking mutable
// business state. A lost HTTP response can therefore replay even after a model,
// conversation or attachment changes. Seal runs once, only for a new Run, and
// must be pure local work; an error rolls back messages, bindings and admission.
func (m *AgentRunModel) Create(ctx context.Context, spec AgentRunCreateSpec, seal func(AgentRunSeed) (string, error)) (*AgentRunRecord, error) {
	if m == nil || m.DB == nil || spec.Run.UserID <= 0 || spec.Request.ImageApproval != nil || strings.HasPrefix(strings.ToLower(spec.Run.IdempotencyKey), autoBatchPrefix) || !agentRunIdempotencyKey.MatchString(spec.Run.IdempotencyKey) || !agentRunDigestPattern.MatchString(spec.Request.RequestDigest) {
		return nil, ErrAgentRunInvalid
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var owner int64
	lock := "SELECT id FROM users WHERE id=?"
	if spec.PrepareDesignBatch != nil && strings.HasPrefix(spec.Run.UserPrompt, "整套出图 ") {
		lock += " AND " + autoBatchUserCondition
	}
	if err := tx.QueryRowContext(ctx, lock+" FOR UPDATE", spec.Run.UserID).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentRunNotFound
		}
		return nil, err
	}
	existing, err := queryAgentRun(ctx, tx, "WHERE r.user_id=? AND r.idempotency_key=?", owner, spec.Run.IdempotencyKey)
	if err == nil {
		if existing.Run.IdempotencyKey != spec.Run.IdempotencyKey || existing.Request.RequestDigest != spec.Request.RequestDigest {
			return nil, ErrAgentRunConflict
		}
		return existing, tx.Commit()
	}
	if !errors.Is(err, ErrAgentRunNotFound) {
		return nil, err
	}
	record, err := insertAgentRun(ctx, tx, spec, seal)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	notifyAgentRunEvents(m.DB, record.Run.UserID, record.Run.TaskNo)
	return record, nil
}

// Caller holds the user lock and checks idempotency or provides a unique,
// server-derived continuation key. Admission and sealing share the transaction.
func insertAgentRun(ctx context.Context, tx *sql.Tx, spec AgentRunCreateSpec, seal func(AgentRunSeed) (string, error)) (*AgentRunRecord, error) {
	owner := spec.Run.UserID
	if err := validateAgentRunCreate(spec); err != nil || seal == nil {
		return nil, ErrAgentRunInvalid
	}
	maxActive, maxDaily := spec.MaxActivePerUser, spec.MaxRunsPerUserDay
	if maxActive == 0 {
		maxActive = 2
	}
	if maxDaily == 0 {
		maxDaily = 20
	}
	var active, daily int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(status NOT IN ('completed','failed','cancelled')),0),
		COALESCE(SUM(created_at>=CURRENT_TIMESTAMP(3)-INTERVAL 24 HOUR),0) FROM agent_runs WHERE user_id=?`, owner).Scan(&active, &daily); err != nil {
		return nil, err
	}
	if active >= maxActive || daily >= maxDaily {
		return nil, ErrAgentRunQuota
	}
	var conv AgentConversation
	var previousRunID int64
	conv.UserID = owner
	if spec.Request.RequestedConversationNo == "" {
		result, err := tx.ExecContext(ctx, "INSERT INTO agent_conversations(conversation_no,user_id,title) VALUES(?,?,?)", spec.NewConversationNo, owner, spec.Title)
		if err != nil {
			return nil, agentRunWriteError(err)
		}
		conv.ID, err = result.LastInsertId()
		if err != nil {
			return nil, err
		}
		conv.ConversationNo = spec.NewConversationNo
	} else {
		err := tx.QueryRowContext(ctx, `SELECT id,conversation_no,COALESCE(summary_json,''),status,COALESCE(last_run_id,0) FROM agent_conversations
			WHERE conversation_no=? AND user_id=? FOR UPDATE`, spec.Request.RequestedConversationNo, owner).Scan(&conv.ID, &conv.ConversationNo, &conv.SummaryJSON, &conv.Status, &previousRunID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (conv.ConversationNo != spec.Request.RequestedConversationNo || conv.Status != "active")) {
			return nil, ErrAgentRunNotFound
		}
		if err != nil {
			return nil, err
		}
		if !validAgentRunText(conv.SummaryJSON, agentRunHistoryLimit) || (conv.SummaryJSON != "" && !json.Valid([]byte(conv.SummaryJSON))) {
			return nil, ErrAgentRunInvalid
		}
		var busy int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_runs WHERE conversation_id=? AND status NOT IN ('completed','failed','cancelled')", conv.ID).Scan(&busy); err != nil {
			return nil, err
		}
		if busy != 0 {
			return nil, ErrAgentRunConflict
		}
	}
	if spec.Run.ConversationID != 0 && spec.Run.ConversationID != conv.ID {
		return nil, ErrAgentRunConflict
	}
	if spec.PrepareDesignBatch != nil && (strings.HasPrefix(spec.Run.UserPrompt, "整套出图 ") || strings.HasPrefix(spec.Run.UserPrompt, "空间核验 ") || spec.Run.ParentRunID != nil) {
		if previousRunID <= 0 || spec.Run.ParentRunID != nil && *spec.Run.ParentRunID != previousRunID {
			return nil, ErrAgentRunConflict
		}
		var unknown bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM agent_model_usage WHERE run_id=? AND user_id=? AND request_status='usage_unknown') OR EXISTS(SELECT 1 FROM agent_runs WHERE id=? AND user_id=? AND error_code='provider_outcome_unknown')", previousRunID, owner, previousRunID, owner).Scan(&unknown); err != nil {
			return nil, err
		}
		if unknown {
			return nil, ErrAgentRunConflict
		}
	}
	if spec.ProjectContext != nil {
		p := spec.ProjectContext
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_project_contexts(conversation_id,user_id,project_id,project_json,notes_json,source,bound_at)
			VALUES(?,?,?,?,?,?,CURRENT_TIMESTAMP(3))`, conv.ID, owner, p.ProjectID, string(p.Project), string(p.Notes), p.Source); err != nil {
			return nil, agentRunWriteError(err)
		}
	}
	source, err := agentRunSourceArtifact(ctx, tx, owner, conv.ID, spec.Request.SourceArtifactID)
	if err != nil {
		return nil, err
	}
	if source != nil {
		if spec.Run.ParentRunID != nil && *spec.Run.ParentRunID != source.RunID {
			return nil, ErrAgentRunConflict
		}
		parent := source.RunID
		spec.Run.ParentRunID = &parent
	}
	if spec.Run.ParentRunID != nil {
		var parentID int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM agent_runs WHERE id=? AND user_id=? AND conversation_id=? AND status IN ('completed','failed','cancelled') FOR SHARE", *spec.Run.ParentRunID, owner, conv.ID).Scan(&parentID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentRunNotFound
		}
		if err != nil {
			return nil, err
		}
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO agent_runs(task_no,conversation_id,user_id,parent_run_id,model_code,provider_code,model_id,user_prompt,idempotency_key)
		VALUES(?,?,?,?,?,?,?,?,?)`, spec.Run.TaskNo, conv.ID, owner, spec.Run.ParentRunID, spec.Run.ModelCode, spec.Run.ProviderCode, spec.Run.ModelID, spec.Run.UserPrompt, spec.Run.IdempotencyKey)
	if err != nil {
		return nil, agentRunWriteError(err)
	}
	runID, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	if spec.PrepareDesignBatch != nil {
		// Persist the plan with admission, so cancelling even a queued run leaves
		// an editable receipt. A failed seal rolls back both changes.
		var raw []byte
		err := tx.QueryRowContext(ctx, "SELECT goal_json FROM agent_tasks WHERE user_id=? AND conversation_id=? AND OCTET_LENGTH(goal_json) BETWEEN 1 AND ? FOR UPDATE", owner, conv.ID, AgentTaskSectionMaxBytes).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentRunConflict
		}
		if err != nil {
			return nil, err
		}
		goal, intent, err := spec.PrepareDesignBatch(previousRunID, runID, raw)
		if err != nil {
			return nil, err
		}
		brief, err := agentRunIntentJSON(intent)
		if err != nil || intent == nil || !intent.MayHaveDesignProgress() || len(goal) == 0 || !validAgentTaskSection(goal) {
			return nil, ErrAgentRunInvalid
		}
		if _, err = tx.ExecContext(ctx, "UPDATE agent_tasks SET goal_json=?,version=version+1 WHERE user_id=? AND conversation_id=?", string(goal), owner, conv.ID); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE agent_runs SET design_brief_json=? WHERE id=? AND user_id=?", brief, runID, owner); err != nil {
			return nil, err
		}
	}
	attachments, err := bindAgentRunAttachments(ctx, tx, owner, conv.ID, runID, spec.Request.AttachmentIDs)
	if err != nil {
		return nil, err
	}
	var sequence uint64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence_no),0) FROM agent_messages WHERE conversation_id=?", conv.ID).Scan(&sequence); err != nil {
		return nil, err
	}
	if sequence > math.MaxUint64-2 {
		return nil, ErrAgentRunInvalid
	}
	requestJSON, err := json.Marshal(spec.Request)
	if err != nil {
		return nil, ErrAgentRunInvalid
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO agent_messages(conversation_id,run_id,user_id,role,content_text,content_json,sequence_no)
		VALUES(?,?,?,'user',?,?,?),(?,?,?,'assistant','',NULL,?)`, conv.ID, runID, owner, spec.Run.UserPrompt, string(requestJSON), sequence+1, conv.ID, runID, owner, sequence+2); err != nil {
		return nil, err
	}
	events := []AgentEventInput{agentRunEvent("run.status", map[string]any{"task_no": spec.Run.TaskNo, "status": AgentRunStatusQueued, "stage": "queued"})}
	for _, step := range []AgentRunStep{{StepCode: "read_files", StepName: "读取资料", StepOrder: 10}, {StepCode: "understand_requirements", StepName: "理解需求", StepOrder: 20}, {StepCode: "finalize_result", StepName: "整理最终结果", StepOrder: 900}} {
		if _, err := tx.ExecContext(ctx, "INSERT INTO agent_run_steps(run_id,step_code,step_name,step_order) VALUES(?,?,?,?)", runID, step.StepCode, step.StepName, step.StepOrder); err != nil {
			return nil, err
		}
		events = append(events, agentRunEvent("step.updated", map[string]any{"step": step.StepCode, "status": "pending", "label": step.StepName, "progress": 0}))
	}
	if err := appendAgentRunEvents(ctx, tx, runID, events); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE agent_conversations SET last_run_id=?,last_message_at=CURRENT_TIMESTAMP(3) WHERE id=?", runID, conv.ID); err != nil {
		return nil, err
	}
	record, err := queryAgentRun(ctx, tx, "WHERE r.id=?", runID)
	if err != nil {
		return nil, err
	}
	history, err := agentRunHistory(ctx, tx, owner, conv.ID, runID)
	if err != nil {
		return nil, err
	}
	ciphertext, err := seal(AgentRunSeed{PreviousRunID: previousRunID, Record: *record, Attachments: attachments, SourceArtifact: source, History: history, SummaryJSON: conv.SummaryJSON})
	if err != nil {
		return nil, err
	}
	if ciphertext == "" || !validAgentRunText(ciphertext, agentRunContextLimit) {
		return nil, ErrAgentRunInvalid
	}
	if _, err := tx.ExecContext(ctx, "UPDATE agent_runs SET context_ciphertext=? WHERE id=?", ciphertext, runID); err != nil {
		return nil, err
	}
	record.Run.ContextCiphertext = ciphertext
	return record, nil
}

func bindAgentRunAttachments(ctx context.Context, tx *sql.Tx, userID, conversationID, runID int64, requested []string) ([]AgentAttachment, error) {
	locked := append([]string(nil), requested...)
	sort.Strings(locked)
	byNo := make(map[string]AgentAttachment, len(requested))
	var total uint64
	for _, no := range locked {
		a, err := scanAgentAttachment(tx.QueryRowContext(ctx, "SELECT "+agentAttachmentColumns+" FROM agent_attachments a JOIN oss_files o ON o.id=a.oss_file_id WHERE a.attachment_no=? AND a.user_id=? FOR UPDATE", no, userID))
		if errors.Is(err, ErrAgentAttachmentNotFound) {
			return nil, ErrAgentRunNotFound
		}
		if err != nil {
			return nil, err
		}
		if a.AttachmentNo != no || a.ParseStatus != "ready" || a.DeletedAt != nil || (a.ConversationID != nil && *a.ConversationID != conversationID) || (a.RunID != nil && a.ConversationID == nil) {
			return nil, ErrAgentRunConflict
		}
		if a.FileSize > 40<<20 || total > (40<<20)-a.FileSize {
			return nil, ErrAgentRunInvalid
		}
		total += a.FileSize
		if a.RunID == nil {
			if _, err := tx.ExecContext(ctx, "UPDATE agent_attachments SET conversation_id=?,run_id=? WHERE id=? AND run_id IS NULL AND parse_status='ready' AND deleted_at IS NULL", conversationID, runID, a.ID); err != nil {
				return nil, err
			}
			c, r := conversationID, runID
			a.ConversationID, a.RunID = &c, &r
		}
		byNo[no] = a.AgentAttachment
	}
	ordered := make([]AgentAttachment, 0, len(requested))
	for _, no := range requested {
		ordered = append(ordered, byNo[no])
	}
	return ordered, nil
}

func agentRunSourceArtifact(ctx context.Context, tx *sql.Tx, userID, conversationID int64, no string) (*AgentArtifact, error) {
	if no == "" {
		return nil, nil
	}
	a := &AgentArtifact{}
	var runStatus string
	err := tx.QueryRowContext(ctx, `SELECT a.id,a.artifact_no,a.conversation_id,a.run_id,a.user_id,a.parent_artifact_id,a.artifact_type,a.version_no,a.oss_file_id,
		a.object_key,a.child_ai_task_no,a.title,COALESCE(a.description,''),COALESCE(a.metadata_json,''),a.status,a.created_at,r.status
		FROM agent_artifacts a JOIN agent_runs r ON r.id=a.run_id AND r.user_id=a.user_id AND r.conversation_id=a.conversation_id
		WHERE a.artifact_no=? AND a.user_id=? AND a.conversation_id=? FOR SHARE`, no, userID, conversationID).Scan(
		&a.ID, &a.ArtifactNo, &a.ConversationID, &a.RunID, &a.UserID, &a.ParentArtifactID, &a.ArtifactType, &a.VersionNo, &a.OSSFileID,
		&a.ObjectKey, &a.ChildAITaskNo, &a.Title, &a.Description, &a.MetadataJSON, &a.Status, &a.CreatedAt, &runStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentRunNotFound
	}
	if err != nil {
		return nil, err
	}
	if a.ArtifactNo != no || a.Status != "ready" || !AgentRunTerminal(runStatus) {
		return nil, ErrAgentRunConflict
	}
	if !validAgentRunText(a.MetadataJSON, agentRunHistoryLimit) || !validAgentRunText(a.Description, agentRunHistoryLimit) {
		return nil, ErrAgentRunInvalid
	}
	return a, nil
}

// Only completed, visible text messages are used as history. SQL bounds each
// individual read, then the byte budget bounds the combined UTF-8 tail. Neither
// message metadata nor the encrypted execution context enters this history.
func agentRunHistory(ctx context.Context, tx *sql.Tx, userID, conversationID, runID int64) ([]AgentMessage, error) {
	rows, err := tx.QueryContext(ctx, `SELECT m.id,m.conversation_id,m.run_id,m.user_id,m.role,m.message_type,
		RIGHT(COALESCE(m.content_text,''),32768),m.sequence_no,m.created_at FROM agent_messages m JOIN agent_runs r ON r.id=m.run_id
		WHERE m.conversation_id=? AND m.user_id=? AND m.run_id<>? AND r.user_id=? AND r.conversation_id=? AND r.status='completed'
		AND m.role IN ('user','assistant') AND m.message_type='text' ORDER BY m.sequence_no DESC LIMIT 12`, conversationID, userID, runID, userID, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	history := make([]AgentMessage, 0, 12)
	remaining := agentRunHistoryLimit
	for rows.Next() {
		var message AgentMessage
		if err := rows.Scan(&message.ID, &message.ConversationID, &message.RunID, &message.UserID, &message.Role, &message.MessageType, &message.ContentText, &message.SequenceNo, &message.CreatedAt); err != nil {
			return nil, err
		}
		if remaining == 0 {
			continue
		}
		if len(message.ContentText) > remaining {
			start := len(message.ContentText) - remaining
			for start < len(message.ContentText) && !utf8.RuneStart(message.ContentText[start]) {
				start++
			}
			message.ContentText = message.ContentText[start:]
		}
		remaining -= len(message.ContentText)
		history = append(history, message)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(history)-1; i < j; i, j = i+1, j-1 {
		history[i], history[j] = history[j], history[i]
	}
	return history, nil
}

func (m *AgentRunModel) Cancel(ctx context.Context, userID int64, no string) (*AgentRunRecord, error) {
	if m == nil || m.DB == nil || userID <= 0 || !agentRunNoPattern.MatchString(no) {
		return nil, ErrAgentRunNotFound
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var conversationID int64
	err = tx.QueryRowContext(ctx, "SELECT conversation_id FROM agent_runs WHERE user_id=? AND task_no=?", userID, no).Scan(&conversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentRunNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT id FROM agent_conversations WHERE id=? AND user_id=? FOR UPDATE", conversationID, userID).Scan(&conversationID); err != nil {
		return nil, err
	}
	record, err := queryAgentRun(ctx, tx, "WHERE r.user_id=? AND r.task_no=? FOR UPDATE", userID, no)
	if err != nil {
		return nil, err
	}
	if record.Run.TaskNo != no {
		return nil, ErrAgentRunNotFound
	}
	requested := record
	if record.Run.Status == AgentRunStatusCompleted {
		tail, err := AutoBatchTail(ctx, tx, userID, conversationID, record.Run.ID, no)
		if err != nil {
			return nil, err
		}
		if tail != "" {
			no = tail
			record, err = queryAgentRun(ctx, tx, "WHERE r.user_id=? AND r.conversation_id=? AND r.task_no=? FOR UPDATE", userID, conversationID, no)
			if err != nil {
				return nil, err
			}
		}
	}
	if AgentRunTerminal(record.Run.Status) || record.Run.CancelRequested {
		return requested, tx.Commit()
	}
	status := AgentRunStatusCancelRequested
	instant := record.Run.Status == AgentRunStatusQueued && record.Run.AttemptCount == 0 && record.Run.LeaseOwner == "" && record.Run.LeaseUntil == nil
	if instant {
		status = AgentRunStatusCancelled
	}
	query := "UPDATE agent_runs SET cancel_requested=1,status=?,next_retry_at=NULL WHERE id=?"
	if instant {
		query = "UPDATE agent_runs SET cancel_requested=1,status=?,context_ciphertext=NULL,lease_owner='',lease_until=NULL,next_retry_at=NULL,completed_at=CURRENT_TIMESTAMP(3) WHERE id=?"
	}
	if _, err := tx.ExecContext(ctx, query, status, record.Run.ID); err != nil {
		return nil, err
	}
	events := []AgentEventInput{agentRunEvent("run.status", map[string]any{"task_no": no, "status": status, "stage": record.Run.CurrentStage})}
	if instant {
		remaining, err := skipRemainingRunSteps(ctx, tx, record.Run.ID)
		if err != nil {
			return nil, err
		}
		events = append(events, remaining...)
		events = append(events, agentRunEvent("run.cancelled", map[string]any{"task_no": no, "status": status}))
	}
	if err := appendAgentRunEvents(ctx, tx, record.Run.ID, events); err != nil {
		return nil, err
	}
	record, err = queryAgentRun(ctx, tx, "WHERE r.id=?", record.Run.ID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	notifyAgentRunEvents(m.DB, record.Run.UserID, record.Run.TaskNo)
	if requested.Run.TaskNo != no {
		// The cancellation receipt always identifies the resource the client
		// requested. Its next snapshot points to the cancelled successor.
		return requested, nil
	}
	return record, nil
}

func agentRunEvent(kind string, payload any) AgentEventInput {
	data, _ := json.Marshal(payload)
	return AgentEventInput{Type: kind, Payload: data}
}

func validAgentRunEvent(event AgentEventInput) bool {
	switch event.Type {
	case "run.status", "step.updated", "message.delta", "tool.started", "tool.completed", "artifact.created", "document.created", "run.completed", "run.failed", "run.cancelled":
	default:
		return false
	}
	data := strings.TrimSpace(string(event.Payload))
	return len(data) > 0 && len(data) <= 32<<10 && data[0] == '{' && json.Valid([]byte(data))
}

func appendAgentRunEvents(ctx context.Context, tx *sql.Tx, runID int64, events []AgentEventInput) error {
	if len(events) == 0 {
		return nil
	}
	var last uint64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(event_seq),0) FROM agent_run_events WHERE run_id=?", runID).Scan(&last); err != nil {
		return err
	}
	if uint64(len(events)) > math.MaxUint64-last {
		return ErrAgentRunInvalid
	}
	for _, event := range events {
		if !validAgentRunEvent(event) {
			return ErrAgentRunInvalid
		}
		last++
		if _, err := tx.ExecContext(ctx, "INSERT INTO agent_run_events(run_id,event_seq,event_type,payload_json) VALUES(?,?,?,?)", runID, last, event.Type, string(event.Payload)); err != nil {
			return err
		}
	}
	return nil
}
