package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

// Each scenario starts at the last checkpoint of a real leased, isolated run.
func TestAgentRunMySQLAutoBatchHandoff(t *testing.T) {
	for _, mode := range []string{"success", "quota", "unknown", "wrong parent", "changed plan", "cancelled", "seal failure", "blocked", "merged"} {
		t.Run(mode, func(t *testing.T) {
			db := agentTaskTestDB(t)
			if _, err := db.Exec("ALTER TABLE users ADD status VARCHAR(20) DEFAULT 'active', ADD merge_status VARCHAR(20) DEFAULT 'normal', ADD user_type VARCHAR(20) DEFAULT 'miniprogram'"); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			runs := NewAgentRunModel(db)
			current := agentRunFixtureCreate(t, runs, agentRunFixtureSpec(1))
			parent := current.Run.ID
			claim := agentRunFixtureClaim(t, runs)
			for _, s := range []string{AgentRunStatusValidating, AgentRunStatusPreparingFiles, AgentRunStatusUnderstanding, AgentRunStatusFinalizing} {
				agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: s})
			}
			if _, err := db.Exec("INSERT INTO agent_tasks(conversation_id,user_id,goal_json) VALUES(?,1,'{}')", current.Run.ConversationID); err != nil {
				t.Fatal(err)
			}
			for _, statement := range agentMigrationFileStatements(t, "agent_run_subscriptions_v1_up.sql") {
				if _, err := db.Exec(statement); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Exec("INSERT INTO agent_run_subscriptions(run_id,user_id,binding_hash) VALUES(?,1,REPEAT('q',32))", parent); err != nil {
				t.Fatal(err)
			}
			next := agentRunFixtureSpec(1)
			next.Run.ParentRunID = &parent
			next.Run.IdempotencyKey = "auto_batch_" + current.Run.TaskNo
			next.Request.RequestedConversationNo = current.ConversationNo
			intent := AgentIntentRecord{Version: 1, Decision: "execute", Message: "继续整套出图", Plan: AgentIntentPlan{Domain: "architecture", Workflow: "design_document", Scope: "all", Action: "generate", Target: "整套方案", ExpectedOutput: "pdf", AttachmentIDs: []string{}, MissingInputs: []string{}, Constraints: []string{}}}
			next.PrepareDesignBatch = func(prev, id int64, raw []byte) ([]byte, *AgentIntentRecord, error) {
				if prev != parent || id <= parent || string(raw) != "{}" {
					t.Fatalf("bad locked plan %d/%d %s", prev, id, raw)
				}
				if mode == "changed plan" {
					return nil, nil, ErrAgentRunConflict
				}
				return []byte(fmt.Sprintf("{\"last_run\":%d}", id)), &intent, nil
			}
			cp := AgentRunCheckpoint{Status: AgentRunStatusCompleted, DesignReceipt: json.RawMessage(`{"design_version":1}`), NextBatch: &AgentNextBatch{Spec: next, Seal: agentRunFixtureSeal}}
			switch mode {
			case "blocked", "merged":
				stmt := "UPDATE users SET status='banned' WHERE id=1"
				if mode == "merged" {
					stmt = "UPDATE users SET merge_status='merged_source' WHERE id=1"
				}
				if _, err := db.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			case "wrong parent":
				wrong := parent + 1
				cp.NextBatch.Spec.Run.ParentRunID = &wrong
			case "quota":
				cp.NextBatch.Spec.MaxRunsPerUserDay = 1
			case "unknown":
				u := reconcileUsageFixture(t, parent, 1)
				u.RequestStatus = "usage_unknown"
				u.ErrorCode = "stream_interrupted"
				u.InputTokens, u.CachedInputTokens, u.OutputTokens, u.EstimatedCostMicroUSD = 0, 0, 0, 0
				if err := NewAgentUsageModel(db).Record(ctx, u); err != nil {
					t.Fatal(err)
				}
			case "cancelled":
				if _, err := runs.Cancel(ctx, 1, current.Run.TaskNo); err != nil {
					t.Fatal(err)
				}
			case "seal failure":
				cp.NextBatch.Seal = func(AgentRunSeed) (string, error) { return "", errors.New("seal failed") }
			}
			_, err := runs.Checkpoint(ctx, parent, claim.Run.LeaseOwner, cp)
			var head, subscriber int64
			var state string
			if e := db.QueryRow("SELECT last_run_id FROM agent_conversations WHERE id=?", current.Run.ConversationID).Scan(&head); e != nil {
				t.Fatal(e)
			}
			if e := db.QueryRow("SELECT run_id FROM agent_run_subscriptions WHERE state='pending'").Scan(&subscriber); e != nil {
				t.Fatal(e)
			}
			if e := db.QueryRow("SELECT status FROM agent_runs WHERE id=?", parent).Scan(&state); e != nil {
				t.Fatal(e)
			}
			switch mode {
			case "success":
				if err != nil || state != "completed" || head == parent || subscriber != head {
					t.Fatalf("handoff: %v %s %d %d", err, state, head, subscriber)
				}
				child := agentRunFixtureClaim(t, runs)
				if child.Run.ID != head || child.Run.TaskNo != next.Run.TaskNo || child.Run.ParentRunID == nil || *child.Run.ParentRunID != parent {
					t.Fatal("bad child")
				}
				if _, err = runs.Checkpoint(ctx, parent, claim.Run.LeaseOwner, cp); !errors.Is(err, ErrAgentRunLeaseLost) {
					t.Fatal("stale worker replay", err)
				}
				if got, err := NewAgentQueryModel(db).OwnedRunSnapshot(ctx, 1, current.Run.TaskNo); err != nil || got.NextBatchTaskNo != child.Run.TaskNo {
					t.Fatalf("snapshot %v %v", got, err)
				}
				// A tap at the boundary still names the previous run. Keep the
				// requested receipt, but stop the active, server-created successor.
				for i := 0; i < 2; i++ {
					got, e := runs.Cancel(ctx, 1, current.Run.TaskNo)
					if e != nil || got.Run.TaskNo != current.Run.TaskNo {
						t.Fatal("stale cancellation receipt", e)
					}
				}
				if err := db.QueryRow("SELECT status FROM agent_runs WHERE id=?", head).Scan(&state); err != nil || state != AgentRunStatusCancelRequested {
					t.Fatalf("active automatic successor was not stopped: %q %v", state, err)
				}
			case "cancelled":
				if err != nil || state != AgentRunStatusCancelled || head != parent || subscriber != parent {
					t.Fatalf("cancel at handoff must suppress completion: %v %s %d", err, state, head)
				}
			case "wrong parent", "seal failure":
				if err == nil || state != "finalizing" || head != parent || subscriber != parent {
					t.Fatalf("failed to roll back: %v %s", err, state)
				}
			default:
				if err != nil || state != "completed" || head != parent || subscriber != parent {
					t.Fatalf("unsafe followup: %v %s %d", err, state, head)
				}
			}
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM agent_runs").Scan(&n); err != nil || n != map[bool]int{true: 2, false: 1}[mode == "success"] {
				t.Fatalf("rows %d %v", n, err)
			}
		})
	}
}

