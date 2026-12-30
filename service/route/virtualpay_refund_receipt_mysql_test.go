package route

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"service/component/virtualpay"
	"service/config"
	"service/internal/testmysql"
	"service/model"
	"service/officialaccount"
)

func refundReceiptFixture(t *testing.T) (*model.UserOrderModel, *model.UserMembershipModel, string) {
	t.Helper()
	return refundOrderFixture(t, true)
}

// settledRefundFixture is a paid order that was never refunded locally.
func settledRefundFixture(t *testing.T) (*model.UserOrderModel, *model.UserMembershipModel, string) {
	t.Helper()
	orders, memberships, no := refundOrderFixture(t, false)
	if err := model.NewSupportTicketModel(orders.DB).InitTable(); err != nil {
		t.Fatal(err)
	}
	return orders, memberships, no
}

func refundOrderFixture(t *testing.T, refundedLocally bool) (*model.UserOrderModel, *model.UserMembershipModel, string) {
	t.Helper()
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	orders := model.NewUserOrderModel(db)
	if err := orders.InitTable(); err != nil {
		t.Fatal(err)
	}
	memberships := model.NewUserMembershipModel(db)
	if err := memberships.InitTable(); err != nil {
		t.Fatal(err)
	}
	env := 0
	const orderNo = "refund-receipt-order"
	if err := orders.CreateVirtualPayOrder(&model.VirtualPayOrderInput{
		UserID: 41, OpenID: "openid-41", OrderNo: orderNo, Type: "recharge",
		OrderCategory: "recharge", Amount: 100, AmountFen: 100, PayMode: "short_series_coin", XPayEnv: &env,
	}); err != nil {
		t.Fatal(err)
	}
	testmysql.InstallRechargeMembershipSnapshots(t, db)
	for _, init := range []func() error{model.NewStoneRecordModel(db).InitTable, model.NewMembershipPlanModel(db).InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	for _, stmt := range []string{
		"CREATE TABLE users(id BIGINT UNSIGNED PRIMARY KEY,stones BIGINT UNSIGNED NOT NULL, username VARCHAR(128) NOT NULL)",
		"INSERT INTO users(id,stones,username) VALUES(41,0,'original-payer')",
		"INSERT INTO membership_plans(plan_code,title,recharge_amount_fen,duration_days) VALUES('month','月卡',100,30)",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := model.SettleRechargeOrder(db, model.RechargeSettlementInput{OrderNo: orderNo, PayChannel: "virtualpay", AmountFen: 100}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if refundedLocally {
		order, err := orders.GetByOrderNo(orderNo)
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := orders.ClaimVirtualPayRefunding(order.ID, "RF"+orderNo)
		if err != nil || !claimed {
			t.Fatalf("claim refund: claimed=%v err=%v", claimed, err)
		}
	}
	return orders, memberships, orderNo
}

func assertRefundState(t *testing.T, orders *model.UserOrderModel, memberships *model.UserMembershipModel, orderNo, wantOrder, wantMembership string) {
	t.Helper()
	order, err := orders.GetByOrderNo(orderNo)
	if err != nil {
		t.Fatal(err)
	}
	var membershipStatus string
	if err := memberships.DB.QueryRow(`SELECT status FROM user_memberships WHERE source_order_no=?`, orderNo).Scan(&membershipStatus); err != nil {
		t.Fatal(err)
	}
	if order.Status != wantOrder || membershipStatus != wantMembership {
		t.Fatalf("order=%s membership=%s, want %s/%s", order.Status, membershipStatus, wantOrder, wantMembership)
	}
}

func TestRefundReceiptRequiresSuccessfulMatchingEvidence(t *testing.T) {
	t.Run("failed receipt is acknowledged without reclaiming", func(t *testing.T) {
		orders, memberships, orderNo := refundReceiptFixture(t)
		retCode := 5
		err := dispatchXPayEvent(context.Background(), &xpayInnerFields{
			Event: "xpay_refund_notify", OutTradeNo: orderNo, RetCode: &retCode,
			MchRefundID: "RF" + orderNo, RetMsg: "failed",
		}, &config.Config{}, VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships})
		if err != nil {
			t.Fatalf("failed receipt must be ACK-able: %v", err)
		}
		assertRefundState(t, orders, memberships, orderNo, "refunding", "active")
	})

	t.Run("missing or conflicting identity stays for review", func(t *testing.T) {
		for _, mchID := range []string{"", "RF-other-order"} {
			orders, memberships, orderNo := refundReceiptFixture(t)
			retCode := 0
			err := dispatchXPayEvent(context.Background(), &xpayInnerFields{
				Event: "xpay_refund_notify", OutTradeNo: orderNo, RetCode: &retCode, MchRefundID: mchID,
			}, &config.Config{}, VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships})
			if err != nil {
				t.Fatalf("ambiguous receipt must be ACK-able: %v", err)
			}
			assertRefundState(t, orders, memberships, orderNo, "refunding", "active")
		}
	})

	t.Run("conflicting order or refund amount stays for review", func(t *testing.T) {
		for _, mutate := range []func(*xpayInnerFields){
			func(receipt *xpayInnerFields) { receipt.OrderIDConflict = true; receipt.MchOrderID = "other-order" },
			func(receipt *xpayInnerFields) { wrong := int64(99); receipt.RefundFee = &wrong },
		} {
			orders, memberships, orderNo := refundReceiptFixture(t)
			retCode := 0
			receipt := &xpayInnerFields{
				Event: "xpay_refund_notify", OutTradeNo: orderNo, RetCode: &retCode, MchRefundID: "RF" + orderNo,
			}
			mutate(receipt)
			if err := dispatchXPayEvent(context.Background(), receipt, &config.Config{}, VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships}); err != nil {
				t.Fatalf("ambiguous receipt must be ACK-able: %v", err)
			}
			assertRefundState(t, orders, memberships, orderNo, "refunding", "active")
		}
	})

	t.Run("missing receipt amount or historical zero order amount stays for review", func(t *testing.T) {
		for _, historicalZero := range []bool{false, true} {
			orders, memberships, orderNo := refundReceiptFixture(t)
			if historicalZero {
				if _, err := orders.DB.Exec(`UPDATE user_orders SET amount_fen=NULL WHERE order_no=?`, orderNo); err != nil {
					t.Fatal(err)
				}
			}
			retCode := 0
			receipt := &xpayInnerFields{
				Event: "xpay_refund_notify", OutTradeNo: orderNo, RetCode: &retCode, MchRefundID: "RF" + orderNo,
			}
			if historicalZero {
				full := int64(100)
				receipt.RefundFee = &full
			}
			if err := dispatchXPayEvent(context.Background(), receipt, &config.Config{}, VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships}); err != nil {
				t.Fatalf("unverifiable amount must be ACK-able: %v", err)
			}
			assertRefundState(t, orders, memberships, orderNo, "refunding", "active")
		}
	})

	t.Run("matching success is idempotent", func(t *testing.T) {
		orders, memberships, orderNo := refundReceiptFixture(t)
		retCode := 0
		receipt := &xpayInnerFields{
			Event: "xpay_refund_notify", OutTradeNo: orderNo, RetCode: &retCode,
			MchRefundID: "RF" + orderNo, WxRefundID: "wx-refund-41",
		}
		full := int64(100)
		receipt.RefundFee = &full
		deps := VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships}
		if err := dispatchXPayEvent(context.Background(), receipt, &config.Config{}, deps); err != nil {
			t.Fatal(err)
		}
		if err := dispatchXPayEvent(context.Background(), receipt, &config.Config{}, deps); err != nil {
			t.Fatalf("duplicate: %v", err)
		}
		assertRefundState(t, orders, memberships, orderNo, "refunded", "revoked")
		identity, err := orders.GetVirtualPayRefundIdentity(orderNo)
		if err != nil {
			t.Fatal(err)
		}
		if identity.MchRefundID != "RF"+orderNo || identity.WxRefundID != "wx-refund-41" {
			t.Fatalf("refund identity not persisted: %+v", identity)
		}
	})

	t.Run("membership write failure remains retryable", func(t *testing.T) {
		orders, memberships, orderNo := refundReceiptFixture(t)
		retCode := 0
		receipt := &xpayInnerFields{
			Event: "xpay_refund_notify", OutTradeNo: orderNo, RetCode: &retCode,
			MchRefundID: "RF" + orderNo,
		}
		full := int64(100)
		receipt.RefundFee = &full
		deps := VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships}
		if _, err := memberships.DB.Exec(`RENAME TABLE user_memberships TO user_memberships_unavailable`); err != nil {
			t.Fatal(err)
		}
		if err := dispatchXPayEvent(context.Background(), receipt, &config.Config{}, deps); err == nil {
			t.Fatal("membership storage failure was swallowed")
		}
		var status string
		if err := orders.DB.QueryRow(`SELECT status FROM user_orders WHERE order_no=?`, orderNo).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != "refunding" {
			t.Fatalf("failed settlement published terminal state: %s", status)
		}
		if _, err := memberships.DB.Exec(`RENAME TABLE user_memberships_unavailable TO user_memberships`); err != nil {
			t.Fatal(err)
		}
		if err := dispatchXPayEvent(context.Background(), receipt, &config.Config{}, deps); err != nil {
			t.Fatalf("retry: %v", err)
		}
		assertRefundState(t, orders, memberships, orderNo, "refunded", "revoked")
	})
}

