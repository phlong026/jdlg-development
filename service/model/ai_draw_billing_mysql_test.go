package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Agent artifact tests share this isolated, disposable fixture. migrate=false
// specifically exercises the supported legacy deployment before A05 DDL.
func agentDrawTestDB(t *testing.T, migrate bool) *sql.DB {
	t.Helper()
	db := agentAttachmentTestDB(t)
	if _, err := db.Exec("ALTER TABLE users ADD COLUMN stones BIGINT UNSIGNED NOT NULL DEFAULT 1000"); err != nil {
		t.Fatal(err)
	}
	for _, setup := range []func() error{NewAITaskModel(db).InitTable, NewStoneRecordModel(db).InitTable, NewUserOrderModel(db).InitTable, NewAIPricingModel(db, nil).InitTable} {
		if err := setup(); err != nil {
			t.Fatal(err)
		}
	}
	if migrate {
		if err := agentDrawApplySQL(t, db, "up", -1); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func agentDrawStatements(t *testing.T, direction string) []string {
	t.Helper()
	if direction != "up" && direction != "down" {
		t.Fatal("invalid fixture migration direction")
	}
	raw, err := os.ReadFile("../sql/agent_draw_v1_" + direction + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	var lines, statements []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines = append(lines, line)
		}
	}
	// Dynamic SQL strings contain no embedded semicolon; PREPARE/EXECUTE must
	// use one connection, just like the production migration dispatcher.
	for _, statement := range strings.Split(strings.Join(lines, "\n"), ";") {
		if strings.TrimSpace(statement) != "" {
			statements = append(statements, statement)
		}
	}
	return statements
}

func agentDrawApplySQL(t *testing.T, db *sql.DB, direction string, limit int) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	for index, statement := range agentDrawStatements(t, direction) {
		if limit >= 0 && index >= limit {
			break
		}
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

// Seed the prior user action for downstream draw-only fixtures. The real
// signed approval transaction is exercised separately in agent_image_approval_test.
func agentDrawFixtureConsent(t *testing.T, db *sql.DB, id int64, intent *AgentIntentRecord) {
	t.Helper()
	var userID int64
	var no string
	if err := db.QueryRow("SELECT user_id,task_no FROM agent_runs WHERE id=?", id).Scan(&userID, &no); err != nil {
		t.Fatal(err)
	}
	if intent == nil {
		count := int64(3)
		intent = &AgentIntentRecord{Version: 1, Decision: "execute", Plan: AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single", ExpectedOutput: "image", ExpectedCount: &count}}
	}
	intent.ImageQuote = NewAgentImageQuote(userID, no, intent.Plan, 100)
	q, err := json.Marshal(intent.ImageQuote)
	if err != nil {
		t.Fatal(err)
	}
	brief, err := agentRunIntentJSON(intent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE agent_runs SET design_brief_json=? WHERE id=?", brief, id); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE agent_messages SET content_json=JSON_SET(content_json,'$.image_approval',CAST(? AS JSON)) WHERE role='user' AND run_id=?", string(q), id); err != nil {
		t.Fatal(err)
	}
}

func agentDrawFixtureGuard(t *testing.T, db *sql.DB, userID int64) AIDrawAgentGuard {
	t.Helper()
	m := NewAgentRunModel(db)
	r := agentRunFixtureCreate(t, m, agentRunFixtureSpec(userID))
	owner := strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := db.Exec("UPDATE agent_runs SET status='executing_tool',lease_owner=?,lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 90 SECOND WHERE id=?", owner, r.Run.ID); err != nil {
		t.Fatal(err)
	}
	agentDrawFixtureConsent(t, db, r.Run.ID, nil)
	g := AIDrawAgentGuard{RunID: r.Run.ID, ConversationID: r.Run.ConversationID, LeaseOwner: owner}
	return agentDrawFixtureStep(t, db, g, 1)
}

func agentDrawFixtureStep(t *testing.T, db *sql.DB, g AIDrawAgentGuard, index int) AIDrawAgentGuard {
	t.Helper()
	hash := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s", g.RunID, index, uuid.NewString())))
	g.ExecutionID = "tool_" + hex.EncodeToString(hash[:])
	g.RequestDigest = strings.Repeat(fmt.Sprint(index), 64)
	if _, err := db.Exec("INSERT INTO agent_run_steps(run_id,step_code,step_name,step_order,status,tool_name,tool_call_id) VALUES(?,?,?,?, 'running','generate_image',?)", g.RunID, fmt.Sprintf("generate_image_%d", index), "生成图片", 99+index, g.ExecutionID); err != nil {
		t.Fatal(err)
	}
	return g
}

func agentDrawFixtureInput(g AIDrawAgentGuard) AIDrawCreateInput {
	return AIDrawCreateInput{UserID: 1, Scene: "ai_draw_single", Agent: &g}
}

func agentDrawFreeze(count int64) func(AIPricing) (AIDrawFrozen, error) {
	return func(AIPricing) (AIDrawFrozen, error) {
		return AIDrawFrozen{PayloadJSON: `{"prompt":"生成现代中式别墅效果图","agent_billing":{"charged_stones":999999},"agent_source_artifact_id":"injected","agent_reference_attachment_ids":["injected"]}`, GenerateCount: count}, nil
	}
}

func agentDrawFixtureCreate(t *testing.T, m *AIDrawStore, g AIDrawAgentGuard, count int64) *AIDrawTask {
	t.Helper()
	task, err := m.Create(context.Background(), agentDrawFixtureInput(g), agentDrawFreeze(count))
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func agentDrawFixtureLegacy(t *testing.T, m *AIDrawStore, count int64, scene string) *AIDrawTask {
	t.Helper()
	in := AIDrawCreateInput{UserID: 1, TaskNo: strings.ReplaceAll(uuid.NewString(), "-", ""), Scene: scene}
	task, err := m.Create(context.Background(), in, agentDrawFreeze(count))
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func agentDrawBalance(t *testing.T, db *sql.DB, userID int64) int64 {
	t.Helper()
	var value int64
	if err := db.QueryRow("SELECT stones FROM users WHERE id=?", userID).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func agentDrawCount(t *testing.T, db *sql.DB, table string) int64 {
	t.Helper()
	switch table {
	case "ai_tasks", "user_orders", "stone_records":
	default:
		t.Fatal("invalid fixture count table")
	}
	var value int64
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func agentDrawManifest(t *testing.T, task *AIDrawTask, complete int, rawOnly bool) json.RawMessage {
	t.Helper()
	manifest := AgentImageManifest{Version: 1}
	for i := 0; i < complete; i++ {
		base := fmt.Sprintf("ai_assets/agent/results/%d/%s/%s/", task.UserID, task.TaskNo, strings.Repeat(fmt.Sprint(i+1), 32))
		raw := AgentStoredObject{ObjectKey: base + "raw.png", Size: 100, MIMEType: "image/png", SHA256: strings.Repeat("a", 64)}
		preview := AgentStoredObject{ObjectKey: base + "preview.png", Size: 80, MIMEType: "image/png", SHA256: strings.Repeat("b", 64)}
		manifest.Images = append(manifest.Images, AgentStoredImage{Index: i, Raw: raw, Preview: &preview})
	}
	if rawOnly {
		manifest.Images = append(manifest.Images, AgentStoredImage{Index: complete, Raw: AgentStoredObject{ObjectKey: fmt.Sprintf("ai_assets/agent/results/%d/%s/%s/raw.png", task.UserID, task.TaskNo, strings.Repeat("c", 32)), Size: 100, MIMEType: "image/png", SHA256: strings.Repeat("d", 64)}})
	}
	raw, err := json.Marshal(map[string]any{"agent_storage": manifest})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAgentDrawMySQLLegacyBeforeMigrationAndAtomicSettlement(t *testing.T) {
	db := agentDrawTestDB(t, false)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	if count, err := m.RequeueUnsent(ctx, 10); err != nil || count != 0 {
		t.Fatalf("optional Agent recovery blocked legacy deployment: %d %v", count, err)
	}
	cancelledContext, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.RequeueUnsent(cancelledContext, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("recovery swallowed database/context error: %v", err)
	}
	if _, err := m.Create(ctx, agentDrawFixtureInput(g), agentDrawFreeze(1)); !errors.Is(err, ErrAIDrawUnavailable) {
		t.Fatalf("Agent without migration: %v", err)
	}
	if agentDrawBalance(t, db, 1) != 1000 || agentDrawCount(t, db, "ai_tasks") != 0 {
		t.Fatal("disabled Agent changed wallet")
	}
	legacyTitle := "AI生成-AI 绘画-多图-3张"
	legacy, err := m.Create(ctx, AIDrawCreateInput{UserID: 1, TaskNo: strings.ReplaceAll(uuid.NewString(), "-", ""), Scene: "ai_draw_multi"}, func(p AIPricing) (AIDrawFrozen, error) {
		frozen, err := agentDrawFreeze(3)(p)
		frozen.BillingTitle = legacyTitle
		return frozen, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.AgentRunID != nil || legacy.StonesUsed != 60 || legacy.RequestedCount != 3 || strings.Contains(legacy.RequestPayload, "agent_") {
		t.Fatalf("legacy snapshot: %+v", legacy)
	}
	var orderTitle, recordTitle string
	if err := db.QueryRow("SELECT title FROM user_orders WHERE order_no=?", "AI"+legacy.TaskNo).Scan(&orderTitle); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT scene_desc FROM stone_records WHERE type='consume' AND remark=?", legacy.TaskNo).Scan(&recordTitle); err != nil {
		t.Fatal(err)
	}
	if orderTitle != legacyTitle || recordTitle != legacyTitle {
		t.Fatalf("legacy Chinese billing title changed: order=%q record=%q", orderTitle, recordTitle)
	}
	if _, err := m.GetOwned(ctx, 2, legacy.TaskNo); !errors.Is(err, ErrAIDrawNotFound) {
		t.Fatalf("foreign task read: %v", err)
	}
	if _, err := m.BeginDispatch(ctx, legacy.TaskNo); err != nil {
		t.Fatal(err)
	}
	if _, err := m.BeginDispatch(ctx, legacy.TaskNo); !errors.Is(err, ErrAIDrawDispatchAlreadyStarted) {
		t.Fatalf("legacy dispatch repeated: %v", err)
	}
	result, err := m.Settle(ctx, AIDrawSettlement{TaskNo: legacy.TaskNo, Status: "success", GeneratedCount: 1, ResultPayload: json.RawMessage(`{"images":["https://example.invalid/result.png"]}`)})
	if err != nil || result.StonesUsed != 20 || result.RefundedStones != 40 || agentDrawBalance(t, db, 1) != 980 {
		t.Fatalf("partial legacy settlement: %+v %v", result, err)
	}
	if err := db.QueryRow("SELECT scene_desc FROM stone_records WHERE type='task' AND user_id=1").Scan(&recordTitle); err != nil || recordTitle != "AI生成退款" {
		t.Fatalf("refund lost Chinese label: %q %v", recordTitle, err)
	}
	if _, err := m.Settle(ctx, AIDrawSettlement{TaskNo: legacy.TaskNo, Status: "failed"}); err != nil {
		t.Fatal(err)
	}
	if agentDrawBalance(t, db, 1) != 980 || agentDrawCount(t, db, "stone_records") != 2 || agentDrawCount(t, db, "user_orders") != 1 {
		t.Fatal("terminal callback duplicated refund/order")
	}
	chat := agentDrawFixtureLegacy(t, m, 1, "ai_chat_multi")
	if _, err := m.Settle(ctx, AIDrawSettlement{TaskNo: chat.TaskNo, Status: "success", GeneratedCount: 1, ResultPayload: json.RawMessage(`{"text":"分析完成"}`)}); err != nil {
		t.Fatal(err)
	}
	if agentDrawBalance(t, db, 1) != 960 {
		t.Fatal("chat without image manifest was refunded")
	}
	free := agentDrawFixtureLegacy(t, m, 1, "building_code_chat")
	if free.StonesUsed != 0 {
		t.Fatal("free legacy scene changed")
	}
}

func TestAgentDrawMySQLCreateRollbackIdempotencyAndFrozenPrice(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	if _, err := db.Exec("CREATE TRIGGER reject_draw_order BEFORE INSERT ON user_orders FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture rejects order'"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, agentDrawFixtureInput(g), agentDrawFreeze(2)); err == nil {
		t.Fatal("order failure accepted")
	}
	for _, table := range []string{"ai_tasks", "stone_records", "user_orders"} {
		if agentDrawCount(t, db, table) != 0 {
			t.Fatalf("failed create left %s", table)
		}
	}
	if agentDrawBalance(t, db, 1) != 1000 {
		t.Fatal("failed transaction consumed wallet")
	}
	var child string
	if err := db.QueryRow("SELECT COALESCE(child_task_no,'') FROM agent_run_steps WHERE tool_call_id=?", g.ExecutionID).Scan(&child); err != nil || child != "" {
		t.Fatalf("failed transaction left child link: %q %v", child, err)
	}
	if _, err := db.Exec("DROP TRIGGER reject_draw_order"); err != nil {
		t.Fatal(err)
	}
	var freezes atomic.Int32
	freeze := func(p AIPricing) (AIDrawFrozen, error) { freezes.Add(1); return agentDrawFreeze(2)(p) }
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			task, err := m.Create(ctx, agentDrawFixtureInput(g), freeze)
			if err == nil && (task.TaskNo != AgentDrawTaskNo(g.ExecutionID) || task.ChargedStones != 40 || task.RequestedCount != 2) {
				err = errors.New("replay changed task identity")
			}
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
	if freezes.Load() != 1 || agentDrawBalance(t, db, 1) != 960 || agentDrawCount(t, db, "ai_tasks") != 1 || agentDrawCount(t, db, "stone_records") != 1 || agentDrawCount(t, db, "user_orders") != 1 {
		t.Fatal("concurrent idempotency repeated billing")
	}
	if _, err := db.Exec("UPDATE ai_pricing SET stones=999 WHERE scene='ai_draw_single'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET lease_until=CURRENT_TIMESTAMP(3)-INTERVAL 1 SECOND,cancel_requested=1,status='cancel_requested' WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	replay, err := m.Create(ctx, agentDrawFixtureInput(g), func(AIPricing) (AIDrawFrozen, error) {
		t.Error("replay repriced")
		return AIDrawFrozen{}, ErrAIDrawInvalid
	})
	if err != nil || !replay.Reused || replay.ChargedStones != 40 {
		t.Fatalf("replay after changed price/stale lease: %+v %v", replay, err)
	}
	changed := g
	changed.RequestDigest = strings.Repeat("a", 64)
	if _, err := m.Create(ctx, agentDrawFixtureInput(changed), freeze); !errors.Is(err, ErrAIDrawConflict) {
		t.Fatalf("same execution with different semantics: %v", err)
	}
}

func TestAgentDrawMySQLPriceGuardRejectsWithoutChargeAndReplayKeepsChild(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	guard := agentDrawFixtureGuard(t, db, 1)

	// A price mismatch is detected before any task, order, ledger record or
	// wallet mutation. Zero is a valid configured price, so it must be checked
	// as an actual expected quote rather than treated as an omitted value.
	zero := int64(0)
	guard.ExpectedUnitStones = &zero
	if _, err := m.Create(ctx, agentDrawFixtureInput(guard), agentDrawFreeze(1)); !errors.Is(err, ErrAIDrawPriceChanged) {
		t.Fatalf("changed quote accepted: %v", err)
	}
	if agentDrawBalance(t, db, 1) != 1000 {
		t.Fatal("changed quote changed wallet")
	}
	for _, table := range []string{"ai_tasks", "user_orders", "stone_records"} {
		if got := agentDrawCount(t, db, table); got != 0 {
			t.Fatalf("changed quote created %s rows: %d", table, got)
		}
	}

	var unit int64
	if err := db.QueryRow("SELECT stones FROM ai_pricing WHERE scene='ai_draw_single'").Scan(&unit); err != nil {
		t.Fatal(err)
	}
	guard.ExpectedUnitStones = &unit
	created := agentDrawFixtureCreate(t, m, guard, 1)
	if got := agentDrawBalance(t, db, 1); got != 1000-unit {
		t.Fatalf("first accepted request charged %d, want %d", got, 1000-unit)
	}
	if _, err := db.Exec("UPDATE ai_pricing SET stones=? WHERE scene='ai_draw_single'", unit+1); err != nil {
		t.Fatal(err)
	}
	// Simulate a response lost after the first transaction committed. The same
	// execution must replay from its frozen child before checking today's quote.
	replayed, err := m.Create(ctx, agentDrawFixtureInput(guard), func(AIPricing) (AIDrawFrozen, error) {
		t.Fatal("lost-response replay recalculated billing")
		return AIDrawFrozen{}, ErrAIDrawInvalid
	})
	if err != nil || !replayed.Reused || replayed.TaskNo != created.TaskNo || replayed.ChargedStones != unit {
		t.Fatalf("lost-response replay did not retain original child: %+v %v", replayed, err)
	}
	if agentDrawBalance(t, db, 1) != 1000-unit {
		t.Fatal("lost-response replay charged a second time")
	}
	for _, table := range []string{"ai_tasks", "user_orders", "stone_records"} {
		if got := agentDrawCount(t, db, table); got != 1 {
			t.Fatalf("lost-response replay duplicated %s rows: %d", table, got)
		}
	}

	// Free scenes are supported by the billing store; expected zero must remain
	// distinct from an absent expected quote and create a zero-charge child.
	freeGuard := agentDrawFixtureStep(t, db, guard, 2)
	freeGuard.ExpectedUnitStones = &zero
	if _, err := db.Exec("UPDATE ai_pricing SET stones=0 WHERE scene='ai_draw_single'"); err != nil {
		t.Fatal(err)
	}
	free := agentDrawFixtureCreate(t, m, freeGuard, 1)
	if free.ChargedStones != 0 || agentDrawBalance(t, db, 1) != 1000-unit {
		t.Fatalf("free price changed charge or wallet: %+v", free)
	}
}

func TestAgentDrawMySQLRunImageBudgetAndOverflow(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	g2 := agentDrawFixtureStep(t, db, g, 2)
	g3 := agentDrawFixtureStep(t, db, g, 3)
	guards := []AIDrawAgentGuard{g, g2, g3}
	results := make(chan error, 3)
	var wg sync.WaitGroup
	for _, guard := range guards {
		wg.Add(1)
		go func(g AIDrawAgentGuard) {
			defer wg.Done()
			_, err := m.Create(ctx, agentDrawFixtureInput(g), agentDrawFreeze(2))
			results <- err
		}(guard)
	}
	wg.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if !errors.Is(err, ErrAIDrawQuota) {
			t.Fatal(err)
		}
	}
	if accepted != 1 || agentDrawBalance(t, db, 1) != 960 || agentDrawCount(t, db, "ai_tasks") != 1 {
		t.Fatalf("run cumulative image budget overrun: %d", accepted)
	}
	if _, err := db.Exec("UPDATE ai_pricing SET stones=? WHERE scene='ai_draw_multi'", int64(math.MaxInt64)); err != nil {
		t.Fatal(err)
	}
	_, err := m.Create(ctx, AIDrawCreateInput{UserID: 1, TaskNo: strings.Repeat("f", 32), Scene: "ai_draw_multi"}, agentDrawFreeze(2))
	if !errors.Is(err, ErrAIDrawInvalid) || agentDrawBalance(t, db, 1) != 960 {
		t.Fatalf("multiplication overflow accepted: %v", err)
	}
	_, err = m.Create(ctx, AIDrawCreateInput{UserID: 1, TaskNo: strings.Repeat("e", 32), Scene: "ai_draw_multi"}, agentDrawFreeze(1))
	if !errors.Is(err, ErrInsufficientStones) || agentDrawCount(t, db, "ai_tasks") != 1 {
		t.Fatalf("insufficient balance changed state: %v", err)
	}
}

func TestAgentDrawMySQLFrozenTargetCommittedBudget(t *testing.T) {
	db := agentDrawTestDB(t, true)
	m := NewAIDrawStore(db)
	ctx := context.Background()
	guard := agentDrawFixtureGuard(t, db, 1)
	intent := AgentIntentRecord{Version: 1, Decision: "execute", Message: "按冻结目标生成一张图。", Plan: AgentIntentPlan{
		Action: "generate", Workflow: "image", Scope: "single", Target: "生成现代中式别墅效果图", ExpectedOutput: "image",
		ExpectedCount: func() *int64 { value := int64(1); return &value }(), AttachmentIDs: []string{},
		Constraints: []string{}, MissingInputs: []string{},
	}}
	agentDrawFixtureConsent(t, db, guard.RunID, &intent)
	first := agentDrawFixtureCreate(t, m, guard, 1)
	beforeBalance := agentDrawBalance(t, db, 1)
	beforeTasks, beforeOrders, beforeRecords := agentDrawCount(t, db, "ai_tasks"), agentDrawCount(t, db, "user_orders"), agentDrawCount(t, db, "stone_records")
	const candidates = 8
	results := make(chan error, candidates)
	var wait sync.WaitGroup
	for index := 0; index < candidates; index++ {
		next := agentDrawFixtureStep(t, db, guard, index+2)
		wait.Add(1)
		go func(next AIDrawAgentGuard) {
			defer wait.Done()
			_, err := m.Create(ctx, agentDrawFixtureInput(next), agentDrawFreeze(1))
			results <- err
		}(next)
	}
	wait.Wait()
	close(results)
	for err := range results {
		if err == nil || !errors.Is(err, ErrAIDrawQuota) {
			t.Fatalf("concurrent frozen budget did not constrain committed count: %v", err)
		}
	}
	if agentDrawBalance(t, db, 1) != beforeBalance || agentDrawCount(t, db, "ai_tasks") != beforeTasks ||
		agentDrawCount(t, db, "user_orders") != beforeOrders || agentDrawCount(t, db, "stone_records") != beforeRecords {
		t.Fatal("rejected frozen overflow changed wallet, task, order or accounting state")
	}
	var linked int
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_run_steps WHERE run_id=? AND tool_call_id<>? AND COALESCE(child_task_no,'')<>''", guard.RunID, guard.ExecutionID).Scan(&linked); err != nil || linked != 0 {
		t.Fatalf("rejected requests linked child tasks: %d %v", linked, err)
	}
	replayed, err := m.Create(ctx, agentDrawFixtureInput(guard), agentDrawFreeze(1))
	if err != nil || !replayed.Reused || replayed.TaskNo != first.TaskNo {
		t.Fatalf("same execution recovery changed: %+v %v", replayed, err)
	}
}

func TestAgentDrawMySQLMigrationReplayAndRollbackGuard(t *testing.T) {
	db := agentDrawTestDB(t, false)
	// A crash between ALTER and later columns is repaired by a complete replay.
	if err := agentDrawApplySQL(t, db, "up", 4); err != nil {
		t.Fatal(err)
	}
	if err := aiDrawSchemaReady(context.Background(), db); !errors.Is(err, ErrAIDrawUnavailable) {
		t.Fatalf("partial migration appeared ready: %v", err)
	}
	for _, direction := range []string{"up", "up", "down", "down", "up"} {
		if err := agentDrawApplySQL(t, db, direction, -1); err != nil {
			t.Fatalf("migration %s: %v", direction, err)
		}
	}
	if err := aiDrawSchemaReady(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	// Ordinary A04 standard steps are harmless and must not prevent rollback.
	agentRunFixtureCreate(t, NewAgentRunModel(db), agentRunFixtureSpec(1))
	if err := agentDrawApplySQL(t, db, "down", -1); err != nil {
		t.Fatalf("standard steps blocked safe rollback: %v", err)
	}
	if err := agentDrawApplySQL(t, db, "up", -1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_orders(user_id,order_no,type,amount,business_key) VALUES(1,'guard-order','consume',0,'agent_draw:fixture')"); err != nil {
		t.Fatal(err)
	}
	if err := agentDrawApplySQL(t, db, "down", -1); err == nil {
		t.Fatal("destructive rollback accepted existing business ledger")
	}
	if err := aiDrawSchemaReady(context.Background(), db); err != nil {
		t.Fatalf("rollback guard removed schema before refusing: %v", err)
	}
}
