package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	mysql "github.com/go-sql-driver/mysql"
)

// AIDrawStore uses the existing wallet, order, stone record and task tables.
// Template draws lock the template, then the wallet, as purchases do. Other
// draws lock users first. No external work occurs inside these transactions.
type AIDrawStore struct{ DB *sql.DB }

func NewAIDrawStore(db *sql.DB) *AIDrawStore { return &AIDrawStore{DB: db} }

var aiDrawLegacyTaskPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var aiDrawAgentTaskPattern = regexp.MustCompile(`^agt_[0-9a-f]{28}$`)
var aiDrawExecutionPattern = regexp.MustCompile(`^tool_[0-9a-f]{64}$`)
var aiDrawAttachmentPattern = regexp.MustCompile(`^att_[0-9a-f]{32}$`)
var aiDrawScenePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

type aiDrawBillingSnapshot struct {
	Version        int    `json:"version"`
	RequestedCount int64  `json:"requested_count"`
	UnitStones     int64  `json:"unit_stones"`
	ChargedStones  int64  `json:"charged_stones"`
	RequestDigest  string `json:"request_digest"`
}

type aiDrawQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const aiDrawTaskColumns = `id,task_no,user_id,tool_id,scene,model,api_endpoint,provider_code,api_cost,
	request_payload,status,result_payload,stones_used,error_message,created_at,updated_at`

func aiDrawValidTaskNo(no string) bool {
	return aiDrawLegacyTaskPattern.MatchString(no) || aiDrawAgentTaskPattern.MatchString(no)
}

func aiDrawTerminal(status string) bool {
	return status == "success" || status == "failed" || status == "cancelled"
}

func aiDrawChatScene(scene string) bool {
	return strings.HasPrefix(scene, "ai_chat") || scene == "building_code_chat"
}

func aiDrawMissingColumn(err error) bool {
	var dbErr *mysql.MySQLError
	return errors.As(err, &dbErr) && dbErr.Number == 1054
}

func aiDrawWriteError(err error) error {
	var dbErr *mysql.MySQLError
	if errors.As(err, &dbErr) && dbErr.Number == 1062 {
		return ErrAIDrawConflict
	}
	return err
}

func aiDrawJSONMap(raw string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if !utf8.ValidString(raw) || json.Unmarshal([]byte(raw), &fields) != nil || fields == nil {
		return nil, ErrAIDrawInvalid
	}
	return fields, nil
}

func aiDrawSnapshot(task *AIDrawTask) (aiDrawBillingSnapshot, error) {
	fields, err := aiDrawJSONMap(task.RequestPayload)
	if err != nil && task.AgentRunID != nil {
		return aiDrawBillingSnapshot{}, ErrAIDrawConflict
	}
	if task.AgentRunID != nil {
		var snap aiDrawBillingSnapshot
		if json.Unmarshal(fields["agent_billing"], &snap) != nil || snap.Version != 1 || snap.RequestedCount < 1 || snap.RequestedCount > 3 ||
			snap.UnitStones < 0 || snap.UnitStones > math.MaxInt64/snap.RequestedCount || snap.ChargedStones != snap.UnitStones*snap.RequestedCount ||
			!agentRunDigestPattern.MatchString(snap.RequestDigest) {
			return snap, ErrAIDrawConflict
		}
		return snap, nil
	}
	// Legacy tasks have no trusted marker predating A05. Derive their charge
	// from the task row, never a client-injectable billing object in the payload.
	count := int64(1)
	if !aiDrawChatScene(task.Scene) {
		var requested int64
		if json.Unmarshal(fields["generate_count"], &requested) == nil && requested >= 1 && requested <= 3 {
			count = requested
		}
	}
	charged := task.StonesUsed
	if task.RefundedStones > math.MaxInt64-charged {
		return aiDrawBillingSnapshot{}, ErrAIDrawConflict
	}
	charged += task.RefundedStones
	return aiDrawBillingSnapshot{Version: 1, RequestedCount: count, UnitStones: charged / count, ChargedStones: charged}, nil
}

