package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func reconcileUsageFixture(t *testing.T, runID int64, seq uint32) *AgentModelUsage {
	t.Helper()
	u := agentUsageFixture(t, runID, seq)
	u.ProviderCode = "provider_test"
	return u
}

func reconcileRunNumber(t *testing.T, db *sql.DB, id int64) string {
	t.Helper()
	var no string
	if err := db.QueryRow("SELECT task_no FROM agent_runs WHERE id=?", id).Scan(&no); err != nil {
		t.Fatal(err)
	}
	return no
}

func reconcileInspectRun(t *testing.T, db *sql.DB, id int64) AgentReconcileRun {
	t.Helper()
	page, err := NewAgentReconcileModel(db).Inspect(context.Background(), AgentReconcileOptions{TaskNo: reconcileRunNumber(t, db, id)})
	if err != nil || len(page.Runs) != 1 {
		t.Fatalf("inspect: %+v %v", page, err)
	}
	if page.ObservedAt.Location() != time.UTC || time.Since(page.ObservedAt) < -time.Second || time.Since(page.ObservedAt) > time.Minute {
		t.Fatal("observed_at is not the database UTC wall clock")
	}
	return page.Runs[0]
}

func reconcileHasIssue(issues []string, want string) bool {
	for _, issue := range issues {
		if issue == want {
			return true
		}
	}
	return false
}

func TestAgentReconcileMySQLKnownCostsPartialDrawAndNoWrites(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	store := NewAIDrawStore(db)
	guard := agentDrawFixtureGuard(t, db, 1)
	task := agentDrawFixtureCreate(t, store, guard, 3)
	usage := NewAgentUsageModel(db)
	for _, seq := range []uint32{1, 3} { // a local, unsent request can legitimately leave a sequence gap
		u := reconcileUsageFixture(t, guard.RunID, seq)
		if seq == 3 {
			u.RequestStatus = "failed"
			u.ErrorCode = "provider_failed"
		}
		if err := usage.Record(ctx, u); err != nil {
			t.Fatal(err)
		}
		if err := usage.Record(ctx, u); err != nil {
			t.Fatal(err)
		} // immutable identical replay
	}
	if _, err := store.BeginDispatch(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	settlement := AIDrawSettlement{TaskNo: task.TaskNo, Status: "success", GeneratedCount: 2, APICost: 77, ResultPayload: agentDrawManifest(t, task, 2, false)}
	if _, err := store.Settle(ctx, settlement); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Settle(ctx, settlement); err != nil {
		t.Fatal(err)
	} // duplicate callback
	agentRunFixtureComplete(t, db, guard.RunID)
	// Today's configuration, private content, and provider metadata must not
	// change a historical estimate or appear in this report.
	for _, statement := range []string{
		"UPDATE ai_pricing SET stones=12345",
		"UPDATE agent_runs SET context_ciphertext='cipher-secret',user_prompt='prompt-secret'",
		"UPDATE ai_tasks SET request_payload=JSON_SET(request_payload,'$.prompt','prompt-secret','$.api_key','credential-secret'),result_payload=JSON_SET(result_payload,'$.private_url','https://private.invalid/signed-secret')",
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	beforeBalance, beforeRecords, beforeOrders := agentDrawBalance(t, db, 1), agentDrawCount(t, db, "stone_records"), agentDrawCount(t, db, "user_orders")
	report := reconcileInspectRun(t, db, guard.RunID)
	if report.Usage.State != "recorded" || report.Usage.InputTokens != "2000" || report.Usage.CachedInputTokens != "800" || report.Usage.OutputTokens != "400" || report.Usage.RecordedCostMicroUSD != "8000" || report.Usage.RecomputedKnownCostMicroUSD != "8000" || len(report.Issues) != 0 || len(report.Usage.Requests) != 2 || len(report.Draws) != 1 {
		t.Fatalf("known costs: %+v", report)
	}
	draw := report.Draws[0]
	if len(draw.Issues) != 0 || draw.NeedsReconciliation || draw.SettlementState != "partial_success" || draw.ChargedStones != "60" || draw.RefundedStones != "20" || draw.NetStones != "40" || draw.ConsumeRecordCount != 1 || draw.RefundRecordCount != 1 || draw.OrderCount != 1 || draw.OriginalOrderStones != "-60" || draw.StoredAPICostFen == nil || *draw.StoredAPICostFen != "77" || draw.APICostCurrency != "CNY" || draw.APICostBasis != "stored_model_estimate_not_invoice" {
		t.Fatalf("partial drawing: %+v", draw)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"prompt-secret", "cipher-secret", "credential-secret", "private.invalid", "signed-secret", "ai_assets/", "provider_test", "gpt-test"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("report exposed private metadata %q", forbidden)
		}
	}
	if agentDrawBalance(t, db, 1) != beforeBalance || agentDrawCount(t, db, "stone_records") != beforeRecords || agentDrawCount(t, db, "user_orders") != beforeOrders {
		t.Fatal("inspection changed billing facts")
	}
	// An anomalous duplicate ledger entry and a changed order are reported;
	// this reader never tries to repair either side.
	if err := NewStoneRecordModel(db).Create(1, "task", 20, "fixture", "AI refund "+task.TaskNo); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE user_orders SET amount=amount+1 WHERE order_no=?", "AI"+task.TaskNo); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE agent_model_usage SET estimated_cost_microusd=estimated_cost_microusd+1 WHERE run_id=? AND request_seq=1", guard.RunID); err != nil {
		t.Fatal(err)
	}
	anomaly := reconcileInspectRun(t, db, guard.RunID)
	if !reconcileHasIssue(anomaly.Issues, "run_usage_cost_mismatch") || !reconcileHasIssue(anomaly.Usage.Requests[0].Issues, "usage_cost_mismatch") || !reconcileHasIssue(anomaly.Draws[0].Issues, "draw_refund_record_count_mismatch") || !reconcileHasIssue(anomaly.Draws[0].Issues, "draw_refund_ledger_mismatch") || !reconcileHasIssue(anomaly.Draws[0].Issues, "draw_order_amount_mismatch") {
		t.Fatalf("accounting anomalies not detected: %+v", anomaly)
	}
}

