package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/function"
	"service/model"
)

const drawTemplateBody = `{"scene":"ai_draw_single","payload":{"template_id":10,"user_prompt":"front","generate_count":2},"idempotency_key":"first","expected_price":40}`

func (f *genFixture) drawRoutes(db *sql.DB) {
	r := gin.New()
	codes := model.NewCodeSessionRedisModel(db, f.client)
	group := r.Group("/api/v1/miniprogram", TokenAuthRequired(codes), MiniprogramBannedBlock(model.NewUserModel(db)))
	RegisterAIRoutes(group, codes, model.NewUserRedisModel(db, f.client), model.NewAIPricingModel(db, f.client), model.NewAITaskModel(db), model.NewStoneRecordModel(db), model.NewUserOrderModel(db), nil, model.NewAIToolModel(db), model.NewTemplateModel(db), model.NewTemplateUnlockModel(db))
	f.route = r
}

func drawRequest(t *testing.T, user int, body string) *http.Request {
	t.Helper()
	token, err := function.GenerateToken(fmt.Sprintf("generate-%d", user))
	if err != nil {
		t.Fatal(err)
	}
	return signedProfileGateJSONRequest(t, "/api/v1/miniprogram/ai/draw", token, "fixture-device", []byte(body))
}

func checkDrawReason(t *testing.T, response string, reason string) {
	t.Helper()
	var obj struct {
		Msg  string
		Data struct{ Reason string }
	}
	if json.Unmarshal([]byte(response), &obj) != nil || obj.Data.Reason != reason {
		t.Errorf("expected reason %s, got %.160s", reason, response)
	}
	if reason == "confirmation_required" && !strings.Contains(obj.Msg, "升级") {
		t.Error("missing upgrade instruction")
	}
	if reason == "price_changed" && !strings.Contains(obj.Msg, "刷新") {
		t.Error("missing refresh instruction")
	}
}
func (f *genFixture) draw(t *testing.T, user int, body string, status int, reason string) string {
	t.Helper()
	w := httptest.NewRecorder()
	f.route.ServeHTTP(w, drawRequest(t, user, body))
	if w.Code != status {
		t.Errorf("status=%d want %d: %.160s", w.Code, status, w.Body.String())
	}
	if reason != "" {
		checkDrawReason(t, w.Body.String(), reason)
	}
	return w.Body.String()
}

func (f *genFixture) checkDraw(t *testing.T, wantBalance, wantCount int64) {
	t.Helper()
	var balance, records, orders, tasks, debit, paid, charge int64
	err := f.db.QueryRow(`SELECT (SELECT stones FROM users WHERE id=1),
		(SELECT COUNT(*) FROM stone_records WHERE user_id=1 AND type='consume'),
		(SELECT COUNT(*) FROM user_orders WHERE user_id=1 AND type='consume' AND order_category='ai' AND status='success'),
		(SELECT COUNT(*) FROM ai_tasks WHERE user_id=1),
		(SELECT COALESCE(SUM(amount),0) FROM stone_records WHERE user_id=1),
		(SELECT -COALESCE(SUM(amount),0) FROM user_orders WHERE user_id=1),
		(SELECT COALESCE(SUM(stones_used),0) FROM ai_tasks WHERE user_id=1)`).Scan(&balance, &records, &orders, &tasks, &debit, &paid, &charge)
	if err != nil {
		t.Fatal(err)
	}
	if balance != wantBalance || records != wantCount || orders != wantCount || tasks != wantCount || debit != 100-wantBalance || paid != debit || charge != debit {
		t.Errorf("balance=%d, records/orders/tasks=%d/%d/%d, ledger/order/task=%d/%d/%d; want balance=%d and count=%d", balance, records, orders, tasks, debit, paid, charge, wantBalance, wantCount)
	}
}

