package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func agentUsageRunFixture(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	result, err := db.Exec(`INSERT INTO agent_runs(task_no,conversation_id,user_id,model_code,provider_code,model_id,user_prompt,idempotency_key)
		VALUES('usage_run',1,1,'model_a','provider_a','gpt-test','test','usage-request')`)
	if err != nil {
		t.Fatal(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func agentUsageFixture(t *testing.T, run int64, seq uint32) *AgentModelUsage {
	t.Helper()
	u := &AgentModelUsage{RunID: run, UserID: 1, RequestSeq: seq, ProviderCode: "provider_a", ModelID: "gpt-test", ResponseID: fmt.Sprintf("response_%d", seq),
		InputTokens: 1000, CachedInputTokens: 400, OutputTokens: 200, InputPricePerMillion: 2500000, CachedInputPricePerMillion: 1250000, OutputPricePerMillion: 10000000,
		Currency: "USD", RequestStatus: "success"}
	cost, err := EstimateAgentUsageCost(*u)
	if err != nil {
		t.Fatal(err)
	}
	u.EstimatedCostMicroUSD = cost
	return u
}

func assertAgentUsageTotals(t *testing.T, db *sql.DB, run int64, rows int, input, output, cost uint64) {
	t.Helper()
	var n int
	var a, b, c uint64
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_model_usage WHERE run_id=?", run).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT input_tokens,output_tokens,estimated_cost_microusd FROM agent_runs WHERE id=?", run).Scan(&a, &b, &c); err != nil {
		t.Fatal(err)
	}
	if n != rows || a != input || b != output || c != cost {
		t.Fatalf("usage rows=%d totals=(%d,%d,%d), want rows=%d totals=(%d,%d,%d)", n, a, b, c, rows, input, output, cost)
	}
}

func TestAgentUsageMySQLIdempotencyConflictAndUnknown(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentUsageModel(db)
	run := agentUsageRunFixture(t, db)
	ctx := context.Background()
	u := agentUsageFixture(t, run, 1)
	if err := m.Record(ctx, u); err != nil {
		t.Fatal(err)
	}
	if u.ID <= 0 || u.CreatedAt.IsZero() {
		t.Fatal("persisted metadata missing")
	}
	duplicate := *u
	if err := m.Record(ctx, &duplicate); err != nil {
		t.Fatal(err)
	}
	if duplicate.ID != u.ID || !duplicate.CreatedAt.Equal(u.CreatedAt) {
		t.Fatal("identical replay created a new record")
	}
	changed := *u
	changed.ResponseID = "another-response"
	if err := m.Record(ctx, &changed); !errors.Is(err, ErrAgentUsageConflict) {
		t.Fatalf("different response silently accepted: %v", err)
	}
	changed = *u
	changed.InputPricePerMillion++
	changed.EstimatedCostMicroUSD, _ = EstimateAgentUsageCost(changed)
	if err := m.Record(ctx, &changed); !errors.Is(err, ErrAgentUsageConflict) {
		t.Fatalf("different price snapshot silently accepted: %v", err)
	}
	unknown := *agentUsageFixture(t, run, 2)
	unknown.RequestStatus = "usage_unknown"
	unknown.ErrorCode = "usage_missing"
	unknown.InputTokens = 0
	unknown.CachedInputTokens = 0
	unknown.OutputTokens = 0
	unknown.EstimatedCostMicroUSD = 0
	if err := m.Record(ctx, &unknown); err != nil {
		t.Fatal(err)
	}
	failed := agentUsageFixture(t, run, 3)
	failed.RequestStatus = "failed"
	failed.ErrorCode = "provider_failed"
	if err := m.Record(ctx, failed); err != nil {
		t.Fatal(err)
	}
	assertAgentUsageTotals(t, db, run, 3, 2000, 400, 8000)
	var state, code string
	var price uint64
	if err := db.QueryRow("SELECT request_status,error_code,input_price_per_million FROM agent_model_usage WHERE id=?", unknown.ID).Scan(&state, &code, &price); err != nil || state != "usage_unknown" || code != "usage_missing" || price != 2500000 {
		t.Fatalf("unknown usage lost its state/price snapshot: %s %s %d %v", state, code, price, err)
	}
}

func TestAgentUsageMySQLConcurrentRequestsAndReplays(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentUsageModel(db)
	run := agentUsageRunFixture(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	results := make(chan error, 40)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 1; i <= 20; i++ {
		fixture := *agentUsageFixture(t, run, uint32(i))
		for replay := 0; replay < 2; replay++ {
			wg.Add(1)
			go func(u AgentModelUsage) { defer wg.Done(); <-start; results <- m.Record(ctx, &u) }(fixture)
		}
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	assertAgentUsageTotals(t, db, run, 20, 20000, 4000, 80000)
}

func TestAgentUsageMySQLRejectsIdentityAndInvalidUsage(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentUsageModel(db)
	run := agentUsageRunFixture(t, db)
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		change func(*AgentModelUsage)
	}{
		{"user mismatch", func(u *AgentModelUsage) { u.UserID = 2 }},
		{"provider mismatch", func(u *AgentModelUsage) { u.ProviderCode = "provider_b" }},
		{"model mismatch", func(u *AgentModelUsage) { u.ModelID = "different-model" }},
		{"run missing", func(u *AgentModelUsage) { u.RunID = 99999 }},
		{"cached overflow", func(u *AgentModelUsage) { u.CachedInputTokens = u.InputTokens + 1 }},
		{"cost mismatch", func(u *AgentModelUsage) { u.EstimatedCostMicroUSD++ }},
		{"invalid currency", func(u *AgentModelUsage) { u.Currency = "CNY" }},
		{"unknown not zero", func(u *AgentModelUsage) { u.RequestStatus = "usage_unknown" }},
		{"missing status", func(u *AgentModelUsage) { u.RequestStatus = "" }},
		{"zero request sequence", func(u *AgentModelUsage) { u.RequestSeq = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := agentUsageFixture(t, run, 1)
			tc.change(u)
			if err := m.Record(ctx, u); !errors.Is(err, ErrAgentUsageInvalid) {
				t.Fatalf("invalid usage accepted: %v", err)
			}
		})
	}
	assertAgentUsageTotals(t, db, run, 0, 0, 0, 0)
}

func TestAgentUsageMySQLAggregateOverflowAndAtomicRollback(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentUsageModel(db)
	run := agentUsageRunFixture(t, db)
	ctx := context.Background()
	max := ^uint64(0)
	for _, column := range []string{"input_tokens", "output_tokens", "estimated_cost_microusd"} {
		if _, err := db.Exec("UPDATE agent_runs SET input_tokens=0,output_tokens=0,estimated_cost_microusd=0 WHERE id=?", run); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE agent_runs SET "+column+"=? WHERE id=?", max, run); err != nil {
			t.Fatal(err)
		}
		u := agentUsageFixture(t, run, 1)
		if err := m.Record(ctx, u); !errors.Is(err, ErrAgentUsageOverflow) {
			t.Fatalf("%s aggregate overflow accepted: %v", column, err)
		}
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM agent_model_usage").Scan(&count); err != nil || count != 0 {
			t.Fatalf("overflow inserted usage: %d %v", count, err)
		}
	}
	if _, err := db.Exec("UPDATE agent_runs SET input_tokens=0,output_tokens=0,estimated_cost_microusd=0 WHERE id=?", run); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_agent_total_update BEFORE UPDATE ON agent_runs FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture failure'`); err != nil {
		t.Fatal(err)
	}
	if err := m.Record(ctx, agentUsageFixture(t, run, 1)); err == nil {
		t.Fatal("forced total update failure accepted")
	}
	assertAgentUsageTotals(t, db, run, 0, 0, 0, 0)
}
