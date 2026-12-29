package virtualpay

import (
	"context"
	"io"
	"net/http"
	"testing"
)

func TestQueryCertificationRefundOrderWhileDisabled(t *testing.T) {
	resetCfg(t, Config{Enabled: false, AppKeyProd: "local-prod", AppKeySandbox: "local-sandbox", SandboxMode: true})
	queries := 0
	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		queries++
		body, err := io.ReadAll(r.Body)
		if err != nil || r.URL.Path != "/xpay/query_order" || r.URL.Query().Get("pay_sig") != CalcPaySig("/xpay/query_order", string(body), "local-prod") {
			t.Error("read-only query did not use the frozen environment")
		}
		_, _ = w.Write([]byte(`{"errcode":0,"order":{"status":4,"order_type":7,"paid_fee":245,"left_fee":0,"env_type":1,"order_id":"original","wx_order_id":"wx-original"}}`))
	}, func() {
		ctx := context.Background()
		req := QueryOrderRequest{OpenID: "fixture", OutTradeNo: "original", Env: 0}
		if _, err := QueryOrder(ctx, "local", req); err == nil {
			t.Error("normal disabled query accepted")
		}
		if _, err := postForEnv(ctx, "local", "/xpay/notify_provide_goods", req, 0); err == nil {
			t.Error("disabled delivery accepted")
		}
		if _, err := QueryCertificationRefundOrder(ctx, "", req); err == nil {
			t.Error("missing token accepted")
		}
		if _, err := QueryCertificationRefundOrder(ctx, "local", QueryOrderRequest{OpenID: "fixture", OutTradeNo: "original", Env: 2}); err == nil {
			t.Error("invalid environment accepted")
		}
		res, err := QueryCertificationRefundOrder(ctx, "local", req)
		if err != nil || res.OrderID != "original" || res.WxOrderID != "wx-original" || res.LeftFee == nil || *res.LeftFee != 0 || queries != 1 {
			t.Fatalf("refund lookup err=%v queries=%d", err, queries)
		}
	})
}
