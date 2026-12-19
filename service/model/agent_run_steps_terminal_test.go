package model

import (
	"context"
	"errors"
	"testing"
)

func TestAgentRunMySQLCloseUnfinishedStepsOnCancel(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	ctx := context.Background()
	for _, queued := range []bool{true, false} {
		r := agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
		var claim *AgentRunClaim
		if !queued {
			claim = agentRunFixtureClaim(t, m)
			agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusValidating, Stage: "read_files", Step: &AgentRunStep{StepCode: "read_files", Status: "running"}})
		}
		if _, err := m.Cancel(ctx, 1, r.Run.TaskNo); err != nil {
			t.Fatal(err)
		}
		if !queued {
			agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusCancelled, Stage: "read_files", Step: &AgentRunStep{StepCode: "read_files", Status: "skipped"}})
		}
		if _, err := m.Cancel(ctx, 1, r.Run.TaskNo); err != nil {
			t.Fatal(err)
		}
		var ended, events int
		if err := db.QueryRow("SELECT COUNT(*) FROM agent_run_steps WHERE run_id=? AND status='skipped' AND completed_at IS NOT NULL", r.Run.ID).Scan(&ended); err != nil || ended != 3 {
			t.Errorf("queued=%v closed=%d err=%v", queued, ended, err)
		}
		if err := db.QueryRow(`SELECT COUNT(*) FROM agent_run_events WHERE run_id=? AND event_type='step.updated' AND payload_json->>'$.status'='skipped'`, r.Run.ID).Scan(&events); err != nil || events != 3 {
			t.Errorf("queued=%v events=%d err=%v", queued, events, err)
		}
	}
}

func TestAgentRunMySQLOnlyDecisionCanFinalizeBeforeAnotherTool(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
	claim := agentRunFixtureClaim(t, m)
	for _, status := range []string{AgentRunStatusValidating, AgentRunStatusPreparingFiles, AgentRunStatusUnderstanding, AgentRunStatusWaitingTool} {
		agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: status, Stage: "read_document_1"})
	}
	if _, err := m.Checkpoint(context.Background(), claim.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusFinalizing, Stage: "finalize_result"}); !errors.Is(err, ErrAgentRunConflict) {
		t.Fatalf("allowed bypass of a selected tool: %v", err)
	}
	agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusExecutingTool, Stage: "read_document_1"})
	agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusWaitingTool, Stage: "plan_next_step"})
	agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusFinalizing, Stage: "finalize_result"})
}
