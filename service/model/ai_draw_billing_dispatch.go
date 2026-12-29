package model

import (
	"context"
	"database/sql"
	"errors"
)

// BeginDispatch is invoked by the request-pool worker after local preparation
// and before issuing a provider request. A committed request_sent
// is deliberately conservative: a crash immediately afterwards cannot resend.
func (m *AIDrawStore) BeginDispatch(ctx context.Context, no string) (*AIDrawTask, error) {
	previous, err := m.GetByTaskNo(ctx, no)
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
	var parent aiDrawParent
	if previous.AgentRunID != nil {
		guard, _ := aiDrawTaskGuard(previous)
		parent, err = aiDrawLockParent(ctx, tx, previous.UserID, guard)
		if err != nil {
			return nil, err
		}
	}
	task, err := aiDrawReadTask(ctx, tx, no, true)
	if err != nil {
		return nil, err
	}
	if task.Status == "cancelled" {
		return task, ErrAIDrawCancelled
	}
	if aiDrawTerminal(task.Status) {
		return task, ErrAIDrawDispatchAlreadyStarted
	}
	if contradictoryDrawQueue(task) {
		return nil, ErrAIDrawConflict
	}
	if task.AgentRunID != nil {
		if err := aiDrawTaskParentMatches(task, parent); err != nil {
			return nil, err
		}
		if task.DispatchState != "queued" {
			return task, ErrAIDrawDispatchAlreadyStarted
		}
		if task.Status != "pending" && task.Status != "processing" {
			return nil, ErrAIDrawConflict
		}
		if parent.CancelRequested || parent.Status == "cancel_requested" || AgentRunTerminal(parent.Status) || parent.ConversationStatus != "active" || parent.StepStatus != "running" {
			if err := aiDrawCancelLocked(ctx, tx, task); err != nil {
				return nil, err
			}
			cancelled, err := aiDrawReadTask(ctx, tx, no, false)
			if err != nil {
				return nil, err
			}
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			return cancelled, ErrAIDrawCancelled
		}
		if _, err := tx.ExecContext(ctx, "UPDATE ai_tasks SET status='processing',agent_dispatch_state='request_sent',agent_dispatched_at=CURRENT_TIMESTAMP(3) WHERE id=?", task.ID); err != nil {
			return nil, err
		}
	} else {
		// Existing schema already supports running. Distinguishing it from
		// claimed-but-unsent processing gives ordinary tasks a local CAS too.
		if task.Status != "pending" && task.Status != "processing" {
			return task, ErrAIDrawDispatchAlreadyStarted
		}
		if _, err := tx.ExecContext(ctx, "UPDATE ai_tasks SET status='running' WHERE id=?", task.ID); err != nil {
			return nil, err
		}
	}
	updated, err := aiDrawReadTask(ctx, tx, no, false)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

// CancelPending refunds only work proven not dispatched. A sent/uncertain child
// remains real work; its caller must wait for the eventual confirmed outcome.
func (m *AIDrawStore) CancelPending(ctx context.Context, userID int64, no string, guard *AIDrawAgentGuard) (*AIDrawTask, error) {
	previous, err := m.GetOwned(ctx, userID, no)
	if err != nil {
		return nil, err
	}
	if previous.AgentRunID != nil {
		if guard == nil || aiDrawValidateGuard(*guard) != nil {
			return nil, ErrAIDrawInvalid
		}
		if err := aiDrawReplay(previous, AIDrawCreateInput{UserID: userID, Scene: previous.Scene, ToolID: previous.GetToolID(), Agent: guard}); err != nil {
			return nil, err
		}
	} else if guard != nil {
		return nil, ErrAIDrawConflict
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := aiDrawLockUser(ctx, tx, userID); err != nil {
		return nil, err
	}
	var parent aiDrawParent
	if guard != nil {
		parent, err = aiDrawLockParent(ctx, tx, userID, *guard)
		if err != nil {
			return nil, err
		}
	}
	task, err := aiDrawReadTask(ctx, tx, no, true)
	if err != nil {
		return nil, err
	}
	if aiDrawTerminal(task.Status) {
		return task, nil
	}
	if contradictoryDrawQueue(task) {
		return nil, ErrAIDrawConflict
	}
	if task.AgentRunID != nil {
		if err := aiDrawTaskParentMatches(task, parent); err != nil {
			return nil, err
		}
		if task.DispatchState != "queued" {
			return task, nil
		}
		if task.Status != "pending" && task.Status != "processing" {
			return nil, ErrAIDrawConflict
		}
		if err := aiDrawCheckFence(ctx, tx, *guard, parent); err != nil {
			return nil, err
		}
	} else if task.Status != "pending" {
		return task, nil
	}
	if err := aiDrawCancelLocked(ctx, tx, task); err != nil {
		return nil, err
	}
	updated, err := aiDrawReadTask(ctx, tx, no, false)
	if err != nil {
		return nil, err
	}
	if guard != nil {
		if err := aiDrawCheckFence(ctx, tx, *guard, parent); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

// ReleaseUnsent is only for a single request that the local queue definitively
// rejected. It cannot release other already accepted submissions.
func (m *AIDrawStore) ReleaseUnsent(ctx context.Context, no string) error {
	previous, err := m.GetByTaskNo(ctx, no)
	if err != nil {
		return err
	}
	if previous.AgentRunID != nil {
		_, err = m.DB.ExecContext(ctx, "UPDATE ai_tasks SET status='pending' WHERE id=? AND status='processing' AND agent_dispatch_state='queued' AND agent_dispatched_at IS NULL AND COALESCE(result_payload,'')='' AND agent_run_id=? AND agent_tool_call_id=?", previous.ID, *previous.AgentRunID, previous.ExecutionID)
	} else {
		_, err = m.DB.ExecContext(ctx, "UPDATE ai_tasks SET status='pending' WHERE id=? AND status='processing' AND COALESCE(result_payload,'')=''", previous.ID)
	}
	return err
}

// RequeueUnsent is bounded startup/recovery work. Only Agent tasks with the
// durable queued marker are known to be safe; old processing tasks are unknown.
func (m *AIDrawStore) RequeueUnsent(ctx context.Context, limit int) (int, error) {
	if m == nil || m.DB == nil {
		return 0, ErrAIDrawUnavailable
	}
	if limit < 1 || limit > 100 {
		return 0, ErrAIDrawInvalid
	}
	if err := aiDrawSchemaReady(ctx, m.DB); err != nil {
		// Before the optional A05 migration there are no trustworthy Agent
		// recovery markers. Ordinary tasks must still reach the legacy queue.
		// SQL/context/connection errors are distinct and must not be hidden.
		if errors.Is(err, ErrAIDrawUnavailable) {
			return 0, nil
		}
		return 0, err
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,task_no,agent_tool_call_id FROM ai_tasks WHERE status='processing' AND agent_dispatch_state='queued'
		AND agent_run_id IS NOT NULL AND agent_tool_call_id IS NOT NULL AND agent_dispatched_at IS NULL
        AND COALESCE(result_payload,'')='' ORDER BY id LIMIT ? FOR UPDATE SKIP LOCKED`, limit)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var no, execution string
		if err = rows.Scan(&id, &no, &execution); err != nil {
			break
		}
		if !aiDrawExecutionPattern.MatchString(execution) || no != AgentDrawTaskNo(execution) {
			err = ErrAIDrawConflict
			break
		}
		ids = append(ids, id)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, "UPDATE ai_tasks SET status='pending' WHERE id=? AND status='processing' AND agent_dispatch_state='queued'", id); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(ids), nil
}
