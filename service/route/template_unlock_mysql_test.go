package route

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"service/function"
	"service/internal/testmysql"
	"service/model"
)

const unlockTestDSN = "JDLG_TEST_MYSQL_DSN"

// Production DDL, Gin handler, signature verification and session lookup. The
// only external state is an ephemeral schema on the loopback test server.
type unlockFixture struct {
	db     *sql.DB
	router *gin.Engine
	tokens map[int64]string
}

func newUnlockFixture(t *testing.T) *unlockFixture {
	t.Helper()
	db := testmysql.Open(t, unlockTestDSN)
	for _, init := range []func() error{
		model.NewUserModel(db).InitTable, model.NewUserRedisModel(db, nil).InitStonesColumn,
		model.NewTemplateModel(db).InitTable, model.NewTemplateUnlockModel(db).InitTable,
		model.NewStoneRecordModel(db).InitTable, model.NewUserOrderModel(db).InitTable,
	} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	f := &unlockFixture{db: db, tokens: make(map[int64]string)}
	f.exec(t, "INSERT INTO users(id,username,stones) VALUES (1,'buyer',1000),(2,'author',100)")
	for _, creator := range []int64{2, 1, 0} {
		item := &model.Template{Name: "样例", Category: "villa", Status: "published", Price: 10, CreatorUserID: creator, Images: "[]"}
		if err := model.NewTemplateModel(db).Create(item); err != nil {
			t.Fatal(err)
		}
	}
	f.register(t, db)
	return f
}

func (f *unlockFixture) register(t *testing.T, db *sql.DB) {
	t.Helper()
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { redisClient.Close() })
	for _, id := range []int64{1, 2} {
		s := model.CodeSession{SessionID: fmt.Sprintf("unlock-%d", id), DeviceID: "fixture-device", UserID: id}
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := redisClient.HSet(context.Background(), "code_session:session:"+s.SessionID, "data", raw).Err(); err != nil {
			t.Fatal(err)
		}
		token, err := function.GenerateToken(s.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		f.tokens[id] = token
	}
	f.router = gin.New()
	RegisterTemplateRoutes(f.router.Group("/api/v1/miniprogram"), model.NewTemplateModel(db), nil, nil, model.NewTemplateUnlockModel(db), nil, nil, nil, model.NewCodeSessionRedisModel(db, redisClient), model.NewUserRedisModel(db, nil), nil, model.NewStoneRecordModel(db), model.NewUserOrderModel(db), nil, nil, nil, nil, nil, nil)
}

func (f *unlockFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *unlockFixture) request(t *testing.T, userID, templateID int64, body string) *http.Request {
	t.Helper()
	return signedProfileGateJSONRequest(t, fmt.Sprintf("/api/v1/miniprogram/templates/%d/unlock", templateID), f.tokens[userID], "fixture-device", []byte(body))
}

func (f *unlockFixture) send(t *testing.T, req *http.Request, want int) string {
	t.Helper()
	out := httptest.NewRecorder()
	f.router.ServeHTTP(out, req)
	var got struct {
		Code int
		Data struct {
			Unlocked bool
			Reason   string
		}
	}
	if json.Unmarshal(out.Body.Bytes(), &got) != nil || out.Code != want || (want == 200 && (!got.Data.Unlocked || got.Code != 0)) || (want != 200 && (got.Data.Unlocked || got.Code != want)) || strings.Contains(out.Body.String(), "forced failure") {
		t.Errorf("got %d %.150s, want %d and consistent envelope", out.Code, out.Body.String(), want)
	}
	return got.Data.Reason
}

type unlockState struct{ buyer, author, unlocks, orders, debits, credits int64 }

func (f *unlockFixture) check(t *testing.T, want unlockState) {
	t.Helper()
	var s unlockState
	err := f.db.QueryRow(`SELECT (SELECT stones FROM users WHERE id=1),(SELECT stones FROM users WHERE id=2),
        (SELECT COUNT(*) FROM template_unlocks),(SELECT COUNT(*) FROM user_orders),
        (SELECT COUNT(*) FROM stone_records WHERE type='consume'),(SELECT COUNT(*) FROM stone_records WHERE type='task')`).
		Scan(&s.buyer, &s.author, &s.unlocks, &s.orders, &s.debits, &s.credits)
	if err != nil {
		t.Fatal(err)
	}
	if s != want {
		t.Errorf("wallet/ledger mismatch: got %+v, want %+v", s, want)
	}
}

func TestTemplateUnlockAtomicWritesMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	for _, tc := range []struct{ name, event, condition string }{
		{"debit", "UPDATE ON users", "NEW.id=1"},
		{"debit record", "INSERT ON stone_records", "NEW.user_id=1"},
		{"order", "INSERT ON user_orders", "TRUE"},
		{"entitlement", "INSERT ON template_unlocks", "TRUE"},
		{"credit", "UPDATE ON users", "NEW.id=2"},
		{"credit record", "INSERT ON stone_records", "NEW.user_id=2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.exec(t, `CREATE TRIGGER force_error BEFORE `+tc.event+` FOR EACH ROW BEGIN IF `+tc.condition+` THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='forced failure'; END IF; END`)
			t.Cleanup(func() { f.exec(t, "DROP TRIGGER force_error"); f.reset(t) })
			f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 500)
			f.check(t, unlockState{buyer: 1000, author: 100})
		})
	}
	f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 200)
	f.check(t, unlockState{990, 110, 1, 1, 1, 1})
}

func (f *unlockFixture) reset(t *testing.T) {
	t.Helper()
	for _, q := range []string{"DELETE FROM template_unlocks", "DELETE FROM stone_records", "DELETE FROM user_orders", "UPDATE users SET stones=IF(id=1,1000,100)", "UPDATE templates SET price=10,is_free=0,status='published',publish_scope='square',description=''"} {
		f.exec(t, q)
	}
}

func TestTemplateUnlockRulesMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	empty := unlockState{buyer: 1000, author: 100}
	for _, tc := range []struct {
		name, setup, body string
		status            int
		state             unlockState
		reason            string
	}{
		{"free", "UPDATE templates SET is_free=1", "{}", 200, empty, ""},
		{"zero", "UPDATE templates SET price=0", "{}", 200, empty, ""},
		{"detail cannot load", "UPDATE templates SET description=NULL", "{}", 500, empty, ""},
		{"draft", "UPDATE templates SET status='draft'", "{}", 404, empty, ""},
		{"homepage only", "UPDATE templates SET publish_scope='homepage_only'", "{}", 404, empty, ""},
		{"insufficient", "UPDATE templates SET price=1001", `{"expected_price":1001}`, 402, empty, ""},
		{"price changed", "UPDATE templates SET price=12", `{"expected_price":10}`, 409, empty, "price_changed"},
		{"bad price", "", `{"expected_price":-1}`, 400, empty, ""},
		{"null price", "", `{"expected_price":null}`, 400, empty, ""},
		{"author overflow", fmt.Sprintf("UPDATE users SET stones=%d WHERE id=2", math.MaxInt64), `{"expected_price":10}`, 500, unlockState{buyer: 1000, author: math.MaxInt64}, ""},
		{"legacy charge missing grant", `INSERT INTO user_orders(user_id,designer_user_id,template_id,order_no,type,order_category,amount,status,title) VALUES(1,2,1,'legacy','culture','template',-10,'success','模板解锁')`, "{}", 409, unlockState{buyer: 1000, author: 100, orders: 1}, "order_conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() { f.reset(t) })
			if tc.setup != "" {
				f.exec(t, tc.setup)
			}
			if got := f.send(t, f.request(t, 1, 1, tc.body), tc.status); got != tc.reason {
				t.Errorf("got reason %q, want %q", got, tc.reason)
			}
			f.check(t, tc.state)
		})
	}
}

func TestTemplateUnlockConcurrentMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	start := make(chan struct{})
	requests := make([]*http.Request, 20)
	for i := range requests {
		requests[i] = f.request(t, 1, 1, `{"expected_price":10}`)
	}
	done := make(chan struct{}, len(requests))
	for _, req := range requests {
		go func() {
			defer func() { done <- struct{}{} }()
			<-start
			f.send(t, req, 200)
		}()
	}
	close(start)
	for range requests {
		<-done
	}
	f.check(t, unlockState{990, 110, 1, 1, 1, 1})
	f.exec(t, "UPDATE templates SET price=1200 WHERE id=1")
	f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 200)
	f.check(t, unlockState{990, 110, 1, 1, 1, 1})
}

