package model

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAgentDrawMySQLUnknownKeepsRawPreviewAndCost(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	store := NewAIDrawStore(db)
	task := agentDrawFixtureCreate(t, store, agentDrawFixtureGuard(t, db, 1), 2)
	if _, err := store.BeginDispatch(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	raw := agentDrawManifest(t, task, 1, true)
	first := AIDrawSettlement{TaskNo: task.TaskNo, Status: "uncertain", GeneratedCount: 1, APICost: 14, ProviderCode: "laozhang", ResultPayload: raw}
	if _, err := store.Settle(ctx, first); err != nil {
		t.Fatal(err)
	}
	store = NewAIDrawStore(db)
	for _, payload := range []string{`{"agent_storage":{"version":1,"images":[]}}`, `{"agent_storage":null}`, `{}`} {
		got, err := store.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "uncertain", ErrorCode: "poll_unavailable", ResultPayload: json.RawMessage(payload)})
		if err != nil {
			t.Fatal(err)
		}
		original, _ := aiDrawJSONMap(string(raw))
		saved, _ := aiDrawJSONMap(got.GetResultPayload())
		if got.GeneratedCount != 1 || got.APICost.Int64 != 14 || string(saved["agent_storage"]) != string(original["agent_storage"]) {
			t.Fatalf("status-only retry erased evidence: images=%d cost=%d", got.GeneratedCount, got.APICost.Int64)
		}
	}
	for _, payload := range []string{strings.ReplaceAll(string(raw), "/results/1/", "/results/2/"), strings.ReplaceAll(string(raw), strings.Repeat("a", 64), strings.Repeat("b", 64)), string(agentDrawManifest(t, task, 1, false))} {
		in := first
		in.ResultPayload = json.RawMessage(payload)
		if _, err := store.Settle(ctx, in); err == nil {
			t.Fatal("unknown retry replaced or dropped an original")
		}
	}
	if _, err := store.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "failed"}); !errors.Is(err, ErrAIDrawConflict) {
		t.Fatal("confirmed partial output became a full refund", err)
	}
	if agentDrawBalance(t, db, 1) != 960 || agentDrawCount(t, db, "stone_records") != 1 {
		t.Fatal("unexpected release")
	}
	first.Status = "success"
	for i := 0; i < 2; i++ {
		got, err := store.Settle(ctx, first)
		if err != nil || got.RefundedStones != 20 || got.StonesUsed != 20 {
			t.Fatal("partial success", err)
		}
	}
	if agentDrawBalance(t, db, 1) != 980 || agentDrawCount(t, db, "stone_records") != 2 {
		t.Fatal("repeated settlement")
	}
}