func TestVerifyRefundingOrderQueryIsObservationalOnly(t *testing.T) {
	orders, memberships, orderNo := refundReceiptFixture(t)
	if _, err := orders.DB.Exec(`UPDATE user_orders SET pay_mode='short_series_goods' WHERE order_no=?`, orderNo); err != nil {
		t.Fatal(err)
	}
	deps := VirtualPayDeps{
		UserOrderModel: orders, UserMembershipModel: memberships,
		GetAccessToken: func(string, string) (string, error) { return "token", nil },
		QueryVirtualPayOrder: func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStateUserRefunded}, nil
		},
	}
	state, err := verifyRefundingOrderAgainstWechat(context.Background(), &config.Config{}, deps, orderNo)
	if err != nil || state != virtualpay.OrderStateUserRefunded {
		t.Fatalf("state=%s err=%v", state, err)
	}
	assertRefundState(t, orders, memberships, orderNo, "refunding", "active")
}

func TestVerifyRefundingCoinOrderDoesNotQueryCashOrder(t *testing.T) {
	orders, _, orderNo := refundReceiptFixture(t)
	called := false
	deps := VirtualPayDeps{
		UserOrderModel: orders,
		GetAccessToken: func(string, string) (string, error) {
			called = true
			return "token", nil
		},
		QueryVirtualPayOrder: func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			called = true
			return nil, nil
		},
	}
	if _, err := verifyRefundingOrderAgainstWechat(context.Background(), &config.Config{}, deps, orderNo); err == nil {
		t.Fatal("coin refund unexpectedly accepted cash-order query path")
	}
	if called {
		t.Fatal("coin refund called cash-order provider")
	}
}

