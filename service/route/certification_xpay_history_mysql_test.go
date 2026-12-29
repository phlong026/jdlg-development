package route

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"service/component/virtualpay"
	"service/config"
	"service/model"
	"service/officialaccount"
)

const certificationRefundJSON = `{"Event":"xpay_refund_notify","MchOrderId":"cert-vp","WxOrderId":"wx-original","OpenId":"fixture","Env":0,"RetCode":0,"RefundFee":245,"WxRefundId":"wx-refund","MchRefundId":"mch-refund"}`

func encryptedCertificationRefund(t *testing.T, f *certificationFixture, deps VirtualPayDeps, enabled bool) func(string, bool) int {
	t.Helper()
	deps.XPayMessageLogModel = model.NewXPayMessageLogModel(f.db)
	if err := deps.XPayMessageLogModel.InitTable(); err != nil {
		t.Fatal(err)
	}
	keys := enabledOfficialConfig(t)
	cfg := &config.Config{
		Wechat:     config.WechatConfig{AppID: keys.AppID},
		VirtualPay: config.VirtualPayConfig{Enabled: enabled, SandboxMode: true, MessageToken: keys.CallbackToken, MessageEncodingAESKey: keys.EncodingAESKey},
	}
	RegisterWXMsgRoutes(f.router.Group("/push"), cfg, deps)
	RegisterVirtualPayManagementRoutes(f.router.Group("/reconcile"), cfg, deps)
	return func(plain string, valid bool) int {
		t.Helper()
		encrypted := encryptOfficialRouteEvent(t, keys, []byte(plain))
		body, err := json.Marshal(map[string]string{"Encrypt": encrypted})
		if err != nil {
			t.Fatal(err)
		}
		signature := officialaccount.SignCallback(keys.CallbackToken, "1700000000", "nonce", encrypted)
		if !valid {
			signature = "bad"
		}
		w := f.post("/push/wxmsg/push?timestamp=1700000000&nonce=nonce&msg_signature="+signature, string(body))
		var ack struct {
			Code *int `json:"ErrCode"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &ack); err != nil || ack.Code == nil || (*ack.Code == 0) != (w.Code == http.StatusOK) {
			t.Fatalf("inconsistent ACK: status=%d body=%s", w.Code, w.Body.String())
		}
		return w.Code
	}
}

func TestCertificationEncryptedRefundHistoryMySQL(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		f, deps := certificationRefundFixture(t)
		f.review(t, "approve", 200)
		send := encryptedCertificationRefund(t, f, deps, enabled)
		if send(certificationRefundJSON, false) < 400 {
			t.Fatal("accepted invalid signature")
		}
		if !enabled {
			f.exec(t, `INSERT INTO user_orders(user_id,order_no,type,status,pay_channel) VALUES (1,'wallet','recharge','success','virtualpay'),(1,'jsapi','certification','success','wechatpay')`)
			for _, bad := range []string{"wallet", "jsapi", "other"} {
				if send(strings.Replace(certificationRefundJSON, "cert-vp", bad, 1), true) < 400 {
					t.Fatalf("disabled virtual payment accepted %s", bad)
				}
			}
			for _, event := range []string{"xpay_goods_deliver_notify", "xpay_coin_pay_notify", "xpay_complaint_notify"} {
				if send(strings.Replace(certificationRefundJSON, "xpay_refund_notify", event, 1), true) < 400 {
					t.Fatalf("accepted disabled event %s", event)
				}
			}
		}
		f.check(t, "SELECT COUNT(*) FROM xpay_message_logs", "0")
		f.exec(t, "CREATE TRIGGER stop_ticket BEFORE INSERT ON support_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='stop'")
		if got := send(certificationRefundJSON, true); got != http.StatusServiceUnavailable {
			t.Errorf("enabled=%t failed local settlement got %d", enabled, got)
		}
		f.check(t, checkCertificationPayment, "success:approved:1")
		f.check(t, checkEligibility, "1:1")
		f.check(t, "SELECT COUNT(*) FROM support_tickets", "0")
		if send(strings.Replace(certificationRefundJSON, `"RetCode":0`, `"RetCode":5`, 1), true) != http.StatusOK {
			t.Errorf("enabled=%t late provider failure not acknowledged", enabled)
		}
		var id, raw string
		var pinned, processed bool
		if err := f.db.QueryRow("SELECT id,raw_payload,pinned_success,processed FROM xpay_message_logs WHERE out_trade_no='cert-vp'").Scan(&id, &raw, &pinned, &processed); err != nil || raw != certificationRefundJSON || !pinned || processed {
			t.Errorf("enabled=%t success evidence lost while pending, pinned=%t processed=%t err=%v", enabled, pinned, processed, err)
		}
		f.exec(t, "DROP TRIGGER stop_ticket")
		if send(strings.Replace(certificationRefundJSON, "wx-refund", "unrelated", 1), true) < 400 {
			t.Error("another refund displaced the original success")
		}
		f.check(t, checkCertificationPayment, "success:approved:1")
		if got := f.post("/reconcile/virtualpay/xpay-logs/"+id+"/replay", ""); got.Code != http.StatusOK {
			t.Errorf("enabled=%t replay failed %d", enabled, got.Code)
		}
		if send(strings.Replace(certificationRefundJSON, `"RetCode":0`, `"RetryTimes":1,"RetCode":0`, 1), true) != http.StatusOK {
			t.Errorf("enabled=%t legitimate retry rejected", enabled)
		}
		f.check(t, checkCertificationPayment, "refunded:approved:1")
		f.check(t, checkEligibility, "0:1")
		f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE source_id='cert-vp' AND source_type='external_refund'", "1")
		f.check(t, "SELECT raw_payload FROM xpay_message_logs WHERE pinned_success=1 AND processed=1", certificationRefundJSON)
	}
}

func TestCertificationEncryptedRefundIdentityMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	send := encryptedCertificationRefund(t, f, deps, true)
	for _, bad := range [][2]string{
		{"cert-vp", "CERT-VP"}, {"cert-vp", "cert-vp "}, {"fixture", "unknown"}, {"245", "244"},
		{`"Env":0`, `"Env":1`}, {`"Env":0`, `"Env":2`}, {`"Env":0`, `"Env":0,"env":1`},
		{`"RetCode":0`, `"RetCode":1,"RetCode":0`}, {`"MchOrderId"`, `"OutTradeNo":"wrong","MchOrderId"`},
		{`"RetCode":0`, `"RetCode":0,"refund_fee":246`},
	} {
		if send(strings.Replace(certificationRefundJSON, bad[0], bad[1], 1), true) < 400 {
			t.Errorf("accepted incorrect %q", bad[1])
		}
		f.check(t, "SELECT COUNT(*) FROM xpay_message_logs WHERE pinned_success=1 OR processed=1", "0")
		f.check(t, "SELECT refund_review FROM certification_applications WHERE id=1", "0")
	}
	f.exec(t, "UPDATE user_orders SET product_id='cert_enterprise' WHERE order_no='cert-vp'")
	if send(certificationRefundJSON, true) < 400 {
		t.Error("wrong product accepted")
	}
	f.check(t, "SELECT COUNT(*) FROM xpay_message_logs WHERE pinned_success=1 OR processed=1", "0")
	f.exec(t, "UPDATE user_orders SET product_id='cert_designer' WHERE order_no='cert-vp'")
	if send(certificationRefundJSON, true) != http.StatusOK {
		t.Error("corrected receipt blocked by mismatched evidence")
	}
	f.check(t, "SELECT out_trade_no FROM xpay_message_logs WHERE processed=1", "cert-vp")
}

func TestCertificationEncryptedRefundEnvironmentMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	withoutEnv := strings.Replace(certificationRefundJSON, `"Env":0,`, "", 1)
	env, kind, paid, left := 1, 7, int64(245), int64(0)
	resp := &virtualpay.QueryOrderResponse{
		OrderID: "cert-vp", WxOrderID: "wx-original", EnvType: &env, OrderType: &kind,
		State: virtualpay.OrderStateDelivered, PaidFee: &paid, LeftFee: &left,
		Raw: []byte(`{"errcode":0,"order":{"order_id":"cert-vp","wx_order_id":"wx-original","status":4,"env_type":1,"order_type":7,"paid_fee":245,"order_fee":245,"left_fee":0}}`),
	}
	var unavailable bool
	probes := 0
	deps.QueryVirtualPayOrder = func(ctx context.Context, token string, req virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
		probes++
		if _, bounded := ctx.Deadline(); !bounded || token == "" || req.OutTradeNo != "cert-vp" || req.OpenID != "fixture" || req.Env != 0 {
			t.Fatal("query not bound to original payment and deadline")
		}
		if unavailable {
			return nil, errors.New("provider unavailable")
		}
		return resp, nil
	}
	send := encryptedCertificationRefund(t, f, deps, false)
	for _, incorrect := range []string{
		strings.Replace(withoutEnv, "fixture", "other", 1),
		strings.Replace(withoutEnv, "cert-vp", "CERT-VP", 1),
		strings.Replace(withoutEnv, "wx-original", "", 1),
		strings.Replace(withoutEnv, `"RetCode":0`, `"Env":"invalid","RetCode":0`, 1),
	} {
		if send(incorrect, true) < 400 {
			t.Error("incomplete or conflicting receipt accepted")
		}
	}
	if send(withoutEnv, false) < 400 || probes != 0 {
		t.Fatal("queried provider without verified original identity")
	}
	for _, fault := range []string{"timeout", "wrong-env", "wrong-order", "wrong-wx-order", "nonzero-left", "missing-amount"} {
		backup := *resp
		unavailable = fault == "timeout"
		switch fault {
		case "wrong-env":
			env = 2
		case "wrong-order":
			resp.OrderID = "unrelated"
		case "wrong-wx-order":
			resp.WxOrderID = "unrelated"
		case "nonzero-left":
			left = 1
		case "missing-amount":
			resp.PaidFee = nil
		}
		if send(withoutEnv, true) < 400 {
			t.Errorf("accepted %s", fault)
		}
		*resp = backup
		env = 1
		left = 0
		f.check(t, "SELECT refund_review FROM certification_applications WHERE id=1", "0")
		f.check(t, "SELECT COUNT(*) FROM xpay_message_logs WHERE pinned_success=1 OR processed=1", "0")
	}
	if send(withoutEnv, true) != http.StatusOK || probes != 7 {
		t.Errorf("official receipt without Env failed, probes=%d", probes)
	}
	f.check(t, "SELECT status FROM user_orders WHERE order_no='cert-vp'", "refunded")
}

func TestCertificationEncryptedRefundDiscountMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	env, kind, paid, left := 1, 0, int64(200), int64(0)
	ev := &virtualpay.QueryOrderResponse{OrderID: "cert-vp", WxOrderID: "wx-original", EnvType: &env, OrderType: &kind,
		State: virtualpay.OrderStateDelivered, PaidFee: &paid, LeftFee: &left}
	deps.QueryVirtualPayOrder = func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
		return ev, nil
	}
	send := encryptedCertificationRefund(t, f, deps, true)
	discounted := strings.Replace(certificationRefundJSON, "245", "200", 1)
	for _, raw := range []string{
		`{"order":{"order_fee":245,"paid_fee":245,"coupon_fee":0}}`,
		`{"order":{"order_fee":245,"paid_fee":200}}`,
		`{"order":{"order_fee":245,"paid_fee":200,"coupon_fee":44}}`,
		`{"order":{"order_fee":245,"paid_fee":200,"coupon_fee":45.3}}`,
	} {
		ev.Raw = []byte(raw)
		if send(discounted, true) < 400 {
			t.Errorf("insufficient discount proof: %s", raw)
		}
	}
	f.check(t, "SELECT COUNT(*) FROM xpay_message_logs WHERE pinned_success=1 OR processed=1", "0")
	f.check(t, "SELECT COUNT(*) FROM support_tickets", "0")
	ev.Raw = []byte(`{"order":{"status":4,"order_id":"cert-vp","wx_order_id":"wx-original","env_type":1,"order_type":0,"order_fee":245,"paid_fee":200,"coupon_fee":45,"left_fee":0}}`)
	if send(discounted, true) != http.StatusOK {
		t.Fatal("verified full discounted refund rejected")
	}
	f.check(t, `SELECT CONCAT_WS(':',source_payload->>'$.order_fee_fen',source_payload->>'$.refund_fee_fen',source_payload->>'$.coupon_fee_fen') FROM support_tickets WHERE source_id='cert-vp'`, "245:200:45")
	f.check(t, "SELECT status FROM user_orders WHERE order_no='cert-vp'", "refunded")
	if err := f.cert.ResolveRefund(1, 42, "verified full payment"); err != nil {
		t.Fatal(err)
	}
}

func TestCertificationEncryptedLegacyRefundMySQL(t *testing.T) {
	for _, tc := range []struct {
		name, original string
		matches        bool
	}{
		{"same", certificationRefundJSON, true},
		{"other-refund", strings.Replace(certificationRefundJSON, "wx-refund", "another", 1), false},
		{"failure", strings.Replace(certificationRefundJSON, `"RetCode":0`, `"RetCode":5`, 1), false},
		{"ambiguous", strings.Replace(certificationRefundJSON, `"RetCode":0`, `"RetCode":5,"RetCode":0`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, deps := certificationRefundFixture(t)
			f.review(t, "approve", 200)
			send := encryptedCertificationRefund(t, f, deps, true)
			f.exec(t, `INSERT INTO xpay_message_logs(event,openid,out_trade_no,raw_payload,processed,pinned_success) VALUES ('xpay_refund_notify','fixture','cert-vp',?,1,0)`, tc.original)
			var id string
			if err := f.db.QueryRow("SELECT id FROM xpay_message_logs").Scan(&id); err != nil {
				t.Fatal(err)
			}
			if tc.matches && f.post("/reconcile/virtualpay/xpay-logs/"+id+"/replay", "").Code < 400 {
				t.Fatal("administrative replay substituted for a fresh signed refund")
			}
			f.check(t, "SELECT pinned_success FROM xpay_message_logs", "0")
			retry := strings.Replace(certificationRefundJSON, `"RetCode":0`, `"RetryTimes":2,"RetCode":0`, 1)
			code := send(retry, true)
			if tc.matches {
				if code != http.StatusOK {
					t.Errorf("verified redelivery blocked: %d", code)
				}
				f.check(t, checkCertificationPayment, "refunded:approved:1")
				f.check(t, checkEligibility, "0:1")
				f.check(t, "SELECT COUNT(*) FROM support_tickets", "1")
				f.check(t, "SELECT pinned_success FROM xpay_message_logs", "1")
			} else {
				if code < 400 {
					t.Errorf("inconsistent legacy evidence silently acknowledged: %d", code)
				}
				f.check(t, checkCertificationPayment, "success:approved:1")
				f.check(t, checkEligibility, "1:1")
				f.check(t, "SELECT COUNT(*) FROM support_tickets", "0")
				f.check(t, "SELECT pinned_success FROM xpay_message_logs", "0")
			}
			f.check(t, "SELECT raw_payload FROM xpay_message_logs WHERE processed=1", tc.original)
		})
	}
}
