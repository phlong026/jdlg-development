package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var (
	ErrTemplateDrawNoReceipt    = errors.New("generation receipt not found")
	ErrTemplateDrawConfirmation = errors.New("generation price and request key required")
	ErrTemplateDrawLocked       = errors.New("please unlock template before generating")
	ErrTemplateDrawNotPublic    = errors.New("template not found")
)

// TemplateDrawIntent is built only from an authenticated request. The digest
// covers the original inputs, before selecting a mutable prompt or price.
type TemplateDrawIntent struct {
	ID            int64
	Dedicated     bool
	Keyed         bool
	ReplayOnly    bool
	ExpectedPrice *int64
	Digest        string
}

func (g TemplateDrawIntent) Confirm(charge int64) error {
	if charge > 0 && (!g.Keyed || g.ExpectedPrice == nil) {
		return ErrTemplateDrawConfirmation
	}
	if g.ExpectedPrice != nil && charge != *g.ExpectedPrice {
		return ErrAIDrawPriceChanged
	}
	return nil
}

// The source_type column was added after the first Mini Program submissions.
// Attribution alone does not make an admin-uploaded template a submission.
func (t *Template) submittedByUser() bool {
	return strings.TrimSpace(t.Creator) == "用户投稿" ||
		(t.CreatorUserID > 0 && strings.TrimSpace(t.SourceType) == "ai_generated")
}

func (t *Template) AcceptsOriginalTaskOwner(ownerID int64) bool {
	return !t.submittedByUser() || (ownerID > 0 && ownerID == t.CreatorUserID)
}

// The general draw path can use a copy of the source prompt saved at submission.
// Check it only for a new draw. The explicit operator override is independent.
func (t *Template) checkCopiedPromptOwner(ctx context.Context, tx *sql.Tx) error {
	if t.OriginalTaskID <= 0 || !t.submittedByUser() || t.MakeSamePromptValue() != "" || strings.TrimSpace(t.InternalPrompt) == "" {
		return nil
	}
	var ownerID int64
	err := tx.QueryRowContext(ctx, "SELECT user_id FROM ai_tasks WHERE id=? FOR SHARE", t.OriginalTaskID).Scan(&ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // A removed original may still have a legitimate saved template prompt.
	}
	if err != nil {
		return err
	}
	if !t.AcceptsOriginalTaskOwner(ownerID) {
		return ErrTemplateDrawNotPublic
	}
	return nil
}

// Lock the template before the wallet, in purchase order. The dedicated
// endpoint also updates download_count. The author pays the drawing fee only.
func (g TemplateDrawIntent) Lock(ctx context.Context, tx *sql.Tx, userID int64) (*Template, int64, error) {
	var id, balance int64
	lock := " FOR SHARE"
	if g.Dedicated {
		lock = " FOR UPDATE"
	}
	err := tx.QueryRowContext(ctx, "SELECT id FROM templates WHERE id=?"+lock, g.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrTemplateDrawNotPublic
	}
	if err != nil {
		return nil, 0, err
	}
	t, err := GetTemplateByID(ctx, tx, id)
	if err != nil {
		return nil, 0, err
	}
	if !t.IsPublicSquare() {
		return nil, 0, ErrTemplateDrawNotPublic
	}
	var eligible bool
	err = tx.QueryRowContext(ctx, "SELECT stones,merge_status<>'merged_source' AND status='active' FROM users WHERE id=? FOR UPDATE", userID).Scan(&balance, &eligible)
	if err != nil {
		return nil, 0, err
	}
	if !eligible {
		return nil, 0, ErrTemplateWalletUnavailable
	}
	if t.RequiresPaidGrant(userID) {
		var granted int
		err = tx.QueryRowContext(ctx, "SELECT 1 FROM template_unlocks WHERE user_id=? AND template_id=? FOR SHARE", userID, id).Scan(&granted)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, ErrTemplateDrawLocked
		}
		if err != nil {
			return nil, 0, err
		}
	}
	return t, balance, nil
}

func (g TemplateDrawIntent) OrderNo(no string) string {
	if g.Dedicated {
		return "ORDTG" + no
	}
	return "AI" + no
}

// The task can be physically deleted and its net charge can change after a
// refund. A surviving order without its original task must never charge again.
func (g TemplateDrawIntent) Receipt(ctx context.Context, q SQLRowQueryer, userID int64, no string) (*AIDrawTask, error) {
	category := "ai"
	if g.Dedicated {
		category = "consume"
	}
	var amount int64
	var matches bool
	err := q.QueryRowContext(ctx, `SELECT amount,user_id=? AND COALESCE(template_id,0)=? AND type='consume'
		AND order_category=? AND status='success' AND BINARY description=BINARY ? FROM user_orders WHERE order_no=?`,
		userID, g.ID, category, no, g.OrderNo(no)).Scan(&amount, &matches)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAIDrawNotFound
	}
	if err != nil {
		return nil, err
	}
	if !matches {
		return nil, ErrAIDrawConflict
	}
	task, err := aiDrawReadTask(ctx, q, no, false)
	if errors.Is(err, ErrAIDrawNotFound) {
		return nil, ErrAIDrawConflict
	}
	if err != nil {
		return nil, err
	}
	var evidence struct {
		ID     int64  `json:"template_id"`
		Digest string `json:"template_request_digest"`
	}
	if task.UserID != userID || task.AgentRunID != nil || task.StonesUsed < 0 || task.ChargedStones < 0 || amount != -task.ChargedStones ||
		json.Unmarshal([]byte(task.RequestPayload), &evidence) != nil || evidence.ID != g.ID || evidence.Digest != g.Digest {
		return nil, ErrAIDrawConflict
	}
	task.Reused = true
	return task, nil
}

// A commit failure is ambiguous. A fresh bounded read against the writer can
// confirm the receipt. Neither outcome permits an out-of-transaction credit.
func (g TemplateDrawIntent) Recover(ctx context.Context, db *sql.DB, userID int64, no string, commitErr error) (*AIDrawTask, error) {
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	task, err := g.Receipt(check, db, userID, no)
	if err != nil {
		return nil, errors.Join(commitErr, err)
	}
	return task, nil
}