func TestRefundReplayUsesStoredRawReceipt(t *testing.T) {
	orders, memberships, orderNo := refundReceiptFixture(t)
	logs := model.NewXPayMessageLogModel(orders.DB)
	if err := logs.InitTable(); err != nil {
		t.Fatal(err)
	}
	// Metadata looks actionable, but the authenticated raw receipt lacks
	// RetCode/refund IDs. Replay must not synthesize those fields from the row.
	if err := logs.Insert(&model.XPayMessageLog{
		Event: "xpay_refund_notify", OutTradeNo: orderNo,
		RawPayload: `{"Event":"xpay_refund_notify","MchOrderId":"` + orderNo + `"}`,
	}); err != nil {
		t.Fatal(err)
	}
	var logID int64
	if err := orders.DB.QueryRow(`SELECT id FROM xpay_message_logs WHERE out_trade_no=?`, orderNo).Scan(&logID); err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterVirtualPayManagementRoutes(router.Group(""), &config.Config{}, VirtualPayDeps{
		UserOrderModel: orders, UserMembershipModel: memberships, XPayMessageLogModel: logs,
	})
	req := httptest.NewRequest(http.MethodPost, "/virtualpay/xpay-logs/"+fmt.Sprint(logID)+"/replay", nil)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
	}
	assertRefundState(t, orders, memberships, orderNo, "refunding", "active")
}