func TestAgentRunMySQLAutoBatchResumeStopsAtManualBoundary(t *testing.T) {
	ctx := context.Background()
	db := agentTaskTestDB(t)
	runs := NewAgentRunModel(db)
	first := agentRunFixtureCreate(t, runs, agentRunFixtureSpec(1))
	current := first
	for i := 0; i < 3; i++ {
		agentRunFixtureComplete(t, db, current.Run.ID)
		spec := agentRunFixtureSpec(1)
		spec.Request.RequestedConversationNo = first.ConversationNo
		child := agentRunFixtureCreate(t, runs, spec)
		if i < 2 {
			if _, err := db.Exec("UPDATE agent_runs SET parent_run_id=?,idempotency_key=? WHERE id=?", current.Run.ID, autoBatchPrefix+current.Run.TaskNo, child.Run.ID); err != nil {
				t.Fatal(err)
			}
		}
		if i == 2 {
			got, err := NewAgentQueryModel(db).OwnedRunSnapshot(ctx, 1, first.Run.TaskNo)
			if err != nil || got.NextBatchTaskNo != current.Run.TaskNo {
				t.Fatalf("resume must skip intermediate batches but stop before manual work: %v %v", got, err)
			}
			if _, err := runs.Cancel(ctx, 1, first.Run.TaskNo); err != nil {
				t.Fatal(err)
			}
			var status string
			if err := db.QueryRow("SELECT status FROM agent_runs WHERE id=?", child.Run.ID).Scan(&status); err != nil || status != AgentRunStatusQueued {
				t.Fatalf("unrelated manual job cancelled: %q %v", status, err)
			}
		}
		current = child
	}
}
