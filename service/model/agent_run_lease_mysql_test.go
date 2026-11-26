package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func agentRunFixtureClaim(t *testing.T, m *AgentRunModel) *AgentRunClaim {
	t.Helper()
	claim, err := m.Claim(context.Background(), 90*time.Second)
	if err != nil || claim == nil {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	return claim
}

func agentRunFixtureCheckpoint(t *testing.T, m *AgentRunModel, claim *AgentRunClaim, cp AgentRunCheckpoint) *AgentRunRecord {
	t.Helper()
	r, err := m.Checkpoint(context.Background(), claim.Run.ID, claim.Run.LeaseOwner, cp)
	if err != nil {
		t.Fatalf("checkpoint %s: %v", cp.Status, err)
	}
	return r
}

func TestAgentRunMySQLClaimSkipsLocksAndFencesExpiredWorkers(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	ctx := context.Background()
	first := agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
	second := agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
	blocked, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocked.Rollback()
	var locked int64
	if err := blocked.QueryRow("SELECT id FROM agent_runs WHERE id=? FOR UPDATE", first.Run.ID).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	short, done := context.WithTimeout(ctx, 2*time.Second)
	claim, err := m.Claim(short, 90*time.Second)
	done()
	if err != nil || claim == nil || claim.Run.ID != second.Run.ID || claim.Run.LeaseOwner == "" || claim.Run.Status != AgentRunStatusQueued || claim.Run.AttemptCount != 1 {
		t.Fatalf("SKIP LOCKED failed: %+v %v", claim, err)
	}
	if err := blocked.Rollback(); err != nil {
		t.Fatal(err)
	}
	var leaseMillis int64
	if err := db.QueryRow("SELECT TIMESTAMPDIFF(MICROSECOND,CURRENT_TIMESTAMP(3),lease_until) DIV 1000 FROM agent_runs WHERE id=?", claim.Run.ID).Scan(&leaseMillis); err != nil {
		t.Fatal(err)
	}
	if leaseMillis < 85000 || leaseMillis > 90000 {
		t.Fatalf("unexpected DB lease duration %dms", leaseMillis)
	}
	start := make(chan struct{})
	claims := make(chan *AgentRunClaim, 8)
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; c, err := m.Claim(ctx, 90*time.Second); claims <- c; errs <- err }()
	}
	close(start)
	wg.Wait()
	close(claims)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	count := 0
	for c := range claims {
		if c != nil {
			count++
			if c.Run.ID != first.Run.ID || c.Run.LeaseOwner == claim.Run.LeaseOwner {
				t.Fatalf("duplicate claim: %+v", c)
			}
		}
	}
	if count != 1 {
		t.Fatalf("concurrent claims acquired %d times", count)
	}
	if requested, err := m.Renew(ctx, claim.Run.ID, claim.Run.LeaseOwner, 90*time.Second); err != nil || requested {
		t.Fatalf("fresh heartbeat falsely reported cancellation: %v %v", requested, err)
	}
	if _, err := m.Renew(ctx, claim.Run.ID, "other-owner", 90*time.Second); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("foreign heartbeat: %v", err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET lease_until=CURRENT_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=?", claim.Run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Renew(ctx, claim.Run.ID, claim.Run.LeaseOwner, 90*time.Second); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("expired lease resurrected: %v", err)
	}
	if _, err := m.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusValidating}); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("expired checkpoint: %v", err)
	}
	recovered := agentRunFixtureClaim(t, m)
	if recovered.Run.ID != claim.Run.ID || recovered.Run.LeaseOwner == claim.Run.LeaseOwner || recovered.Run.AttemptCount != 2 {
		t.Fatalf("recovery did not fence: %+v", recovered.Run)
	}
	if _, err := m.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusValidating, MessageDelta: "stale"}); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("old worker overwrote new owner: %v", err)
	}
	agentRunFixtureCheckpoint(t, m, recovered, AgentRunCheckpoint{Status: AgentRunStatusValidating})
	waiting := agentRunFixtureCheckpoint(t, m, recovered, AgentRunCheckpoint{Status: AgentRunStatusRetryWaiting, Stage: "validating", Release: true, RetryAfter: 2 * time.Second, ContextCiphertext: "saved-retry-budget-unchanged"})
	if waiting.Run.LeaseOwner != "" || waiting.Run.LeaseUntil != nil || waiting.Run.NextRetryAt == nil {
		t.Fatal("retry did not release and schedule")
	}
	if c, err := m.Claim(ctx, 90*time.Second); err != nil || c != nil {
		t.Fatalf("retry claimed early: %+v %v", c, err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET next_retry_at=CURRENT_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=?", claim.Run.ID); err != nil {
		t.Fatal(err)
	}
	next := agentRunFixtureClaim(t, m)
	if next.Run.AttemptCount != 3 || next.Run.ContextCiphertext != "saved-retry-budget-unchanged" || next.Run.LeaseOwner == recovered.Run.LeaseOwner {
		t.Fatal("claim altered durable retry budget or reused token")
	}
}