func TestFailedRefundPushPersistsRawReceiptAndAcknowledges(t *testing.T) {
	orders, memberships, orderNo := refundReceiptFixture(t)
	logs := model.NewXPayMessageLogModel(orders.DB)
	if err := logs.InitTable(); err != nil {
		t.Fatal(err)
	}
	keys := enabledOfficialConfig(t)
	cfg := &config.Config{
		Wechat:     config.WechatConfig{AppID: keys.AppID},
		VirtualPay: config.VirtualPayConfig{Enabled: true, MessageToken: keys.CallbackToken, MessageEncodingAESKey: keys.EncodingAESKey},
	}
	router := gin.New()
	RegisterWXMsgRoutes(router.Group("/api/v1"), cfg, VirtualPayDeps{
		UserOrderModel: orders, UserMembershipModel: memberships, XPayMessageLogModel: logs,
	})
	plain := []byte(`{"Event":"xpay_refund_notify","MchOrderId":"` + orderNo + `","RetCode":5,"RetMsg":"provider rejected","MchRefundId":"RF` + orderNo + `"}`)
	encrypted := encryptOfficialRouteEvent(t, keys, plain)
	body, err := json.Marshal(map[string]string{"Encrypt": encrypted})
	if err != nil {
		t.Fatal(err)
	}
	signature := officialaccount.SignCallback(keys.CallbackToken, "1700000000", "nonce", encrypted)
	path := "/api/v1/wxmsg/push?timestamp=1700000000&nonce=nonce&msg_signature=" + signature
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)))
	if resp.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
	}
	var raw string
	var processed bool
	if err := orders.DB.QueryRow(`SELECT raw_payload, processed FROM xpay_message_logs WHERE out_trade_no=? AND event='xpay_refund_notify'`, orderNo).Scan(&raw, &processed); err != nil {
		t.Fatal(err)
	}
	if raw != string(plain) || processed {
		t.Fatalf("raw receipt not retained for review: processed=%v raw=%s", processed, raw)
	}
	assertRefundState(t, orders, memberships, orderNo, "refunding", "active")
}

