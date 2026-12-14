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
	TaskNo        string    `json:"task_no"`
	Slot          int       `json:"slot"`
	Attempt       int       `json:"attempt"`
	Model         string    `json:"model"`
	Quality       string    `json:"quality"`
	Agent         bool      `json:"agent"`
	RequestedSize string    `json:"requested_size"`
	RequestID     string    `json:"request_id,omitempty"`
	HTTPStatus    int       `json:"http_status,omitempty"`
	State         string    `json:"state"`
	Delivered     bool      `json:"delivered"`
	EstimatedUSD  float64   `json:"estimated_usd"`
	ActualUSD     *float64  `json:"actual_usd"`
	DispatchedAt  time.Time `json:"dispatched_at"`
}

// Reserve before network I/O. A duplicate assignment, missing record or unavailable
// database blocks dispatch. The second attempt also requires durable proof of rejection.
func (m *AITaskModel) ReserveImageAttempt(ctx context.Context, a ImageAttempt) error {
	if a.Slot < 1 || a.Slot > 3 || a.Attempt < 1 || a.Attempt > 2 || (a.Agent && a.Attempt != 1) {
		return ErrAIDrawInvalid
	}
	q := `INSERT INTO ai_image_attempts (task_no,slot,attempt,model,quality,agent,estimated_usd,requested_size) SELECT ?,?,?,?,?,?,?,?`
	args := []any{a.TaskNo, a.Slot, a.Attempt, a.Model, a.Quality, a.Agent, a.EstimatedUSD, a.RequestedSize}
	if a.Attempt == 2 {
		q += ` FROM ai_image_attempts WHERE task_no=? AND slot=? AND attempt=1 AND state='unbilled' AND (actual_usd IS NULL OR actual_usd=0) AND http_status IN (429,503) AND agent=0 AND model<>?`
		args = append(args, a.TaskNo, a.Slot, a.Model)
	}
	result, err := m.DB.ExecContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("reserve image attempt: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrAIDrawConflict
	}
	return nil
}

func (m *AITaskModel) FinishImageAttempt(ctx context.Context, a ImageAttempt) error {
	result, err := m.DB.ExecContext(ctx, `UPDATE ai_image_attempts SET requested_size=?,request_id=NULLIF(?,''),http_status=NULLIF(?,0),
 state=?,delivered=?,estimated_usd=?,finished_at=CURRENT_TIMESTAMP(3)
 WHERE task_no=? AND slot=? AND attempt=? AND finished_at IS NULL`, a.RequestedSize, a.RequestID, a.HTTPStatus, a.State, a.Delivered, a.EstimatedUSD, a.TaskNo, a.Slot, a.Attempt)
	if err != nil {
		return fmt.Errorf("finish image attempt: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrAIDrawConflict
	}
	return nil
}

func (m *AITaskModel) ImageAttempts(ctx context.Context, no string) ([]ImageAttempt, error) {
	rows, err := m.DB.QueryContext(ctx, `SELECT task_no,slot,attempt,model,quality,agent,requested_size,COALESCE(request_id,''),COALESCE(http_status,0),state,delivered,estimated_usd,actual_usd,dispatched_at FROM ai_image_attempts WHERE task_no=? ORDER BY slot,attempt LIMIT 6`, no)
	if err != nil {
		return nil, fmt.Errorf("read image attempts: %w", err)
	}
	defer rows.Close()
	var list []ImageAttempt
	for rows.Next() {
		var a ImageAttempt
		if err := rows.Scan(&a.TaskNo, &a.Slot, &a.Attempt, &a.Model, &a.Quality, &a.Agent, &a.RequestedSize, &a.RequestID, &a.HTTPStatus, &a.State, &a.Delivered, &a.EstimatedUSD, &a.ActualUSD, &a.DispatchedAt); err != nil {
			return nil, err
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
 FROM (SELECT task_no,COUNT(*) n,SUM(delivered) done,SUM(state='pending' AND actual_usd IS NULL) pending,
 COUNT(actual_usd) checked,SUM(estimated_usd) estimate,SUM(actual_usd) actual
 FROM ai_image_attempts WHERE dispatched_at>=? GROUP BY task_no) a LEFT JOIN ai_tasks t ON t.task_no=a.task_no`, since).
		Scan(&v.Attempts, &v.Delivered, &v.Pending, &v.Reconciled, &v.RefundedStones, &v.EstimatedUSD, &v.ActualUSD)
	if err != nil {
		return nil, fmt.Errorf("aggregate image spend: %w", err)
	}
	return &v, nil
}

// Apply only an exact provider request ID + model match. Never infer charges from timestamps.
func (m *AITaskModel) ReconcileImageAttempt(ctx context.Context, id, name string, micros int64) error {
	if id == "" || name == "" || micros < 0 || micros > 999999999999 {
		return ErrAIDrawInvalid
	}
	result, err := m.DB.ExecContext(ctx, `UPDATE ai_image_attempts SET actual_usd=? * 0.000001,reconciled_at=CURRENT_TIMESTAMP(3)
 WHERE request_id=? AND BINARY model=? AND finished_at IS NOT NULL AND actual_usd IS NULL`, micros, id, name)
	if err != nil {
		return fmt.Errorf("reconcile image attempt: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		var current sql.NullInt64
		err = m.DB.QueryRowContext(ctx, `SELECT CAST(actual_usd*1000000 AS SIGNED) FROM ai_image_attempts WHERE request_id=? AND BINARY model=?`, id, name).Scan(&current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !current.Valid || current.Int64 != micros {
			return ErrAIDrawConflict
		}
	}
	return nil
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
		if a.Delivered || (a.ActualUSD != nil && *a.ActualUSD > 0) || (a.ActualUSD == nil && a.State != "unbilled") {
			return true
		}
	}
	return false
}

// Keep the existing unique task_no as a fence against double-clicks, reconnects
// and concurrent compensation requests. A second deliberate retry must refer
// to the failed replacement, not replay the original request.
func (m *AITaskModel) CreateImageCompensation(original *AITask) (*AITask, error) {
	if original == nil || original.Status != "failed" || original.TaskNo == "" || strings.HasPrefix(original.TaskNo, "agt_") {
		return nil, ErrAIDrawInvalid
	}
	digest := sha256.Sum256([]byte("image-compensation:" + original.TaskNo))
	task := &AITask{TaskNo: fmt.Sprintf("%x", digest[:16]), UserID: original.UserID, ToolID: original.ToolID, Scene: original.Scene, RequestPayload: original.RequestPayload, Status: "pending"}
	if err := m.Create(task); err != nil {
		if !errors.Is(aiDrawWriteError(err), ErrAIDrawConflict) {
			return nil, err
		}
		existing, lookupErr := m.GetByTaskNo(task.TaskNo)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if existing.UserID != task.UserID || existing.Scene != task.Scene || existing.RequestPayload != task.RequestPayload {
			return nil, ErrAIDrawConflict
		}
		return existing, nil
	}
	return task, nil
}
