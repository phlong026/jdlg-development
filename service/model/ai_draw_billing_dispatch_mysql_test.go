package model

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAgentDrawMySQLDispatchCASAndUncertainNeverResends(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	task := agentDrawFixtureCreate(t, m, g, 2)
	var wg sync.WaitGroup
	results := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := m.BeginDispatch(ctx, task.TaskNo); results <- err }()
	}
	wg.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if !errors.Is(err, ErrAIDrawDispatchAlreadyStarted) {
			t.Fatal(err)
		}
	}
	if accepted != 1 {
		t.Fatalf("multiple dispatch winners: %d", accepted)
	}
	// A different worker's local preparation failed before it learned that the
	// winner was sent. That stale failure cannot refund or end the real work.
	stale, err := m.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "failed", PreDispatchFailure: true, ErrorCode: "reference_unavailable"})
	if err != nil || stale.Status != "processing" || stale.DispatchState != "request_sent" || stale.StonesUsed != 40 || !stale.Reused {
		t.Fatalf("stale local failure changed sent task: %+v %v", stale, err)
	}
	unknown, err := m.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "uncertain", ResultPayload: agentDrawManifest(t, task, 0, true), ErrorCode: "storage_incomplete"})
	if err != nil || unknown.DispatchState != "uncertain" || unknown.StonesUsed != 40 || unknown.RefundedStones != 0 || unknown.DispatchedAt == nil {
		t.Fatalf("uncertain lost billing/fence: %+v %v", unknown, err)
	}
	if _, err := m.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "uncertain", ErrorCode: "poll_unavailable"}); err != nil {
		t.Fatal(err)
	}
	unknown, err = m.GetByTaskNo(ctx, task.TaskNo)
	if err != nil || !strings.Contains(unknown.GetResultPayload(), "agent_storage") {
		t.Fatalf("unknown retry erased durable raw: %+v %v", unknown, err)
	}
	if _, err := m.BeginDispatch(ctx, task.TaskNo); !errors.Is(err, ErrAIDrawDispatchAlreadyStarted) {
		t.Fatalf("uncertain resent: %v", err)
	}
	if err := m.ReleaseUnsent(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	if n, err := m.RequeueUnsent(ctx, 10); err != nil || n != 0 {
		t.Fatalf("uncertain was recovered to pending: %d %v", n, err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET cancel_requested=1,status='cancel_requested' WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	cancelled, err := m.CancelPending(ctx, 1, task.TaskNo, &g)
	if err != nil || cancelled.DispatchState != "uncertain" || cancelled.Status != "processing" || agentDrawBalance(t, db, 1) != 960 {
		t.Fatalf("sent task was fake-cancelled: %+v %v", cancelled, err)
	}
	// Later reconciliation is allowed to publish actual complete images exactly
	// once, without repeating the external request or debit.
	done, err := m.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "success", GeneratedCount: 1, ResultPayload: agentDrawManifest(t, task, 1, false)})
	if err != nil || done.Status != "success" || done.DispatchState != "resolved" || done.RefundedStones != 20 || done.StonesUsed != 20 || agentDrawBalance(t, db, 1) != 980 {
		t.Fatalf("reconciled partial success: %+v %v", done, err)
	}
}

