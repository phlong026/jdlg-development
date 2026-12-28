package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// An image revision may edit one room of a managed goal. A stand-alone image,
// a conversation about architecture, or a request for clarification cannot.
func (r *AgentIntentRecord) MayHaveDesignProgress() bool {
	return r != nil && r.Decision == "execute" && r.Plan.Domain != "general" && (agentIntentExtendedWorkflow(r.Plan.Workflow) ||
		r.Plan.Workflow == "image" && r.Plan.Action == "revise" && r.Plan.SourceArtifactID != "")
}

// Read the final receipt from this run, never from a later conversation turn.
// In-flight work has no receipt. Its live goal must name precisely this run.
func agentQueryDesign(ctx context.Context, tx *sql.Tx, snapshot *AgentRunSnapshotRecord) error {
	run := snapshot.Run
	intent, _ := ParseAgentIntentRecord(run.DesignBriefJSON)
	if !intent.MayHaveDesignProgress() {
		return nil
	}
	var raw []byte
	if AgentRunTerminal(run.Status) {
		err := tx.QueryRowContext(ctx, `SELECT content_json FROM agent_messages WHERE user_id=? AND conversation_id=? AND run_id=? AND role='assistant' AND OCTET_LENGTH(content_json) BETWEEN 1 AND ?`, run.UserID, run.ConversationID, run.ID, AgentTaskSectionMaxBytes).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	// A failed or cancelled turn can stop before saving its final receipt.
	// Its live goal is safe only if the last_run check below still matches.
	if len(raw) == 0 && run.Status != AgentRunStatusCompleted {
		err := tx.QueryRowContext(ctx, `SELECT goal_json FROM agent_tasks WHERE user_id=? AND conversation_id=? AND OCTET_LENGTH(goal_json) BETWEEN 1 AND ?`, run.UserID, run.ConversationID, AgentTaskSectionMaxBytes).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) && !agentProjectContextSchemaMissing(err) {
			return err
		}
	}
	type queryGoal struct {
		Version      int64    `json:"design_version"`
		LastRun      int64    `json:"last_run"`
		Sources      []string `json:"sources"`
		PlanPreviews []string `json:"plan_previews"`
		Items        []struct {
			ArtifactID string `json:"artifact_id"`
		} `json:"items"`
	}
	var goal queryGoal
	if len(raw) == 0 || json.Unmarshal(raw, &goal) != nil || goal.Version <= 0 || goal.Version > run.ID || goal.LastRun != run.ID || len(goal.Items) == 0 || len(goal.Items) > MaxAgentQueryDesignItems {
		return nil
	}
	// A free user edit may supersede an outstanding quote without adding a
	// paid turn. Only the same current run can see this overlay. Historical
	// assistant receipts never change, even after further edits.
	if run.IsCurrent && run.Status == AgentRunStatusCompleted {
		for _, item := range goal.Items {
			if item.ArtifactID != "" {
				continue
			}
			var live []byte
			err := tx.QueryRowContext(ctx, `SELECT goal_json FROM agent_tasks WHERE user_id=? AND conversation_id=? AND OCTET_LENGTH(goal_json) BETWEEN 1 AND ?`, run.UserID, run.ConversationID, AgentTaskSectionMaxBytes).Scan(&live)
			if err != nil && !errors.Is(err, sql.ErrNoRows) && !agentProjectContextSchemaMissing(err) {
				return err
			}
			var edit struct {
				Last    int64 `json:"last_run"`
				Edited  int64 `json:"plan_edited_run"`
				Version int64 `json:"design_version"`
			}
			if json.Unmarshal(live, &edit) == nil && edit.Last == run.ID && edit.Edited == run.ID && edit.Version == goal.Version {
				raw = live
				goal = queryGoal{} // Do not reuse artifact fields omitted from the edited list.
				if err := json.Unmarshal(raw, &goal); err != nil || len(goal.Items) == 0 || len(goal.Items) > MaxAgentQueryDesignItems {
					return errAgentQueryData
				}
			}
			break
		}
	}
	snapshot.DesignGoal = raw
	if len(goal.PlanPreviews) > 0 && len(goal.Sources) > 0 && len(goal.Sources) <= 5 {
		sources, err := agentQueryDesignSources(ctx, tx, run, goal.Sources)
		if err != nil {
			return err
		}
		snapshot.DesignSources = sources
	}
	known := map[string]bool{}
	for _, image := range snapshot.Artifacts {
		known[image.Record.Artifact.ArtifactNo] = true
	}
	if snapshot.SourceArtifact != nil {
		known[snapshot.SourceArtifact.Record.Artifact.ArtifactNo] = true
	}
	args := []any{run.UserID, run.ConversationID, run.ID}
	for _, t := range goal.Items {
		if known[t.ArtifactID] || !agentArtifactNoPattern.MatchString(t.ArtifactID) {
			continue
		}
		known[t.ArtifactID] = true
		args = append(args, t.ArtifactID)
	}
	if len(args) == 3 {
		return nil
	}
	// Reuse the ordinary child/manifest validation, batching every earlier run
	// into one query rather than looking up a child for every room on each poll.
	markers := "?" + strings.Repeat(",?", len(args)-4)
	rows, err := tx.QueryContext(ctx, "SELECT "+agentQueryArtifactColumns+`,r.task_no,COALESCE(t.agent_tool_call_id,''),t.status,SUBSTRING(COALESCE(t.result_payload,''),1,262145)
		FROM agent_artifacts a
		JOIN agent_runs r ON r.id=a.run_id AND r.user_id=a.user_id AND r.conversation_id=a.conversation_id
		JOIN ai_tasks t ON t.user_id=a.user_id AND t.agent_run_id=r.id AND t.task_no=a.child_ai_task_no
		WHERE a.user_id=? AND a.conversation_id=? AND r.id<? AND a.status='ready' AND a.artifact_no IN (`+markers+")", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var task, execution, status, payload string
		record, err := scanAgentArtifact(rows, &task, &execution, &status, &payload)
		if errors.Is(err, ErrAgentArtifactInvalid) {
			continue
		}
		if err != nil {
			return err
		}
		if child, err := agentQueryVerifiedChild(*record, task, execution, status, payload); err == nil {
			snapshot.DesignArtifacts = append(snapshot.DesignArtifacts, child)
		}
	}
	return rows.Err()
}

// Goals are already bounded by AgentTaskSectionMaxBytes including room IDs,
// geometry, and storage receipts. Cap work independently for corrupted rows.
const MaxAgentQueryDesignItems = 256

// Reused PDFs are often absent from a continuation's attachment list.
// Recheck their current availability rather than trusting old receipt IDs.
func agentQueryDesignSources(ctx context.Context, tx *sql.Tx, run AgentQueryRun, ids []string) (map[string]bool, error) {
	args := []any{run.UserID, run.ConversationID, run.ID}
	for _, id := range ids {
		args = append(args, id)
	}
	markers := "?" + strings.Repeat(",?", len(ids)-1)
	rows, err := tx.QueryContext(ctx, `SELECT a.attachment_no FROM agent_attachments a
		JOIN oss_files o ON o.id=a.oss_file_id AND o.source_id=a.user_id AND o.source_type='agent_input'
		WHERE a.user_id=? AND a.conversation_id=? AND a.run_id<=? AND a.file_kind='pdf'
		AND a.parse_status='ready' AND a.deleted_at IS NULL AND a.attachment_no IN (`+markers+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		sources[id] = true
	}
	return sources, rows.Err()
}