func aiDrawReadTask(ctx context.Context, q aiDrawQuerier, no string, lock bool) (*AIDrawTask, error) {
	task := &AIDrawTask{}
	suffix := ""
	if lock {
		suffix = " FOR UPDATE"
	}
	err := q.QueryRowContext(ctx, "SELECT "+aiDrawTaskColumns+" FROM ai_tasks WHERE task_no=?"+suffix, no).Scan(
		&task.ID, &task.TaskNo, &task.UserID, &task.ToolID, &task.Scene, &task.Model, &task.APIEndpoint, &task.ProviderCode, &task.APICost,
		&task.RequestPayload, &task.Status, &task.ResultPayload, &task.StonesUsed, &task.ErrorMessage, &task.CreatedAt, &task.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAIDrawNotFound
	}
	if err != nil {
		return nil, err
	}
	if task.TaskNo != no {
		return nil, ErrAIDrawConflict
	}
	var runID sql.NullInt64
	var execution, dispatch sql.NullString
	var dispatched sql.NullTime
	err = q.QueryRowContext(ctx, `SELECT agent_run_id,agent_tool_call_id,agent_dispatch_state,agent_dispatched_at FROM ai_tasks WHERE id=?`, task.ID).Scan(&runID, &execution, &dispatch, &dispatched)
	if err != nil && !(aiDrawMissingColumn(err) && aiDrawLegacyTaskPattern.MatchString(task.TaskNo)) {
		if aiDrawMissingColumn(err) {
			return nil, ErrAIDrawUnavailable
		}
		return nil, err
	}
	if err == nil && (runID.Valid || execution.Valid || dispatch.Valid || dispatched.Valid) {
		if !runID.Valid || runID.Int64 <= 0 || !aiDrawExecutionPattern.MatchString(execution.String) || task.TaskNo != AgentDrawTaskNo(execution.String) ||
			(dispatch.String != "queued" && dispatch.String != "request_sent" && dispatch.String != "uncertain" && dispatch.String != "resolved") {
			return nil, ErrAIDrawConflict
		}
		task.AgentRunID, task.ExecutionID, task.DispatchState = &runID.Int64, execution.String, dispatch.String
		if dispatched.Valid {
			task.DispatchedAt = &dispatched.Time
		}
		var userID int64
		if err := q.QueryRowContext(ctx, "SELECT user_id,conversation_id FROM agent_runs WHERE id=?", runID.Int64).Scan(&userID, &task.ConversationID); err != nil {
			return nil, err
		}
		if userID != task.UserID {
			return nil, ErrAIDrawConflict
		}
	} else if aiDrawAgentTaskPattern.MatchString(task.TaskNo) {
		return nil, ErrAIDrawConflict
	}
	if task.ResultPayload.Valid && task.ResultPayload.String != "" {
		var result struct {
			GeneratedCount int64 `json:"generated_count"`
			RefundedStones int64 `json:"refunded_stones"`
		}
		if json.Unmarshal([]byte(task.ResultPayload.String), &result) == nil {
			if result.GeneratedCount < 0 || result.RefundedStones < 0 {
				return nil, ErrAIDrawConflict
			}
			task.GeneratedCount, task.RefundedStones = result.GeneratedCount, result.RefundedStones
		}
	}
	snapshot, err := aiDrawSnapshot(task)
	if err != nil {
		return nil, err
	}
	task.RequestedCount, task.ChargedStones = snapshot.RequestedCount, snapshot.ChargedStones
	if task.AgentRunID != nil && (task.RefundedStones > task.ChargedStones || task.StonesUsed != task.ChargedStones-task.RefundedStones) {
		return nil, ErrAIDrawConflict
	}
	return task, nil
}

func (m *AIDrawStore) GetByTaskNo(ctx context.Context, no string) (*AIDrawTask, error) {
	if m == nil || m.DB == nil {
		return nil, ErrAIDrawUnavailable
	}
	if !aiDrawValidTaskNo(no) {
		return nil, ErrAIDrawNotFound
	}
	return aiDrawReadTask(ctx, m.DB, no, false)
}

func (m *AIDrawStore) GetOwned(ctx context.Context, userID int64, no string) (*AIDrawTask, error) {
	task, err := m.GetByTaskNo(ctx, no)
	if err != nil {
		return nil, err
	}
	if userID <= 0 || task.UserID != userID {
		return nil, ErrAIDrawNotFound
	}
	return task, nil
}

func aiDrawSchemaReady(ctx context.Context, q aiDrawQuerier) error {
	var cols, indexes int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND
		((TABLE_NAME='ai_tasks' AND COLUMN_NAME IN ('agent_run_id','agent_tool_call_id','agent_dispatch_state','agent_dispatched_at')) OR
		(TABLE_NAME='user_orders' AND COLUMN_NAME='business_key'))`).Scan(&cols)
	if err != nil {
		return err
	}
	err = q.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA=DATABASE() AND NON_UNIQUE=0 AND SEQ_IN_INDEX=1 AND
		((TABLE_NAME='ai_tasks' AND INDEX_NAME='uk_ai_task_agent_tool' AND COLUMN_NAME='agent_tool_call_id') OR
		(TABLE_NAME='user_orders' AND INDEX_NAME='uk_user_order_business' AND COLUMN_NAME='business_key'))`).Scan(&indexes)
	if err != nil {
		return err
	}
	if cols != 5 || indexes != 2 {
		return ErrAIDrawUnavailable
	}
	return nil
}

func aiDrawLockUser(ctx context.Context, tx *sql.Tx, userID int64) (int64, error) {
	var balance int64
	err := tx.QueryRowContext(ctx, "SELECT stones FROM users WHERE id=? FOR UPDATE", userID).Scan(&balance)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrAIDrawNotFound
	}
	return balance, err
}

type aiDrawParent struct {
	Status, LeaseOwner, ConversationStatus, ChildTaskNo, StepStatus string
	CancelRequested                                                 bool
	StepID                                                          int64
	DesignBriefJSON                                                 string
}

func aiDrawLockParent(ctx context.Context, tx *sql.Tx, userID int64, guard AIDrawAgentGuard) (aiDrawParent, error) {
	var parent aiDrawParent
	if err := tx.QueryRowContext(ctx, "SELECT status FROM agent_conversations WHERE id=? AND user_id=? FOR UPDATE", guard.ConversationID, userID).Scan(&parent.ConversationStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return parent, ErrAIDrawNotFound
		}
		return parent, err
	}
	var owner, conversationID int64
	err := tx.QueryRowContext(ctx, `SELECT user_id,conversation_id,status,cancel_requested,COALESCE(lease_owner,''),COALESCE(design_brief_json,'') FROM agent_runs WHERE id=? FOR UPDATE`, guard.RunID).Scan(&owner, &conversationID, &parent.Status, &parent.CancelRequested, &parent.LeaseOwner, &parent.DesignBriefJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return parent, ErrAIDrawNotFound
	}
	if err != nil {
		return parent, err
	}
	if owner != userID || conversationID != guard.ConversationID {
		return parent, ErrAIDrawNotFound
	}
	err = tx.QueryRowContext(ctx, `SELECT id,COALESCE(child_task_no,''),status FROM agent_run_steps WHERE run_id=? AND tool_call_id=? FOR UPDATE`, guard.RunID, guard.ExecutionID).Scan(&parent.StepID, &parent.ChildTaskNo, &parent.StepStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return parent, ErrAIDrawConflict
	}
	return parent, err
}