func TestLaterSuccessfulRefundReceiptReplacesPendingEvidenceAndReplays(t *testing.T) {
	orders, memberships, orderNo := refundReceiptFixture(t)
	logs := model.NewXPayMessageLogModel(orders.DB)
	if err := logs.InitTable(); err != nil {
		t.Fatal(err)
	}
	keys := enabledOfficialConfig(t)
	cfg := &config.Config{
		Wechat:     config.WechatConfig{AppID: keys.AppID},
		VirtualPay: config.VirtualPayConfig{Enabled: true, MessageToken: keys.CallbackToken, MessageEncodingAESKey: keys.EncodingAESKey},
	}
	pushRouter := gin.New()
	deps := VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships, XPayMessageLogModel: logs}
	RegisterWXMsgRoutes(pushRouter.Group("/api/v1"), cfg, deps)
	postPush := func(plain []byte) *httptest.ResponseRecorder {
		t.Helper()
		encrypted := encryptOfficialRouteEvent(t, keys, plain)
		body, err := json.Marshal(map[string]string{"Encrypt": encrypted})
		if err != nil {
			t.Fatal(err)
		}
		signature := officialaccount.SignCallback(keys.CallbackToken, "1700000000", "nonce", encrypted)
		path := "/api/v1/wxmsg/push?timestamp=1700000000&nonce=nonce&msg_signature=" + signature
		resp := httptest.NewRecorder()
		pushRouter.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)))
		return resp
	}

	failed := []byte(`{"Event":"xpay_refund_notify","MchOrderId":"` + orderNo + `","RetCode":5,"MchRefundId":"RF` + orderNo + `"}`)
	if resp := postPush(failed); resp.Code != http.StatusOK {
		t.Fatalf("failed receipt status=%d body=%s", resp.Code, resp.Body.String())
	}
	if _, err := memberships.DB.Exec(`RENAME TABLE user_memberships TO user_memberships_unavailable`); err != nil {
		t.Fatal(err)
	}
	success := []byte(`{"Event":"xpay_refund_notify","MchOrderId":"` + orderNo + `","RetCode":0,"MchRefundId":"RF` + orderNo + `","WxRefundId":"wx-replay","RefundFee":100}`)
	if resp := postPush(success); resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("membership failure status=%d body=%s", resp.Code, resp.Body.String())
	}
	var logID int64
	var raw string
	var processed bool
	if err := orders.DB.QueryRow(`SELECT id, raw_payload, processed FROM xpay_message_logs WHERE out_trade_no=? AND event='xpay_refund_notify'`, orderNo).Scan(&logID, &raw, &processed); err != nil {
		t.Fatal(err)
	}
	if raw != string(success) || processed {
		t.Fatalf("pending evidence did not advance to successful receipt: processed=%v raw=%s", processed, raw)
	}
	if _, err := memberships.DB.Exec(`RENAME TABLE user_memberships_unavailable TO user_memberships`); err != nil {
		t.Fatal(err)
	}

	management := gin.New()
	RegisterVirtualPayManagementRoutes(management.Group(""), cfg, deps)
	resp := httptest.NewRecorder()
	management.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/virtualpay/xpay-logs/"+fmt.Sprint(logID)+"/replay", nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("replay status=%d body=%s", resp.Code, resp.Body.String())
	}
	assertRefundState(t, orders, memberships, orderNo, "refunded", "revoked")
	if err := orders.DB.QueryRow(`SELECT processed FROM xpay_message_logs WHERE id=?`, logID).Scan(&processed); err != nil {
		t.Fatal(err)
	}
	if !processed {
		t.Fatal("successful replay did not mark receipt processed")
	}
}

