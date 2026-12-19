package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
)

const AgentImageConfirmationRequired = "image_confirmation_required"

var ErrAgentImageConfirmation = errors.New("agent image confirmation expired or changed")

// The planner can propose a count, but cannot set this quote or sign off on it.
// A user's acceptance lives separately on their original message, not the plan.
type AgentImageQuote struct {
	ID         string `json:"quote_id"`
	Count      int64  `json:"count"`
	UnitStones int64  `json:"unit_stones"`
}

func (q AgentImageQuote) Valid() bool {
	return agentRunDigestPattern.MatchString(q.ID) && q.Count >= 1 && q.Count <= 3 &&
		q.UnitStones >= 0 && q.UnitStones <= ((1<<53)-1)/q.Count
}

func NewAgentImageQuote(userID int64, no string, plan AgentIntentPlan, unit int64) *AgentImageQuote {
	if plan.ExpectedCount == nil {
		return nil
	}
	raw, err := json.Marshal([]any{userID, no, plan, unit})
	if err != nil {
		return nil
	}
	sum := sha256.Sum256(raw)
	return &AgentImageQuote{ID: hex.EncodeToString(sum[:]), Count: *plan.ExpectedCount, UnitStones: unit}
}

func (q AgentImageQuote) Matches(userID int64, no string, intent *AgentIntentRecord) bool {
	if !q.Valid() || intent == nil || intent.Plan.Workflow != "image" || intent.Decision != "execute" || intent.ImageQuote == nil || *intent.ImageQuote != q {
		return false
	}
	bound := NewAgentImageQuote(userID, no, intent.Plan, q.UnitStones)
	return bound != nil && *bound == q
}

// WeChat release sequence 21 belongs to this app's 8.0.125. Record the
// exact release on creation, never inherit it from a conversation or a read.
const AgentDirectImageRelease125 = "wx94fdc48861913ede/21"

func (r AgentRunRequestMeta) DirectImageFlow() bool {
	return r.DirectImageRelease == AgentDirectImageRelease125
}

// ExecutableImageQuote keeps the price and quantity checks identical for
// both flows. A direct request never fabricates a manual image approval.
func (r AgentRunRequestMeta) ExecutableImageQuote(userID int64, no string, intent *AgentIntentRecord) *AgentImageQuote {
	q := r.ImageApproval
	if q == nil && r.DirectImageFlow() && intent != nil {
		q = intent.ImageQuote
	}
	if q == nil || !q.Matches(userID, no, intent) {
		return nil
	}
	return q
}

// Quote the upper bound of applicable reference modes, never a new price.
// The actual scene, rate and balance are checked again under the debit lock.
func (m *AgentRunModel) ImagePriceCeiling(ctx context.Context, multi bool) (int64, error) {
	var price int64
	var count int
	if err := m.DB.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MAX(stones),0) FROM ai_pricing
 WHERE scene='ai_draw_single' OR (? AND scene='ai_draw_multi')`, multi).Scan(&count, &price); err != nil {
		return 0, err
	}
	if count == 0 || multi && count != 2 || price < 0 {
		return 0, ErrAIDrawUnavailable
	}
	return price, nil
}

func (m *AgentRunModel) ConfirmImages(ctx context.Context, userID int64, no string, q AgentImageQuote) (*AgentRunRecord, error) {
	if userID <= 0 || !agentRunNoPattern.MatchString(no) {
		return nil, ErrAgentRunNotFound
	}
	if !q.Valid() {
		return nil, ErrAgentRunInvalid
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Same lock order as child creation: user -> active conversation -> run.
	balance, err := aiDrawLockUser(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	var cid int64
	err = tx.QueryRowContext(ctx, "SELECT conversation_id FROM agent_runs WHERE user_id=? AND task_no=?", userID, no).Scan(&cid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentRunNotFound
	}
	if err != nil {
		return nil, err
	}
	err = tx.QueryRowContext(ctx, "SELECT id FROM agent_conversations WHERE id=? AND user_id=? AND status='active' FOR UPDATE", cid, userID).Scan(&cid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentRunNotFound
	}
	if err != nil {
		return nil, err
	}
	record, err := queryAgentRun(ctx, tx, "WHERE r.user_id=? AND r.task_no=? FOR UPDATE", userID, no)
	if err != nil {
		return nil, err
	}
	r := record.Run
	intent, err := ParseAgentIntentRecord(r.DesignBriefJSON)
	if err != nil || r.TaskNo != no || r.ConversationID != cid || !q.Matches(userID, no, intent) || record.Request.ImageApproval != nil ||
		r.CancelRequested || r.LeaseOwner != "" || r.Status != AgentRunStatusRetryWaiting || r.ErrorCode != AgentImageConfirmationRequired {
		return nil, ErrAgentImageConfirmation
	}
	// Database time and the locked, one-way transition fence both expiry and
	// duplicate taps, including an acceptance racing the worker or cancellation.
	result, err := tx.ExecContext(ctx, `UPDATE agent_runs SET status='understanding', next_retry_at=NULL,error_code='',error_message=''
 WHERE id=? AND next_retry_at>CURRENT_TIMESTAMP(3) AND lease_owner='' AND cancel_requested=0`, r.ID)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, ErrAgentImageConfirmation
	}
	if balance < q.Count*q.UnitStones {
		return nil, ErrInsufficientStones
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return nil, ErrAgentRunInvalid
	}
	result, err = tx.ExecContext(ctx, `UPDATE agent_messages SET content_json=JSON_SET(content_json,'$.image_approval',CAST(? AS JSON))
 WHERE user_id=? AND run_id=? AND role='user'`, string(raw), userID, r.ID)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, ErrAgentImageConfirmation
	}
	if err = appendAgentRunEvents(ctx, tx, r.ID, []AgentEventInput{agentRunEvent("run.status", map[string]any{"task_no": no, "status": AgentRunStatusUnderstanding, "stage": r.CurrentStage})}); err != nil {
		return nil, err
	}
	confirmed, err := queryAgentRun(ctx, tx, "WHERE r.id=?", r.ID)
	if err != nil {
		return nil, err
	}
	return confirmed, tx.Commit()
}
