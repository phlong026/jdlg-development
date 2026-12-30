package route

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"service/internal/testmysql"
	"service/model"
)

func TestManualReviewOrderUsesOneTraceableTicketWithoutMovingFunds(t *testing.T) {
	db := testmysql.Open(t, "JDLG_ORDER_REVIEW_TEST_MYSQL_DSN")
	for _, statement := range []string{
		`CREATE TABLE users(id BIGINT UNSIGNED PRIMARY KEY,username VARCHAR(64) NOT NULL,user_type VARCHAR(32) NOT NULL,stones BIGINT NOT NULL DEFAULT 0,password VARCHAR(255) NOT NULL DEFAULT '',openid VARCHAR(128) NULL,unionid VARCHAR(128) NULL,can_withdraw TINYINT NOT NULL DEFAULT 0,created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP) ENGINE=InnoDB`,
		`CREATE TABLE user_profiles(user_id BIGINT UNSIGNED PRIMARY KEY,nickname VARCHAR(64) NOT NULL DEFAULT '') ENGINE=InnoDB`,
		`CREATE TABLE user_orders(
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,user_id BIGINT UNSIGNED NOT NULL,designer_user_id BIGINT UNSIGNED NOT NULL DEFAULT 0,template_id BIGINT UNSIGNED NULL,
			order_no VARCHAR(64) NOT NULL UNIQUE,type VARCHAR(32) NOT NULL,order_category VARCHAR(32) NOT NULL DEFAULT '',amount BIGINT NOT NULL DEFAULT 0,status VARCHAR(32) NOT NULL,
			review_status VARCHAR(32) NOT NULL DEFAULT 'not_applicable',title VARCHAR(255) NOT NULL DEFAULT '',description VARCHAR(512) NOT NULL DEFAULT '',pay_channel VARCHAR(16) NOT NULL DEFAULT 'wechatpay',
			pay_mode VARCHAR(32) NULL,product_id VARCHAR(64) NULL,amount_fen BIGINT NULL,deliver_reported TINYINT(1) NOT NULL DEFAULT 0,deliver_report_attempts INT NOT NULL DEFAULT 0,
			openid VARCHAR(64) NULL,xpay_env TINYINT UNSIGNED NULL,settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0,completed_at DATETIME NULL,created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
		`INSERT INTO users(id,username,user_type,stones) VALUES(41,'review-user','miniprogram',100)`,
		`INSERT INTO user_profiles VALUES(41,'资金核对客户')`,
		`INSERT INTO user_orders(id,user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,amount_fen,settlement_version,completed_at) VALUES(7,41,'review-success','recharge','recharge',100,'success','virtualpay','short_series_coin',1000,4,NOW())`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	tickets := model.NewSupportTicketModel(db)
	if err := tickets.InitTable(); err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(sessions.Sessions("test", cookie.NewStore([]byte("test-only-cookie-signing-key-32-bytes"))))
	group := router.Group("/api")
	orders := model.NewUserOrderModel(db)
	RegisterOrderManagementRoutes(group, orders, nil, nil, nil, tickets, nil, nil)
	RegisterSupportTicketManagementRoutes(group, tickets)

	first := performOrderReviewRequest(t, router, http.MethodPost, "/api/orders/7/support-ticket", `{}`)
	var firstPayload struct {
		Data struct {
			ID      int64 `json:"id"`
			Existed bool  `json:"existed"`
		} `json:"data"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &firstPayload); err != nil || first.Code != http.StatusOK || firstPayload.Data.ID <= 0 || firstPayload.Data.Existed {
		t.Fatalf("first create code=%d body=%s err=%v", first.Code, first.Body.String(), err)
	}
	second := performOrderReviewRequest(t, router, http.MethodPost, "/api/orders/7/support-ticket", `{}`)
	var secondPayload struct {
		Data struct {
			ID      int64 `json:"id"`
			Existed bool  `json:"existed"`
		} `json:"data"`
	}
	if err := json.Unmarshal(second.Body.Bytes(), &secondPayload); err != nil || secondPayload.Data.ID != firstPayload.Data.ID || !secondPayload.Data.Existed {
		t.Fatalf("second create was not idempotent: body=%s err=%v", second.Body.String(), err)
	}

	detail := performOrderReviewRequest(t, router, http.MethodGet, "/api/support-tickets/"+jsonNumber(firstPayload.Data.ID), "")
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), "待资金核对") || !strings.Contains(detail.Body.String(), "关闭工单") {
		t.Fatalf("ticket does not explain the manual review boundary: code=%d body=%s", detail.Code, detail.Body.String())
	}
	performOrderReviewRequest(t, router, http.MethodPost, "/api/support-tickets/"+jsonNumber(firstPayload.Data.ID)+"/resolution-note", `{"resolution_note":"已核对历史证据；本次只记录结论，未执行发放或退款"}`)
	performOrderReviewRequest(t, router, http.MethodPost, "/api/support-tickets/"+jsonNumber(firstPayload.Data.ID)+"/status", `{"status":"closed"}`)

	var ticketCount, stones, settlementVersion int
	var ticketStatus, note, orderStatus string
	var closed bool
	if err := db.QueryRow(`SELECT COUNT(*),MAX(status),MAX(resolution_note),MAX(closed_at IS NOT NULL) FROM support_tickets WHERE source_type='order' AND source_id='7'`).Scan(&ticketCount, &ticketStatus, &note, &closed); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT status,settlement_version FROM user_orders WHERE id=7`).Scan(&orderStatus, &settlementVersion); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones); err != nil {
		t.Fatal(err)
	}
	if ticketCount != 1 || ticketStatus != "closed" || !closed || !strings.Contains(note, "未执行发放或退款") {
		t.Fatalf("ticket trace incomplete: count=%d status=%q note=%q closed=%v", ticketCount, ticketStatus, note, closed)
	}
	if orderStatus != "success" || settlementVersion != 4 || stones != 100 {
		t.Fatalf("closing ticket moved funds/order: status=%q version=%d stones=%d", orderStatus, settlementVersion, stones)
	}
}

func performOrderReviewRequest(t *testing.T, router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code >= http.StatusBadRequest {
		t.Fatalf("%s %s returned %d: %s", method, path, response.Code, response.Body.String())
	}
	return response
}

func jsonNumber(value int64) string {
	return strconv.FormatInt(value, 10)
}