func TestAgentDrawMySQLCancelQueuedAndClaimRace(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	task := agentDrawFixtureCreate(t, m, g, 1)
	if _, err := m.CancelPending(ctx, 2, task.TaskNo, &g); !errors.Is(err, ErrAIDrawNotFound) {
		t.Fatalf("foreign cancel: %v", err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET cancel_requested=1,status='cancel_requested' WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	// Claim and cancellation lock the same task row. A claimed-but-unsent task
	// is still refundable, but no later dequeue may dispatch it.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); _, err := NewAITaskModel(db).ClaimPendingTasks(5); errs <- err }()
	go func() { defer wg.Done(); _, err := m.CancelPending(ctx, 1, task.TaskNo, &g); errs <- err }()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := m.GetOwned(ctx, 1, task.TaskNo)
	if err != nil || got.Status != "cancelled" || got.DispatchState != "resolved" || got.StonesUsed != 0 || got.RefundedStones != 20 || agentDrawBalance(t, db, 1) != 1000 {
		t.Fatalf("cancel/claim race: %+v %v", got, err)
	}
	if _, err := m.BeginDispatch(ctx, task.TaskNo); !errors.Is(err, ErrAIDrawCancelled) {
		t.Fatalf("cancelled child dispatched: %v", err)
	}
	if _, err := m.CancelPending(ctx, 1, task.TaskNo, &g); err != nil {
		t.Fatal(err)
	}
	if agentDrawCount(t, db, "stone_records") != 2 {
		t.Fatal("cancel refund repeated")
	}
}

func TestAgentDrawMySQLDequeueParentCancellationRefundsAtomically(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	task := agentDrawFixtureCreate(t, m, g, 1)
	if _, err := db.Exec("UPDATE agent_runs SET cancel_requested=1,status='cancelled',lease_owner='',lease_until=NULL WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	cancelled, err := m.BeginDispatch(ctx, task.TaskNo)
	if !errors.Is(err, ErrAIDrawCancelled) || cancelled == nil || cancelled.Status != "cancelled" || cancelled.StonesUsed != 0 || cancelled.DispatchState != "resolved" {
		t.Fatalf("dequeue cancellation did not settle: %+v %v", cancelled, err)
	}
	if agentDrawBalance(t, db, 1) != 1000 || agentDrawCount(t, db, "stone_records") != 2 {
		t.Fatal("dequeue cancellation refund was not atomic")
	}
}

func TestAgentDrawMySQLSettlementRollbackConcurrentRefundAndOverflow(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	task := agentDrawFixtureCreate(t, m, g, 3)
	if _, err := m.BeginDispatch(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TRIGGER reject_refund_ledger BEFORE INSERT ON stone_records FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture rejects refund'"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "failed"}); err == nil {
		t.Fatal("failed refund ledger accepted")
	}
	got, err := m.GetByTaskNo(ctx, task.TaskNo)
	if err != nil || got.Status != "processing" || got.DispatchState != "request_sent" || got.StonesUsed != 60 || agentDrawBalance(t, db, 1) != 940 {
		t.Fatalf("failed refund transaction partially committed: %+v %v", got, err)
	}
	if _, err := db.Exec("DROP TRIGGER reject_refund_ledger"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE users SET stones=? WHERE id=1", int64(math.MaxInt64)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "failed"}); !errors.Is(err, ErrAIDrawConflict) {
		t.Fatalf("refund balance overflow accepted: %v", err)
	}
	if _, err := db.Exec("UPDATE users SET stones=940 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 15)
	for i := 0; i < 15; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := m.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "failed"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err = m.GetByTaskNo(ctx, task.TaskNo)
	if err != nil || got.Status != "failed" || got.StonesUsed != 0 || got.RefundedStones != 60 || agentDrawBalance(t, db, 1) != 1000 || agentDrawCount(t, db, "stone_records") != 2 {
		t.Fatalf("duplicate callback repeated refund: %+v %v", got, err)
	}
}

func TestAgentDrawMySQLRecoveryRequeuesOnlyKnownUnsent(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	a := agentDrawFixtureCreate(t, m, g, 1)
	b := agentDrawFixtureCreate(t, m, agentDrawFixtureStep(t, db, g, 2), 1)
	c := agentDrawFixtureCreate(t, m, agentDrawFixtureStep(t, db, g, 3), 1)
	if _, err := NewAITaskModel(db).ClaimPendingTasks(10); err != nil {
		t.Fatal(err)
	}
	if _, err := m.BeginDispatch(ctx, c.TaskNo); err != nil {
		t.Fatal(err)
	}
	if err := m.ReleaseUnsent(ctx, a.TaskNo); err != nil {
		t.Fatal(err)
	}
	if err := m.ReleaseUnsent(ctx, c.TaskNo); err != nil {
		t.Fatal(err)
	}
	bNow, _ := m.GetByTaskNo(ctx, b.TaskNo)
	cNow, _ := m.GetByTaskNo(ctx, c.TaskNo)
	if bNow.Status != "processing" || cNow.DispatchState != "request_sent" {
		t.Fatal("single rejected submission reset other queued/sent work")
	}
	if n, err := m.RequeueUnsent(ctx, 1); err != nil || n != 1 {
		t.Fatalf("bounded recovery: %d %v", n, err)
	}
	if n, err := m.RequeueUnsent(ctx, 100); err != nil || n != 0 {
		t.Fatalf("recovery included sent work: %d %v", n, err)
	}
	legacy := agentDrawFixtureLegacy(t, m, 1, "ai_draw_single")
	if _, err := m.BeginDispatch(ctx, legacy.TaskNo); err != nil {
		t.Fatal(err)
	}
	unknown, err := m.Settle(ctx, AIDrawSettlement{TaskNo: legacy.TaskNo, Status: "uncertain", ErrorCode: "provider_outcome_unknown"})
	if err != nil || unknown.Status != "running" {
		t.Fatalf("legacy uncertainty lost dispatch fence: %+v %v", unknown, err)
	}
	if err := m.ReleaseUnsent(ctx, legacy.TaskNo); err != nil {
		t.Fatal(err)
	}
	if _, err := m.BeginDispatch(ctx, legacy.TaskNo); !errors.Is(err, ErrAIDrawDispatchAlreadyStarted) {
		t.Fatalf("legacy unknown resent: %v", err)
	}
}

func TestAgentDrawMySQLCreateFenceAfterWalletLockWaitAndLedgerWrite(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	g := agentDrawFixtureGuard(t, db, 1)
	block, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer block.Rollback()
	if _, err := block.ExecContext(ctx, "UPDATE users SET stones=stones WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE agent_runs SET lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 150000 MICROSECOND WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := m.Create(ctx, agentDrawFixtureInput(g), agentDrawFreeze(1)); result <- err }()
	// The lease is measured on the database, so wait for actual DB expiry rather
	// than relying on the caller's local clock for the assertion.
	for {
		var expired bool
		if err := db.QueryRowContext(ctx, "SELECT lease_until<=CURRENT_TIMESTAMP(3) FROM agent_runs WHERE id=?", g.RunID).Scan(&expired); err != nil {
			t.Fatal(err)
		}
		if expired {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := block.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("lock wait revived expired lease: %v", err)
	}
	if agentDrawBalance(t, db, 1) != 1000 || agentDrawCount(t, db, "ai_tasks") != 0 {
		t.Fatal("stale lease charged")
	}
	// A long transactional ledger insertion must also be fenced immediately
	// before commit. The trigger is only a deterministic disposable fixture.
	if _, err := db.ExecContext(ctx, "UPDATE agent_runs SET lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 100000 MICROSECOND WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TRIGGER slow_draw_order BEFORE INSERT ON user_orders FOR EACH ROW SET @agent_draw_fixture_sleep=SLEEP(0.2)"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, agentDrawFixtureInput(g), agentDrawFreeze(1)); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("ledger wait outlived lease: %v", err)
	}
	for _, table := range []string{"ai_tasks", "stone_records", "user_orders"} {
		if agentDrawCount(t, db, table) != 0 {
			t.Fatalf("post-lease commit left %s", table)
		}
	}
}

func TestAgentDrawMySQLSuccessRequiresOwnedCompletePreview(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	task := agentDrawFixtureCreate(t, m, g, 1)
	if _, err := m.BeginDispatch(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]json.RawMessage{
		"missing":  json.RawMessage(`{"images":["https://example.invalid/public.png"]}`),
		"raw_only": agentDrawManifest(t, task, 0, true),
		"foreign":  json.RawMessage(strings.ReplaceAll(string(agentDrawManifest(t, task, 1, false)), "/results/1/", "/results/2/")),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := m.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "success", GeneratedCount: 1, ResultPayload: raw}); !errors.Is(err, ErrAIDrawInvalid) {
				t.Fatalf("invalid success accepted: %v", err)
			}
		})
	}
	if agentDrawBalance(t, db, 1) != 980 || agentDrawCount(t, db, "stone_records") != 1 {
		t.Fatal("invalid manifest changed billing")
	}
}

func TestAgentDrawMySQLMalformedLegacyCanFailAndRefundOnce(t *testing.T) {
	db := agentDrawTestDB(t, false)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	task := agentDrawFixtureLegacy(t, m, 2, "ai_draw_multi")
	if _, err := db.Exec("UPDATE ai_tasks SET request_payload='{broken',status='processing' WHERE id=?", task.ID); err != nil {
		t.Fatal(err)
	}
	got, err := m.GetByTaskNo(ctx, task.TaskNo)
	if err != nil || got.StonesUsed != 40 {
		t.Fatalf("malformed old task cannot reach failure handler: %+v %v", got, err)
	}
	for i := 0; i < 2; i++ {
		got, err = m.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "failed", PreDispatchFailure: true, ErrorCode: "invalid_payload"})
		if err != nil || got.Status != "failed" || got.StonesUsed != 0 {
			t.Fatalf("bad JSON failed settlement: %+v %v", got, err)
		}
	}
	if agentDrawBalance(t, db, 1) != 1000 || agentDrawCount(t, db, "stone_records") != 2 {
		t.Fatal("bad legacy payload refund was lost/duplicated")
	}
}