func TestTemplateGenerateConfirmationMySQL(t *testing.T) {
	f := newGenFixture(t)
	for _, body := range []string{"", "{}", `{"idempotency_key":"once"}`, `{"expected_price":20}`} {
		checkDrawReason(t, f.post(t, 1, 10, body, 409), "confirmation_required")
	}
	f.check(t, 100, 0)
	confirmed := `{"idempotency_key":"once","expected_price":20}`
	original := f.post(t, 1, 10, confirmed, 200)
	checkDrawReason(t, f.post(t, 1, 10, `{"idempotency_key":"once","expected_price":21}`, 409), "request_conflict")
	checkDrawReason(t, f.post(t, 1, 11, confirmed, 409), "request_conflict")
	f.exec(t, "UPDATE ai_pricing SET stones=17 WHERE scene='ai_draw_single'")
	if replay := f.post(t, 1, 10, confirmed, 200); replay != original {
		t.Error("same receipt was not replayed")
	}
	checkDrawReason(t, f.post(t, 1, 10, `{"idempotency_key":"again","expected_price":20}`, 409), "price_changed")
	f.check(t, 80, 1)
}

func TestTemplateDrawConfirmAndGrantMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.drawRoutes(f.db)
	f.draw(t, 2, drawTemplateBody, 403, "")
	for _, body := range []string{
		strings.Replace(drawTemplateBody, `,"expected_price":40`, "", 1),
		strings.Replace(drawTemplateBody, `,"idempotency_key":"first"`, "", 1),
		strings.Replace(drawTemplateBody, `,"idempotency_key":"first","expected_price":40`, "", 1),
	} {
		f.draw(t, 1, body, 409, "confirmation_required")
	}
	for _, body := range []string{
		strings.Replace(drawTemplateBody, `"first"`, "null", 1),
		strings.Replace(drawTemplateBody, `"first"`, `" "`, 1),
		strings.Replace(drawTemplateBody, "40", "null", 1),
		strings.Replace(drawTemplateBody, "40", "-1", 1),
		strings.Replace(drawTemplateBody, "40", `40,"expected_price":40`, 1),
		strings.Replace(drawTemplateBody, "10", `10,"template_id":11`, 1),
		strings.Replace(drawTemplateBody, "10", "10.5", 1),
		strings.Replace(drawTemplateBody, `"generate_count":2`, `"generate_count":2.5`, 1),
	} {
		f.draw(t, 1, body, 400, "")
	}
	f.draw(t, 1, strings.Replace(drawTemplateBody, "40", "20", 1), 409, "price_changed")
	f.exec(t, "UPDATE templates SET publish_scope='homepage_only' WHERE id=10")
	f.draw(t, 1, drawTemplateBody, 404, "")
	f.exec(t, "UPDATE templates SET publish_scope='square' WHERE id=10", "DELETE FROM template_unlocks")
	f.draw(t, 1, drawTemplateBody, 403, "")
	f.checkDraw(t, 100, 0)
	f.exec(t, "UPDATE templates SET creator_user_id=1,make_same_prompt='protected' WHERE id=10")
	response := f.draw(t, 1, drawTemplateBody, 200, "")
	if strings.Contains(response, "protected") {
		t.Fatal("private prompt leaked")
	}
	f.checkDraw(t, 60, 1)
	var payload string
	if err := f.db.QueryRow("SELECT request_payload FROM ai_tasks WHERE user_id=1").Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var p struct {
		Prompt string
		Hide   bool `json:"hide_prompt_in_response"`
		Count  int  `json:"generate_count"`
		Images []string
	}
	if json.Unmarshal([]byte(payload), &p) != nil || !p.Hide || p.Count != 2 || !strings.Contains(p.Prompt, "front；protected") || len(p.Images) != 1 {
		t.Fatal("prompt, count or references not frozen correctly")
	}
	f.exec(t, "UPDATE templates SET creator_user_id=2 WHERE id=10")
	f.draw(t, 1, drawTemplateBody, 403, "")
	f.checkDraw(t, 60, 1)
}

func TestTemplateDrawConcurrentReplayMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.drawRoutes(f.db)
	const n = 8
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, n)
	for i := 0; i < n; i++ {
		req := drawRequest(t, 1, drawTemplateBody)
		go func() {
			<-start
			w := httptest.NewRecorder()
			f.route.ServeHTTP(w, req)
			results <- w
		}()
	}
	close(start)
	var first string
	for i := 0; i < n; i++ {
		w := <-results
		if i == 0 {
			first = w.Body.String()
		}
		if w.Code != 200 || w.Body.String() != first {
			t.Errorf("same request returned a different result, status=%d", w.Code)
		}
	}
	f.checkDraw(t, 60, 1)
	for _, body := range []string{
		strings.Replace(drawTemplateBody, "10", "11", 1),
		strings.Replace(drawTemplateBody, "front", "side", 1),
		strings.Replace(drawTemplateBody, "40", "20", 1),
		strings.Replace(drawTemplateBody, "single", "multi", 1),
		strings.Replace(drawTemplateBody, `"generate_count":2`, `"generate_count":1`, 1),
		strings.Replace(drawTemplateBody, `"user_prompt":"front"`, `"user_prompt":"front","nested":{"id":1}`, 1),
	} {
		f.draw(t, 1, body, 409, "request_conflict")
	}
	f.exec(t, "UPDATE users SET stones=0 WHERE id=1", "UPDATE ai_pricing SET stones=99 WHERE scene='ai_draw_single'", "UPDATE templates SET make_same_prompt='changed' WHERE id=10")
	reordered := `{"expected_price":40,"payload":{"user_prompt":"front","generate_count":2,"template_id":10},"scene":"ai_draw_single","idempotency_key":"first"}`
	if replay := f.draw(t, 1, reordered, 200, ""); replay != first {
		t.Error("reordered retry lost original response")
	}
	f.exec(t, "UPDATE users SET stones=100 WHERE id=1", "UPDATE ai_pricing SET stones=20 WHERE scene='ai_draw_single'", "UPDATE user_orders SET user_deleted=1 WHERE user_id=1", "DELETE FROM ai_tasks WHERE user_id=1")
	f.draw(t, 1, drawTemplateBody, 409, "request_conflict")
	var balance, orders int
	if err := f.db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM user_orders WHERE user_id=1) FROM users WHERE id=1").Scan(&balance, &orders); err != nil || balance != 100 || orders != 1 {
		t.Fatal("deleted task was charged again")
	}
}

func TestTemplateDrawFaultAndCommitMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.exec(t, "UPDATE ai_tools SET detail_description='',preset_reference_images='[]',style_presets='[]',default_prompt='tool',usage_tips_content='' WHERE id=999")
	f.drawRoutes(f.db)
	body := strings.Replace(drawTemplateBody, `"template_id":10`, `"template_id":10,"tool_id":999`, 1)
	for _, tc := range []struct{ table, op string }{{"users", "UPDATE"}, {"stone_records", "INSERT"}, {"user_orders", "INSERT"}, {"ai_tasks", "INSERT"}, {"ai_tools", "UPDATE"}} {
		t.Run(tc.table, func(t *testing.T) {
			f.exec(t, "CREATE TRIGGER draw_fail BEFORE "+tc.op+" ON "+tc.table+" FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='write failed'")
			defer f.exec(t, "DROP TRIGGER draw_fail")
			f.draw(t, 1, body, 500, "")
			f.checkDraw(t, 100, 0)
		})
	}
	f.drawRoutes(dbWithFailedCommit(t, f.db, genMySQLEnv))
	f.draw(t, 1, body, 500, "")
	f.checkDraw(t, 100, 0)
	f.drawRoutes(dbWithLostCommit(t, f.db, genMySQLEnv))
	first := f.draw(t, 1, body, 200, "")
	f.checkDraw(t, 60, 1)
	f.drawRoutes(f.db)
	if retry := f.draw(t, 1, body, 200, ""); retry != first {
		t.Error("lost commit could not be reconciled")
	}
	f.checkDraw(t, 60, 1)
	var count int
	if err := f.db.QueryRow("SELECT usage_count FROM ai_tools WHERE id=999").Scan(&count); err != nil || count != 1 {
		t.Fatal("tool counted more than once")
	}
}

func TestTemplateDrawReplayOnlyMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.drawRoutes(f.db)
	query := strings.Replace(drawTemplateBody, `"scene"`, `"replay_only":true,"scene"`, 1)
	f.draw(t, 1, query, 409, "receipt_not_found")
	f.checkDraw(t, 100, 0)
	first := f.draw(t, 1, drawTemplateBody, 200, "")
	f.checkDraw(t, 60, 1)
	f.exec(t, "UPDATE users SET stones=0 WHERE id=1")
	if replay := f.draw(t, 1, query, 200, ""); first != replay {
		t.Error("query-only could not recover a paid draw")
	}
	f.draw(t, 1, strings.Replace(query, "first", "unknown", 1), 409, "receipt_not_found")
	f.draw(t, 1, strings.Replace(query, "front", "other", 1), 409, "request_conflict")
	f.draw(t, 1, strings.Replace(query, `,"idempotency_key":"first"`, "", 1), 400, "")
}

func TestTemplateDrawFreshAuthorizationMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.drawRoutes(f.db)
	// Hold an uncommitted revocation. Observe the actual InnoDB waiter before
	// allowing it to commit, so the test cannot pass by winning a timing race.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM template_unlocks WHERE user_id=1 AND template_id=10"); err != nil {
		t.Fatal(err)
	}
	request := drawRequest(t, 1, drawTemplateBody).WithContext(ctx)
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		f.route.ServeHTTP(w, request)
		done <- w.Code
	}()
	for {
		var waiting bool
		if err := f.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM performance_schema.data_lock_waits w
		JOIN performance_schema.data_locks l ON l.ENGINE_LOCK_ID=w.REQUESTING_ENGINE_LOCK_ID
		WHERE l.OBJECT_SCHEMA=DATABASE() AND l.OBJECT_NAME='template_unlocks')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case status := <-done:
			t.Fatalf("grant read did not wait for revocation, status=%d", status)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if status := <-done; status != 403 {
		t.Fatalf("revoked grant admitted request, status=%d", status)
	}
	f.checkDraw(t, 100, 0)
}

func TestTemplateDrawRefundAndIndependentRequestMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.drawRoutes(f.db)
	f.db.SetMaxOpenConns(1)
	first := f.draw(t, 1, drawTemplateBody, 200, "")
	var response struct {
		Data struct {
			TaskNo string `json:"task_no"`
		}
	}
	if err := json.Unmarshal([]byte(first), &response); err != nil || len(response.Data.TaskNo) != 32 {
		t.Fatal("invalid task number")
	}
	store := model.NewAIDrawStore(f.db)
	settlement := model.AIDrawSettlement{TaskNo: response.Data.TaskNo, Status: "success", GeneratedCount: 1}
	for i := 0; i < 2; i++ {
		task, err := store.Settle(t.Context(), settlement)
		if err != nil || task.ChargedStones != 40 || task.RefundedStones != 20 || task.StonesUsed != 20 {
			t.Fatalf("partial refund failed: %v", err)
		}
		if replay := f.draw(t, 1, drawTemplateBody, 200, ""); replay != first {
			t.Fatal("retry lost settled receipt")
		}
	}
	second := f.draw(t, 1, strings.Replace(drawTemplateBody, "first", "second", 1), 200, "")
	if second == first {
		t.Fatal("new generation was incorrectly collapsed")
	}
	var balance, refunds, orders int
	err := f.db.QueryRow(`SELECT stones,(SELECT COUNT(*) FROM stone_records WHERE user_id=1 AND type='task' AND amount=20),
		(SELECT COUNT(*) FROM user_orders WHERE user_id=1 AND amount=-40) FROM users WHERE id=1`).Scan(&balance, &refunds, &orders)
	if err != nil || balance != 40 || refunds != 1 || orders != 2 {
		t.Fatalf("balance=%d refunds=%d orders=%d error=%v", balance, refunds, orders, err)
	}
}

func TestTemplateDrawLegacyAndInvalidLookupMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.drawRoutes(f.db)
	f.draw(t, 1, `{"scene":"ai_draw_single","payload":{},"replay_only":true}`, 400, "")
	f.draw(t, 1, `{"scene":"ai_draw_single","payload":{},"expected_price":20,"idempotency_key":"missing-template"}`, 400, "")
	f.draw(t, 1, `{"scene":"ai_draw_single","payload":{"template_id":10},"expected_price":20,"idempotency_key":"k","replay_only":null}`, 400, "")
	f.checkDraw(t, 100, 0)
	first := f.draw(t, 1, `{"scene":"ai_draw_single","payload":{"prompt":"plain"}}`, 200, "")
	second := f.draw(t, 1, `{"scene":"ai_draw_single","payload":{"prompt":"plain"}}`, 200, "")
	if first == second {
		t.Fatal("ordinary drawings lost independent task IDs")
	}
	f.checkDraw(t, 60, 2)
	f.exec(t, "UPDATE ai_pricing SET stones=0 WHERE scene='ai_draw_single'")
	f.draw(t, 1, `{"scene":"ai_draw_single","payload":{"template_id":10}}`, 200, "")
	f.checkDraw(t, 60, 3)
}
