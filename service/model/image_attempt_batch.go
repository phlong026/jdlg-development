package model

import (
	"context"
	"database/sql"
	"errors"
	"math/bits"
	"strings"
)

// Native outputs retain their original ordered slot numbers, including gaps
// left by earlier routes. Bit 0 represents slot 1, bit 2 represents slot 3.
func imageBatchMask(group []ImageAttempt) (uint8, error) {
	if len(group) < 2 || len(group) > 3 {
		return 0, ErrAIDrawInvalid
	}
	first := group[0]
	if first.TaskNo == "" || first.Model == "" || first.Attempt < 1 || first.Attempt > 4 {
		return 0, ErrAIDrawInvalid
	}
	var mask uint8
	for i, a := range group {
		if a.Agent || a.TaskNo != first.TaskNo || a.Model != first.Model || a.Quality != first.Quality || a.Attempt != first.Attempt ||
			a.Slot < 1 || a.Slot > 3 || (i > 0 && (a.Slot <= group[i-1].Slot || a.RequestID != "")) || a.HTTPStatus != first.HTTPStatus {
			return 0, ErrAIDrawInvalid
		}
		mask |= 1 << (a.Slot - 1)
	}
	return mask, nil
}

// The entire set is reserved before one POST. A duplicate, an invalid quote
// or a missing predecessor proof rolls back every slot.
func (m *AITaskModel) ReserveImageBatch(ctx context.Context, group []ImageAttempt) error {
	mask, err := imageBatchMask(group)
	if err != nil {
		return err
	}
	return m.reserveImageGroup(ctx, group, &mask)
}

// Serialize only the database decision for fallbacks on the same task.
// No locks survive into the provider request. A self-join in INSERT SELECT
// can instead give parallel slots mutually blocking gap locks.
func (m *AITaskModel) reserveImageGroup(ctx context.Context, group []ImageAttempt, mask *uint8) error {
	first := group[0]
	if mask == nil && first.Attempt == 1 {
		return insertImageAttempts(ctx, m.DB, group, nil)
	}
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	task, err := aiDrawReadTask(ctx, tx, first.TaskNo, true)
	if err != nil {
		return err
	}
	if task.AgentRunID != nil || task.Status != "running" || int64(group[len(group)-1].Slot) > task.RequestedCount {
		return ErrAIDrawConflict
	}
	if first.Attempt > 1 {
		rows, err := scanImageAttempts(tx.QueryContext(ctx, imageAttemptsQuery+" FOR UPDATE", first.TaskNo))
		if err != nil {
			return err
		}
		for _, a := range group {
			if !confirmedImagePredecessors(rows, a) {
				return ErrAIDrawConflict
			}
		}
	}
	if err := insertImageAttempts(ctx, tx, group, mask); err != nil {
		return err
	}
	return tx.Commit()
}

// Rows are locked and ordered by slot and attempt. No gaps, repeats,
// previous bills or ambiguous receipts can authorize a later POST.
func confirmedImagePredecessors(rows []ImageAttempt, next ImageAttempt) bool {
	expected := 1
	for _, prior := range rows {
		if prior.Slot != next.Slot {
			continue
		}
		if prior.TaskNo != next.TaskNo || prior.Attempt != expected || prior.Agent || !prior.finished ||
			prior.State != "unbilled" || prior.Delivered || (prior.HTTPStatus != 429 && prior.HTTPStatus != 503) ||
			strings.EqualFold(strings.TrimSpace(prior.Model), strings.TrimSpace(next.Model)) || (prior.ActualUSD != nil && *prior.ActualUSD != 0) {
			return false
		}
		if prior.BatchSlots != nil {
			group, ok := imageBillGroup(rows, prior)
			if !ok {
				return false
			}
			for _, peer := range group {
				if peer.Delivered || peer.State != "unbilled" || peer.ActualUSD != nil && *peer.ActualUSD != 0 {
					return false
				}
			}
		}
		expected++
	}
	return expected == next.Attempt
}

