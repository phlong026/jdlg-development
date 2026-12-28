package model

import (
	"context"
	"database/sql"
	"errors"
)

// WithReviewPlan serializes a user's edit with the next run's admission. The
// lock is held only for the state transition, never during object downloads.
func (m *AgentQueryModel) WithReviewPlan(ctx context.Context, userID int64, task string, save bool, fn func(AgentQueryRun, *AgentTaskState) error) error {
	if m == nil || m.DB == nil || userID <= 0 || !agentRunNoPattern.MatchString(task) || fn == nil {
		return ErrAgentRunInvalid
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: !save})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var last int64
	lock := ""
	if save {
		// Use the same conversation-first order as insertAgentRun.
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(last_run_id,0) FROM agent_conversations
   WHERE user_id=? AND status='active' AND id=(SELECT conversation_id FROM agent_runs WHERE user_id=? AND task_no=?) FOR UPDATE`, userID, userID, task).Scan(&last)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAgentRunNotFound
		}
		if err != nil {
			return err
		}
		lock = " FOR UPDATE"
	}
	run, err := agentQueryOwnedRun(ctx, tx, userID, task)
	if err != nil {
		return err
	}
	intent, _ := ParseAgentIntentRecord(run.DesignBriefJSON)
	if save && last != run.ID || run.TaskNo != task || !run.IsCurrent || !intent.MayHaveDesignProgress() || run.Status != AgentRunStatusCompleted || run.CancelRequested || run.UsageUnknown || run.ErrorCode == "provider_outcome_unknown" {
		return ErrAgentRunConflict
	}
	var state AgentTaskState
	var sections [4]sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT goal_json,style_json,plan_json,document_json,version FROM agent_tasks WHERE conversation_id=? AND user_id=?"+lock, run.ConversationID, userID).
		Scan(&sections[0], &sections[1], &sections[2], &sections[3], &state.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAgentRunNotFound
	}
	if err != nil {
		return err
	}
	state.Goal, state.Style, state.Plan, state.Document = sectionBytes(sections[0]), sectionBytes(sections[1]), sectionBytes(sections[2]), sectionBytes(sections[3])
	if !state.valid() {
		return ErrAgentTaskInvalid
	}
	version := state.Version
	if err := fn(run, &state); err != nil {
		return err
	}
	if save {
		if !state.valid() {
			return ErrAgentTaskInvalid
		}
		result, err := tx.ExecContext(ctx, `UPDATE agent_tasks SET goal_json=?,style_json=?,document_json=?,version=version+1
    WHERE conversation_id=? AND user_id=? AND version=?`, sectionString(state.Goal), sectionString(state.Style), sectionString(state.Document), run.ConversationID, userID, version)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return ErrAgentRunConflict
		}
	}
	return tx.Commit()
}

// Require the original attachment to still be available in this conversation
// before showing a derivative of its internal raster.
func (m *AgentQueryModel) ReviewSourceAvailable(ctx context.Context, run AgentQueryRun, source string) error {
	tx, err := m.readTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	owned, err := agentQueryDesignSources(ctx, tx, run, []string{source})
	if err != nil {
		return err
	}
	if !owned[source] {
		return ErrAgentRunNotFound
	}
	return tx.Commit()
}

type AgentDesignEstimate struct {
	Balance         int64 `json:"balance"`
	DailyRemaining  int   `json:"daily_remaining"`
	SecondsPerImage int   `json:"seconds_per_image,omitempty"`
}

// Use this account's recent single-image jobs. Whole-run duration includes
// document preparation and is not a meaningful per-drawing estimate.
func (m *AgentQueryModel) DesignEstimate(ctx context.Context, userID int64, limit int) (*AgentDesignEstimate, error) {
	var estimate AgentDesignEstimate
	var used int
	err := m.DB.QueryRowContext(ctx, `SELECT COALESCE(stones,0),
  (SELECT COUNT(*) FROM agent_runs WHERE user_id=? AND created_at>=CURRENT_TIMESTAMP(3)-INTERVAL 24 HOUR),
  COALESCE((SELECT CEIL(AVG(seconds_elapsed)) FROM (
    SELECT TIMESTAMPDIFF(SECOND,created_at,updated_at) seconds_elapsed FROM ai_tasks
    WHERE user_id=? AND agent_run_id IS NOT NULL AND status='success' AND scene='ai_draw_single'
    AND updated_at>created_at ORDER BY id DESC LIMIT 20
  ) recent WHERE seconds_elapsed BETWEEN 1 AND 3600),0)
  FROM users WHERE id=?`, userID, userID, userID).Scan(&estimate.Balance, &used, &estimate.SecondsPerImage)
	if err != nil {
		return nil, err
	}
	estimate.DailyRemaining = max(0, limit-used)
	return &estimate, nil
}
