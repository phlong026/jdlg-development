package route

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/config"
	"service/internal/testmysql"
	"service/model"
)

func TestVirtualPayLogOrderBoundaryMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	logs := model.NewXPayMessageLogModel(db)
	if err := logs.InitTable(); err != nil {
		t.Fatal(err)
	}
	exec := func(stmt string, vals ...any) {
		t.Helper()
		if _, err := db.Exec(stmt, vals...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE user_orders(order_no VARCHAR(64) PRIMARY KEY,user_id BIGINT NOT NULL)")
	exec("CREATE TABLE users(id BIGINT PRIMARY KEY,username VARCHAR(64) NOT NULL)")
	exec("INSERT INTO users VALUES (1,'client-one'),(2,'AA-12')")
	exec("INSERT INTO user_orders VALUES ('AA-12',1),('different',2)")
	const exact = "AA-12"
	add := func(order, event string) {
		exec("INSERT INTO xpay_message_logs(event,openid,out_trade_no) VALUES(?,?,?)", event, "fixture", order)
	}
	add(exact, "xpay_refund_notify")
	add(exact, "xpay_refund_conflict")
	// All arrive after the matching receipts and would displace both on page one.
	for i := 0; i < 12; i++ {
		add(fmt.Sprintf("AA-12-%d", i), "xpay_refund_notify")
	}
	add("different", "xpay_refund_notify")
	add("aa-12", "xpay_coin_pay_notify")
	// Log timestamps have only second precision. Pin all values to the same
	// instant so page boundaries also exercise the identifier tie-breaker.
	exec("UPDATE xpay_message_logs SET created_at='2026-12-14 10:00:00'")
	router := gin.New()
	RegisterVirtualPayManagementRoutes(router.Group("/management"), &config.Config{}, VirtualPayDeps{XPayMessageLogModel: logs})
	get := func(q string, status int) ([]*model.XPayMessageLog, int) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/management/virtualpay/logs?"+q, nil))
		if w.Code != status {
			t.Fatalf("query %q status %d, want %d", q, w.Code, status)
		}
		var result struct {
			Data struct {
				List  []*model.XPayMessageLog
				Total int
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data.List, result.Data.Total
	}
	for i, event := range []string{"xpay_refund_conflict", "xpay_refund_notify"} {
		list, total := get(fmt.Sprintf("keyword=AA-12&order_no=AA-12&page=%d&page_size=1", i+1), 200)
		if len(list) != 1 || total != 2 || list[0].OutTradeNo != exact || list[0].Event != event || list[0].UserID != 1 {
			t.Errorf("order filter must precede count and paging: page=%d total=%d size=%d", i+1, total, len(list))
		}
	}
	if list, total := get("order_no=AA-12&event=xpay_refund_conflict&processed=false", 200); total != 1 || len(list) != 1 || list[0].Event != "xpay_refund_conflict" {
		t.Fatal("combined filters changed")
	}
	if list, total := get("order_no=aa-12", 200); len(list) != 1 || total != 1 || list[0].OutTradeNo != "aa-12" || list[0].UserID != 0 || list[0].Username != "" {
		t.Error("a case-variant receipt inherited another order's customer")
	}
	if list, total := get("order_no=AA-1%25", 200); len(list) != 0 || total != 0 {
		t.Error("order_no became a wildcard search")
	}
	if list, total := get("keyword=AA-12&page_size=100", 200); len(list) != 16 || total != 16 {
		t.Error("legacy keyword no longer covers users and partial matches", len(list), total)
	}
	for _, s := range []string{"", " ", "AA-12 ", strings.Repeat("A", 65)} {
		get("order_no="+url.QueryEscape(s), 400)
	}
	get("order_no=AA-12&order_no=different", 400)
}