// A refund started outside this system (merchant platform, App Store) carries
// no local attempt. Its success receipt still means the payer has the money
// back, so a settled order must not stay settled.
func TestRefundReceiptClosesAnOrderRefundedOutsideTheSystem(t *testing.T) {
	receiptFor := func(orderNo string, refundFee int64) *xpayInnerFields {
		retCode := 0
		return &xpayInnerFields{
			Event: "xpay_refund_notify", OutTradeNo: orderNo, OpenID: "openid-41", RetCode: &retCode,
			MchRefundID: "EXT" + orderNo, WxRefundID: "wx-refund-1", RefundFee: &refundFee,
		}
	}

	t.Run("whole-order success closes the order and reclaims membership", func(t *testing.T) {
		orders, memberships, orderNo := settledRefundFixture(t)
		deps := VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships}
		if err := dispatchXPayEvent(context.Background(), receiptFor(orderNo, 100), &config.Config{}, deps); err != nil {
			t.Fatalf("external refund receipt: %v", err)
		}
		assertRefundState(t, orders, memberships, orderNo, "refunded", "revoked")
		if err := dispatchXPayEvent(context.Background(), receiptFor(orderNo, 100), &config.Config{}, deps); err != nil {
			t.Fatalf("repeated receipt: %v", err)
		}
		assertRefundState(t, orders, memberships, orderNo, "refunded", "revoked")
	})

	t.Run("an amount other than the whole order stays for review", func(t *testing.T) {
		orders, memberships, orderNo := settledRefundFixture(t)
		if err := dispatchXPayEvent(context.Background(), receiptFor(orderNo, 60), &config.Config{}, VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships}); err != nil {
			t.Fatalf("partial receipt must be ACK-able: %v", err)
		}
		assertRefundState(t, orders, memberships, orderNo, "success", "active")
	})

	t.Run("a receipt from another payer stays for review", func(t *testing.T) {
		orders, memberships, orderNo := settledRefundFixture(t)
		receipt := receiptFor(orderNo, 100)
		receipt.OpenID = "openid-other"
		if err := dispatchXPayEvent(context.Background(), receipt, &config.Config{}, VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships}); err != nil {
			t.Fatalf("foreign receipt must be ACK-able: %v", err)
		}
		assertRefundState(t, orders, memberships, orderNo, "success", "active")
	})
}

func TestExternalRefundRequiresExactEvidenceAndDurableFundReview(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*xpayInnerFields)
	}{
		{"unknown payer", func(r *xpayInnerFields) { r.OpenID = "" }},
		{"missing refund identifiers", func(r *xpayInnerFields) { r.MchRefundID = ""; r.WxRefundID = "" }},
		{"different environment", func(r *xpayInnerFields) { r.Env = refundNumber(1) }},
		{"ambiguous fee", func(r *xpayInnerFields) {
			r.Raw = bytes.ReplaceAll(r.Raw, []byte(`"RefundFee":100`), []byte(`"RefundFee":40,"RefundFee":100`))
		}},
		{"unknown historical amount", nil},
		{"settlement on hold", nil},
		{"review unavailable", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orders, memberships, no := settledRefundFixture(t)
			db := orders.DB
			tickets := model.NewSupportTicketModel(db)
			logs := model.NewXPayMessageLogModel(db)
			for _, init := range []func() error{tickets.InitTable, logs.InitTable} {
				if err := init(); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "unknown historical amount":
				if _, err := db.Exec("UPDATE user_orders SET amount_fen=NULL"); err != nil {
					t.Fatal(err)
				}
			case "settlement on hold":
				if _, err := db.Exec("UPDATE user_orders SET settlement_version=4"); err != nil {
					t.Fatal(err)
				}
			case "review unavailable":
				if _, err := db.Exec("CREATE TRIGGER fail_ticket BEFORE INSERT ON support_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='review unavailable'"); err != nil {
					t.Fatal(err)
				}
			}
			deps := VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships, SupportTicketModel: tickets, XPayMessageLogModel: logs}
			raw := []byte(fmt.Sprintf(`{"Event":"xpay_refund_notify","MchOrderId":%q,"OpenId":"openid-41","MchRefundId":"external-41","WxRefundId":"wx-41","RefundFee":100,"RetCode":0,"Env":0}`, no))
			r, err := extractInnerFields(raw)
			if err != nil {
				t.Fatal(err)
			}
			if tc.mutate != nil {
				tc.mutate(r)
			}
			err = dispatchXPayEvent(t.Context(), r, &config.Config{}, deps)
			if r.RefundProcessed {
				t.Fatal("closed an unverified or unreviewable external refund")
			}
			assertRefundState(t, orders, memberships, no, "success", "active")
			if tc.name != "review unavailable" {
				return
			}
			if err == nil {
				t.Fatal("lost review failure")
			}
			var pinned int
			if err := db.QueryRow("SELECT COUNT(*) FROM xpay_message_logs WHERE event='xpay_refund_notify' AND out_trade_no=? AND pinned_success=1 AND processed=0 AND BINARY raw_payload=?", no, raw).Scan(&pinned); err != nil || pinned != 1 {
				t.Fatalf("missing durable receipt: %d %v", pinned, err)
			}
			if _, err := db.Exec("DROP TRIGGER fail_ticket"); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				r, err = extractInnerFields(raw)
				if err != nil {
					t.Fatal(err)
				}
				if err := dispatchXPayEvent(t.Context(), r, &config.Config{}, deps); err != nil || !r.RefundProcessed {
					t.Fatalf("replay %d: %v", i, err)
				}
			}
			assertRefundState(t, orders, memberships, no, "refunded", "revoked")
			for _, stmt := range []string{
				"CREATE TABLE user_profiles(user_id BIGINT UNSIGNED PRIMARY KEY,nickname VARCHAR(128) NOT NULL)",
			} {
				if _, err := db.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			router := gin.New()
			RegisterSupportTicketManagementRoutes(router.Group("/ops"), tickets)
			resp := performOrderReviewRequest(t, router, http.MethodGet, "/ops/support-tickets?source_type=external_refund&type=order&status=open&keyword="+no, "")
			var body struct {
				Data struct {
					Total int
					List  []model.SupportTicket
				}
			}
			if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil || body.Data.Total != 1 || len(body.Data.List) != 1 || body.Data.List[0].SourceID != no || body.Data.List[0].SourceType != "external_refund" || body.Data.List[0].Type != "order" {
				t.Fatalf("missing review in order queue: %s %v", resp.Body, err)
			}
			var count int
			if err := db.QueryRow(`SELECT COUNT(*) FROM support_tickets WHERE source_id=? AND source_type='external_refund' AND type='order' AND priority='high' AND status='open' AND JSON_EXTRACT(source_payload,'$.refund_fee_fen')=100 AND JSON_EXTRACT(source_payload,'$.stones')=100`, no).Scan(&count); err != nil || count != 1 {
				t.Fatalf("fund review count=%d err=%v", count, err)
			}
		})
	}
}