func TestAgentDrawMySQLCancelFenceAfterRefundLedgerWait(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	g := agentDrawFixtureGuard(t, db, 1)
	task := agentDrawFixtureCreate(t, m, g, 1)
	if _, err := db.ExecContext(ctx, "CREATE TRIGGER slow_draw_refund BEFORE INSERT ON stone_records FOR EACH ROW SET @agent_draw_refund_sleep=SLEEP(0.2)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE agent_runs SET cancel_requested=1,status='cancel_requested',lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 100000 MICROSECOND WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CancelPending(ctx, 1, task.TaskNo, &g); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("cancel committed after its lease expired in refund ledger: %v", err)
	}
	got, err := m.GetOwned(ctx, 1, task.TaskNo)
	if err != nil || got.Status != "pending" || got.DispatchState != "queued" || got.StonesUsed != 20 || got.RefundedStones != 0 || agentDrawBalance(t, db, 1) != 980 || agentDrawCount(t, db, "stone_records") != 1 {
		t.Fatalf("late cancel partially committed: %+v %v", got, err)
	}
	if _, err := db.ExecContext(ctx, "DROP TRIGGER slow_draw_refund"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE agent_runs SET lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 90 SECOND WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	got, err = m.CancelPending(ctx, 1, task.TaskNo, &g)
	if err != nil || got.Status != "cancelled" || agentDrawBalance(t, db, 1) != 1000 || agentDrawCount(t, db, "stone_records") != 2 {
		t.Fatalf("fresh cancel could not recover: %+v %v", got, err)
	}
}