func TestAgentRunMySQLCheckpointAtomicEventsAndCancellation(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	ctx := context.Background()
	r := agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
	claim := agentRunFixtureClaim(t, m)
	if _, err := m.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusCompleted}); !errors.Is(err, ErrAgentRunConflict) {
		t.Fatalf("skipped state machine: %v", err)
	}
	agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusValidating})
	agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusPreparingFiles, Step: &AgentRunStep{StepCode: "read_files", Status: "running", Progress: 10}})
	agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusUnderstanding, Step: &AgentRunStep{StepCode: "read_files", Status: "completed"}, MessageDelta: "你好"})
	beforeEvents := agentRunTestCount(t, db, "agent_run_events")
	if _, err := db.Exec("CREATE TRIGGER reject_agent_event BEFORE INSERT ON agent_run_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture event failure'"); err != nil {
		t.Fatal(err)
	}
	text := "你好 新内容"
	cp := AgentRunCheckpoint{Status: AgentRunStatusFinalizing, Stage: "finalize_result", VisibleText: &text, MessageDelta: " 新内容", ContextCiphertext: "new-checkpoint", Step: &AgentRunStep{StepCode: "understand_requirements", Status: "completed"}}
	if _, err := m.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, cp); err == nil {
		t.Fatal("event insertion failure accepted")
	}
	stored, err := m.Find(ctx, 1, r.Run.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	var visible, stepStatus string
	if err := db.QueryRow("SELECT content_text FROM agent_messages WHERE run_id=? AND role='assistant'", r.Run.ID).Scan(&visible); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT status FROM agent_run_steps WHERE run_id=? AND step_code='understand_requirements'", r.Run.ID).Scan(&stepStatus); err != nil {
		t.Fatal(err)
	}
	if stored.Run.Status != AgentRunStatusUnderstanding || stored.Run.ContextCiphertext != r.Run.ContextCiphertext || visible != "你好" || stepStatus != "pending" || agentRunTestCount(t, db, "agent_run_events") != beforeEvents {
		t.Fatal("failed event did not roll back snapshot/text/step")
	}
	if _, err := db.Exec("DROP TRIGGER reject_agent_event"); err != nil {
		t.Fatal(err)
	}
	agentRunFixtureCheckpoint(t, m, claim, cp)
	oversized := strings.Repeat("a", (256<<10)+1)
	if _, err := m.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusFinalizing, VisibleText: &oversized}); !errors.Is(err, ErrAgentRunInvalid) {
		t.Fatalf("visible output bound: %v", err)
	}
	wrong := "snapshot disagrees"
	if _, err := m.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusFinalizing, VisibleText: &wrong, MessageDelta: "delta"}); !errors.Is(err, ErrAgentRunInvalid) {
		t.Fatalf("inconsistent delta: %v", err)
	}
	if _, err := m.Cancel(ctx, 2, r.Run.TaskNo); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("foreign cancel: %v", err)
	}
	cancelled, err := m.Cancel(ctx, 1, r.Run.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Run.Status != AgentRunStatusCancelRequested || !cancelled.Run.CancelRequested || cancelled.Run.LeaseOwner != claim.Run.LeaseOwner || cancelled.Run.ContextCiphertext == "" || cancelled.Run.CompletedAt != nil {
		t.Fatal("running request was prematurely cancelled")
	}
	if requested, err := m.Renew(ctx, claim.Run.ID, claim.Run.LeaseOwner, 90*time.Second); err != nil || !requested {
		t.Fatalf("heartbeat did not deliver cancellation: %v %v", requested, err)
	}
	kept := agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusFinalizing, ContextCiphertext: "inflight-result-after-cancel"})
	if kept.Run.Status != AgentRunStatusCancelRequested {
		t.Fatal("checkpoint erased cancellation")
	}
	callID := "run-tool-" + r.Run.TaskNo
	child := AgentRunStep{StepCode: "generate_image_1", StepName: "生成效果图", StepOrder: 100, Status: "running", ToolName: "generate_image", ToolCallID: &callID, ChildTaskNo: "child_task_fixture"}
	waiting := agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusWaitingChildTask, Step: &child})
	if waiting.Run.Status != AgentRunStatusWaitingChildTask || !waiting.Run.CancelRequested {
		t.Fatal("child cancellation lost its pending status")
	}
	if _, err := m.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusCancelled}); !errors.Is(err, ErrAgentRunConflict) {
		t.Fatalf("cancelled before child resolved: %v", err)
	}
	child.Status = "skipped"
	ended := agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusCancelled, Step: &child})
	if ended.Run.ContextCiphertext != "" || ended.Run.LeaseOwner != "" || ended.Run.LeaseUntil != nil || ended.Run.NextRetryAt != nil || ended.Run.CompletedAt == nil || ended.Run.Status != AgentRunStatusCancelled {
		t.Fatal("terminal state retained execution lease/context")
	}
	count := agentRunTestCount(t, db, "agent_run_events")
	if _, err := m.Cancel(ctx, 1, r.Run.TaskNo); err != nil {
		t.Fatal(err)
	}
	if agentRunTestCount(t, db, "agent_run_events") != count {
		t.Fatal("terminal cancel replay appended events")
	}
	if _, err := m.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusCancelled}); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("terminal Run accepted stale writes: %v", err)
	}
	if _, err := m.Renew(ctx, claim.Run.ID, claim.Run.LeaseOwner, 90*time.Second); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("terminal Run accepted a heartbeat: %v", err)
	}
	rows, err := db.Query("SELECT event_seq,event_type,payload_json FROM agent_run_events WHERE run_id=? ORDER BY event_seq", r.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seq := uint64(0)
	lastType := ""
	replay := ""
	for rows.Next() {
		var got uint64
		var kind, payload string
		if err := rows.Scan(&got, &kind, &payload); err != nil {
			t.Fatal(err)
		}
		seq++
		if got != seq || !json.Valid([]byte(payload)) {
			t.Fatal("nonmonotonic or malformed event")
		}
		if strings.Contains(payload, "test-sealed:") || strings.Contains(payload, "inflight-result-after-cancel") || strings.Contains(payload, claim.Run.LeaseOwner) {
			t.Fatal("execution context leaked to events")
		}
		if kind == "message.delta" {
			var delta struct {
				Delta string `json:"delta"`
			}
			if err := json.Unmarshal([]byte(payload), &delta); err != nil {
				t.Fatal(err)
			}
			replay += delta.Delta
		}
		lastType = kind
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if lastType != "run.cancelled" || replay != text {
		t.Fatalf("event replay diverged: type=%s text=%q", lastType, replay)
	}
	if replayed, err := m.ByIdempotency(ctx, 1, r.Run.IdempotencyKey); err != nil || replayed.Request.RequestDigest != r.Request.RequestDigest || replayed.Run.ContextCiphertext != "" {
		t.Fatalf("terminal request metadata lost: %+v %v", replayed, err)
	}
}

func TestAgentRunMySQLConcurrentCheckpointSequenceAndCompletedCleanup(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	ctx := context.Background()
	r := agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
	claim := agentRunFixtureClaim(t, m)
	for _, status := range []string{AgentRunStatusValidating, AgentRunStatusPreparingFiles, AgentRunStatusUnderstanding} {
		agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: status})
	}
	start := make(chan struct{})
	errs := make(chan error, 20)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := m.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusUnderstanding, MessageDelta: fmt.Sprintf("[%02d]", i)})
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var visible string
	if err := db.QueryRow("SELECT content_text FROM agent_messages WHERE run_id=? AND role='assistant'", r.Run.ID).Scan(&visible); err != nil {
		t.Fatal(err)
	}
	if len(visible) != 80 {
		t.Fatalf("lost concurrent output: %q", visible)
	}
	agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusFinalizing, Step: &AgentRunStep{StepCode: "finalize_result", Status: "running"}})
	// A maximum-sized final answer is split into bounded, ordered delta events.
	delta := strings.Repeat("<", (256<<10)-len(visible))
	whole := visible + delta
	completed := agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusCompleted, VisibleText: &whole, MessageDelta: delta, Step: &AgentRunStep{StepCode: "finalize_result", Status: "completed"}})
	if completed.Run.LeaseOwner != "" || completed.Run.ContextCiphertext != "" || completed.Run.CompletedAt == nil {
		t.Fatal("completion retained recoverable context")
	}
	rows, err := db.Query("SELECT event_seq,event_type,payload_json FROM agent_run_events WHERE run_id=? ORDER BY event_seq", r.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var last uint64
	var replay strings.Builder
	lastType := ""
	for rows.Next() {
		var seq uint64
		var kind, payload string
		if err := rows.Scan(&seq, &kind, &payload); err != nil {
			t.Fatal(err)
		}
		if seq != last+1 || len(payload) > 32<<10 {
			t.Fatalf("event sequence/payload bound %d %d", seq, len(payload))
		}
		last = seq
		lastType = kind
		if kind == "message.delta" {
			var p struct {
				Delta string `json:"delta"`
			}
			if err := json.Unmarshal([]byte(payload), &p); err != nil {
				t.Fatal(err)
			}
			replay.WriteString(p.Delta)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if replay.String() != whole || lastType != "run.completed" {
		t.Fatal("SSE replay does not equal final message")
	}
}

func TestAgentRunMySQLCancellationBeforeClaimAndAfterRetry(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	ctx := context.Background()
	r := agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
	ended, err := m.Cancel(ctx, 1, r.Run.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	if ended.Run.Status != AgentRunStatusCancelled || ended.Run.AttemptCount != 0 || ended.Run.ContextCiphertext != "" || ended.Run.CompletedAt == nil {
		t.Fatal("unclaimed queue entry did not cancel immediately")
	}
	if c, err := m.Claim(ctx, 90*time.Second); err != nil || c != nil {
		t.Fatalf("cancelled queue entry claimed: %+v %v", c, err)
	}
	r = agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
	claim := agentRunFixtureClaim(t, m)
	agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusValidating})
	agentRunFixtureCheckpoint(t, m, claim, AgentRunCheckpoint{Status: AgentRunStatusRetryWaiting, Release: true, RetryAfter: time.Hour})
	pending, err := m.Cancel(ctx, 1, r.Run.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	if pending.Run.Status != AgentRunStatusCancelRequested || pending.Run.NextRetryAt != nil || pending.Run.ContextCiphertext == "" {
		t.Fatal("cancellation did not wake scheduled recovery")
	}
	resumed := agentRunFixtureClaim(t, m)
	if resumed.Run.LeaseOwner == claim.Run.LeaseOwner || !resumed.Run.CancelRequested {
		t.Fatal("cancel recovery did not fence")
	}
	agentRunFixtureCheckpoint(t, m, resumed, AgentRunCheckpoint{Status: AgentRunStatusCancelled})
}

func TestAgentRunMySQLRenewCannotReviveLeaseAfterWaitingForLock(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
	claim, err := m.Claim(ctx, 2*time.Second)
	if err != nil || claim == nil {
		t.Fatalf("short lease: %+v %v", claim, err)
	}
	blocker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	var id int64
	if err := blocker.QueryRowContext(ctx, "SELECT id FROM agent_runs WHERE id=? FOR UPDATE", claim.Run.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := m.Renew(ctx, claim.Run.ID, claim.Run.LeaseOwner, 90*time.Second)
		result <- err
	}()
	// Observe the actual InnoDB wait, so this test cannot accidentally pass by
	// starting Renew only after expiry. This fixture uses a disposable root DSN.
	for {
		var waiting bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM performance_schema.data_lock_waits w
			JOIN performance_schema.data_locks l ON l.ENGINE_LOCK_ID=w.BLOCKING_ENGINE_LOCK_ID
			WHERE l.OBJECT_SCHEMA=DATABASE() AND l.OBJECT_NAME='agent_runs')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("heartbeat did not wait for the row lock: %v", err)
		case <-ctx.Done():
			t.Fatal("did not observe the fixture lock wait")
		case <-time.After(10 * time.Millisecond):
		}
	}
	var remaining int64
	if err := db.QueryRowContext(ctx, "SELECT TIMESTAMPDIFF(MICROSECOND,CURRENT_TIMESTAMP(3),lease_until) FROM agent_runs WHERE id=?", claim.Run.ID).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining <= 0 {
		t.Fatal("fixture did not start the blocked heartbeat before expiry")
	}
	select {
	case <-time.After(time.Duration(remaining)*time.Microsecond + 30*time.Millisecond):
	case <-ctx.Done():
		t.Fatal("fixture timeout before lease expiry")
	}
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, ErrAgentRunLeaseLost) {
			t.Fatalf("blocked heartbeat revived an expired lease: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("heartbeat failed to return after releasing the lock")
	}
	var expired bool
	if err := db.QueryRowContext(ctx, "SELECT lease_until<=CURRENT_TIMESTAMP(3) FROM agent_runs WHERE id=?", claim.Run.ID).Scan(&expired); err != nil || !expired {
		t.Fatalf("expired lease was extended: %v %v", expired, err)
	}
}