// Never publish a partial refusal or a partially visible billable receipt.
func (m *AITaskModel) FinishImageBatch(ctx context.Context, group []ImageAttempt) error {
	mask, err := imageBatchMask(group)
	if err != nil {
		return err
	}
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, a := range group {
		if err := finishImageAttempt(ctx, tx, a, &mask); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// rows are read in primary-key order. The first member owns the unique
// request ID and amount. All other members carry coverage, never a fake $0.
func imageBillGroup(rows []ImageAttempt, anchor ImageAttempt) ([]ImageAttempt, bool) {
	if anchor.Slot < 1 || anchor.Slot > 3 || anchor.Attempt < 1 || anchor.Attempt > 4 || !anchor.finished {
		return nil, false
	}
	mask := uint8(1 << (anchor.Slot - 1))
	if anchor.BatchSlots != nil {
		mask = *anchor.BatchSlots
		if bits.OnesCount8(mask) < 2 || mask > 7 || mask&(1<<(anchor.Slot-1)) == 0 {
			return nil, false
		}
	}
	group := make([]ImageAttempt, 0, 3)
	for _, a := range rows {
		if a.TaskNo != anchor.TaskNo || a.Attempt != anchor.Attempt {
			continue
		}
		if a.Slot < 1 || a.Slot > 3 {
			return nil, false
		}
		if mask&(1<<(a.Slot-1)) == 0 {
			if a.BatchSlots != nil && *a.BatchSlots&mask != 0 {
				return nil, false
			}
			continue
		}
		if !a.finished || a.Reconciled != anchor.Reconciled || (a.BatchSlots == nil) != (anchor.BatchSlots == nil) || (a.BatchSlots != nil && *a.BatchSlots != mask) || (len(group) > 0 && a.ActualUSD != nil) {
			return nil, false
		}
		group = append(group, a)
	}
	if len(group) != bits.OnesCount8(mask) {
		return nil, false
	}
	if anchor.BatchSlots != nil {
		actual, err := imageBatchMask(group)
		if err != nil || actual != mask || group[0].Reconciled != (group[0].ActualUSD != nil) {
			return nil, false
		}
	}
	return group, true
}

// ReconcileImageAttempt never infers related slots from time or model alone.
// Lock the original task before its receipts, as for a compensation request.
func (m *AITaskModel) ReconcileImageAttempt(ctx context.Context, id, name string, micros int64) error {
	if id == "" || name == "" || strings.TrimSpace(id) != id || strings.TrimSpace(name) != name || micros < 0 || micros > 999999999999 {
		return ErrAIDrawInvalid
	}
	var no string
	var batch bool
	err := m.DB.QueryRowContext(ctx, `SELECT task_no,batch_slots IS NOT NULL FROM ai_image_attempts WHERE request_id=? AND BINARY model=?`, id, name).Scan(&no, &batch)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAIDrawConflict
	}
	if err != nil {
		return err
	}
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var task *AIDrawTask
	if batch {
		task, err = aiDrawReadTask(ctx, tx, no, true)
		if err != nil {
			return err
		}
	}
	rows, err := scanImageAttempts(tx.QueryContext(ctx, imageAttemptsQuery+" FOR UPDATE", no))
	if err != nil {
		return err
	}
	for _, a := range rows {
		if a.RequestID != id || a.TaskNo != no || a.Model != name {
			continue
		}
		group, ok := imageBillGroup(rows, a)
		if !ok || group[0].Slot != a.Slot || (a.BatchSlots != nil) != batch {
			return ErrAIDrawConflict
		}
		if batch && (task.AgentRunID != nil || int64(bits.Len8(*a.BatchSlots)) > task.RequestedCount) {
			return ErrAIDrawConflict
		}
		if a.actualMicros.Valid {
			if a.actualMicros.Int64 != micros {
				return ErrAIDrawConflict
			}
			return nil
		}
		if a.Reconciled {
			return ErrAIDrawConflict
		}
		res, err := tx.ExecContext(ctx, `UPDATE ai_image_attempts
 SET actual_usd=IF(slot=?,? * 0.000001,NULL),reconciled_at=CURRENT_TIMESTAMP(3)
 WHERE task_no=? AND attempt=? AND BINARY model=? AND batch_slots <=> ?
 AND (slot=? OR batch_slots IS NOT NULL) AND finished_at IS NOT NULL AND actual_usd IS NULL AND reconciled_at IS NULL`,
			a.Slot, micros, no, a.Attempt, name, a.BatchSlots, a.Slot)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != int64(len(group)) {
			return ErrAIDrawConflict
		}
		return tx.Commit()
	}
	return ErrAIDrawConflict
}