func TestTemplateUnlockCommitRecoveryMySQL(t *testing.T) {
	for _, commit := range []bool{true, false} {
		t.Run(fmt.Sprintf("committed=%t", commit), func(t *testing.T) {
			f := newUnlockFixture(t)
			if commit {
				f.register(t, dbWithLostCommit(t, f.db, unlockTestDSN))
				f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 200)
				f.check(t, unlockState{990, 110, 1, 1, 1, 1})
			} else {
				f.register(t, dbWithFailedCommit(t, f.db, unlockTestDSN))
				f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 500)
				f.check(t, unlockState{buyer: 1000, author: 100})
			}
			// No compensating credit or second debit after the client retries.
			f.register(t, f.db)
			f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 200)
			f.check(t, unlockState{990, 110, 1, 1, 1, 1})
		})
	}
}

func TestTemplateUnlockMissingOrInvalidReadMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	f.exec(t, "RENAME TABLE template_unlocks TO grants_offline")
	f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 500)
	f.exec(t, "RENAME TABLE grants_offline TO template_unlocks")
	f.check(t, unlockState{buyer: 1000, author: 100})
	f.exec(t, "UPDATE templates SET creator_user_id=999 WHERE id=1")
	f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 500)
	f.check(t, unlockState{buyer: 1000, author: 100})
}

func TestTemplateUnlockSettlementDetailsMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	for _, tc := range []struct {
		name        string
		id, creator int64
		review      string
		state       unlockState
	}{
		{"creator", 1, 2, "pending_review", unlockState{990, 110, 1, 1, 1, 1}},
		{"platform", 3, 0, "not_applicable", unlockState{990, 100, 1, 1, 1, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() { f.reset(t) })
			f.send(t, f.request(t, 1, tc.id, `{"expected_price":10}`), 200)
			f.send(t, f.request(t, 1, tc.id, ""), 200)
			f.check(t, tc.state)
			var order, grant, debit, credit int64
			err := f.db.QueryRow(`SELECT
                (SELECT COUNT(*) FROM user_orders WHERE user_id=1 AND template_id=? AND designer_user_id=? AND type='culture' AND order_category='template' AND review_status=? AND amount=-10 AND status='success' AND completed_at IS NOT NULL),
                (SELECT COUNT(*) FROM template_unlocks WHERE user_id=1 AND template_id=?),
                (SELECT COUNT(*) FROM stone_records WHERE user_id=1 AND template_id=? AND scene_desc='模板解锁' AND amount=10 AND type='consume'),
                (SELECT COUNT(*) FROM stone_records WHERE user_id=? AND template_id=? AND scene_desc='模板付费' AND amount=10 AND type='task')`,
				tc.id, tc.creator, tc.review, tc.id, tc.id, tc.creator, tc.id).Scan(&order, &grant, &debit, &credit)
			if err != nil || order != 1 || grant != 1 || debit != 1 || credit != tc.state.credits {
				t.Fatalf("incorrect transaction detail: order=%d grant=%d debit=%d credit=%d err=%v", order, grant, debit, credit, err)
			}
		})
	}
}

func TestTemplateUnlockOppositeTransfersMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	start := make(chan struct{})
	done := make(chan struct{}, 2)
	for _, id := range []int64{1, 2} {
		req := f.request(t, id, id, `{"expected_price":10}`)
		go func() {
			defer func() { done <- struct{}{} }()
			<-start
			f.send(t, req, 200)
		}()
	}
	close(start)
	<-done
	<-done
	f.check(t, unlockState{1000, 100, 2, 2, 2, 2})
}

