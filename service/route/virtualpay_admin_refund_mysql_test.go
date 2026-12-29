package route

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/component/virtualpay"
	"service/config"
	"service/internal/testmysql"
	"service/model"
	"service/officialaccount"
)

func refundNumber[T int | int64](v T) *T { return &v }

func adminRefundFixture(t *testing.T) (VirtualPayDeps, *model.UserOrder, *virtualpay.QueryOrderResponse) {
	t.Helper()
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	testmysql.InstallRechargeMembershipSnapshots(t, db)
	orders := model.NewUserOrderModel(db)
	memberships := model.NewUserMembershipModel(db)
	for _, init := range []func() error{orders.InitTable, memberships.InitTable, model.NewSupportTicketModel(db).InitTable, model.NewStoneRecordModel(db).InitTable, model.NewXPayMessageLogModel(db).InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("CREATE TABLE users (id BIGINT UNSIGNED PRIMARY KEY, stones BIGINT UNSIGNED NOT NULL) ENGINE=InnoDB"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO users(id,stones) VALUES(41,220)"); err != nil {
		t.Fatal(err)
	}
	const no = "merchant-admin-refund-41"
	if err := orders.CreateVirtualPayOrder(&model.VirtualPayOrderInput{UserID: 41, OpenID: "payer-41", OrderNo: no, Type: "recharge", OrderCategory: "recharge", Amount: 120, AmountFen: 1500, PayMode: "short_series_coin", XPayEnv: refundNumber(1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE user_orders SET status='success', settlement_version=? WHERE order_no=?", model.RechargeSettlementVersionAtomic, no); err != nil {
		t.Fatal(err)
	}
	order, err := orders.GetByOrderNo(no)
	if err != nil {
		t.Fatal(err)
	}
	cash := &virtualpay.QueryOrderResponse{State: virtualpay.OrderStateDelivered, ProviderStatus: refundNumber(4), EnvType: refundNumber(2), OrderType: refundNumber(0), OrderID: no, WxOrderID: "wx-payment", PayTime: time.Now().Add(-24 * time.Hour).Unix(), OpenID: "payer-41", OrderFee: refundNumber[int64](1500), PaidFee: refundNumber[int64](1350), CouponFee: refundNumber[int64](150), LeftFee: refundNumber[int64](1350)}
	deps := VirtualPayDeps{UserOrderModel: orders, UserModel: model.NewUserRedisModel(db, nil), UserMembershipModel: memberships, XPayMessageLogModel: model.NewXPayMessageLogModel(db),
		GetAccessToken: func(string, string) (string, error) { return "fixture-token", nil },
		QueryVirtualPayOrder: func(_ context.Context, token string, r virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			if token != "fixture-token" || r.Env != 1 || r.OpenID != "payer-41" || r.OutTradeNo != no {
				t.Fatalf("wrong original payment evidence %+v", r)
			}
			return cash, nil
		}}
	return deps, order, cash
}

// adminRefundEnabledConfig 打开管理端主动退款的开关（默认关闭）。
func adminRefundEnabledConfig() *config.Config {
	return &config.Config{VirtualPay: config.VirtualPayConfig{AdminRefundEnabled: true}}
}

func adminRefundCall(t *testing.T, deps VirtualPayDeps, id int64, method, action, body string) (int, map[string]any) {
	t.Helper()
	engine := gin.New()
	RegisterVirtualPayManagementRoutes(engine.Group("/management"), adminRefundEnabledConfig(), deps)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, fmt.Sprintf("/management/virtualpay/orders/%d/%s", id, action), bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec, req)
	var envelope map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return rec.Code, envelope
}

// 发起退款会预扣灵石并向微信真实退款：整套流程经真实渠道验证之前不开放。
func TestAdminRefundStaysClosedUntilEnabled(t *testing.T) {
	deps, order, _ := adminRefundFixture(t)
	engine := gin.New()
	RegisterVirtualPayManagementRoutes(engine.Group("/management"), &config.Config{}, deps)
	for _, call := range []struct{ method, action string }{
		{http.MethodGet, "refund-preview"}, {http.MethodPost, "refund"},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(call.method, fmt.Sprintf("/management/virtualpay/orders/%d/%s", order.ID, call.action), bytes.NewBufferString("{}"))
		req.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "尚未开放") {
			t.Fatalf("%s %s: status=%d body=%s", call.method, call.action, rec.Code, rec.Body.String())
		}
	}
	var status string
	var stones int64
	if err := deps.UserOrderModel.DB.QueryRow(`SELECT status FROM user_orders WHERE id=?`, order.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if err := deps.UserOrderModel.DB.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones); err != nil {
		t.Fatal(err)
	}
	if _, err := deps.UserOrderModel.GetVirtualPayRefundAttempt(context.Background(), order.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("closed refund must not leave an attempt: %v", err)
	}
	if status != "success" || stones != 220 {
		t.Fatalf("closed refund changed the order: status=%s stones=%d", status, stones)
	}
}

func TestAdminRefundHTTPUsesOriginalCashAndSettlesOnlyMatchingReceipt(t *testing.T) {
	deps, order, _ := adminRefundFixture(t)
	var sent []virtualpay.RefundOrderRequest
	deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, r virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		sent = append(sent, r)
		return &virtualpay.RefundOrderResponse{RefundOrderID: r.RefundOrderID, RefundWxOrderID: "wx-refund", PayOrderID: r.OrderID, PayWxOrderID: "wx-payment"}, nil
	}
	if code, resp := adminRefundCall(t, deps, order.ID, http.MethodGet, "refund-preview", ""); code != 200 || resp["data"].(map[string]any)["amount_fen"] != float64(1350) || resp["data"].(map[string]any)["order_amount_fen"] != float64(1500) || resp["data"].(map[string]any)["coupon_fee_fen"] != float64(150) || resp["data"].(map[string]any)["xpay_env"] != float64(1) {
		t.Fatalf("preview %d %v", code, resp)
	}
	for i := 0; i < 2; i++ {
		code, resp := adminRefundCall(t, deps, order.ID, http.MethodPost, "refund", `{"reason":"售后协商","platform":"ios"}`)
		if code != 200 {
			t.Fatalf("submit %d %v", code, resp)
		}
		info := resp["data"].(map[string]any)
		if info["refund_fee_fen"] != float64(1350) || info["refund_amount"] != float64(120) || info["status"] != "refunding" {
			t.Fatalf("refund result %v", info)
		}
	}
	if len(sent) != 1 {
		t.Fatalf("submit count %d", len(sent))
	}
	r := sent[0]
	if r.Env != 1 || r.LeftFee != 1350 || r.RefundFee != 1350 || r.OrderID != order.OrderNo || r.OpenID != "payer-41" || r.ReqFrom != 1 || r.BizMeta != "售后协商" {
		t.Fatalf("wrong wire request %+v", r)
	}
	ret := 0
	receipt := &xpayInnerFields{Event: "xpay_refund_notify", OutTradeNo: order.OrderNo, OpenID: "payer-41", MchRefundID: r.RefundOrderID, WxRefundID: "wx-refund", RetCode: &ret, RefundFee: refundNumber[int64](1500)}
	deliver := func() {
		t.Helper()
		wire, err := json.Marshal(map[string]any{"Event": receipt.Event, "MchOrderId": order.OrderNo, "OpenId": order.OpenID, "MchRefundId": receipt.MchRefundID, "WxRefundId": receipt.WxRefundID, "WxOrderId": "wx-payment", "RefundFee": receipt.RefundFee, "RetCode": receipt.RetCode})
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := extractInnerFields(wire)
		if err != nil {
			t.Fatal(err)
		}
		if err := dispatchXPayEvent(context.Background(), parsed, &config.Config{}, deps); err != nil {
			t.Fatal(err)
		}
	}
	deliver()
	before, err := deps.UserOrderModel.GetByID(order.ID)
	if err != nil || before.Status != "refunding" {
		t.Fatalf("wrong face value settled %v %v", before, err)
	}
	receipt.RefundFee = refundNumber[int64](1350)
	deliver()
	deliver()
	after, err := deps.UserOrderModel.GetByID(order.ID)
	if err != nil || after.Status != "refunded" {
		t.Fatalf("actual full refund failed %v %v", after, err)
	}
	bal, err := deps.UserModel.GetStones(order.UserID)
	if err != nil || bal != 100 {
		t.Fatalf("wallet %d %v", bal, err)
	}
}