func TestAgentReconcileMySQLUnknownDispatchedCancellationAndQueuedRefund(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	store := NewAIDrawStore(db)
	guard := agentDrawFixtureGuard(t, db, 1)
	task := agentDrawFixtureCreate(t, store, guard, 1)
	u := reconcileUsageFixture(t, guard.RunID, 1)
	u.RequestStatus, u.ErrorCode = "usage_unknown", "stream_interrupted"
	u.InputTokens, u.CachedInputTokens, u.OutputTokens, u.EstimatedCostMicroUSD = 0, 0, 0, 0
	if err := NewAgentUsageModel(db).Record(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginDispatch(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET cancel_requested=1 WHERE id=?", guard.RunID); err != nil {
		t.Fatal(err)
	}
	sent := reconcileInspectRun(t, db, guard.RunID)
	if sent.Draws[0].SettlementState != "cancel_requested_in_flight" || !sent.Draws[0].NeedsReconciliation || sent.Draws[0].RefundedStones != "0" || sent.Draws[0].StoredAPICostFen != nil {
		t.Fatalf("sent cancellation treated as refund: %+v", sent)
	}
	if _, err := store.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "uncertain", ErrorCode: "storage_unavailable", ResultPayload: agentDrawManifest(t, task, 0, true)}); err != nil {
		t.Fatal(err)
	}
	report := reconcileInspectRun(t, db, guard.RunID)
	if report.Usage.State != "usage_unknown" || report.Usage.UnknownRequests != 1 || report.Usage.Requests[0].RecomputedKnownCostMicroUSD != nil || !report.Usage.InFlight || report.Draws[0].SettlementState != "cancel_requested_uncertain" || report.Draws[0].NetStones != "20" || report.Draws[0].RefundRecordCount != 0 || !report.Draws[0].NeedsReconciliation || len(report.Draws[0].Issues) != 0 {
		t.Fatalf("unknown was treated as free/failed: %+v", report)
	}
	if agentDrawBalance(t, db, 1) != 980 {
		t.Fatal("unknown inspection refunded an already-dispatched request")
	}
	guard2 := agentDrawFixtureGuard(t, db, 1)
	task2 := agentDrawFixtureCreate(t, store, guard2, 1)
	if _, err := store.CancelPending(ctx, 1, task2.TaskNo, &guard2); err != nil {
		t.Fatal(err)
	}
	refunded := reconcileInspectRun(t, db, guard2.RunID).Draws[0]
	if refunded.Status != "cancelled" || refunded.NetStones != "0" || refunded.RefundedStones != "20" || refunded.OriginalOrderStones != "-20" || len(refunded.Issues) != 0 {
		t.Fatalf("queued cancellation accounting: %+v", refunded)
	}
}

