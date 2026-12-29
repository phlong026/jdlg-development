package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

func validAgentRunLease(ttl time.Duration) bool {
	return ttl >= 100*time.Millisecond && ttl <= 5*time.Minute
}

// Claim locks only the candidate Run, so one busy worker never blocks another
// queue reader. Every acquisition (including recovery) receives a fresh fencing
// token. attempt_count counts acquisitions, not the model/tool retry budget.
func (m *AgentRunModel) Claim(ctx context.Context, ttl time.Duration) (*AgentRunClaim, error) {
	if m == nil || m.DB == nil || !validAgentRunLease(ttl) {
		return nil, ErrAgentRunInvalid
	}
	token, err := uuid.NewRandom()
	if err != nil {
		return nil, err
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var id int64
	var attempts uint32
	err = tx.QueryRowContext(ctx, `SELECT id,attempt_count FROM agent_runs
		WHERE status IN ('queued','validating','preparing_files','understanding','waiting_tool','executing_tool','waiting_child_task','finalizing','retry_waiting','cancel_requested')
		AND (next_retry_at IS NULL OR next_retry_at<=CURRENT_TIMESTAMP(3))
		AND (lease_until IS NULL OR lease_until<=CURRENT_TIMESTAMP(3)) ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&id, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if attempts == math.MaxUint32 {
		return nil, ErrAgentRunInvalid
	}
	owner := "claim_" + strings.ReplaceAll(token.String(), "-", "")
	if _, err := tx.ExecContext(ctx, `UPDATE agent_runs SET lease_owner=?,lease_until=TIMESTAMPADD(MICROSECOND,?,CURRENT_TIMESTAMP(3)),
		heartbeat_at=CURRENT_TIMESTAMP(3),started_at=COALESCE(started_at,CURRENT_TIMESTAMP(3)),next_retry_at=NULL,attempt_count=attempt_count+1 WHERE id=?`, owner, ttl.Microseconds(), id); err != nil {
		return nil, err
	}
	record, err := queryAgentRun(ctx, tx, "WHERE r.id=?", id)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &AgentRunClaim{AgentRunRecord: *record}, nil
}

// Expiry is a hard fence: a late heartbeat must never resurrect its own expired
// lease, even if another worker has not acquired the Run yet. The boolean is the
// latest cancel_requested flag, not a lease-success flag; a lost lease is always
// ErrAgentRunLeaseLost so callers cannot confuse it with a non-cancelled Run.
func (m *AgentRunModel) Renew(ctx context.Context, id int64, owner string, ttl time.Duration) (bool, error) {
	if m == nil || m.DB == nil || id <= 0 || owner == "" || len(owner) > 128 || !validAgentRunLease(ttl) {
		return false, ErrAgentRunInvalid
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// MySQL CURRENT_TIMESTAMP is fixed at statement start. Acquire the row
	// before issuing the time-sensitive UPDATE: a heartbeat that waited for a
	// lock past expiry must not renew using the earlier statement's clock.
	var lockedID int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM agent_runs WHERE id=? FOR UPDATE", id).Scan(&lockedID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrAgentRunLeaseLost
		}
		return false, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE agent_runs SET lease_until=TIMESTAMPADD(MICROSECOND,?,CURRENT_TIMESTAMP(3)),heartbeat_at=CURRENT_TIMESTAMP(3)
		WHERE id=? AND lease_owner=? AND lease_until>CURRENT_TIMESTAMP(3) AND status NOT IN ('completed','failed','cancelled')`, ttl.Microseconds(), id, owner)
	if err != nil {
		return false, err
	}
	// An immediate heartbeat in the same database millisecond can be a valid
	// no-op. Check the fence under the same transaction, regardless of MySQL's
	// changed-row count, and read cancellation before releasing the row lock.
	var fresh, requested bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(lease_owner=? AND lease_until>CURRENT_TIMESTAMP(3)
		AND status NOT IN ('completed','failed','cancelled'),FALSE),cancel_requested FROM agent_runs WHERE id=? FOR UPDATE`, owner, id).Scan(&fresh, &requested)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !fresh {
		return false, ErrAgentRunLeaseLost
	}
	if err != nil {
		return false, err
	}
	return requested, tx.Commit()
}

func validAgentRunStatus(status string) bool {
	switch status {
	case AgentRunStatusQueued, AgentRunStatusValidating, AgentRunStatusPreparingFiles, AgentRunStatusUnderstanding,
		AgentRunStatusWaitingTool, AgentRunStatusExecutingTool, AgentRunStatusWaitingChildTask, AgentRunStatusFinalizing,
		AgentRunStatusRetryWaiting, AgentRunStatusCompleted, AgentRunStatusFailed, AgentRunStatusCancelRequested, AgentRunStatusCancelled:
		return true
	}
	return false
}

// AgentRunStagePlanNext waits for the model to select another tool or finish.
// There is no selected tool or step row to start until that decision returns.
const AgentRunStagePlanNext = "plan_next_step"

func agentRunTransition(from, stage, to string, cancelRequested bool) bool {
	if !validAgentRunStatus(from) || !validAgentRunStatus(to) || AgentRunTerminal(from) {
		return false
	}
	if to == AgentRunStatusCancelled {
		return cancelRequested
	}
	if to == AgentRunStatusCancelRequested {
		return cancelRequested
	}
	if from == to || to == AgentRunStatusFailed || to == AgentRunStatusRetryWaiting {
		return true
	}
	if from == AgentRunStatusCancelRequested {
		return to == AgentRunStatusWaitingChildTask || to == AgentRunStatusCompleted
	}
	if from == AgentRunStatusRetryWaiting {
		return to == AgentRunStatusValidating || to == AgentRunStatusPreparingFiles || to == AgentRunStatusUnderstanding || to == AgentRunStatusWaitingTool ||
			to == AgentRunStatusExecutingTool || to == AgentRunStatusWaitingChildTask || to == AgentRunStatusFinalizing
	}
	switch from {
	case AgentRunStatusQueued:
		return to == AgentRunStatusValidating
	case AgentRunStatusValidating:
		return to == AgentRunStatusPreparingFiles
	case AgentRunStatusPreparingFiles:
		return to == AgentRunStatusUnderstanding
	case AgentRunStatusUnderstanding:
		return to == AgentRunStatusWaitingTool || to == AgentRunStatusFinalizing
	case AgentRunStatusWaitingTool:
		return to == AgentRunStatusExecutingTool || stage == AgentRunStagePlanNext && to == AgentRunStatusFinalizing
	case AgentRunStatusExecutingTool:
		return to == AgentRunStatusWaitingChildTask || to == AgentRunStatusWaitingTool || to == AgentRunStatusFinalizing
	case AgentRunStatusWaitingChildTask:
		return to == AgentRunStatusExecutingTool || to == AgentRunStatusWaitingTool || to == AgentRunStatusFinalizing
	case AgentRunStatusFinalizing:
		return to == AgentRunStatusCompleted || to == AgentRunStatusWaitingTool
	}
	return false
}

func validateAgentRunCheckpoint(cp AgentRunCheckpoint) error {
	if pub := cp.SpatialPublication; pub != nil && (cp.Status != AgentRunStatusCompleted || cp.ErrorCode != "" || len(cp.DesignReceipt) == 0 || cp.NextBatch != nil || pub.TaskVersion == 0 || len(pub.Goal) == 0 || !validAgentTaskSection(pub.Goal)) {
		return ErrAgentRunInvalid
	}
	if cp.NextBatch != nil && (cp.Status != AgentRunStatusCompleted || cp.ErrorCode != "" || len(cp.DesignReceipt) == 0) {
		return ErrAgentRunInvalid
	}
	if len(cp.DesignReceipt) > 0 && (!AgentRunTerminal(cp.Status) || !validAgentTaskSection(cp.DesignReceipt)) {
		return ErrAgentRunInvalid
	}
	if !validAgentRunStatus(cp.Status) || !validAgentRunText(cp.Stage, 64) || !validAgentRunText(cp.ContextCiphertext, agentRunContextLimit) ||
		!validAgentRunText(cp.ErrorCode, 64) || !validAgentRunText(cp.ErrorMessage, 4000) || utf8.RuneCountInString(cp.ErrorMessage) > 1000 ||
		!validAgentRunText(cp.MessageDelta, agentRunVisibleLimit) || len(cp.Events) > 16 || cp.RetryAfter < 0 || cp.RetryAfter > 24*time.Hour ||
		(cp.RetryAfter > 0 && (!cp.Release || AgentRunTerminal(cp.Status))) || (cp.Status == AgentRunStatusRetryWaiting && (!cp.Release || cp.RetryAfter <= 0)) {
		return ErrAgentRunInvalid
	}
	if cp.VisibleText != nil && !validAgentRunText(*cp.VisibleText, agentRunVisibleLimit) {
		return ErrAgentRunInvalid
	}
	if _, err := agentRunIntentJSON(cp.Intent); err != nil {
		return err
	}
	for _, event := range cp.Events {
		if !validAgentRunEvent(event) {
			return ErrAgentRunInvalid
		}
		// Status, message and step events are generated from the same writes;
		// callers supply only additional business events, never a competing view.
		if event.Type != "tool.started" && event.Type != "tool.completed" && event.Type != "artifact.created" {
			return ErrAgentRunInvalid
		}
	}
	return nil
}

// Intent is a bounded public business record. Raw planner output must never be
// accepted as a checkpoint field or copied into this durable projection.
func agentRunIntentJSON(intent *AgentIntentRecord) (string, error) {
	if intent == nil {
		return "", nil
	}
	if ValidateAgentIntentRecord(*intent) != nil {
		return "", ErrAgentRunInvalid
	}
	encoded, err := json.Marshal(intent)
	if err != nil || len(encoded) > AgentIntentMaxBytes {
		return "", ErrAgentRunInvalid
	}
	return string(encoded), nil
}

// Checkpoint commits the worker snapshot, visible message, step and event log
// together. It locks conversation before Run, matching creation and cancellation
// and preventing opposite-order deadlocks when the conversation is updated.
func (m *AgentRunModel) Checkpoint(ctx context.Context, id int64, owner string, cp AgentRunCheckpoint) (*AgentRunRecord, error) {
	if m == nil || m.DB == nil || id <= 0 || owner == "" || len(owner) > 128 {
		return nil, ErrAgentRunLeaseLost
	}
	if err := validateAgentRunCheckpoint(cp); err != nil {
		return nil, err
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var conversationID, userID int64
	if err := tx.QueryRowContext(ctx, "SELECT conversation_id,user_id FROM agent_runs WHERE id=?", id).Scan(&conversationID, &userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentRunLeaseLost
		}
		return nil, err
	}
	var batchUserActive bool
	if cp.NextBatch != nil {
		// Match Create's lock order before checking the shared daily quota.
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE("+autoBatchUserCondition+",FALSE) FROM users WHERE id=? FOR UPDATE", userID).Scan(&batchUserActive); err != nil {
			return nil, err
		}
	}
	if err := tx.QueryRowContext(ctx, "SELECT id FROM agent_conversations WHERE id=? FOR UPDATE", conversationID).Scan(&conversationID); err != nil {
		return nil, err
	}
	record, err := queryAgentRun(ctx, tx, "WHERE r.id=? FOR UPDATE", id)
	if err != nil {
		return nil, err
	}
	var fresh bool
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(lease_owner=? AND lease_until>CURRENT_TIMESTAMP(3),FALSE) FROM agent_runs WHERE id=?", owner, id).Scan(&fresh); err != nil {
		return nil, err
	}
	if !fresh || record.Run.LeaseOwner != owner || AgentRunTerminal(record.Run.Status) {
		return nil, ErrAgentRunLeaseLost
	}
	// Cancellation can win the conversation lock after the worker prepared a
	// successor. Keep the image receipt, skip finalization and suppress notices.
	if cp.SpatialPublication != nil && record.Run.CancelRequested {
		// Never acknowledge a private replacement after cancellation won the lock.
		cp = AgentRunCheckpoint{Status: AgentRunStatusCancelled, Stage: "finalize_result", ErrorCode: "user_cancelled", ErrorMessage: "任务已取消"}
	}
	if cp.NextBatch != nil && record.Run.CancelRequested {
		cp.Status, cp.ErrorCode, cp.ErrorMessage = AgentRunStatusCancelled, "user_cancelled", "任务已取消"
		cp.NextBatch, cp.Step, cp.VisibleText, cp.MessageDelta = nil, nil, nil, ""
	}
	status := cp.Status
	if record.Run.CancelRequested && !AgentRunTerminal(status) && status != AgentRunStatusWaitingChildTask {
		status = AgentRunStatusCancelRequested
	}
	if !agentRunTransition(record.Run.Status, record.Run.CurrentStage, status, record.Run.CancelRequested) {
		return nil, ErrAgentRunConflict
	}
	intentJSON, err := agentRunIntentJSON(cp.Intent)
	if err != nil {
		return nil, err
	}
	if cp.Intent != nil {
		// Freeze the first validated plan for this Run. Formatting-only legacy
		// differences are idempotent; pre-intent design briefs are not plans.
		if previous, parseErr := ParseAgentIntentRecord(record.Run.DesignBriefJSON); parseErr == nil {
			previousJSON, encodeErr := json.Marshal(previous)
			if encodeErr != nil || string(previousJSON) != intentJSON {
				return nil, ErrAgentRunConflict
			}
		}
	}
	stage := cp.Stage
	if stage == "" {
		stage = record.Run.CurrentStage
	}
	ciphertext := cp.ContextCiphertext
	if ciphertext == "" {
		ciphertext = record.Run.ContextCiphertext
	}
	terminal := AgentRunTerminal(status)
	if terminal {
		ciphertext = ""
	}
	var messageID int64
	var oldText string
	if err := tx.QueryRowContext(ctx, "SELECT id,COALESCE(content_text,'') FROM agent_messages WHERE run_id=? AND role='assistant' ORDER BY id LIMIT 1 FOR UPDATE", id).Scan(&messageID, &oldText); err != nil {
		return nil, err
	}
	text := oldText
	if cp.VisibleText != nil {
		text = *cp.VisibleText
	}
	if cp.MessageDelta != "" {
		if len(oldText) > agentRunVisibleLimit-len(cp.MessageDelta) {
			return nil, ErrAgentRunInvalid
		}
		if cp.VisibleText != nil && text != oldText+cp.MessageDelta {
			return nil, ErrAgentRunInvalid
		}
		text = oldText + cp.MessageDelta
	}
	if !validAgentRunText(text, agentRunVisibleLimit) {
		return nil, ErrAgentRunInvalid
	}
	events := make([]AgentEventInput, 0, len(cp.Events)+4)
	if status != record.Run.Status || stage != record.Run.CurrentStage {
		events = append(events, agentRunEvent("run.status", map[string]any{"task_no": record.Run.TaskNo, "status": status, "stage": stage}))
	}
	if cp.Step != nil {
		step, err := saveAgentRunStep(ctx, tx, id, *cp.Step)
		if err != nil {
			return nil, err
		}
		events = append(events, agentRunEvent("step.updated", map[string]any{"step": step.StepCode, "status": step.Status, "label": step.StepName, "progress": step.Progress, "child_task_no": step.ChildTaskNo}))
	}
	if status == AgentRunStatusCancelled {
		var unresolved int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_run_steps WHERE run_id=? AND child_task_no<>'' AND status IN ('pending','running')", id).Scan(&unresolved); err != nil {
			return nil, err
		}
		if unresolved != 0 {
			return nil, ErrAgentRunConflict
		}
	}
	if status == AgentRunStatusFailed || status == AgentRunStatusCancelled {
		remaining, err := skipRemainingRunSteps(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		events = append(events, remaining...)
	}
	if pub := cp.SpatialPublication; pub != nil {
		// Checkpoint already holds the conversation and run locks. The
		// version pins the exact goal used to build both snapshots.
		result, err := tx.ExecContext(ctx, "UPDATE agent_tasks SET goal_json=?,version=version+1 WHERE conversation_id=? AND user_id=? AND version=?", string(pub.Goal), conversationID, userID, pub.TaskVersion)
		if err != nil {
			return nil, err
		}
		if changed, err := result.RowsAffected(); err != nil {
			return nil, err
		} else if changed != 1 {
			return nil, ErrAgentTaskConflict
		}
	}
	if len(cp.DesignReceipt) > 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE agent_messages SET content_json=? WHERE id=?", string(cp.DesignReceipt), messageID); err != nil {
			return nil, err
		}
	}
	if text != oldText {
		if _, err := tx.ExecContext(ctx, "UPDATE agent_messages SET content_text=? WHERE id=?", text, messageID); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE agent_conversations SET last_message_at=CURRENT_TIMESTAMP(3) WHERE id=?", conversationID); err != nil {
			return nil, err
		}
	}
	// Split automatic deltas so a long visible answer still respects the event
	// payload bound (including JSON escaping) without losing UTF-8 characters.
	for remaining := cp.MessageDelta; remaining != ""; {
		end := len(remaining)
		if end > 4096 {
			end = 4096
			for end > 0 && !utf8.RuneStart(remaining[end]) {
				end--
			}
		}
		events = append(events, agentRunEvent("message.delta", map[string]any{"task_no": record.Run.TaskNo, "delta": remaining[:end]}))
		remaining = remaining[end:]
	}
	events = append(events, cp.Events...)
	if terminal {
		events = append(events, agentRunEvent("run."+status, map[string]any{"task_no": record.Run.TaskNo, "status": status, "error_code": cp.ErrorCode, "error_message": cp.ErrorMessage}))
	}
	query := `UPDATE agent_runs SET status=?,current_stage=?,context_ciphertext=NULLIF(?,''),error_code=?,error_message=?,next_retry_at=NULL`
	args := []any{status, stage, ciphertext, cp.ErrorCode, cp.ErrorMessage}
	if cp.RetryAfter > 0 && !(status == AgentRunStatusCancelRequested && cp.ErrorCode == AgentImageConfirmationRequired) {
		query = strings.TrimSuffix(query, "next_retry_at=NULL") + "next_retry_at=TIMESTAMPADD(MICROSECOND,?,CURRENT_TIMESTAMP(3))"
		args = append(args, cp.RetryAfter.Microseconds())
	}
	if cp.Intent != nil {
		query += ",design_brief_json=?"
		args = append(args, intentJSON)
	}
	if terminal || cp.Release {
		query += ",lease_owner='',lease_until=NULL"
	}
	if terminal {
		query += ",completed_at=CURRENT_TIMESTAMP(3)"
	}
	query += " WHERE id=? AND lease_owner=? AND lease_until>CURRENT_TIMESTAMP(3) AND status NOT IN ('completed','failed','cancelled')"
	args = append(args, id, owner)
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if changed == 0 {
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(lease_owner=? AND lease_until>CURRENT_TIMESTAMP(3),FALSE) FROM agent_runs WHERE id=?", owner, id).Scan(&fresh); err != nil {
			return nil, err
		}
		if !fresh {
			return nil, ErrAgentRunLeaseLost
		}
	}
	if err := appendAgentRunEvents(ctx, tx, id, events); err != nil {
		return nil, err
	}
	record, err = queryAgentRun(ctx, tx, "WHERE r.id=?", id)
	if err != nil {
		return nil, err
	}
	var next *AgentRunRecord
	if cp.NextBatch != nil && batchUserActive {
		next, err = admitNextBatch(ctx, tx, record, cp.NextBatch)
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if len(events) > 0 {
		notifyAgentRunEvents(m.DB, record.Run.UserID, record.Run.TaskNo)
	}
	if next != nil {
		notifyAgentRunEvents(m.DB, next.Run.UserID, next.Run.TaskNo)
	}
	return record, nil
}

// The caller holds the run lock. Publish skipped steps in the same transaction
// as the terminal event, without asserting an outcome for a pending child.
func skipRemainingRunSteps(ctx context.Context, tx *sql.Tx, runID int64) ([]AgentEventInput, error) {
	const open = " WHERE run_id=? AND child_task_no='' AND status IN ('pending','running')"
	rows, err := tx.QueryContext(ctx, "SELECT step_code,step_name,progress FROM agent_run_steps"+open+" ORDER BY step_order,id FOR UPDATE", runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []AgentEventInput
	for rows.Next() {
		var code, label string
		var progress uint8
		if err := rows.Scan(&code, &label, &progress); err != nil {
			return nil, err
		}
		events = append(events, agentRunEvent("step.updated", map[string]any{"step": code, "status": "skipped", "label": label, "progress": progress}))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(events) > 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE agent_run_steps SET status='skipped',completed_at=CURRENT_TIMESTAMP(3)"+open, runID); err != nil {
			return nil, err
		}
	}
	return events, nil
}

const agentRunStepColumns = `id,run_id,step_code,step_name,step_order,status,progress,tool_name,tool_call_id,
	COALESCE(tool_arguments_json,''),COALESCE(tool_result_summary,''),child_task_no,error_code,error_message,started_at,completed_at,created_at,updated_at`

func scanAgentRunStep(row aiAPIConfigScanner) (*AgentRunStep, error) {
	s := &AgentRunStep{}
	err := row.Scan(&s.ID, &s.RunID, &s.StepCode, &s.StepName, &s.StepOrder, &s.Status, &s.Progress, &s.ToolName, &s.ToolCallID,
		&s.ToolArgumentsJSON, &s.ToolResultSummary, &s.ChildTaskNo, &s.ErrorCode, &s.ErrorMessage, &s.StartedAt, &s.CompletedAt, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

func validAgentRunStep(s AgentRunStep) bool {
	if s.ID < 0 || len(s.StepCode) > 64 || !agentRunIdentifier.MatchString(s.StepCode) || !validAgentRunText(s.StepName, 512) || utf8.RuneCountInString(s.StepName) > 128 ||
		s.Progress > 100 || s.StepOrder > 1000000 || !validAgentRunText(s.ToolName, 64) || !validAgentRunText(s.ToolArgumentsJSON, 32<<10) ||
		(s.ToolArgumentsJSON != "" && !json.Valid([]byte(s.ToolArgumentsJSON))) || !validAgentRunText(s.ToolResultSummary, 32<<10) ||
		!validAgentRunText(s.ChildTaskNo, 40) || !validAgentRunText(s.ErrorCode, 64) || !validAgentRunText(s.ErrorMessage, 4000) || utf8.RuneCountInString(s.ErrorMessage) > 1000 {
		return false
	}
	if s.ToolCallID != nil && (*s.ToolCallID == "" || !validAgentRunText(*s.ToolCallID, 128)) {
		return false
	}
	switch s.Status {
	case "pending", "running", "completed", "failed", "skipped":
		return true
	}
	return false
}

func saveAgentRunStep(ctx context.Context, tx *sql.Tx, runID int64, next AgentRunStep) (*AgentRunStep, error) {
	if !validAgentRunStep(next) || (next.RunID != 0 && next.RunID != runID) {
		return nil, ErrAgentRunInvalid
	}
	var old *AgentRunStep
	var err error
	if next.ID > 0 {
		old, err = scanAgentRunStep(tx.QueryRowContext(ctx, "SELECT "+agentRunStepColumns+" FROM agent_run_steps WHERE id=? AND run_id=? FOR UPDATE", next.ID, runID))
	} else if next.ToolCallID != nil {
		old, err = scanAgentRunStep(tx.QueryRowContext(ctx, "SELECT "+agentRunStepColumns+" FROM agent_run_steps WHERE tool_call_id=? AND run_id=? FOR UPDATE", *next.ToolCallID, runID))
	} else {
		old, err = scanAgentRunStep(tx.QueryRowContext(ctx, "SELECT "+agentRunStepColumns+" FROM agent_run_steps WHERE run_id=? AND step_code=? AND tool_call_id IS NULL ORDER BY id LIMIT 1 FOR UPDATE", runID, next.StepCode))
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		if next.ID > 0 {
			return nil, ErrAgentRunNotFound
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_run_steps WHERE run_id=?", runID).Scan(&count); err != nil {
			return nil, err
		}
		if count >= 32 || next.StepName == "" || next.StepOrder == 0 {
			return nil, ErrAgentRunInvalid
		}
		next.RunID = runID
		if next.Status == "completed" {
			next.Progress = 100
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO agent_run_steps(run_id,step_code,step_name,step_order,status,progress,tool_name,tool_call_id,
			tool_arguments_json,tool_result_summary,child_task_no,error_code,error_message,started_at,completed_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,IF(? IN ('running','completed','failed'),CURRENT_TIMESTAMP(3),NULL),IF(? IN ('completed','failed','skipped'),CURRENT_TIMESTAMP(3),NULL))`,
			runID, next.StepCode, next.StepName, next.StepOrder, next.Status, next.Progress, next.ToolName, next.ToolCallID, next.ToolArgumentsJSON, next.ToolResultSummary, next.ChildTaskNo, next.ErrorCode, next.ErrorMessage, next.Status, next.Status)
		if err != nil {
			return nil, agentRunWriteError(err)
		}
		next.ID, err = result.LastInsertId()
		if err != nil {
			return nil, err
		}
		return &next, nil
	}
	if old.StepCode != next.StepCode || (old.ToolCallID != nil && (next.ToolCallID == nil || *old.ToolCallID != *next.ToolCallID)) {
		return nil, ErrAgentRunConflict
	}
	if (old.Status == "completed" || old.Status == "skipped") && next.Status != old.Status {
		return nil, ErrAgentRunConflict
	}
	if old.Status == "running" && next.Status == "pending" {
		return nil, ErrAgentRunConflict
	}
	if old.Status == "failed" && next.Status != "failed" && next.Status != "running" && next.Status != "skipped" {
		return nil, ErrAgentRunConflict
	}
	if next.StepName == "" {
		next.StepName = old.StepName
	}
	if next.StepOrder == 0 {
		next.StepOrder = old.StepOrder
	}
	if next.ToolName == "" {
		next.ToolName = old.ToolName
	}
	if next.ToolArgumentsJSON == "" {
		next.ToolArgumentsJSON = old.ToolArgumentsJSON
	}
	if next.ToolResultSummary == "" {
		next.ToolResultSummary = old.ToolResultSummary
	}
	if next.ChildTaskNo == "" {
		next.ChildTaskNo = old.ChildTaskNo
	}
	if old.ChildTaskNo != "" && next.ChildTaskNo != old.ChildTaskNo {
		return nil, ErrAgentRunConflict
	}
	if next.Status == "completed" {
		next.Progress = 100
	} else if next.Progress < old.Progress && !(old.Status == "failed" && next.Status == "running") {
		next.Progress = old.Progress
	}
	next.ID, next.RunID = old.ID, runID
	_, err = tx.ExecContext(ctx, `UPDATE agent_run_steps SET step_name=?,step_order=?,status=?,progress=?,tool_name=?,tool_arguments_json=?,tool_result_summary=?,child_task_no=?,error_code=?,error_message=?,
		started_at=IF(? IN ('running','completed','failed'),COALESCE(started_at,CURRENT_TIMESTAMP(3)),started_at),
		completed_at=IF(? IN ('completed','failed','skipped'),COALESCE(completed_at,CURRENT_TIMESTAMP(3)),NULL) WHERE id=? AND run_id=?`,
		next.StepName, next.StepOrder, next.Status, next.Progress, next.ToolName, next.ToolArgumentsJSON, next.ToolResultSummary, next.ChildTaskNo, next.ErrorCode, next.ErrorMessage, next.Status, next.Status, old.ID, runID)
	if err != nil {
		return nil, err
	}
	return &next, nil
}