func TestAdminRefundPreflightRejectsUnverifiedOriginalBeforeDebit(t *testing.T) {
	for _, tc := range []string{"iOS", "missing order", "missing provider environment", "wrong provider environment", "missing provider order", "missing paid time", "expired", "future", "different order", "different payer", "no type", "no left fee", "partial", "unexplained discount", "not paid", "missing env", "token failure"} {
		t.Run(tc, func(t *testing.T) {
			deps, o, cash := adminRefundFixture(t)
			switch tc {
			case "iOS":
				cash.OrderType = refundNumber(7)
			case "missing provider environment":
				cash.EnvType = nil
			case "wrong provider environment":
				cash.EnvType = refundNumber(1)
			case "missing order":
				cash.OrderID = ""
			case "missing provider order":
				cash.WxOrderID = ""
			case "missing paid time":
				cash.PayTime = 0
			case "expired":
				cash.PayTime = time.Now().Add(-366 * 24 * time.Hour).Unix()
			case "future":
				cash.PayTime = time.Now().Add(24 * time.Hour).Unix()
			case "different order":
				cash.OrderID = "another"
			case "different payer":
				cash.OpenID = "somebody-else"
			case "no type":
				cash.OrderType = nil
			case "no left fee":
				cash.LeftFee = nil
			case "partial":
				cash.LeftFee = refundNumber[int64](1250)
			case "unexplained discount":
				cash.CouponFee = nil
			case "not paid":
				cash.ProviderStatus = refundNumber(5)
			case "missing env":
				if _, err := deps.UserOrderModel.DB.Exec("UPDATE user_orders SET xpay_env=NULL WHERE id=?", o.ID); err != nil {
					t.Fatal(err)
				}
			case "token failure":
				deps.GetAccessToken = func(string, string) (string, error) { return "", errors.New("fixture unavailable") }
			}
			deps.SubmitVirtualPayRefund = func(context.Context, string, virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
				t.Fatal("preflight issued a refund")
				return nil, nil
			}
			code, resp := adminRefundCall(t, deps, o.ID, http.MethodPost, "refund", `{"platform":"android"}`)
			if code < 400 {
				t.Fatalf("unverified accepted %d %v", code, resp)
			}
			current, err := deps.UserOrderModel.GetByID(o.ID)
			if err != nil || current.Status != "success" {
				t.Fatalf("changed order %v %v", current, err)
			}
			bal, err := deps.UserModel.GetStones(o.UserID)
			if err != nil || bal != 220 {
				t.Fatalf("balance=%d %v", bal, err)
			}
		})
	}
}