func TestAgentDrawMySQLRestartAfterSecondReceiptWriteFault(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	store := NewAIDrawStore(db)
	task := agentDrawFixtureCreate(t, store, agentDrawFixtureGuard(t, db, 1), 3)
	if _, err := store.BeginDispatch(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	in := AIDrawSettlement{TaskNo: task.TaskNo, ReceiptOnly: true, ProviderCode: "laozhang", ResultPayload: json.RawMessage(`{"external_task_id":"one"}`)}
	if _, err := store.Settle(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER block_second_receipt BEFORE UPDATE ON ai_tasks FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture rollback'`); err != nil {
		t.Fatal(err)
	}
	in.ResultPayload = json.RawMessage(`{"external_task_id":"two","external_task_ids":["one","two"]}`)
	if _, err := store.Settle(ctx, in); err == nil {
		t.Fatal("receipt write should fail")
	}
	if _, err := db.Exec("DROP TRIGGER block_second_receipt"); err != nil {
		t.Fatal(err)
	}
	store = NewAIDrawStore(db)
	before, err := store.GetOwned(ctx, 1, task.TaskNo)
	if err != nil || !strings.Contains(before.GetResultPayload(), `"one"`) || strings.Contains(before.GetResultPayload(), `"two"`) {
		t.Fatal("receipt rollback", err)
	}
	in.ReceiptOnly, in.Status = false, "uncertain"
	for i := 0; i < 2; i++ {
		if _, err = store.Settle(ctx, in); err != nil {
			t.Fatal(err)
		}
		store = NewAIDrawStore(db)
	}
	after, err := store.GetOwned(ctx, 1, task.TaskNo)
	if err != nil || after.DispatchState != "uncertain" || !strings.Contains(after.GetResultPayload(), `["one","two"]`) {
		t.Fatal("serial receipt fallback", err)
	}
	if _, err = store.BeginDispatch(ctx, task.TaskNo); !errors.Is(err, ErrAIDrawDispatchAlreadyStarted) {
		t.Fatal("sent twice", err)
	}
	if n, err := store.RequeueUnsent(ctx, 100); n != 0 || err != nil {
		t.Fatal("restart requeued unknown", n, err)
	}
	if agentDrawBalance(t, db, 1) != 940 || agentDrawCount(t, db, "stone_records") != 1 {
		t.Fatal("unknown job refunded")
	}
}

func TestAgentDrawMySQLQueuedMarkerCannotOverrideDeliveryEvidence(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	store := NewAIDrawStore(db)
	first := agentDrawFixtureGuard(t, db, 1)
	for i, facts := range []string{"agent_dispatched_at=CURRENT_TIMESTAMP(3)", `result_payload='{"external_task_id":"accepted"}'`} {
		g := first
		if i != 0 {
			g = agentDrawFixtureStep(t, db, first, i+1)
		}
		task := agentDrawFixtureCreate(t, store, g, 1)
		if _, err := db.Exec("UPDATE ai_tasks SET status='processing',"+facts+" WHERE id=?", task.ID); err != nil {
			t.Fatal(err)
		}
		if n, err := store.RequeueUnsent(ctx, 10); err != nil || n != 0 {
			t.Fatal("requeued contradictory task", n, err)
		}
		if err := store.ReleaseUnsent(ctx, task.TaskNo); err != nil && !errors.Is(err, ErrAIDrawConflict) {
			t.Fatal(err)
		}
		if _, err := store.BeginDispatch(ctx, task.TaskNo); err == nil {
			t.Fatal("replayed after acceptance")
		}
		if _, err := store.CancelPending(ctx, 1, task.TaskNo, &g); err == nil {
			t.Fatal("refunded contradictory task")
		}
		if _, err := store.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "failed", PreDispatchFailure: true}); err == nil {
			t.Fatal("stale pre-dispatch failure released task")
		}
	}
	if agentDrawBalance(t, db, 1) != 960 || agentDrawCount(t, db, "stone_records") != 2 {
		t.Fatal("wallet changed after unknown acceptance")
	}
}

func TestAgentDrawMySQLLegacyQueuedReceiptNeverResends(t *testing.T) {
	db := agentDrawTestDB(t, false)
	ctx := context.Background()
	store := NewAIDrawStore(db)
	task := agentDrawFixtureLegacy(t, store, 1, "ai_draw_single")
	if _, err := db.Exec(`UPDATE ai_tasks SET status='processing',result_payload='{"execution_meta":{"external_task_id":"accepted"}}' WHERE id=?`, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseUnsent(ctx, task.TaskNo); err != nil && !errors.Is(err, ErrAIDrawConflict) {
		t.Fatal(err)
	}
	got, err := store.GetByTaskNo(ctx, task.TaskNo)
	if err != nil || got.Status != "processing" {
		t.Fatal("legacy proof returned to queue", err)
	}
	if _, err = store.BeginDispatch(ctx, task.TaskNo); err == nil {
		t.Fatal("legacy receipt sent twice")
	}
	if _, err = store.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "failed", PreDispatchFailure: true}); err == nil {
		t.Fatal("legacy acceptance became a pre-dispatch refund")
	}
	if agentDrawBalance(t, db, 1) != 1000-task.ChargedStones {
		t.Fatal("legacy receipt lost its hold")
	}
}
