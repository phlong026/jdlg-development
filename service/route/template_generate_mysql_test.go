package route

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"service/function"
	"service/internal/testmysql"
	"service/model"
)

const genMySQLEnv = "JDLG_TEST_MYSQL_DSN"
const genKeyBody = `{"idempotency_key":"once","expected_price":20}`

type genFixture struct {
	db     *sql.DB
	client *redis.Client
	route  *gin.Engine
}

func newGenFixture(t *testing.T) *genFixture {
	t.Helper()
	db := testmysql.Open(t, genMySQLEnv)
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { client.Close() })
	for _, init := range []func() error{
		model.NewUserModel(db).InitTable, model.NewUserRedisModel(db, client).InitStonesColumn,
		model.NewTemplateModel(db).InitTable, model.NewTemplateUnlockModel(db).InitTable,
		model.NewAIPricingModel(db, client).InitTable, model.NewStoneRecordModel(db).InitTable,
		model.NewUserOrderModel(db).InitTable, model.NewAITaskModel(db).InitTable, model.NewAIToolModel(db).InitTable,
	} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	f := &genFixture{db: db, client: client}
	f.exec(t,
		"INSERT INTO users(id,username,stones) VALUES (1,'buyer',100),(2,'other',100)",
		"INSERT INTO ai_tasks(id,task_no,user_id,scene,request_payload,status) VALUES (5,'source',2,'ai_draw_single','{\"tool_id\":999,\"prompt\":\"original\"}','success')",
		"INSERT INTO ai_tools(id,code,name,category,short_description) VALUES (999,'fixture','fixture','fixture','fixture')",
		`INSERT INTO templates(id,name,category,description,thumbnail,preview_url,images,internal_prompt,price,is_free,status,creator,original_task_id)
		VALUES (10,'paid','villa','','','','["https://example.org/image.jpg"]','private',40,0,'published','test',5),
		(11,'free','villa','','','','["https://example.org/image.jpg"]','private',0,1,'published','test',5)`,
		"INSERT INTO template_unlocks(user_id,template_id) VALUES (1,10)")
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	for _, user := range []int64{1, 2} {
		session := model.CodeSession{SessionID: fmt.Sprintf("generate-%d", user), UserID: user, DeviceID: "fixture-device"}
		raw, err := json.Marshal(session)
		if err != nil {
			t.Fatal(err)
		}
		if err := client.HSet(context.Background(), "code_session:session:"+session.SessionID, "data", raw).Err(); err != nil {
			t.Fatal(err)
		}
	}
	f.use(db)
	return f
}

func (f *genFixture) use(db *sql.DB) {
	r := gin.New()
	RegisterTemplateRoutes(r.Group("/api/v1/miniprogram"), model.NewTemplateModel(db), nil, nil, model.NewTemplateUnlockModel(db),
		nil, nil, nil, model.NewCodeSessionRedisModel(db, f.client), model.NewUserRedisModel(db, f.client), model.NewAIPricingModel(db, f.client),
		model.NewStoneRecordModel(db), model.NewUserOrderModel(db), nil, nil, model.NewUserModel(db), nil, model.NewAITaskModel(db), model.NewAIToolModel(db))
	f.route = r
}

