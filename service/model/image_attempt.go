package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Only provider metadata belongs here. References, prompts and image bytes never enter the ledger.
type ImageAttempt struct {
	TaskNo        string   `json:"task_no"`
	Slot          int      `json:"slot"`
	Attempt       int      `json:"attempt"`
	Model         string   `json:"model"`
	Quality       string   `json:"quality"`
	Agent         bool     `json:"agent"`
	RequestedSize string   `json:"requested_size"`
	RequestID     string   `json:"request_id,omitempty"`
	HTTPStatus    int      `json:"http_status,omitempty"`
	State         string   `json:"state"`
	Delivered     bool     `json:"delivered"`
	EstimatedUSD  float64  `json:"estimated_usd"`
	ActualUSD     *float64 `json:"actual_usd"`
	BatchSlots    *uint8   `json:"batch_slots,omitempty"` // Actual POST membership. NULL has no cross-slot evidence.
	Reconciled    bool     `json:"reconciled"`
	finished      bool
	actualMicros  sql.NullInt64
	DispatchedAt  time.Time `json:"dispatched_at"`
}

// Reserve before network I/O. A duplicate assignment, missing record or unavailable
// database blocks dispatch. The second attempt also requires durable proof of rejection.
func (m *AITaskModel) ReserveImageAttempt(ctx context.Context, a ImageAttempt) error {
	if a.BatchSlots != nil || a.Slot < 1 || a.Slot > 3 || a.Attempt < 1 || a.Attempt > 2 || (a.Agent && a.Attempt != 1) {
		return ErrAIDrawInvalid
	}
	return m.reserveImageGroup(ctx, []ImageAttempt{a}, nil)
}

// The configured ordinary image chain has up to four routes. Beyond the
// primary and first backup, require a running task and proof for every prior
// slot assignment. The single-attempt Agent contract does not change.
func (m *AITaskModel) ReserveLaterImageFallback(ctx context.Context, a ImageAttempt) error {
	if a.BatchSlots != nil || a.Agent || a.Slot < 1 || a.Slot > 3 || a.Attempt < 3 || a.Attempt > 4 || a.Model == "" {
		return ErrAIDrawInvalid
	}
	return m.reserveImageGroup(ctx, []ImageAttempt{a}, nil)
}

type imageAttemptWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func insertImageAttempts(ctx context.Context, db imageAttemptWriter, group []ImageAttempt, mask *uint8) error {
	const prefix = `INSERT INTO ai_image_attempts (task_no,slot,attempt,model,quality,agent,estimated_usd,requested_size,batch_slots) VALUES `
	const row = "(?,?,?,?,?,?,?,?,?)"
	// A single statement gives a native batch one dispatch timestamp, even
	// when a reporting time boundary falls between two output slots.
	args := make([]any, 0, 9*len(group))
	for _, a := range group {
		args = append(args, a.TaskNo, a.Slot, a.Attempt, a.Model, a.Quality, a.Agent, a.EstimatedUSD, a.RequestedSize, mask)
	}
	result, err := db.ExecContext(ctx, prefix+row+strings.Repeat(","+row, len(group)-1), args...)
	if err != nil {
		return fmt.Errorf("reserve image attempt: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != int64(len(group)) {
		return ErrAIDrawConflict
	}
	return nil
}

func (m *AITaskModel) FinishImageAttempt(ctx context.Context, a ImageAttempt) error {
	if a.BatchSlots != nil {
		return ErrAIDrawInvalid
	}
	return finishImageAttempt(ctx, m.DB, a, nil)
}

func finishImageAttempt(ctx context.Context, db imageAttemptWriter, a ImageAttempt, mask *uint8) error {
	result, err := db.ExecContext(ctx, `UPDATE ai_image_attempts SET requested_size=?,request_id=NULLIF(?,''),http_status=NULLIF(?,0),
 state=?,delivered=?,estimated_usd=?,finished_at=CURRENT_TIMESTAMP(3)
 WHERE task_no=? AND slot=? AND attempt=? AND finished_at IS NULL AND BINARY model=? AND batch_slots <=> ?`,
		a.RequestedSize, a.RequestID, a.HTTPStatus, a.State, a.Delivered, a.EstimatedUSD, a.TaskNo, a.Slot, a.Attempt, a.Model, mask)
	if err != nil {
		return fmt.Errorf("finish image attempt: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrAIDrawConflict
	}
	return nil
}

const imageAttemptsQuery = `SELECT task_no,slot,attempt,model,quality,agent,requested_size,COALESCE(request_id,''),COALESCE(http_status,0),state,delivered,estimated_usd,CAST(actual_usd*1000000 AS SIGNED),dispatched_at,finished_at IS NOT NULL,reconciled_at IS NOT NULL,batch_slots FROM ai_image_attempts WHERE task_no=? ORDER BY slot,attempt`

func (m *AITaskModel) ImageAttempts(ctx context.Context, no string) ([]ImageAttempt, error) {
	rows, err := m.DB.QueryContext(ctx, imageAttemptsQuery+" LIMIT 12", no)
	if aiDrawMissingColumn(err) {
		// Read-only compatibility before the manual migration. Never infer a group.
		legacy := strings.Replace(imageAttemptsQuery, ",batch_slots FROM", ",NULL FROM", 1)
		rows, err = m.DB.QueryContext(ctx, legacy+" LIMIT 12", no)
	}
	return scanImageAttempts(rows, err)
}

func scanImageAttempts(rows *sql.Rows, err error) ([]ImageAttempt, error) {
	if err != nil {
		return nil, fmt.Errorf("read image attempts: %w", err)
	}
	defer rows.Close()
	var list []ImageAttempt
	for rows.Next() {
		var a ImageAttempt
		if err := rows.Scan(&a.TaskNo, &a.Slot, &a.Attempt, &a.Model, &a.Quality, &a.Agent, &a.RequestedSize, &a.RequestID, &a.HTTPStatus, &a.State, &a.Delivered, &a.EstimatedUSD, &a.actualMicros, &a.DispatchedAt, &a.finished, &a.Reconciled, &a.BatchSlots); err != nil {
			return nil, err
		}
		if a.actualMicros.Valid {
			usd := float64(a.actualMicros.Int64) / 1_000_000
			a.ActualUSD = &usd
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

type ImageSpend struct {
	Attempts       int64    `json:"attempts"`
	Delivered      int64    `json:"delivered"`
	Pending        int64    `json:"pending"`
	Reconciled     int64    `json:"reconciled"`
	RefundedStones int64    `json:"refunded_stones"`
	EstimatedUSD   float64  `json:"estimated_usd"`
	ActualUSD      *float64 `json:"actual_usd"`
}

// Aggregate per task first so a refund is counted only once across all slots.
func (m *AITaskModel) ImageSpendSince(ctx context.Context, since time.Time) (*ImageSpend, error) {
	var v ImageSpend
	err := m.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(a.n),0),COALESCE(SUM(a.done),0),COALESCE(SUM(a.pending),0),COALESCE(SUM(a.checked),0),
 COALESCE(SUM(IF(JSON_VALID(t.result_payload),CAST(JSON_UNQUOTE(JSON_EXTRACT(t.result_payload,'$.refunded_stones')) AS UNSIGNED),0)),0),
 COALESCE(SUM(a.estimate),0),SUM(a.actual)
 FROM (SELECT task_no,COUNT(*) n,SUM(delivered) done,SUM(state='pending' AND actual_usd IS NULL AND reconciled_at IS NULL) pending,
 SUM(actual_usd IS NOT NULL OR reconciled_at IS NOT NULL) checked,SUM(estimated_usd) estimate,SUM(actual_usd) actual
 FROM ai_image_attempts WHERE dispatched_at>=? GROUP BY task_no) a LEFT JOIN ai_tasks t ON t.task_no=a.task_no`, since).
		Scan(&v.Attempts, &v.Delivered, &v.Pending, &v.Reconciled, &v.RefundedStones, &v.EstimatedUSD, &v.ActualUSD)
	if err != nil {
		return nil, fmt.Errorf("aggregate image spend: %w", err)
	}
	return &v, nil
}

// LaoZhang default group cost per requested output, USD, checked 2026-12-11.
// An estimate for potentially billed calls, never a substitute for a provider bill.
func ImageEstimateUSD(name, quality string, references int) float64 {
	switch name {
	case "gemini-nano-banana-2.1":
		return .045
	case "gemini-nano-banana-3":
		switch quality {
		case "1K":
			return .025
		case "4K":
			return .070
		}
		return .035
	case "seedream-5-5-261028":
		base := .035
		if quality == "4K" {
			base = .079
		}
		return base + .008*float64(references)
	case "gpt-image-2.5-web", "gpt-image-2.6-web", "gpt-image-2.6-sunburst", "gpt-image-2.6-sunburst-vip", "gpt-image-2.5-sunburst-vip":
		return .030
	}
	return 0
}

// For the admin compensation action, require either explicit non-billing or
// a verified zero charge. A delivered slot must never be replayed in a batch.
func ImageRetryBlocked(rows []ImageAttempt) bool {
	for _, a := range rows {
		if a.Delivered || (a.ActualUSD != nil && *a.ActualUSD > 0) {
			return true
		}
		if a.BatchSlots != nil {
			group, ok := imageBillGroup(rows, a)
			if !ok {
				return true
			}
			// Zero on the sole invoice is proof for the whole batch only
			// when every member was verified in the same transaction.
			if group[0].Reconciled && group[0].ActualUSD != nil && *group[0].ActualUSD == 0 {
				continue
			}
		}
		if a.ActualUSD == nil && a.State != "unbilled" {
			return true
		}
	}
	return false
}

// Keep the existing unique task_no as a fence against double-clicks, reconnects
// and concurrent compensation requests. A second deliberate retry must refer
// to the failed replacement, not replay the original request.
func (m *AITaskModel) CreateImageCompensation(original *AITask) (*AITask, error) {
	return m.CreateImageCompensationContext(context.Background(), original)
}

func (m *AITaskModel) CreateImageCompensationContext(ctx context.Context, original *AITask) (*AITask, error) {
	if original == nil || original.Status != "failed" || original.TaskNo == "" || strings.HasPrefix(original.TaskNo, "agt_") || original.Scene == "ai_cost_doc" {
		return nil, ErrAIDrawInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// A payment reconciliation, a late completion or another administrator
	// can change the evidence between opening the ticket and confirming it.
	// Lock the task and all its receipts until the compensation is enqueued.
	current, err := aiDrawReadTask(ctx, tx, original.TaskNo, true)
	if err != nil {
		return nil, err
	}
	if current.ID != original.ID || current.Status != "failed" || current.AgentRunID != nil || current.UserID != original.UserID || current.ToolID != original.ToolID || current.Scene != original.Scene || current.RequestPayload != original.RequestPayload {
		return nil, ErrAIDrawConflict
	}
	rows, err := scanImageAttempts(tx.QueryContext(ctx, imageAttemptsQuery+" FOR UPDATE", current.TaskNo))
	if err != nil {
		return nil, err
	}
	if ImageRetryBlocked(rows) {
		return nil, ErrAIDrawConflict
	}

	digest := sha256.Sum256([]byte("image-compensation:" + current.TaskNo))
	task := &AITask{TaskNo: fmt.Sprintf("%x", digest[:16]), UserID: current.UserID, ToolID: current.ToolID, Scene: current.Scene, RequestPayload: current.RequestPayload, Status: "pending"}
	if err := m.CreateWithTx(tx, task); err != nil {
		if !errors.Is(aiDrawWriteError(err), ErrAIDrawConflict) {
			return nil, err
		}
		existing, lookupErr := aiDrawReadTask(ctx, tx, task.TaskNo, true)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if existing.AgentRunID != nil || existing.UserID != task.UserID || existing.ToolID != task.ToolID || existing.Scene != task.Scene || existing.RequestPayload != task.RequestPayload || existing.StonesUsed != 0 {
			return nil, ErrAIDrawConflict
		}
		task = &existing.AITask
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return task, nil
}