func TestAgentReconcileMySQLRepeatableReadDuringConcurrentSettlement(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	store := NewAIDrawStore(db)
	guard := agentDrawFixtureGuard(t, db, 1)
	task := agentDrawFixtureCreate(t, store, guard, 2)
	if _, err := store.BeginDispatch(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	if err := NewAgentUsageModel(db).Record(ctx, reconcileUsageFixture(t, guard.RunID, 1)); err != nil {
		t.Fatal(err)
	}
	no := reconcileRunNumber(t, db, guard.RunID)
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var before uint64
	if err := tx.QueryRowContext(ctx, "SELECT input_tokens FROM agent_runs WHERE id=?", guard.RunID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	completed := make(chan error, 1)
	second := reconcileUsageFixture(t, guard.RunID, 2)
	manifest := agentDrawManifest(t, task, 1, false)
	go func() {
		if err := NewAgentUsageModel(db).Record(ctx, second); err != nil {
			completed <- err
			return
		}
		_, err := store.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "success", GeneratedCount: 1, ResultPayload: manifest})
		completed <- err
	}()
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
	old, err := inspectAgentReconcileTx(ctx, tx, AgentReconcileOptions{TaskNo: no, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	current := reconcileInspectRun(t, db, guard.RunID)
	prior := old.Runs[0]
	if before != 1000 || prior.Usage.RecordedCostMicroUSD != "4000" || prior.Usage.RunCostMicroUSD != "4000" || prior.Draws[0].NetStones != "40" || prior.Draws[0].RefundRecordCount != 0 || prior.Draws[0].SettlementState != "in_flight" || len(prior.Issues) != 0 || len(prior.Draws[0].Issues) != 0 {
		t.Fatalf("RR mixed old/new facts: %+v", prior)
	}
	if current.Usage.RecordedCostMicroUSD != "8000" || current.Usage.RunCostMicroUSD != "8000" || current.Draws[0].NetStones != "20" || current.Draws[0].RefundRecordCount != 1 || current.Draws[0].SettlementState != "partial_success" || len(current.Issues) != 0 || len(current.Draws[0].Issues) != 0 {
		t.Fatalf("new snapshot missed settled facts: %+v", current)
	}
}

func TestAgentReconcileMySQLExactUnsignedAmountsAndCorruptRowsBounded(t *testing.T) {
	db := agentDrawTestDB(t, true)
	run := agentRunFixtureCreate(t, NewAgentRunModel(db), agentRunFixtureSpec(1))
	u := reconcileUsageFixture(t, run.Run.ID, 1)
	u.InputTokens, u.CachedInputTokens, u.OutputTokens = ^uint64(0), 0, 0
	u.InputPricePerMillion, u.CachedInputPricePerMillion, u.OutputPricePerMillion = 1000000, 0, 0
	u.EstimatedCostMicroUSD = ^uint64(0)
	if err := NewAgentUsageModel(db).Record(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	agentRunFixtureComplete(t, db, run.Run.ID)
	report := reconcileInspectRun(t, db, run.Run.ID)
	if report.Usage.InputTokens != "18446744073709551615" || report.Usage.RecordedCostMicroUSD != "18446744073709551615" || len(report.Issues) != 0 {
		t.Fatalf("large integers rounded: %+v", report)
	}
	if _, err := db.Exec(`INSERT INTO agent_model_usage(run_id,user_id,request_seq,provider_code,model_id,input_tokens,input_price_per_million,estimated_cost_microusd,currency,request_status)
		VALUES(?,1,2,'provider_test','gpt-test',1,1000000,1,'USD','success')`, run.Run.ID); err != nil {
		t.Fatal(err)
	}
	overflow := reconcileInspectRun(t, db, run.Run.ID)
	if overflow.Usage.InputTokens != "18446744073709551616" || overflow.Usage.RecordedCostMicroUSD != "18446744073709551616" || !reconcileHasIssue(overflow.Issues, "usage_aggregate_overflow") {
		t.Fatalf("aggregate silently wrapped: %+v", overflow)
	}
	for seq := 3; seq <= 65; seq++ {
		if _, err := db.Exec(`INSERT INTO agent_model_usage(run_id,user_id,request_seq,provider_code,model_id,currency,request_status) VALUES(?,1,?,'provider_test','gpt-test','USD','usage_unknown')`, run.Run.ID, seq); err != nil {
			t.Fatal(err)
		}
	}
	bounded := reconcileInspectRun(t, db, run.Run.ID)
	if len(bounded.Usage.Requests) != 64 || bounded.Usage.State != "invalid" || !reconcileHasIssue(bounded.Issues, "usage_rows_truncated") {
		t.Fatalf("corrupt row expansion not bounded: %+v", bounded)
	}
}

func TestAgentReconcileMySQLPageAnchorAndUserFilter(t *testing.T) {
	db := agentDrawTestDB(t, true)
	repo := NewAgentRunModel(db)
	first := agentRunFixtureCreate(t, repo, agentRunFixtureSpec(1))
	agentRunFixtureComplete(t, db, first.Run.ID)
	second := agentRunFixtureCreate(t, repo, agentRunFixtureSpec(1))
	agentRunFixtureComplete(t, db, second.Run.ID)
	third := agentRunFixtureCreate(t, repo, agentRunFixtureSpec(2))
	agentRunFixtureComplete(t, db, third.Run.ID)
	reader := NewAgentReconcileModel(db)
	page, err := reader.Inspect(context.Background(), AgentReconcileOptions{Limit: 1})
	if err != nil || len(page.Runs) != 1 || page.Runs[0].TaskNo != first.Run.TaskNo || !page.HasMore {
		t.Fatalf("first page: %+v %v", page, err)
	}
	fourth := agentRunFixtureCreate(t, repo, agentRunFixtureSpec(1))
	agentRunFixtureComplete(t, db, fourth.Run.ID)
	after, _ := strconv.ParseInt(page.NextAfterRunID, 10, 64)
	through, _ := strconv.ParseInt(page.ThroughRunID, 10, 64)
	next, err := reader.Inspect(context.Background(), AgentReconcileOptions{AfterRunID: after, ThroughRunID: through, Limit: 100})
	if err != nil || next.HasMore || len(next.Runs) != 2 || next.Runs[0].TaskNo != second.Run.TaskNo || next.Runs[1].TaskNo != third.Run.TaskNo {
		t.Fatalf("stable candidate anchor: %+v %v", next, err)
	}
	owned, err := reader.Inspect(context.Background(), AgentReconcileOptions{UserID: 2})
	if err != nil || len(owned.Runs) != 1 || owned.Runs[0].TaskNo != third.Run.TaskNo || owned.Runs[0].Usage.State != "no_recorded_usage" {
		t.Fatalf("operator filter: %+v %v", owned, err)
	}
	if _, err := reader.Inspect(context.Background(), AgentReconcileOptions{TaskNo: third.Run.TaskNo, UserID: 1}); !errors.Is(err, ErrAgentReconcileNotFound) {
		t.Fatalf("single Run filter: %v", err)
	}
}