func (f *genFixture) exec(t *testing.T, statements ...string) {
	t.Helper()
	for _, s := range statements {
		if _, err := f.db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
}

func genRequest(t *testing.T, user, id int, body string) *http.Request {
	t.Helper()
	token, err := function.GenerateToken(fmt.Sprintf("generate-%d", user))
	if err != nil {
		t.Fatal(err)
	}
	return signedProfileGateJSONRequest(t, fmt.Sprintf("/api/v1/miniprogram/templates/%d/generate", id), token, "fixture-device", []byte(body))
}

func (f *genFixture) post(t *testing.T, user, id int, body string, status int) string {
	t.Helper()
	w := httptest.NewRecorder()
	f.route.ServeHTTP(w, genRequest(t, user, id, body))
	if w.Code != status {
		t.Errorf("status=%d want %d: %.150s", w.Code, status, w.Body.String())
	}
	return w.Body.String()
}

func (f *genFixture) check(t *testing.T, wantBalance, wantCount int64) {
	t.Helper()
	var balance, records, orders, tasks, downloads, tools, debit, paid, charge int64
	err := f.db.QueryRow(`SELECT (SELECT stones FROM users WHERE id=1),
		(SELECT COUNT(*) FROM stone_records WHERE user_id=1 AND type='consume'),
		(SELECT COUNT(*) FROM user_orders WHERE user_id=1 AND type='consume' AND status='success'),
		(SELECT COUNT(*) FROM ai_tasks WHERE user_id=1),
		(SELECT download_count FROM templates WHERE id=10),
		(SELECT usage_count FROM ai_tools WHERE id=999),
		(SELECT COALESCE(SUM(amount),0) FROM stone_records WHERE user_id=1),
		(SELECT -COALESCE(SUM(amount),0) FROM user_orders WHERE user_id=1),
		(SELECT COALESCE(SUM(stones_used),0) FROM ai_tasks WHERE user_id=1)`).Scan(&balance, &records, &orders, &tasks, &downloads, &tools, &debit, &paid, &charge)
	if err != nil {
		t.Fatal(err)
	}
	if balance != wantBalance || records != wantCount || orders != wantCount || tasks != wantCount || downloads != wantCount || tools != wantCount || debit != 100-wantBalance || paid != debit || charge != debit {
		t.Errorf("balance=%d, records/orders/tasks/downloads/tools=%d/%d/%d/%d/%d, ledger/order/task=%d/%d/%d; want balance=%d and count=%d", balance, records, orders, tasks, downloads, tools, debit, paid, charge, wantBalance, wantCount)
	}
}

func TestTemplateGenerateAtomicMySQL(t *testing.T) {
	f := newGenFixture(t)
	// A compensating credit is not possible if the database also rejects that write.
	f.exec(t, `CREATE TRIGGER no_compensation BEFORE UPDATE ON users FOR EACH ROW
		BEGIN IF NEW.stones>OLD.stones THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='no refund'; END IF; END`)
	for _, tc := range []struct{ table, op string }{{"stone_records", "INSERT"}, {"user_orders", "INSERT"}, {"ai_tasks", "INSERT"}, {"ai_tools", "UPDATE"}, {"templates", "UPDATE"}} {
		t.Run(tc.table, func(t *testing.T) {
			f.exec(t, "CREATE TRIGGER gen_fail BEFORE "+tc.op+" ON "+tc.table+" FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='write failed'")
			defer f.exec(t, "DROP TRIGGER gen_fail")
			f.post(t, 1, 10, genKeyBody, 500)
			f.check(t, 100, 0)
		})
	}
	f.post(t, 1, 10, genKeyBody, 200)
	f.check(t, 80, 1)
}

func TestTemplateGenerateCommitOutcomeMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.use(dbWithFailedCommit(t, f.db, genMySQLEnv))
	f.post(t, 1, 10, genKeyBody, 500)
	f.check(t, 100, 0)
	f.use(dbWithLostCommit(t, f.db, genMySQLEnv))
	got := f.post(t, 1, 10, genKeyBody, 200)
	f.check(t, 80, 1)
	f.use(f.db)
	if replay := f.post(t, 1, 10, genKeyBody, 200); replay != got {
		t.Error("retry did not recover original task")
	}
	f.check(t, 80, 1)
}

func TestTemplateGenerateConcurrentReplayMySQL(t *testing.T) {
	f := newGenFixture(t)
	const n = 8
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, n)
	for i := 0; i < n; i++ {
		req := genRequest(t, 1, 10, genKeyBody)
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
	f.check(t, 80, 1)
}

func TestTemplateGeneratePriceAndPermissionMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.post(t, 2, 10, genKeyBody, 403)
	f.exec(t, "UPDATE templates SET publish_scope='homepage_only' WHERE id=10")
	f.post(t, 1, 10, genKeyBody, 404)
	f.exec(t, "UPDATE templates SET publish_scope='square' WHERE id=10")
	if _, err := model.NewAIPricingModel(f.db, f.client).GetByScene("ai_draw_single"); err != nil {
		t.Fatal(err)
	}
	f.exec(t, "UPDATE ai_pricing SET stones=101 WHERE scene='ai_draw_single'")
	f.post(t, 1, 10, `{"idempotency_key":"once","expected_price":101}`, 402)
	f.check(t, 100, 0)
	f.exec(t, "UPDATE ai_pricing SET stones=27 WHERE scene='ai_draw_single'")
	const confirmed = `{"idempotency_key":"once","expected_price":27}`
	got := f.post(t, 1, 10, confirmed, 200)
	f.check(t, 73, 1)
	f.exec(t, "UPDATE ai_pricing SET stones=105 WHERE scene='ai_draw_single'")
	if replay := f.post(t, 1, 10, confirmed, 200); replay != got {
		t.Error("replay repriced committed generation")
	}
	f.exec(t, "DELETE FROM template_unlocks")
	f.post(t, 1, 10, confirmed, 403)
	f.check(t, 73, 1)
}