func TestTemplateUnlockPriceContract(t *testing.T) {
	for _, body := range []string{"", "{}", " { } "} {
		if value, ok := templateUnlockPrice(httptest.NewRequest("POST", "/", strings.NewReader(body))); !ok || value != nil {
			t.Errorf("legacy body rejected: %q", body)
		}
	}
	for _, amount := range []int64{0, 10, math.MaxInt64} {
		body := fmt.Sprintf(`{"expected_price":%d}`, amount)
		if value, ok := templateUnlockPrice(httptest.NewRequest("POST", "/", strings.NewReader(body))); !ok || value == nil || *value != amount {
			t.Errorf("wrong price for %q", body)
		}
	}
	for _, body := range []string{
		"null", "[]", "{}{}", "not-json", `{"price":10}`, `{"expected_price":10,"expected_price":11}`,
		`{"expected_price":1.2}`, `{"expected_price":-1}`, `{"expected_price":null}`, `{"expected_price":"10"}`,
		`{"expected_price":9223372036854775808}`,
	} {
		if _, ok := templateUnlockPrice(httptest.NewRequest("POST", "/", strings.NewReader(body))); ok {
			t.Errorf("accepted invalid price %q", body)
		}
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"expected_price":10}`))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	if _, ok := templateUnlockPrice(req); ok {
		t.Error("accepted price not covered by the body signature")
	}
}

func TestTemplateUnlockConcurrentRepriceMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	tx, err := f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE templates SET price=15 WHERE id=1"); err != nil {
		t.Fatal(err)
	}

	// The in-flight change holds the template. A stale nonlocking read would
	// accept the old offer while the editor still owns the row.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req := f.request(t, 1, 1, `{"expected_price":10}`).WithContext(ctx)
	f.send(t, req, 500)
	if ctx.Err() != context.DeadlineExceeded {
		t.Fatal("purchase did not wait for the template edit")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 409)
	f.check(t, unlockState{buyer: 1000, author: 100})
	f.send(t, f.request(t, 1, 1, `{"expected_price":15}`), 200)
	f.check(t, unlockState{985, 115, 1, 1, 1, 1})
}

func TestTemplateUnlockDetailFailsClosedMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	f.exec(t, "RENAME TABLE template_unlocks TO grants_offline")
	req := signedProfileGateRequest(t, "/api/v1/miniprogram/templates/1/detail", f.tokens[1], "fixture-device")
	out := httptest.NewRecorder()
	f.router.ServeHTTP(out, req)
	if out.Code != http.StatusInternalServerError || !strings.Contains(out.Body.String(), "获取模板解锁状态失败") || strings.Contains(out.Body.String(), "template_unlocks") {
		t.Fatalf("detail should report unavailable access, got %d %.150s", out.Code, out.Body.String())
	}
}

func TestTemplateUnlockRequiresConfirmedPriceOnFirstPurchaseMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	for _, body := range []string{"", "{}", " { } "} {
		if reason := f.send(t, f.request(t, 1, 1, body), 409); reason != "confirmation_required" {
			t.Errorf("unconfirmed first charge was not blocked: %s", reason)
		}
		f.check(t, unlockState{buyer: 1000, author: 100})
	}
	f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 200)
	f.send(t, f.request(t, 1, 1, "{}"), 200)
	f.check(t, unlockState{990, 110, 1, 1, 1, 1})
}

// A valid session can outlive a ban. The transaction itself must recheck
// eligibility after waiting for the wallet, even if the gateway already did.
func TestTemplateUnlockBlockedBuyerMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	req := f.request(t, 1, 1, `{"expected_price":10}`)
	f.exec(t, "UPDATE users SET status='banned' WHERE id=1")
	f.send(t, req, 403)
	f.check(t, unlockState{buyer: 1000, author: 100})
}

func TestTemplateUnlockAuthorDoesNotBuyOwnTemplateMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	f.exec(t, "UPDATE users SET stones=0 WHERE id=1")
	assertDetail := func(want bool) {
		t.Helper()
		out := httptest.NewRecorder()
		f.router.ServeHTTP(out, signedProfileGateRequest(t, "/api/v1/miniprogram/templates/2/detail", f.tokens[1], "fixture-device"))
		var body struct{ Data struct{ Unlocked *bool } }
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &body) != nil || body.Data.Unlocked == nil || *body.Data.Unlocked != want {
			t.Fatalf("detail returned status %d, want unlocked=%t", out.Code, want)
		}
	}
	assertDetail(true)
	f.exec(t, "UPDATE users SET stones=1000 WHERE id=1")
	f.send(t, f.request(t, 1, 2, `{"expected_price":10}`), 200)
	f.check(t, unlockState{buyer: 1000, author: 100})
	f.exec(t, "UPDATE users SET stones=0 WHERE id=1")
	for _, body := range []string{"{}", `{"expected_price":10}`} {
		f.send(t, f.request(t, 1, 2, body), 200)
	}
	f.check(t, unlockState{author: 100})
	f.exec(t, "UPDATE templates SET creator_user_id=2 WHERE id=2")
	assertDetail(false)
	f.send(t, f.request(t, 1, 2, `{"expected_price":10}`), 402)
	f.check(t, unlockState{author: 100})
}