func TestLegacyRefundOrderWriteFailureKeepsEntitlementAndReceipt(t *testing.T) {
	orders, memberships, no := refundReceiptFixture(t)
	logs := model.NewXPayMessageLogModel(orders.DB)
	if err := logs.InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := orders.DB.Exec(`CREATE TRIGGER block_terminal BEFORE UPDATE ON user_orders FOR EACH ROW BEGIN IF NEW.status='refunded' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='order write unavailable'; END IF; END`); err != nil {
		t.Fatal(err)
	}
	raw := []byte(fmt.Sprintf(`{"Event":"xpay_refund_notify","MchOrderId":%q,"MchRefundId":%q,"WxRefundId":"verified-provider-id","OpenId":"openid-41","RefundFee":100,"RetCode":0}`, no, "RF"+no))
	deps := VirtualPayDeps{UserOrderModel: orders, UserMembershipModel: memberships, XPayMessageLogModel: logs}
	apply := func() error {
		r, err := extractInnerFields(raw)
		if err != nil {
			t.Fatal(err)
		}
		return dispatchXPayEvent(t.Context(), r, &config.Config{}, deps)
	}
	if err := apply(); err == nil {
		t.Fatal("order write failure disappeared")
	}
	assertRefundState(t, orders, memberships, no, "refunding", "active")
	var count int
	if err := orders.DB.QueryRow("SELECT COUNT(*) FROM xpay_message_logs WHERE event='xpay_refund_notify' AND out_trade_no=? AND BINARY raw_payload=? AND pinned_success=1 AND processed=0", no, raw).Scan(&count); err != nil || count != 1 {
		t.Fatalf("lost original receipt: %d %v", count, err)
	}
	if _, err := orders.DB.Exec("DROP TRIGGER block_terminal"); err != nil {
		t.Fatal(err)
	}
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	assertRefundState(t, orders, memberships, no, "refunded", "revoked")
}