func TestAdminRefundSignedSuccessSurvivesSettlementOutageAndLaterFailure(t *testing.T) {
	deps, order, _ := adminRefundFixture(t)
	deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, r virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		return &virtualpay.RefundOrderResponse{RefundOrderID: r.RefundOrderID, RefundWxOrderID: "wr-outage", PayOrderID: r.OrderID, PayWxOrderID: "wx-payment"}, nil
	}
	start := callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"expected_refund_fee_fen":1350}`)
	id := start["out_refund_no"].(string)
	keys := enabledOfficialConfig(t)
	cfg := &config.Config{Wechat: config.WechatConfig{AppID: keys.AppID}, VirtualPay: config.VirtualPayConfig{Enabled: true, AdminRefundEnabled: true, MessageToken: keys.CallbackToken, MessageEncodingAESKey: keys.EncodingAESKey}}
	router := gin.New()
	RegisterWXMsgRoutes(router.Group("/api/v1"), cfg, deps)
	RegisterVirtualPayManagementRoutes(router.Group("/management"), cfg, deps)
	push := func(ret int) (int, string) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"Event": "xpay_refund_notify", "MchOrderId": order.OrderNo, "OpenId": order.OpenID, "MchRefundId": id, "WxRefundId": "wr-outage", "WxOrderId": "wx-payment", "RefundFee": 1350, "RetCode": ret})
		if err != nil {
			t.Fatal(err)
		}
		encrypted := encryptOfficialRouteEvent(t, keys, raw)
		body, _ := json.Marshal(map[string]string{"Encrypt": encrypted})
		sig := officialaccount.SignCallback(keys.CallbackToken, "1700000000", "refund-event", encrypted)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/wxmsg/push?timestamp=1700000000&nonce=refund-event&msg_signature="+sig, bytes.NewReader(body)))
		return rec.Code, string(raw)
	}
	if _, err := deps.UserOrderModel.DB.Exec("RENAME TABLE user_memberships TO memberships_awaiting_restore"); err != nil {
		t.Fatal(err)
	}
	code, good := push(0)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("outage did not signal retry: %d", code)
	}
	if code, _ = push(7); code != 200 {
		t.Fatalf("late failure ack=%d", code)
	}
	requireRefundWallet(t, deps, order.UserID, 100)
	inspection := callRefundData(t, deps, order.ID, http.MethodPost, "verify-refund", "{}")
	if inspection["settled"] != false || inspection["can_retry"] != false {
		t.Fatalf("inspection of confirmed pending local settlement: %v", inspection)
	}
	var logID int64
	var saved string
	var processed bool
	if err := deps.UserOrderModel.DB.QueryRow("SELECT id,raw_payload,processed FROM xpay_message_logs WHERE out_trade_no=? AND event='xpay_refund_notify'", order.OrderNo).Scan(&logID, &saved, &processed); err != nil || saved != good || processed {
		t.Fatalf("success receipt not replayable processed=%v err=%v raw=%s", processed, err, saved)
	}
	if _, err := deps.UserOrderModel.DB.Exec("RENAME TABLE memberships_awaiting_restore TO user_memberships"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/management/virtualpay/xpay-logs/%d/replay", logID), nil))
	if rec.Code != 200 {
		t.Fatalf("replay %d %s", rec.Code, rec.Body.String())
	}
	current, err := deps.UserOrderModel.GetByID(order.ID)
	if err != nil || current.Status != "refunded" {
		t.Fatalf("replay order=%v err=%v", current, err)
	}
	requireRefundWallet(t, deps, order.UserID, 100)
}

func TestAdminRefundOldEnvironmentUsesOnlyMatchingVerifiedPaymentReceipt(t *testing.T) {
	deps, order, _ := adminRefundFixture(t)
	if _, err := deps.UserOrderModel.DB.Exec("UPDATE user_orders SET xpay_env=NULL WHERE id=?", order.ID); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		payer    string
		quantity int
		eligible bool
	}{{"elsewhere", 120, false}, {order.OpenID, 121, false}, {order.OpenID, 120, true}} {
		raw, err := json.Marshal(map[string]any{"Event": "xpay_coin_pay_notify", "OutTradeNo": order.OrderNo, "OpenId": step.payer, "Env": 1, "CoinInfo": map[string]int{"Quantity": step.quantity}})
		if err != nil {
			t.Fatal(err)
		}
		if err = deps.XPayMessageLogModel.SaveVerifiedCoinReceipt(order.OrderNo, step.payer, string(raw)); err != nil {
			t.Fatal(err)
		}
		code, _ := adminRefundCall(t, deps, order.ID, http.MethodGet, "refund-preview", "")
		if (code == 200) != step.eligible {
			t.Fatalf("env source payer=%s quantity=%d got %d", step.payer, step.quantity, code)
		}
	}
}

func TestAdminRefundChangedRemainingAmountRechecksAndReleasesFirstRejection(t *testing.T) {
	deps, o, _ := adminRefundFixture(t)
	query := deps.QueryVirtualPayOrder
	calls := 0
	deps.QueryVirtualPayOrder = func(ctx context.Context, token string, req virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
		calls++
		resp, err := query(ctx, token, req)
		if calls == 2 {
			resp.LeftFee = refundNumber[int64](1000)
		}
		return resp, err
	}
	deps.SubmitVirtualPayRefund = func(context.Context, string, virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		return nil, &virtualpay.APIError{Code: 268490016}
	}
	data := callRefundData(t, deps, o.ID, http.MethodPost, "refund", "{}")
	if calls != 2 || data["request_status"] != "released" || !strings.Contains(data["message"].(string), "可退") {
		t.Fatalf("stale quote queries %d result %v", calls, data)
	}
	requireRefundWallet(t, deps, o.UserID, 220)
}

func TestAdminRefundNullResultDoesNotAuthorizeSettlement(t *testing.T) {
	r, err := extractInnerFields([]byte(`{"Event":"xpay_refund_notify","RetCode":null,"RefundFee":1350}`))
	if err != nil || r.RetCode != nil {
		t.Fatalf("null result was interpreted as success %v %v", r, err)
	}
}

func TestAdminRefundMatchingFailedReceiptReleasesOnlyItsOwnHold(t *testing.T) {
	deps, o, _ := adminRefundFixture(t)
	deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, r virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		return &virtualpay.RefundOrderResponse{RefundOrderID: r.RefundOrderID, RefundWxOrderID: "wx-failure", PayOrderID: r.OrderID, PayWxOrderID: "wx-payment"}, nil
	}
	start := callRefundData(t, deps, o.ID, http.MethodPost, "refund", "{}")
	id := start["out_refund_no"].(string)
	raw, err := json.Marshal(map[string]any{"Event": "xpay_refund_notify", "MchOrderId": o.OrderNo, "OpenId": o.OpenID, "MchRefundId": id, "WxRefundId": "wx-failure", "WxOrderId": "wx-payment", "RefundFee": 1350, "RetCode": 5})
	if err != nil {
		t.Fatal(err)
	}
	r, err := extractInnerFields(raw)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := deps.XPayMessageLogModel.SaveVerifiedRefundReceipt(o.OrderNo, o.OpenID, string(raw)); err != nil {
			t.Fatal(err)
		}
		if err := dispatchXPayEvent(context.Background(), r, &config.Config{}, deps); err != nil || !r.RefundReleased {
			t.Fatalf("failed notification not closed %v %v", r, err)
		}
	}
	current, err := deps.UserOrderModel.GetByID(o.ID)
	if err != nil || current.Status != "success" {
		t.Fatalf("order=%v err=%v", current, err)
	}
	requireRefundWallet(t, deps, o.UserID, 220)
	var processed bool
	var receipt string
	if err := deps.UserOrderModel.DB.QueryRow("SELECT processed,raw_payload FROM xpay_message_logs WHERE out_trade_no=?", o.OrderNo).Scan(&processed, &receipt); err != nil || !processed || receipt != string(raw) {
		t.Fatalf("failed receipt not archived processed=%v err=%v", processed, err)
	}
	latest := callRefundData(t, deps, o.ID, http.MethodGet, "refund-preview", "")
	if latest["previous_refund_id"] != id {
		t.Fatalf("handoff=%v", latest)
	}
}

// A full cash quote can omit the openid echo. WeChat binds the payer through the signed query.
func TestAdminRefundOfficialCashQuoteWithoutPayerEcho(t *testing.T) {
	deps, o, cash := adminRefundFixture(t)
	cash.OpenID = ""
	data := callRefundData(t, deps, o.ID, http.MethodGet, "refund-preview", "")
	if data["amount_fen"] != float64(1350) {
		t.Fatalf("quoted %v", data)
	}
}

// A released hold has already been returned to the wallet. A later, different
// refund on the same payment must never reuse that debit or disappear as a
// duplicate of the old failure.
func TestAdminRefundReleasedThenExternalSuccessRequiresDurableReview(t *testing.T) {
	deps, order, _ := adminRefundFixture(t)
	db := deps.UserOrderModel.DB
	deps.SupportTicketModel = model.NewSupportTicketModel(db)
	if err := deps.SupportTicketModel.InitTable(); err != nil {
		t.Fatal(err)
	}
	calls := 0
	deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, r virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		calls++
		return &virtualpay.RefundOrderResponse{RefundOrderID: r.RefundOrderID, RefundWxOrderID: "failed-vendor", PayOrderID: r.OrderID, PayWxOrderID: "wx-payment"}, nil
	}
	start := callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"expected_refund_fee_fen":1350}`)
	failedID := start["out_refund_no"].(string)
	cfg, push := signedAdminRefundPush(t, deps, order)
	status, failed := push(failedID, "failed-vendor", 5)
	if status != http.StatusOK {
		t.Fatalf("failed attempt status=%d", status)
	}
	requireRefundWallet(t, deps, order.UserID, 220)
	if _, err := db.Exec("CREATE TRIGGER review_outage BEFORE INSERT ON support_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='review unavailable'"); err != nil {
		t.Fatal(err)
	}
	if status, _ := push("other-merchant", "other-vendor", 0); status != http.StatusServiceUnavailable {
		t.Errorf("acknowledged new success without durable review: %d", status)
	}
	if _, err := db.Exec("DROP TRIGGER review_outage"); err != nil {
		t.Fatal(err)
	}
	var successful string
	for i := 0; i < 2; i++ {
		status, successful = push("other-merchant", "other-vendor", 0)
		if status != http.StatusOK {
			t.Fatalf("new success retry %d status=%d", i, status)
		}
	}
	if status, _ := push("other-merchant", "conflicting-vendor", 0); status != http.StatusServiceUnavailable {
		t.Fatalf("conflicting third success unexpectedly acknowledged: %d", status)
	}
	if status, _ := adminRefundCall(t, deps, order.ID, http.MethodGet, "refund-preview", ""); status != http.StatusBadRequest {
		t.Fatalf("released order with pending review offered another quote: %d", status)
	}
	stale := []byte(fmt.Sprintf(`{"order_id":%q,"refund_order_id":"stale-preview","left_fee":1350,"refund_fee":1350}`, order.OrderNo))
	if _, err := deps.UserOrderModel.ReserveVirtualPayRefund(t.Context(), order.ID, "stale-preview", stale, model.VirtualPayRefundReserveOptions{
		ExpectedOrder: order, PreviousRefundID: failedID, ProviderOrderID: "wx-payment",
	}); !errors.Is(err, model.ErrVirtualPayRefundConflict) {
		t.Fatalf("stale quote bypassed pending review under lock: %v", err)
	}
	if status, _ := push(failedID, "failed-vendor", 5); status != http.StatusOK {
		t.Errorf("old failure duplicate: %d", status)
	}
	var raw string
	var pinned, processed bool
	if err := db.QueryRow("SELECT raw_payload,pinned_success,processed FROM xpay_message_logs WHERE out_trade_no=? AND event='xpay_refund_notify'", order.OrderNo).Scan(&raw, &pinned, &processed); err != nil || raw != successful || !pinned || processed {
		t.Fatalf("new success is missing from pending review: pinned=%t processed=%t err=%v", pinned, processed, err)
	}
	a, err := deps.UserOrderModel.GetVirtualPayRefundAttempt(t.Context(), order.ID)
	if err != nil || a.Status != model.VirtualPayRefundStatusReleased || string(a.FailureReceipt) != failed {
		t.Fatalf("original failure lost: %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM support_tickets WHERE source_type='external_refund' AND source_id=? AND status='open' AND type='order' AND priority='high'
            AND source_payload->>'$.refund_fee_fen'=1350 AND source_payload->>'$.previous_refund_id'=?
            AND source_payload->>'$.mch_refund_id'='other-merchant' AND source_payload->>'$.wx_refund_id'='other-vendor'`, order.OrderNo, failedID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("missing unique review: %d %v", count, err)
	}
	if _, err := refundVirtualPayRechargeOrder(t.Context(), cfg, deps, order.ID, adminRefundInput{PreviousRefundID: failedID, ExpectedFee: refundNumber[int64](1350)}); err == nil {
		t.Fatal("fresh intent accepted while a successful refund needs review")
	}
	requireRefundWallet(t, deps, order.UserID, 220)
	current, err := deps.UserOrderModel.GetByID(order.ID)
	if err != nil || current.Status != "success" || calls != 1 {
		t.Fatalf("credited or charged twice: order=%v submissions=%d err=%v", current, calls, err)
	}
}

func TestAdminRefundPreviewMissingMembershipProofNeverPromisesRecovery(t *testing.T) {
	deps, o, _ := adminRefundFixture(t)
	for _, managed := range []bool{false, true} {
		if managed {
			if _, err := deps.UserOrderModel.DB.Exec(`INSERT INTO user_memberships(user_id,source_order_no,status,started_at,granted_at,expired_at,prev_expired_at)
     VALUES(?,?,'active',NOW(),NOW(),DATE_ADD(NOW(),INTERVAL 30 DAY),DATE_ADD(NOW(),INTERVAL 10 DAY))`, o.UserID, o.OrderNo); err != nil {
				t.Fatal(err)
			}
		}
		data := callRefundData(t, deps, o.ID, http.MethodGet, "refund-preview", "")
		if data["membership_recover_plan"] != "manual_review" || data["membership_review_reason"] != "membership_snapshot_missing" {
			t.Errorf("unsafe preview %v", data)
		}
		if managed {
			member, ok := data["membership"].(map[string]any)
			if !ok || member["recover_plan"] != "manual_review" || member["review_reason"] != "membership_snapshot_missing" {
				t.Fatalf("wrong membership preview %v", member)
			}
		}
	}
}

func TestAdminRefundRechecksEntitlementAfterPreviewAndPersistsOneReview(t *testing.T) {
	deps, order, _ := adminRefundFixture(t)
	db := deps.UserOrderModel.DB
	if err := model.NewMembershipPlanModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE users SET stones=100 WHERE id=41"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE user_orders SET status='pending',settlement_version=? WHERE id=?", model.RechargeSettlementVersionAtomicEligible, order.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := model.SettleRechargeOrder(db, model.RechargeSettlementInput{OrderNo: order.OrderNo, PayChannel: "virtualpay", AmountFen: 1500}, time.Now()); err != nil {
		t.Fatal(err)
	}
	requireRefundWallet(t, deps, order.UserID, 220)
	preview := callRefundData(t, deps, order.ID, http.MethodGet, "refund-preview", "")
	member, ok := preview["membership"].(map[string]any)
	if !ok || preview["membership_recover_plan"] != "revoke" || member["recover_plan"] != "revoke" || member["source_order_no"] != order.OrderNo {
		t.Fatalf("unverified attribution %v", preview)
	}
	var submits int
	deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, r virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		submits++
		return &virtualpay.RefundOrderResponse{RefundOrderID: r.RefundOrderID, RefundWxOrderID: "provider", PayOrderID: r.OrderID, PayWxOrderID: "wx-payment"}, nil
	}
	started := callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"expected_refund_fee_fen":1350}`)
	id := started["out_refund_no"].(string)
	requireRefundWallet(t, deps, order.UserID, 100)
	if err := deps.UserMembershipModel.UpdateTemplateDownloadEnabled(order.UserID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TRIGGER review_unavailable BEFORE INSERT ON support_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='outage'"); err != nil {
		t.Fatal(err)
	}
	raw := []byte(fmt.Sprintf(`{"Event":"xpay_refund_notify","MchOrderId":%q,"OpenId":%q,"MchRefundId":%q,"WxRefundId":"provider","WxOrderId":"wx-payment","RefundFee":1350,"RetCode":0,"Env":1}`, order.OrderNo, order.OpenID, id))
	deliver := func() error {
		r, err := extractInnerFields(raw)
		if err != nil {
			return err
		}
		if err := dispatchXPayEvent(t.Context(), r, &config.Config{}, deps); err != nil {
			return err
		}
		if !r.RefundProcessed {
			return errors.New("receipt unprocessed")
		}
		return nil
	}
	if err := deliver(); err == nil {
		t.Fatal("unavailable review was silently ignored")
	}
	current, err := deps.UserOrderModel.GetByID(order.ID)
	if err != nil || current.Status != "refunding" {
		t.Fatalf("premature closure %+v %v", current, err)
	}
	a, err := deps.UserOrderModel.GetVirtualPayRefundAttempt(t.Context(), order.ID)
	if err != nil || a.Status != model.VirtualPayRefundStatusConfirmed {
		t.Fatalf("lost signed success %+v %v", a, err)
	}
	if _, err := db.Exec("DROP TRIGGER review_unavailable"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 8)
	for range 8 {
		go func() { done <- deliver() }()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Errorf("delivery: %v", err)
		}
	}
	current, err = deps.UserOrderModel.GetByID(order.ID)
	if err != nil || current.Status != "refunded" || submits != 1 {
		t.Fatalf("terminal %+v submissions %d %v", current, submits, err)
	}
	grant, err := deps.UserMembershipModel.GetByUserID(order.UserID)
	if err != nil || grant.TemplateDownloadEnabled || grant.Status != "active" || grant.SourceOrderNo != order.OrderNo {
		t.Fatalf("overwrote staff changes %+v %v", grant, err)
	}
	var total, exact, debits int
	if err := db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(type='order' AND source_type='membership_refund' AND source_id=? AND created_by='system:membership_refund'
  AND priority='high' AND status='open' AND source_payload->>'$.user_id'=41 AND source_payload->>'$.order_no'=?
  AND source_payload->>'$.review_reason'='membership_changed' AND NOT JSON_CONTAINS_PATH(source_payload,'one','$.stones','$.refund_fee_fen')),0),
  (SELECT COUNT(*) FROM stone_records WHERE type='refund_deduct') FROM support_tickets`, order.OrderNo, order.OrderNo).Scan(&total, &exact, &debits); err != nil || total != 1 || exact != 1 || debits != 1 {
		t.Fatalf("total=%d correct=%d debits=%d err=%v", total, exact, debits, err)
	}
	requireRefundWallet(t, deps, order.UserID, 100)
}

func TestAdminRefundSuccessCannotDisappearAcrossReleaseHandoff(t *testing.T) {
	for _, newOwner := range []bool{false, true} {
		t.Run(fmt.Sprintf("newOwner=%t", newOwner), func(t *testing.T) {
			deps, o, _ := adminRefundFixture(t)
			submits := 0
			deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, r virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
				submits++
				return &virtualpay.RefundOrderResponse{RefundOrderID: r.RefundOrderID, RefundWxOrderID: fmt.Sprintf("vendor-%d", submits), PayOrderID: r.OrderID, PayWxOrderID: "wx-payment"}, nil
			}
			first := callRefundData(t, deps, o.ID, http.MethodPost, "refund", `{"expected_refund_fee_fen":1350}`)
			id := first["out_refund_no"].(string)
			m := deps.UserOrderModel
			prior, err := m.GetVirtualPayRefundAttempt(t.Context(), o.ID)
			if err != nil {
				t.Fatal(err)
			}
			success := fmt.Sprintf(`{"Event":"xpay_refund_notify","MchOrderId":%q,"OpenId":%q,"MchRefundId":%q,"WxRefundId":"vendor-1","WxOrderId":"wx-payment","RefundFee":1350,"RetCode":0,"Env":1}`, o.OrderNo, o.OpenID, id)
			failure := strings.Replace(success, `"RetCode":0`, `"RetCode":5`, 1)
			r, err := extractInnerFields([]byte(success))
			if err != nil {
				t.Fatal(err)
			}
			// Interleave the two callbacks after success was received but before
			// it takes the order lock. The failed callback commits a release first.
			if err := deps.XPayMessageLogModel.SaveVerifiedRefundReceipt(o.OrderNo, o.OpenID, success); err != nil {
				t.Fatal(err)
			}
			if err := m.FailVirtualPayRefund(t.Context(), o.ID, id, "vendor-1", "verified failure", failure); err != nil {
				t.Fatal(err)
			}
			if newOwner {
				next := callRefundData(t, deps, o.ID, http.MethodPost, "refund", fmt.Sprintf(`{"previous_refund_id":%q,"expected_refund_fee_fen":1350}`, id))
				if next["out_refund_no"] == id {
					t.Fatal("failed to install next owner")
				}
				// This callback fetched the order after the new attempt won the lock.
				err = dispatchXPayEvent(t.Context(), r, &config.Config{}, deps)
			} else {
				// This callback fetched the original, active attempt before release.
				err = settleAdminRefundReceipt(t.Context(), m, prior, r)
			}
			if err == nil || r.RefundProcessed {
				t.Errorf("acknowledged conflicting success with no durable record: %v", err)
			}
			var raw string
			if err = m.DB.QueryRow("SELECT failure_receipt FROM virtualpay_refund_attempts WHERE refund_id=?", id).Scan(&raw); err != nil || raw != failure {
				t.Fatalf("lost prior evidence %v", err)
			}
			if newOwner {
				requireRefundWallet(t, deps, o.UserID, 100)
				latest, err := m.GetVirtualPayRefundAttempt(t.Context(), o.ID)
				if err != nil || latest.RefundID == id || latest.Status != model.VirtualPayRefundStatusAccepted {
					t.Fatalf("new owner changed %+v %v", latest, err)
				}
				return
			}
			if err := dispatchXPayEvent(t.Context(), r, &config.Config{}, deps); err != nil {
				t.Fatal(err)
			}
			var pending int
			if err := m.DB.QueryRow("SELECT COUNT(*) FROM xpay_message_logs WHERE raw_payload=? AND processed=0 AND pinned_success=1", success).Scan(&pending); err != nil || pending != 1 {
				t.Fatalf("retry failed to retain archived success %d %v", pending, err)
			}
			requireRefundWallet(t, deps, o.UserID, 220)
		})
	}
}

func waitRefundLock(t *testing.T, ctx context.Context, db *sql.DB, table string, finished <-chan error) {
	t.Helper()
	for {
		var waiting bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM performance_schema.data_locks WHERE OBJECT_SCHEMA=DATABASE() AND OBJECT_NAME=? AND LOCK_STATUS='WAITING')`, table).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		select {
		case err := <-finished:
			t.Fatalf("expected wait on %s, completed: %v", table, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestAdminRefundWaitsForWalletThenRechecksRealReceiptSlot(t *testing.T) {
	deps, o, _ := adminRefundFixture(t)
	m := deps.UserOrderModel
	db := m.DB
	// Use the full face value for a verified external refund so the ordinary
	// external receipt path can finish as soon as the reservation rolls back.
	if _, err := db.Exec("UPDATE user_orders SET amount_fen=1350 WHERE id=?", o.ID); err != nil {
		t.Fatal(err)
	}
	deps.QueryVirtualPayOrder = func(_ context.Context, _ string, r virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
		return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStateDelivered, ProviderStatus: refundNumber(4), EnvType: refundNumber(2), OrderType: refundNumber(0), OrderID: o.OrderNo, WxOrderID: "wx-payment", PayTime: time.Now().Add(-time.Hour).Unix(), OpenID: o.OpenID, OrderFee: refundNumber[int64](1350), PaidFee: refundNumber[int64](1350), LeftFee: refundNumber[int64](1350)}, nil
	}
	var called atomic.Int32
	deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, req virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		called.Add(1)
		return nil, context.DeadlineExceeded
	}
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	locker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Rollback()
	var balance int
	if err := locker.QueryRowContext(ctx, "SELECT stones FROM users WHERE id=? FOR UPDATE", o.UserID).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := refundVirtualPayRechargeOrder(ctx, adminRefundEnabledConfig(), deps, o.ID, adminRefundInput{ExpectedFee: refundNumber[int64](1350)})
		result <- err
	}()
	waitRefundLock(t, ctx, db, "users", result)
	raw := fmt.Sprintf(`{"Event":"xpay_refund_notify","MchOrderId":%q,"OpenId":%q,"MchRefundId":"external-id","WxRefundId":"external-wx","WxOrderId":"wx-payment","RefundFee":1350,"RetCode":0,"Env":1}`, o.OrderNo, o.OpenID)
	receipt, err := extractInnerFields([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := deps.XPayMessageLogModel.SaveVerifiedRefundReceipt(o.OrderNo, o.OpenID, raw); err != nil {
		t.Fatal(err)
	}
	callback := make(chan error, 1)
	go func() { callback <- dispatchXPayEvent(ctx, receipt, &config.Config{}, deps) }()
	waitRefundLock(t, ctx, db, "user_orders", callback)
	if err = locker.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = <-result; err == nil || called.Load() != 0 {
		t.Errorf("debited or sent after competing success: calls=%d err=%v", called.Load(), err)
	}
	if err = <-callback; err != nil || !receipt.RefundProcessed {
		t.Errorf("external success not settled: %v", err)
	}
	var holds, debits, proof int
	if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM virtualpay_refund_attempts),(SELECT COUNT(*) FROM stone_records WHERE type='refund_deduct'),
  (SELECT COUNT(*) FROM xpay_message_logs WHERE out_trade_no=? AND pinned_success=1 AND BINARY raw_payload=?)`, o.OrderNo, raw).Scan(&holds, &debits, &proof); err != nil || holds != 0 || debits != 0 || proof != 1 {
		t.Errorf("holds=%d debits=%d proof=%d err=%v", holds, debits, proof, err)
	}
	requireRefundWallet(t, deps, o.UserID, int64(balance))
}

func signedAdminRefundPush(t *testing.T, deps VirtualPayDeps, order *model.UserOrder, retry ...int) (*config.Config, func(string, string, int) (int, string)) {
	t.Helper()
	keys := enabledOfficialConfig(t)
	cfg := &config.Config{Wechat: config.WechatConfig{AppID: keys.AppID}, VirtualPay: config.VirtualPayConfig{Enabled: true, AdminRefundEnabled: true, MessageToken: keys.CallbackToken, MessageEncodingAESKey: keys.EncodingAESKey}}
	router := gin.New()
	RegisterWXMsgRoutes(router.Group("/api/v1"), cfg, deps)
	push := func(merchantID, providerID string, ret int) (int, string) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"Event": "xpay_refund_notify", "MchOrderId": order.OrderNo, "OpenId": order.OpenID, "MchRefundId": merchantID, "WxRefundId": providerID, "WxOrderId": "wx-payment", "RefundFee": 1350, "RetCode": ret, "Env": 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(retry) > 0 {
			raw = bytes.Replace(raw, []byte("{"), []byte(fmt.Sprintf(`{"RetryTimes":%d,`, retry[0])), 1)
		}
		encrypted := encryptOfficialRouteEvent(t, keys, raw)
		body, err := json.Marshal(map[string]string{"Encrypt": encrypted})
		if err != nil {
			t.Fatal(err)
		}
		sig := officialaccount.SignCallback(keys.CallbackToken, "1700000000", "refund", encrypted)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/wxmsg/push?timestamp=1700000000&nonce=refund&msg_signature="+sig, bytes.NewReader(body)))
		return w.Code, string(raw)
	}
	return cfg, push
}

func TestAdminRefundDifferentSuccessFreezesActiveHoldAndRetainsBothReceipts(t *testing.T) {
	for _, retryable := range []bool{false, true} {
		t.Run(fmt.Sprintf("retryable=%t", retryable), func(t *testing.T) {
			deps, o, _ := adminRefundFixture(t)
			m := deps.UserOrderModel
			db := m.DB
			var calls int
			deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, r virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
				calls++
				if retryable {
					return nil, &virtualpay.APIError{Code: 268490014}
				}
				return nil, context.DeadlineExceeded
			}
			first := callRefundData(t, deps, o.ID, http.MethodPost, "refund", `{"expected_refund_fee_fen":1350}`)
			id := first["out_refund_no"].(string)
			cfg, push := signedAdminRefundPush(t, deps, o)
			if _, err := db.Exec("CREATE TRIGGER no_conflict_ticket BEFORE INSERT ON support_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='review offline'"); err != nil {
				t.Fatal(err)
			}
			status, raw := push("another", "external-wx", 0)
			if status != http.StatusServiceUnavailable {
				t.Fatalf("acknowledged without review %d", status)
			}
			var auditID int64
			if err := db.QueryRow(`SELECT id FROM xpay_message_logs WHERE out_trade_no=? AND event='xpay_refund_conflict' AND BINARY raw_payload=? AND pinned_success=1 AND processed=0`, o.OrderNo, raw).Scan(&auditID); err != nil {
				t.Fatalf("competing success lost during queue outage: %v", err)
			}
			if err := m.ReleaseVirtualPayRefund(t.Context(), o.ID, id, "late-rejection"); !errors.Is(err, model.ErrVirtualPayRefundConflict) {
				t.Fatalf("released while under review: %v", err)
			}
			if _, err := db.Exec("DROP TRIGGER no_conflict_ticket"); err != nil {
				t.Fatal(err)
			}
			if status, _ := push("third", "third-wx", 0); status != http.StatusServiceUnavailable {
				t.Fatalf("different refund id replaced evidence %d", status)
			}
			for i := range 2 {
				_, redeliver := signedAdminRefundPush(t, deps, o, i+1)
				if status, _ := redeliver("another", "external-wx", 0); status != http.StatusOK {
					t.Fatalf("cannot persist conflict review %d", status)
				}
			}
			var n int
			if err := db.QueryRow(`SELECT COUNT(*) FROM support_tickets WHERE source_type='external_refund' AND type='order' AND source_id=? AND status='open' AND priority='high'
     AND source_payload->>'$.review_reason'='refund_during_hold' AND source_payload->>'$.mch_refund_id'='another'
     AND source_payload->>'$.current_refund_id'=? AND source_payload->>'$.wx_refund_id'='external-wx' AND source_payload->>'$.refund_fee_fen'=1350`, o.OrderNo, id).Scan(&n); err != nil || n != 1 {
				t.Fatalf("review=%d %v", n, err)
			}
			router := gin.New()
			RegisterVirtualPayManagementRoutes(router.Group("/management"), cfg, deps)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/management/virtualpay/xpay-logs/%d/replay", auditID), nil))
			if w.Code != http.StatusConflict {
				t.Fatalf("audit event allowed replay: %d", w.Code)
			}
			if err := m.SetVirtualPayRefundRetryable(t.Context(), o.ID, id); !errors.Is(err, model.ErrVirtualPayRefundConflict) {
				t.Errorf("late retry permission: %v", err)
			}
			current, err := m.GetByID(o.ID)
			if err != nil {
				t.Fatal(err)
			}
			if claimed, err := m.ClaimVirtualPayRefundRetry(t.Context(), current, id); err != nil || claimed {
				t.Fatalf("claim after conflict %v %v", claimed, err)
			}
			if got, err := inspectAdminRefund(t.Context(), cfg, deps, o.ID); err != nil || got.CanRetry || got.Settled || !strings.Contains(got.Message, "人工") {
				t.Fatalf("unsafe inspection %+v %v", got, err)
			}
			if _, err := refundVirtualPayRechargeOrder(t.Context(), cfg, deps, o.ID, adminRefundInput{RetryOriginal: true, ExpectedRefundID: id}); err == nil {
				t.Error("new dispatch allowed despite adverse evidence")
			}
			if err := m.FailVirtualPayRefund(t.Context(), o.ID, id, "current-wx", "late failure", "raw-failure"); !errors.Is(err, model.ErrVirtualPayRefundConflict) {
				t.Fatalf("late failure released original prehold %v", err)
			}
			if status, _ := push(id, "current-wx", 0); status != http.StatusServiceUnavailable {
				t.Errorf("conflicting successes caused automatic settlement %d", status)
			}
			if err := db.QueryRow("SELECT COUNT(*) FROM xpay_message_logs WHERE out_trade_no=? AND pinned_success=1 AND processed=0 AND (event='xpay_refund_notify' OR (id=? AND event='xpay_refund_conflict' AND BINARY raw_payload=?))", o.OrderNo, auditID, raw).Scan(&n); err != nil || n != 2 {
				t.Fatalf("evidence count %d %v", n, err)
			}
			if current, err := m.GetByID(o.ID); err != nil || current.Status != "refunding" || calls != 1 {
				t.Fatalf("status %+v calls=%d err=%v", current, calls, err)
			}
			requireRefundWallet(t, deps, o.UserID, 100)
		})
	}
}
