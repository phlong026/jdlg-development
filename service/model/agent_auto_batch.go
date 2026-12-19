package model

import (
	"context"
	"database/sql"
	"errors"
)

const autoBatchPrefix = "auto_batch_"
const autoBatchUserCondition = "user_type='miniprogram' AND status='active' AND merge_status='normal'"

// AutoBatchTail resumes a whole set in one read, even when the phone missed several batches.
// Follow only uninterrupted, server-issued links. Ordinary follow-ups in the
// same conversation are separate tasks and must never receive a stale cancel.
func AutoBatchTail(ctx context.Context, tx *sql.Tx, userID, conversationID, id int64, taskNo string) (string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,parent_run_id,task_no,idempotency_key FROM agent_runs
		WHERE user_id=? AND conversation_id=? AND id>? AND EXISTS (
			SELECT 1 FROM agent_runs WHERE user_id=? AND idempotency_key=? AND parent_run_id=?
		) ORDER BY id LIMIT ?`, userID, conversationID, id, userID, autoBatchPrefix+taskNo, id, 2*MaxAgentQueryDesignItems+8)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var tail string
	for rows.Next() {
		var nextID int64
		var parent sql.NullInt64
		var next, key string
		if err := rows.Scan(&nextID, &parent, &next, &key); err != nil {
			return "", err
		}
		if !parent.Valid || parent.Int64 != id || key != autoBatchPrefix+taskNo || !agentRunNoPattern.MatchString(next) {
			break
		}
		id, taskNo, tail = nextID, next, next
	}
	return tail, rows.Err()
}

// No other writer can advance this conversation until both the previous
// receipt and the sealed continuation have committed.
func admitNextBatch(ctx context.Context, tx *sql.Tx, parent *AgentRunRecord, batch *AgentNextBatch) (*AgentRunRecord, error) {
	spec := batch.Spec
	r, p := spec.Run, parent.Run
	if p.Status != AgentRunStatusCompleted || r.UserID != p.UserID || r.ParentRunID == nil || *r.ParentRunID != p.ID ||
		r.IdempotencyKey != autoBatchPrefix+p.TaskNo || r.ModelCode != p.ModelCode || r.ProviderCode != p.ProviderCode || r.ModelID != p.ModelID ||
		spec.Request.RequestedConversationNo != parent.ConversationNo || !agentRunDigestPattern.MatchString(spec.Request.RequestDigest) ||
		len(spec.Request.AttachmentIDs) != 0 || spec.Request.SourceArtifactID != "" || spec.ProjectContext != nil || spec.PrepareDesignBatch == nil || batch.Seal == nil {
		return nil, ErrAgentRunInvalid
	}
	// The frozen plan can become invalid after the parent produced useful
	// work. Discard only admission on a refusal; SQL/sealing failures remain fatal.
	if _, err := tx.ExecContext(ctx, "SAVEPOINT admit_batch"); err != nil {
		return nil, err
	}
	child, err := insertAgentRun(ctx, tx, spec, batch.Seal)
	if errors.Is(err, ErrAgentRunConflict) || errors.Is(err, ErrAgentRunQuota) || errors.Is(err, ErrAgentRunNotFound) {
		_, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT admit_batch")
		return nil, rollbackErr
	}
	if err != nil {
		return nil, err
	}
	// Carry exactly the user's still-pending single opt-in for this execution.
	// The notification migration is optional on earlier installations.
	_, err = tx.ExecContext(ctx, "UPDATE agent_run_subscriptions SET run_id=? WHERE run_id=? AND user_id=? AND state='pending'", child.Run.ID, p.ID, p.UserID)
	if err != nil && !agentProjectContextSchemaMissing(err) {
		return nil, err
	}
	return child, nil
}