func aiDrawCheckFence(ctx context.Context, tx *sql.Tx, guard AIDrawAgentGuard, parent aiDrawParent) error {
	if guard.LeaseOwner == "" || parent.LeaseOwner != guard.LeaseOwner || AgentRunTerminal(parent.Status) {
		return ErrAgentRunLeaseLost
	}
	// This statement starts after all parent locks were acquired. MySQL NOW()
	// from a lock-blocked statement must never revive an expired owner.
	var fresh bool
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(lease_owner=? AND lease_until>CURRENT_TIMESTAMP(3),FALSE) FROM agent_runs WHERE id=?", guard.LeaseOwner, guard.RunID).Scan(&fresh); err != nil {
		return err
	}
	if !fresh {
		return ErrAgentRunLeaseLost
	}
	return nil
}

func aiDrawValidateGuard(guard AIDrawAgentGuard) error {
	if guard.RunID <= 0 || guard.ConversationID <= 0 || guard.LeaseOwner == "" || len(guard.LeaseOwner) > 128 ||
		!aiDrawExecutionPattern.MatchString(guard.ExecutionID) || !agentRunDigestPattern.MatchString(guard.RequestDigest) ||
		(guard.SourceArtifactID != "" && !agentArtifactNoPattern.MatchString(guard.SourceArtifactID)) {
		return ErrAIDrawInvalid
	}
	seen := map[string]bool{}
	for _, no := range guard.AttachmentIDs {
		if !aiDrawAttachmentPattern.MatchString(no) || seen[no] {
			return ErrAIDrawInvalid
		}
		seen[no] = true
	}
	// The provider takes five images at most: uploads, the chosen source and
	// stored files together. Refusing here keeps an oversized request unpaid.
	references := len(guard.AttachmentIDs) + len(guard.InternalReferences)
	if guard.SourceArtifactID != "" {
		references++
	}
	if references > 5 {
		return ErrAIDrawInvalid
	}
	return nil
}

// aiDrawCheckInternalReferences accepts only files the request's own user
// stored for the request's own conversation. Their bytes are verified when
// the worker reads them back.
func aiDrawCheckInternalReferences(userID int64, guard AIDrawAgentGuard) error {
	seen := map[string]bool{}
	for _, ref := range guard.InternalReferences {
		if seen[ref.ObjectKey] || ValidateAgentInternalObject(ref, userID, guard.ConversationID) != nil {
			return ErrAIDrawInvalid
		}
		seen[ref.ObjectKey] = true
	}
	return nil
}