func TestTemplateGenerateKeysAndLegacyMySQL(t *testing.T) {
	f := newGenFixture(t)
	for _, body := range []string{`{"idempotency_key":""}`, `{"idempotency_key":null}`, `{"idempotency_key":42}`, `{"expected_price":null}`, `{"expected_price":-1}`, `{"expected_price":12.5}`, `{"idempotency_key":"ok"}{}`} {
		f.post(t, 1, 10, body, 400)
	}
	f.post(t, 1, 10, `{"expected_price":19}`, 409)
	f.check(t, 100, 0)
	// Legacy calls may only submit an unconfirmed task when it costs zero.
	f.exec(t, "UPDATE ai_pricing SET stones=0 WHERE scene='ai_draw_single'")
	first := f.post(t, 1, 10, "", 200)
	second := f.post(t, 1, 10, "{}", 200)
	if first == second {
		t.Error("independent zero-cost legacy calls were collapsed")
	}
	f.check(t, 100, 2)
	f.exec(t, "UPDATE ai_pricing SET stones=20 WHERE scene='ai_draw_single'")
	paid := f.post(t, 1, 10, genKeyBody, 200)
	f.check(t, 80, 3)
	f.post(t, 1, 11, genKeyBody, 409)
	other := f.post(t, 2, 11, genKeyBody, 200)
	if other == paid {
		t.Error("idempotency key leaked across users")
	}
	f.exec(t, "UPDATE user_orders SET user_deleted=1 WHERE user_id=1", "DELETE FROM ai_tasks WHERE user_id=1")
	f.post(t, 1, 10, genKeyBody, 409)
	var balance, count int
	if err := f.db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM user_orders WHERE user_id=1) FROM users WHERE id=1").Scan(&balance, &count); err != nil || balance != 80 || count != 3 {
		t.Fatalf("deleted history charged again: balance=%d orders=%d, err=%v", balance, count, err)
	}
}

func TestTemplateGenerateReceiptAndMissingDataMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.db.SetMaxOpenConns(1)
	f.exec(t, "RENAME TABLE template_unlocks TO missing_unlocks")
	f.post(t, 1, 10, genKeyBody, 500)
	f.exec(t, "RENAME TABLE missing_unlocks TO template_unlocks", "UPDATE ai_tools SET id=1000 WHERE id=999")
	f.post(t, 1, 10, genKeyBody, 500)
	f.exec(t, "UPDATE ai_tools SET id=999 WHERE id=1000")
	f.check(t, 100, 0)
	first := f.post(t, 1, 10, genKeyBody, 200)
	f.check(t, 80, 1)
	// Refunds change the task's net debit. A replay must return the original
	// response without reviving a failed task or posting another debit.
	f.exec(t, `UPDATE ai_tasks SET status='failed',stones_used=0,result_payload='{"refunded_stones":20}' WHERE user_id=1`,
		"UPDATE users SET stones=100 WHERE id=1", "INSERT INTO stone_records(user_id,type,amount) VALUES(1,'task',20)")
	if replay := f.post(t, 1, 10, genKeyBody, 200); replay != first {
		t.Error("retry lost original charged amount")
	}
	f.exec(t, "UPDATE user_orders SET amount=-21 WHERE user_id=1")
	f.post(t, 1, 10, genKeyBody, 409)
	f.exec(t, "UPDATE user_orders SET amount=-20,template_id=11 WHERE user_id=1")
	f.post(t, 1, 10, genKeyBody, 409)
	f.exec(t, "UPDATE user_orders SET template_id=10 WHERE user_id=1", `UPDATE ai_tasks SET request_payload='{"template_id":11}' WHERE user_id=1`)
	f.post(t, 1, 10, genKeyBody, 409)
	var balance, count int
	if err := f.db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM ai_tasks WHERE user_id=1) FROM users WHERE id=1").Scan(&balance, &count); err != nil || balance != 100 || count != 1 {
		t.Fatalf("inconsistent receipt mutated data: balance=%d tasks=%d, err=%v", balance, count, err)
	}
}

func TestTemplateGenerateCurrentAuthorStillPaysDrawFeeMySQL(t *testing.T) {
	f := newGenFixture(t)
	f.exec(t, "DELETE FROM template_unlocks", "UPDATE templates SET creator_user_id=1 WHERE id=10")
	f.post(t, 1, 10, "{}", 409)
	f.check(t, 100, 0)
	f.post(t, 1, 10, genKeyBody, 200)
	f.check(t, 80, 1)
	f.exec(t, "UPDATE templates SET creator_user_id=2 WHERE id=10")
	f.post(t, 1, 10, genKeyBody, 403)
	f.check(t, 80, 1)
}