func aiDrawCheckReferences(ctx context.Context, tx *sql.Tx, userID int64, guard AIDrawAgentGuard) error {
	nos := append([]string(nil), guard.AttachmentIDs...)
	sort.Strings(nos)
	for _, no := range nos {
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM agent_attachments WHERE attachment_no=? AND user_id=? AND conversation_id=?
			AND run_id IS NOT NULL AND file_kind='image' AND parse_status='ready' AND deleted_at IS NULL FOR SHARE`, no, userID, guard.ConversationID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAIDrawNotFound
		}
		if err != nil {
			return err
		}
	}
	if guard.SourceArtifactID != "" {
		var id int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM agent_artifacts WHERE artifact_no=? AND user_id=? AND conversation_id=? AND artifact_type='image' AND status='ready' FOR SHARE", guard.SourceArtifactID, userID, guard.ConversationID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAIDrawNotFound
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func aiDrawReplay(task *AIDrawTask, in AIDrawCreateInput) error {
	if task.UserID != in.UserID || task.Scene != in.Scene || task.GetToolID() != in.ToolID {
		return ErrAIDrawConflict
	}
	if in.Agent == nil {
		if task.AgentRunID != nil {
			return ErrAIDrawConflict
		}
		return nil
	}
	g := in.Agent
	snap, err := aiDrawSnapshot(task)
	if err != nil || task.AgentRunID == nil || *task.AgentRunID != g.RunID || task.ConversationID != g.ConversationID || task.ExecutionID != g.ExecutionID || snap.RequestDigest != g.RequestDigest {
		return ErrAIDrawConflict
	}
	fields, err := aiDrawJSONMap(task.RequestPayload)
	var attachments []string
	var source string
	var internal []AgentInternalObject
	// A child created before internal references existed carries no list.
	if err != nil || json.Unmarshal(fields["agent_reference_attachment_ids"], &attachments) != nil || json.Unmarshal(fields["agent_source_artifact_id"], &source) != nil || source != g.SourceArtifactID || len(attachments) != len(g.AttachmentIDs) {
		return ErrAIDrawConflict
	}
	if raw := fields["agent_reference_objects"]; len(raw) > 0 && json.Unmarshal(raw, &internal) != nil || len(internal) != len(g.InternalReferences) {
		return ErrAIDrawConflict
	}
	if err := g.checkDesignReplay(fields); err != nil {
		return err
	}
	for i := range internal {
		if internal[i] != g.InternalReferences[i] {
			return ErrAIDrawConflict
		}
	}
	for i := range attachments {
		if attachments[i] != g.AttachmentIDs[i] {
			return ErrAIDrawConflict
		}
	}
	return nil
}

func (m *AIDrawStore) Create(ctx context.Context, in AIDrawCreateInput, freeze func(AIPricing) (AIDrawFrozen, error)) (*AIDrawTask, error) {
	if m == nil || m.DB == nil {
		return nil, ErrAIDrawUnavailable
	}
	if in.UserID <= 0 || in.ToolID < 0 || !aiDrawScenePattern.MatchString(in.Scene) || freeze == nil {
		return nil, ErrAIDrawInvalid
	}
	if in.Agent != nil {
		if err := aiDrawValidateGuard(*in.Agent); err != nil || aiDrawChatScene(in.Scene) {
			return nil, ErrAIDrawInvalid
		}
		no := AgentDrawTaskNo(in.Agent.ExecutionID)
		if in.TaskNo != "" && in.TaskNo != no {
			return nil, ErrAIDrawInvalid
		}
		in.TaskNo = no
		if err := aiDrawSchemaReady(ctx, m.DB); err != nil {
			return nil, err
		}
	} else if !aiDrawLegacyTaskPattern.MatchString(in.TaskNo) {
		return nil, ErrAIDrawInvalid
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var balance int64
	var template *Template
	if in.Template != nil {
		if in.Agent != nil || in.Template.Dedicated || in.Template.ID <= 0 || !strings.HasPrefix(in.Scene, "ai_draw") ||
			in.BindTemplate == nil || len(in.Template.Digest) != 64 {
			return nil, ErrAIDrawInvalid
		}
		template, balance, err = in.Template.Lock(ctx, tx, in.UserID)
	} else {
		balance, err = aiDrawLockUser(ctx, tx, in.UserID)
	}
	if err != nil {
		return nil, err
	}
	var parent aiDrawParent
	if in.Agent != nil {
		parent, err = aiDrawLockParent(ctx, tx, in.UserID, *in.Agent)
		if err != nil {
			return nil, err
		}
	}
	var previous *AIDrawTask
	if in.Template != nil {
		previous, err = in.Template.Receipt(ctx, tx, in.UserID, in.TaskNo)
	} else {
		previous, err = aiDrawReadTask(ctx, tx, in.TaskNo, true)
	}
	if err == nil {
		if err := aiDrawReplay(previous, in); err != nil {
			return nil, err
		}
		if in.Agent != nil && parent.ChildTaskNo != previous.TaskNo {
			return nil, ErrAIDrawConflict
		}
		previous.Reused = true
		return previous, nil // Read-only replay precedes pricing and freshness.
	}
	if !errors.Is(err, ErrAIDrawNotFound) {
		return nil, err
	}
	if in.Template != nil && in.Template.ReplayOnly {
		return nil, ErrTemplateDrawNoReceipt
	}
	if in.Agent != nil {
		if parent.ChildTaskNo != "" || parent.StepStatus != "running" {
			return nil, ErrAIDrawConflict
		}
		if parent.CancelRequested || parent.Status == "cancel_requested" || parent.ConversationStatus != "active" {
			return nil, ErrAIDrawCancelled
		}
		if err := aiDrawCheckFence(ctx, tx, *in.Agent, parent); err != nil {
			return nil, err
		}
		if err := aiDrawCheckReferences(ctx, tx, in.UserID, *in.Agent); err != nil {
			return nil, err
		}
		if err := aiDrawCheckInternalReferences(in.UserID, *in.Agent); err != nil {
			return nil, err
		}
	}
	var price AIPricing
	err = tx.QueryRowContext(ctx, "SELECT id,scene,stones,extra_config,created_at,updated_at FROM ai_pricing WHERE scene=? FOR SHARE", in.Scene).Scan(&price.ID, &price.Scene, &price.Stones, &price.ExtraConfig, &price.CreatedAt, &price.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAIDrawUnavailable
	}
	if err != nil {
		return nil, err
	}
	if in.Agent != nil && in.Agent.ExpectedUnitStones != nil && price.Stones != *in.Agent.ExpectedUnitStones {
		return nil, ErrAIDrawPriceChanged
	}
	if in.Template != nil {
		if err := template.checkCopiedPromptOwner(ctx, tx); err != nil {
			return nil, err
		}
		in.BindTemplate(template)
	}
	frozen, err := freeze(price)
	if err != nil {
		return nil, err
	}
	billingTitle := strings.TrimSpace(frozen.BillingTitle)
	if billingTitle == "" {
		billingTitle = "AI生成"
	}
	if !validAgentRunText(billingTitle, 4*255) || utf8.RuneCountInString(billingTitle) > 255 {
		return nil, ErrAIDrawInvalid
	}
	if len(frozen.PayloadJSON) > 60000 || frozen.GenerateCount < 1 || frozen.GenerateCount > 3 || price.Stones < 0 || price.Stones > math.MaxInt64/frozen.GenerateCount ||
		(aiDrawChatScene(in.Scene) && frozen.GenerateCount != 1) {
		return nil, ErrAIDrawInvalid
	}
	fields, err := aiDrawJSONMap(frozen.PayloadJSON)
	if err != nil {
		return nil, err
	}
	for key := range fields {
		if strings.HasPrefix(strings.ToLower(key), "agent_") {
			delete(fields, key)
		}
	}
	fields["generate_count"], _ = json.Marshal(frozen.GenerateCount)
	charge := price.Stones * frozen.GenerateCount
	if in.Template != nil {
		if err := in.Template.Confirm(charge); err != nil {
			return nil, err
		}
		fields["template_id"], _ = json.Marshal(in.Template.ID)
		fields["template_request_digest"], _ = json.Marshal(in.Template.Digest)
	}
	if in.Agent != nil {
		if err := in.Agent.freezeDesignGeometry(fields); err != nil {
			return nil, err
		}
		intent, _ := ParseAgentIntentRecord(parent.DesignBriefJSON)
		var limit int64
		if intent != nil && intent.Decision == "execute" && agentIntentExtendedWorkflow(intent.Plan.Workflow) && in.Agent.ExpectedUnitStones != nil {
			// A managed batch has its own user-approved quote. Only a target
			// claimed by the design workflow supplies its frozen unit price.
			// Image revisions still go through the per-run approval below.
			limit = 3
			if intent.Plan.ExpectedCount != nil {
				limit = *intent.Plan.ExpectedCount
			}
		} else {
			// Replay of a committed child returned before pricing. Re-read
			// the original request and its frozen quote under the debit lock.
			record, readErr := queryAgentRun(ctx, tx, "WHERE r.id=?", in.Agent.RunID)
			if readErr != nil {
				return nil, readErr
			}
			quote := record.Request.ExecutableImageQuote(in.UserID, record.Run.TaskNo, intent)
			if quote == nil || price.Stones > quote.UnitStones {
				return nil, ErrAgentImageConfirmation
			}
			limit = quote.Count
		}
		rows, err := tx.QueryContext(ctx, "SELECT request_payload FROM ai_tasks WHERE agent_run_id=? ORDER BY id", in.Agent.RunID)
		if err != nil {
			return nil, err
		}
		requested := int64(0)
		for rows.Next() {
			var raw string
			if err = rows.Scan(&raw); err != nil {
				break
			}
			var previous struct {
				Billing aiDrawBillingSnapshot `json:"agent_billing"`
			}
			if json.Unmarshal([]byte(raw), &previous) != nil || previous.Billing.Version != 1 || previous.Billing.RequestedCount < 1 || previous.Billing.RequestedCount > 3 {
				err = ErrAIDrawConflict
				break
			}
			requested += previous.Billing.RequestedCount
			if requested > limit {
				err = ErrAIDrawConflict
				break
			}
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return nil, err
		}
		if requested+frozen.GenerateCount > limit {
			return nil, ErrAIDrawQuota
		}
		if err := aiDrawCheckFence(ctx, tx, *in.Agent, parent); err != nil {
			return nil, err
		}
		fields["agent_billing"], _ = json.Marshal(aiDrawBillingSnapshot{Version: 1, RequestedCount: frozen.GenerateCount, UnitStones: price.Stones, ChargedStones: charge, RequestDigest: in.Agent.RequestDigest})
		attachments := append([]string{}, in.Agent.AttachmentIDs...)
		fields["agent_reference_attachment_ids"], _ = json.Marshal(attachments)
		fields["agent_source_artifact_id"], _ = json.Marshal(in.Agent.SourceArtifactID)
		if len(in.Agent.InternalReferences) > 0 {
			fields["agent_reference_objects"], _ = json.Marshal(in.Agent.InternalReferences)
		}
	}
	payload, err := json.Marshal(fields)
	if err != nil || len(payload) > 65535 {
		return nil, ErrAIDrawInvalid
	}
	if balance < charge {
		return nil, ErrInsufficientStones
	}
	if charge != 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE users SET stones=stones-? WHERE id=?", charge, in.UserID); err != nil {
			return nil, err
		}
	}
	var toolID any
	if in.ToolID > 0 {
		toolID = in.ToolID
	}
	query := `INSERT INTO ai_tasks(task_no,user_id,tool_id,scene,request_payload,status,stones_used) VALUES(?,?,?,?,?,'pending',?)`
	args := []any{in.TaskNo, in.UserID, toolID, in.Scene, string(payload), charge}
	if in.Agent != nil {
		query = `INSERT INTO ai_tasks(task_no,user_id,tool_id,scene,request_payload,status,stones_used,agent_run_id,agent_tool_call_id,agent_dispatch_state)
			VALUES(?,?,?,?,?,'pending',?,?,?,'queued')`
		args = append(args, in.Agent.RunID, in.Agent.ExecutionID)
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return nil, aiDrawWriteError(err)
	}
	if in.Agent != nil {
		if _, err := tx.ExecContext(ctx, "UPDATE agent_run_steps SET child_task_no=? WHERE id=?", in.TaskNo, parent.StepID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO stone_records(user_id,type,amount,scene_desc,remark) VALUES(?,'consume',?,?,?)`, in.UserID, charge, billingTitle, in.TaskNo); err != nil {
		return nil, err
	}
	query = `INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,review_status,title,description,completed_at)
		VALUES(?,?,'consume','ai',?,'success','not_applicable',?,?,CURRENT_TIMESTAMP)`
	args = []any{in.UserID, "AI" + in.TaskNo, -charge, billingTitle, in.TaskNo}
	if in.Template != nil {
		query = `INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,review_status,title,description,completed_at,template_id)
			VALUES(?,?,'consume','ai',?,'success','not_applicable',?,?,CURRENT_TIMESTAMP,?)`
		args = append(args, in.Template.ID)
	}
	if in.Agent != nil {
		query = `INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,review_status,title,description,completed_at,business_key)
			VALUES(?,?,'consume','ai',?,'success','not_applicable',?,?,CURRENT_TIMESTAMP,?)`
		args = append(args, "agent_draw:"+in.Agent.ExecutionID)
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return nil, aiDrawWriteError(err)
	}
	if in.Template != nil && in.ToolID > 0 {
		r, err := tx.ExecContext(ctx, "UPDATE ai_tools SET usage_count=usage_count+1 WHERE id=? AND is_published=1", in.ToolID)
		if err != nil {
			return nil, err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n != 1 {
			return nil, ErrAIDrawUnavailable
		}
	}
	task, err := aiDrawReadTask(ctx, tx, in.TaskNo, false)
	if err != nil {
		return nil, err
	}
	if in.Agent != nil {
		if err := aiDrawCheckFence(ctx, tx, *in.Agent, parent); err != nil {
			return nil, err
		}
	}
	// A commit error is ambiguous. Never compensate outside this transaction;
	// replay of the same stable task ID decides whether it actually committed.
	if err := tx.Commit(); err != nil {
		if in.Template != nil {
			return in.Template.Recover(ctx, m.DB, in.UserID, in.TaskNo, err)
		}
		return nil, err
	}
	return task, nil
}

func aiDrawNullable(text string) any {
	if text == "" {
		return nil
	}
	return text
}

func aiDrawRefund(ctx context.Context, tx *sql.Tx, task *AIDrawTask, amount int64) error {
	if amount < 0 || amount > task.StonesUsed {
		return ErrAIDrawConflict
	}
	if amount == 0 {
		return nil
	}
	result, err := tx.ExecContext(ctx, "UPDATE users SET stones=stones+? WHERE id=? AND stones<=?", amount, task.UserID, int64(math.MaxInt64)-amount)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrAIDrawConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO stone_records(user_id,type,amount,scene_desc,remark) VALUES(?,'task',?,?,?)`, task.UserID, amount, "AI生成退款", "AI refund "+task.TaskNo)
	return err
}

func aiDrawPayloadWithSettlement(task *AIDrawTask, in AIDrawSettlement, refund int64) (string, error) {
	fields := map[string]json.RawMessage{}
	if task.ResultPayload.Valid && task.ResultPayload.String != "" {
		old, err := aiDrawJSONMap(task.ResultPayload.String)
		if err == nil {
			fields = old
		}
	}
	if len(in.ResultPayload) != 0 {
		incoming, err := aiDrawJSONMap(string(in.ResultPayload))
		if err != nil {
			return "", err
		}
		for key, value := range incoming {
			// An uncertain retry without persisted images must not erase evidence
			// already written by an earlier storage attempt.
			if key == "agent_storage" && string(value) == "null" {
				continue
			}
			fields[key] = value
		}
	}
	for key, value := range map[string]any{
		"requested_count": task.RequestedCount, "generated_count": in.GeneratedCount,
		"charged_stones": task.ChargedStones, "refunded_stones": refund,
		"refunded_image_count": task.RequestedCount - in.GeneratedCount,
		"stones_used":          task.ChargedStones - refund,
		"settlement_status":    in.Status, "error_code": in.ErrorCode,
	} {
		fields[key], _ = json.Marshal(value)
	}
	if in.Status == "uncertain" {
		fields["refunded_image_count"] = json.RawMessage("0")
	}
	raw, err := json.Marshal(fields)
	if err != nil || len(raw) > 256<<10 {
		return "", ErrAIDrawInvalid
	}
	return string(raw), nil
}

// ValidAgentDrawExternalID is shared by the provider parser and the durable
// receipt guard. Do not normalize provider-issued identifiers.
func ValidAgentDrawExternalID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// Legacy rows and native batch APIs have a single ID. Providers that accept
// only one image per job may add one distinct receipt per authorized slot.
func aiDrawExternalReceipts(raw string, limit int64) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	fields, err := aiDrawJSONMap(raw)
	if err != nil {
		return nil, err
	}
	last, ok := fields["external_task_id"]
	list, multiple := fields["external_task_ids"]
	if !ok && !multiple {
		return nil, nil
	}
	var id string
	if json.Unmarshal(last, &id) != nil || !ValidAgentDrawExternalID(id) {
		return nil, ErrAIDrawInvalid
	}
	if !multiple {
		return []string{id}, nil
	}
	var ids []string
	if json.Unmarshal(list, &ids) != nil || len(ids) == 0 || int64(len(ids)) > limit || ids[len(ids)-1] != id {
		return nil, ErrAIDrawInvalid
	}
	for i, v := range ids {
		if !ValidAgentDrawExternalID(v) || slices.Contains(ids[:i], v) {
			return nil, ErrAIDrawInvalid
		}
	}
	return ids, nil
}

func validateAgentDrawReceipts(task *AIDrawTask, in AIDrawSettlement) error {
	incoming, err := aiDrawExternalReceipts(string(in.ResultPayload), task.RequestedCount)
	if err != nil {
		return err
	}
	if len(incoming) > 0 && !agentProviderCode.MatchString(in.ProviderCode) {
		return ErrAIDrawInvalid
	}
	if in.ReceiptOnly && (task.DispatchState != "request_sent" || len(incoming) == 0) {
		return ErrAIDrawConflict
	}
	if task.DispatchState != "uncertain" && task.DispatchState != "request_sent" {
		return nil
	}
	prior, err := aiDrawExternalReceipts(task.ResultPayload.String, task.RequestedCount)
	if err != nil {
		return ErrAIDrawConflict
	}
	if (len(prior) > 0 || in.ReceiptOnly) && task.ProviderCode.Valid && in.ProviderCode != "" && in.ProviderCode != task.ProviderCode.String {
		return ErrAIDrawConflict
	}
	if len(prior) == 0 {
		if in.ReceiptOnly && len(incoming) != 1 {
			return ErrAIDrawConflict
		}
		return nil
	}
	if len(incoming) == 0 && in.Status == "uncertain" {
		return nil
	} // status-only update retains previous IDs
	if len(incoming) < len(prior) || !slices.Equal(prior, incoming[:len(prior)]) {
		return ErrAIDrawConflict
	}
	// If persistence failed after accepting a serial job, the final unknown
	// outcome carries that same next ID. Once uncertain the list is sealed.
	if len(incoming) != len(prior) {
		allowNext := task.DispatchState == "request_sent" && (in.ReceiptOnly || in.Status == "uncertain")
		if !allowNext || len(incoming) != len(prior)+1 {
			return ErrAIDrawConflict
		}
	}
	return nil
}

func validateAIDrawSettlement(in AIDrawSettlement) error {
	if in.ReceiptOnly {
		if in.Status != "" || in.GeneratedCount != 0 || in.APICost != 0 || in.ErrorCode != "" || in.ErrorMessage != "" {
			return ErrAIDrawInvalid
		}
	} else if in.Status != "success" && in.Status != "failed" && in.Status != "uncertain" {
		return ErrAIDrawInvalid
	}
	if !aiDrawValidTaskNo(in.TaskNo) ||
		in.GeneratedCount < 0 || in.GeneratedCount > 3 || in.APICost < 0 || len(in.ResultPayload) > 256<<10 ||
		!validAgentRunText(in.ErrorCode, 64) || !validAgentRunText(in.ErrorMessage, 2048) || !validAgentRunText(in.UsedModel, 128) ||
		!validAgentRunText(in.APIEndpoint, 255) || !validAgentRunText(in.ProviderCode, 64) ||
		(in.Status == "failed" && in.GeneratedCount != 0) || (in.PreDispatchFailure && in.Status != "failed") {
		return ErrAIDrawInvalid
	}
	if len(in.ResultPayload) != 0 {
		if _, err := aiDrawJSONMap(string(in.ResultPayload)); err != nil {
			return err
		}
	}
	return nil
}

func (m *AIDrawStore) Settle(ctx context.Context, in AIDrawSettlement) (*AIDrawTask, error) {
	if err := validateAIDrawSettlement(in); err != nil {
		return nil, err
	}
	previous, err := m.GetByTaskNo(ctx, in.TaskNo)
	if err != nil {
		return nil, err
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := aiDrawLockUser(ctx, tx, previous.UserID); err != nil {
		return nil, err
	}
	task, err := aiDrawReadTask(ctx, tx, in.TaskNo, true)
	if err != nil {
		return nil, err
	}
	if in.ReceiptOnly && (task.AgentRunID == nil || aiDrawTerminal(task.Status)) {
		return nil, ErrAIDrawConflict
	}
	if aiDrawTerminal(task.Status) {
		task.Reused = true
		return task, nil
	}
	// A late worker callback is not proof that an ambiguous ordinary image
	// request failed. Preserve its original deliveries and frozen balance.
	if task.AgentRunID == nil && task.Status == "running" && task.ResultPayload.Valid {
		var previous struct {
			Settlement string `json:"settlement_status"`
			ErrorCode  string `json:"error_code"`
		}
		if json.Unmarshal([]byte(task.ResultPayload.String), &previous) == nil && previous.Settlement == "uncertain" && previous.ErrorCode == "provider_outcome_unknown" {
			replay, err := aiDrawPayloadWithSettlement(task, in, 0)
			if err != nil || replay != task.ResultPayload.String || in.APICost != task.APICost.Int64 {
				return nil, ErrAIDrawConflict
			}
			task.Reused = true
			return task, nil
		}
	}
	if (task.AgentRunID != nil || in.PreDispatchFailure) && contradictoryDrawQueue(task) {
		return nil, ErrAIDrawConflict
	}
	if task.AgentRunID != nil {
		if err := validateAgentDrawReceipts(task, in); err != nil {
			return nil, err
		}
		if err := preserveDrawCheckpoint(task, &in); err != nil {
			return nil, err
		}
	}
	if in.ReceiptOnly {
		if err := aiDrawSaveReceipt(ctx, tx, task, in); err != nil {
			return nil, err
		}
		return aiDrawCommitTask(ctx, tx, in.TaskNo)
	}
	if in.PreDispatchFailure && ((task.AgentRunID != nil && task.DispatchState != "queued") ||
		(task.AgentRunID == nil && task.Status != "pending" && task.Status != "processing")) {
		task.Reused = true
		return task, nil
	}
	if task.AgentRunID == nil && in.Status != "failed" {
		if _, err := aiDrawJSONMap(task.RequestPayload); err != nil {
			return nil, ErrAIDrawConflict
		}
	}
	if in.GeneratedCount > task.RequestedCount || (in.Status == "success" && in.GeneratedCount < 1) {
		return nil, ErrAIDrawInvalid
	}
	if task.AgentRunID != nil && in.Status == "success" && task.DispatchState != "request_sent" && task.DispatchState != "uncertain" {
		return nil, ErrAIDrawConflict
	}
	if in.Status == "uncertain" && task.AgentRunID != nil && task.DispatchState != "request_sent" && task.DispatchState != "uncertain" {
		return nil, ErrAIDrawConflict
	}
	snapshot, err := aiDrawSnapshot(task)
	if err != nil {
		return nil, err
	}
	refund := int64(0)
	if in.Status == "failed" {
		refund = task.ChargedStones
	} else if in.Status == "success" {
		refund = snapshot.UnitStones * (task.RequestedCount - in.GeneratedCount)
	}
	payload, err := aiDrawPayloadWithSettlement(task, in, refund)
	if err != nil {
		return nil, err
	}
	if task.AgentRunID != nil && in.Status == "success" {
		images, err := AgentCompleteImages(payload, task.UserID, task.TaskNo)
		if err != nil || int64(len(images)) != in.GeneratedCount {
			return nil, ErrAIDrawInvalid
		}
	}
	if err := aiDrawRefund(ctx, tx, task, refund); err != nil {
		return nil, err
	}
	status := in.Status
	if status == "uncertain" {
		status = "processing"
		if task.AgentRunID == nil {
			status = "running"
		}
	}
	query := `UPDATE ai_tasks SET status=?,result_payload=?,stones_used=?,error_message=?,model=COALESCE(?,model),api_endpoint=COALESCE(?,api_endpoint),provider_code=COALESCE(?,provider_code),api_cost=? WHERE id=?`
	args := []any{status, payload, task.ChargedStones - refund, aiDrawNullable(in.ErrorMessage), aiDrawNullable(in.UsedModel), aiDrawNullable(in.APIEndpoint), aiDrawNullable(in.ProviderCode), in.APICost, task.ID}
	if task.AgentRunID != nil {
		dispatch := "resolved"
		if in.Status == "uncertain" {
			dispatch = "uncertain"
		}
		query = `UPDATE ai_tasks SET status=?,result_payload=?,stones_used=?,error_message=?,model=COALESCE(?,model),api_endpoint=COALESCE(?,api_endpoint),provider_code=COALESCE(?,provider_code),api_cost=?,agent_dispatch_state=? WHERE id=?`
		args = append(args[:len(args)-1], dispatch, task.ID)
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return nil, err
	}
	return aiDrawCommitTask(ctx, tx, in.TaskNo)
}

// The caller holds the task row lock and has checked the ordered ID prefix.
// An accepted request is still running; only a lost outcome is uncertain.
func aiDrawSaveReceipt(ctx context.Context, tx *sql.Tx, task *AIDrawTask, in AIDrawSettlement) error {
	fields := map[string]json.RawMessage{}
	if task.ResultPayload.Valid && task.ResultPayload.String != "" {
		var err error
		fields, err = aiDrawJSONMap(task.ResultPayload.String)
		if err != nil {
			return err
		}
	}
	incoming, err := aiDrawJSONMap(string(in.ResultPayload))
	if err != nil {
		return err
	}
	for key, value := range incoming {
		switch key {
		case "external_task_id", "external_task_ids":
		case "external_status":
			var status string
			if json.Unmarshal(value, &status) != nil || len(status) > 32 || !ValidAgentDrawExternalID(status) {
				return ErrAIDrawInvalid
			}
		default:
			return ErrAIDrawInvalid
		}
		fields[key] = value
	}
	payload, err := json.Marshal(fields)
	if err != nil || len(payload) > 256<<10 {
		return ErrAIDrawInvalid
	}
	_, err = tx.ExecContext(ctx, "UPDATE ai_tasks SET result_payload=?,provider_code=? WHERE id=?", string(payload), in.ProviderCode, task.ID)
	return err
}

func aiDrawCommitTask(ctx context.Context, tx *sql.Tx, no string) (*AIDrawTask, error) {
	updated, err := aiDrawReadTask(ctx, tx, no, false)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

func aiDrawCancelLocked(ctx context.Context, tx *sql.Tx, task *AIDrawTask) error {
	if err := aiDrawRefund(ctx, tx, task, task.StonesUsed); err != nil {
		return err
	}
	payload, err := aiDrawPayloadWithSettlement(task, AIDrawSettlement{Status: "failed", ErrorCode: "cancelled_before_dispatch"}, task.ChargedStones)
	if err != nil {
		return err
	}
	query := "UPDATE ai_tasks SET status='cancelled',stones_used=0,result_payload=?,error_message='cancelled before dispatch' WHERE id=?"
	if task.AgentRunID != nil {
		query = "UPDATE ai_tasks SET status='cancelled',stones_used=0,result_payload=?,error_message='cancelled before dispatch',agent_dispatch_state='resolved' WHERE id=?"
	}
	_, err = tx.ExecContext(ctx, query, payload, task.ID)
	return err
}

func aiDrawTaskGuard(task *AIDrawTask) (AIDrawAgentGuard, error) {
	if task.AgentRunID == nil {
		return AIDrawAgentGuard{}, ErrAIDrawConflict
	}
	return AIDrawAgentGuard{RunID: *task.AgentRunID, ConversationID: task.ConversationID, ExecutionID: task.ExecutionID}, nil
}

func aiDrawTaskParentMatches(task *AIDrawTask, parent aiDrawParent) error {
	if parent.ChildTaskNo != task.TaskNo {
		return fmt.Errorf("%w: child link is inconsistent", ErrAIDrawConflict)
	}
	return nil
}
