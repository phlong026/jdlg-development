package virtualpay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestQueryOrder_ParsesPaidState 锁定查询接口对 PAID 状态的解析。
//
// 这条测试存在的意义：confirm/补偿任务都依据 state==PAID 触发发货。
// 一旦字段名解析错（例如把 "state" 看成 "status"），整个发货链路会卡在 pending 直到超时。
func TestQueryOrder_ParsesPaidState(t *testing.T) {
	resetCfg(t, Config{Enabled: true, OfferID: "o", AppKeyProd: "k", MessageToken: "t", MessageEncodingAESKey: "x", CoinRatio: 10})

	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xpay/query_order" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		// 服务端类接口不应带 signature
		if _, ok := r.URL.Query()["signature"]; ok {
			t.Error("query_order 不应携带 signature")
		}
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok","state":"PAID","pay_time":1747000000}`))
	}, func() {
		resp, err := QueryOrder(context.Background(), "atk", QueryOrderRequest{OpenID: "o1", OutTradeNo: "T1", Env: 0})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.State != OrderStatePaid {
			t.Errorf("state=%q, want PAID", resp.State)
		}
		if resp.PayTime != 1747000000 {
			t.Errorf("pay_time=%d, want 1747000000", resp.PayTime)
		}
	})
}

// TestRefundOrder_RequiresOutRefundNo 锁定退款接口对必填字段的本地校验。
//
// 这条测试存在的意义：微信侧若 refund_order_id 为空会以 -xxxxx 错误码返回，
// 但发货侧此时已经发完货、若本地未先校验就发请求，会误把网络往返计入失败重试，浪费配额且日志噪音。
// 在客户端侧先做必填校验，能让"参数错误"立即可见。
func TestRefundOrder_RequiresOutRefundNo(t *testing.T) {
	resetCfg(t, Config{Enabled: true, OfferID: "o", AppKeyProd: "k", MessageToken: "t", MessageEncodingAESKey: "x", CoinRatio: 10})

	_, err := SubmitRefundOrder(context.Background(), "atk", RefundOrderRequest{OpenID: "o1", OrderID: "T1"})
	if err == nil || !strings.Contains(err.Error(), "refund_order_id") {
		t.Fatalf("expected refund_order_id validation error, got: %v", err)
	}
}

// TestNotifyProvideGoods_PathAndBody 锁定道具模式发货回执的路径与必填字段。
//
// 这条测试存在的意义（D5 决策）：发货回执失败不阻塞本地发货，但上报必须能正确发出，
// 否则微信侧订单状态长期不闭环，会触发后台告警与运营排查。
// 锁定路径与字段格式能避免后续重构悄悄改坏。
func TestNotifyProvideGoods_PathAndBody(t *testing.T) {
	resetCfg(t, Config{Enabled: true, OfferID: "o", AppKeyProd: "k", MessageToken: "t", MessageEncodingAESKey: "x", CoinRatio: 10})

	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xpay/notify_provide_goods" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("body not json: %v", err)
		}
		if req["openid"] != "o1" || req["order_id"] != "T1" {
			t.Errorf("body fields wrong: %v", req)
		}
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}, func() {
		err := NotifyProvideGoods(context.Background(), "atk", NotifyProvideGoodsRequest{OpenID: "o1", OutTradeNo: "T1", Env: 0})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestQueryOrderUsesOriginalEnvironmentKeyAndExposesRefundEvidence(t *testing.T) {
	resetCfg(t, Config{Enabled: true, AppKeyProd: "prod-key", AppKeySandbox: "sandbox-key", SandboxMode: true})

	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if got, want := r.URL.Query().Get("pay_sig"), CalcPaySig("/xpay/query_order", string(body), "prod-key"); got != want {
			t.Fatalf("query_order must use env=0 key: got %q want %q", got, want)
		}
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok","order":{"status":2,"order_type":0,"paid_time":1747000000,"paid_fee":900,"left_fee":700,"env_type":1,"order_id":"P2025","wx_order_id":"wx-payment"}}`))
	}, func() {
		got, err := QueryOrder(context.Background(), "token", QueryOrderRequest{OpenID: "payer", OutTradeNo: "P2025", Env: 0})
		if err != nil {
			t.Fatal(err)
		}
		if got.OrderType == nil || *got.OrderType != 0 || got.PaidFee == nil || *got.PaidFee != 900 || got.LeftFee == nil || *got.LeftFee != 700 {
			t.Fatalf("missing refund evidence: %+v", got)
		}
	})
}

func TestQueryOrderPreservesOptionalCashAmountEvidence(t *testing.T) {
	resetCfg(t, Config{Enabled: true, AppKeyProd: "prod-key"})
	cases := []struct {
		name       string
		order      string
		wantNil    bool
		wantPaid   int64
		wantOrder  int64
		wantCoupon int64
		wantError  bool
	}{
		{name: "missing", order: `{"status":2,"order_type":0}`, wantNil: true},
		{name: "explicit-zero", order: `{"status":2,"order_type":0,"paid_fee":0,"order_fee":0,"coupon_fee":0}`},
		{name: "discounted", order: `{"status":2,"order_type":0,"paid_fee":900,"order_fee":1000,"coupon_fee":100}`, wantPaid: 900, wantOrder: 1000, wantCoupon: 100},
		{name: "fractional-rejected", order: `{"status":2,"order_type":0,"paid_fee":9.5,"order_fee":10,"coupon_fee":0}`, wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprintf(w, `{"errcode":0,"order":%s}`, tc.order)
			}, func() {
				got, err := QueryOrder(context.Background(), "token", QueryOrderRequest{OpenID: "payer", OutTradeNo: "P"})
				if tc.wantError {
					if err == nil {
						t.Fatal("fractional cash evidence must fail")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if tc.wantNil {
					if got.PaidFee != nil || got.OrderFee != nil || got.CouponFee != nil {
						t.Fatalf("missing fields must remain missing: %+v", got)
					}
					return
				}
				if got.PaidFee == nil || got.OrderFee == nil || got.CouponFee == nil || *got.PaidFee != tc.wantPaid || *got.OrderFee != tc.wantOrder || *got.CouponFee != tc.wantCoupon {
					t.Fatalf("cash evidence mismatch: %+v", got)
				}
			})
		})
	}
}

func TestQueryOrderRejectsMalformedOrAmbiguousResponse(t *testing.T) {
	resetCfg(t, Config{Enabled: true, AppKeyProd: "prod-key"})
	for _, response := range []string{`not-json`, `{"errmsg":"missing errcode","state":"PAID"}`} {
		t.Run(response, func(t *testing.T) {
			withTestServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(response)) }, func() {
				if _, err := QueryOrder(context.Background(), "token", QueryOrderRequest{OpenID: "payer", OutTradeNo: "P"}); err == nil {
					t.Fatal("ambiguous response must fail")
				}
			})
		})
	}
}

func TestQueryOrderReadsCashOrderEnvelope(t *testing.T) {
	resetCfg(t, Config{Enabled: true, OfferID: "offer", AppKeyProd: "test-key"})
	for _, tc := range []struct {
		status int
		state  OrderState
	}{
		{0, OrderStateNotPay}, {1, OrderStatePaying}, {2, OrderStatePaid}, {3, "DELIVERING"}, {4, "DELIVERED"},
		{5, "REFUND_RECORDED"}, {6, OrderStateClosed}, {7, "REFUND_FAILED"}, {8, "USER_REFUNDED"}, {9, "AD_RECOVERED"}, {10, "SHARE_REVERSED"}, {99, ""},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"errcode":0,"order":{"status":%d,"order_type":0,"paid_time":1747000000,"paid_fee":1000}}`, tc.status)
			}, func() {
				got, err := QueryOrder(context.Background(), "test", QueryOrderRequest{OpenID: "openid", OutTradeNo: "vp"})
				if tc.state == "" {
					if err == nil {
						t.Fatal("unknown provider status must remain retryable")
					}
					return
				}
				if err != nil || got.State != tc.state || got.PayTime != 1747000000 || got.ProviderStatus == nil || *got.ProviderStatus != tc.status || got.OrderType == nil || *got.OrderType != 0 || len(got.Raw) == 0 {
					t.Fatalf("want %s; response=%+v err=%v", tc.state, got, err)
				}
			})
		})
	}
}

func TestRefundAndDeliveryUseOriginalEnvironmentKey(t *testing.T) {
	for _, env := range []int{0, 1} {
		t.Run(fmt.Sprint(env), func(t *testing.T) {
			resetCfg(t, Config{Enabled: true, AppKeyProd: "prod-fixture", AppKeySandbox: "sandbox-fixture", SandboxMode: env == 0})
			withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				key := []string{"prod-fixture", "sandbox-fixture"}[env]
				var got struct {
					Env *int `json:"env"`
				}
				if err := json.Unmarshal(body, &got); err != nil || got.Env == nil || *got.Env != env || r.URL.Query().Get("pay_sig") != CalcPaySig(r.URL.Path, string(body), key) {
					t.Errorf("%s did not use original environment %d", r.URL.Path, env)
				}
				_, _ = w.Write([]byte(`{"errcode":0,"refund_order_id":"reversal","pay_order_id":"original","pay_wx_order_id":"wx","refund_wx_order_id":"wxrefund"}`))
			}, func() {
				if _, err := SubmitRefundOrder(t.Context(), "fixture", RefundOrderRequest{OpenID: "payer", OrderID: "original", RefundOrderID: "reversal", LeftFee: 100, RefundFee: 100, ReqFrom: 1, Env: env}); err != nil {
					t.Error(err)
				}
				if err := NotifyProvideGoods(t.Context(), "fixture", NotifyProvideGoodsRequest{OpenID: "payer", OutTradeNo: "original", Env: env}); err != nil {
					t.Error(err)
				}
			})
		})
	}
}

func TestSubmitRefundOrderUsesOfficialFieldsAndOriginalEnvironmentKey(t *testing.T) {
	resetCfg(t, Config{Enabled: true, AppKeyProd: "prod-key", AppKeySandbox: "sandbox-key", SandboxMode: false})

	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if got, want := r.URL.Query().Get("pay_sig"), CalcPaySig("/xpay/refund_order", string(body), "sandbox-key"); got != want {
			t.Fatalf("refund_order must use env=1 key: got %q want %q", got, want)
		}
		var got map[string]any
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{
			"openid": "payer", "order_id": "P2025", "refund_order_id": "R20250001",
			"left_fee": float64(900), "refund_fee": float64(900), "biz_meta": "admin-refund",
			"refund_reason": "2", "req_from": "1", "env": float64(1),
		}
		if len(got) != len(want) {
			t.Fatalf("unexpected refund fields: %#v", got)
		}
		for key, value := range want {
			if got[key] != value {
				t.Fatalf("field %s=%v want %v; body=%s", key, got[key], value, body)
			}
		}
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok","refund_order_id":"R20250001","refund_wx_order_id":"WR1","pay_order_id":"P2025","pay_wx_order_id":"WP1"}`))
	}, func() {
		got, err := SubmitRefundOrder(context.Background(), "token", RefundOrderRequest{
			OpenID: "payer", OrderID: "P2025", RefundOrderID: "R20250001", LeftFee: 900, RefundFee: 900,
			BizMeta: "admin-refund", RefundReason: 2, ReqFrom: 1, Env: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.RefundOrderID != "R20250001" || got.RefundWxOrderID != "WR1" || got.PayOrderID != "P2025" || got.PayWxOrderID != "WP1" {
			t.Fatalf("response evidence missing: %+v", got)
		}
	})
}

func TestSubmitRefundOrderReturnsTypedProviderError(t *testing.T) {
	resetCfg(t, Config{Enabled: true, AppKeyProd: "prod-key"})
	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errcode":268490014,"errmsg":"processing"}`))
	}, func() {
		_, err := SubmitRefundOrder(context.Background(), "token", RefundOrderRequest{OpenID: "payer", OrderID: "P", RefundOrderID: "R12345678", LeftFee: 100, RefundFee: 100, ReqFrom: 1})
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != 268490014 {
			t.Fatalf("expected typed provider error, got %T %v", err, err)
		}
	})
}

func TestSubmitRefundOrderRejectsMismatchedAcceptanceEvidence(t *testing.T) {
	resetCfg(t, Config{Enabled: true, AppKeyProd: "prod-key"})
	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok","refund_order_id":"OTHER001","refund_wx_order_id":"WR1","pay_order_id":"P"}`))
	}, func() {
		_, err := SubmitRefundOrder(context.Background(), "token", RefundOrderRequest{
			OpenID: "payer", OrderID: "P", RefundOrderID: "R12345678", LeftFee: 100, RefundFee: 100, ReqFrom: 1,
		})
		if err == nil || !strings.Contains(err.Error(), "identity mismatch") {
			t.Fatalf("mismatched acceptance evidence must remain unknown: %v", err)
		}
	})
}

func TestSubmitRefundOrder_RequiresRefundOrderID(t *testing.T) {
	resetCfg(t, Config{Enabled: true, OfferID: "o", AppKeyProd: "k", MessageToken: "t", MessageEncodingAESKey: "x", CoinRatio: 10})

	_, err := SubmitRefundOrder(context.Background(), "atk", RefundOrderRequest{OpenID: "o1", OrderID: "T1"})
	if err == nil || !strings.Contains(err.Error(), "refund_order_id") {
		t.Fatalf("expected refund_order_id validation error, got: %v", err)
	}
}

func TestSubmitRefundOrderRequiresOriginalProviderPaymentID(t *testing.T) {
	resetCfg(t, Config{Enabled: true, AppKeyProd: "prod-key"})
	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errcode":0,"refund_order_id":"R12345678","refund_wx_order_id":"WR1","pay_order_id":"P"}`))
	}, func() {
		_, err := SubmitRefundOrder(context.Background(), "token", RefundOrderRequest{OpenID: "payer", OrderID: "P", RefundOrderID: "R12345678", LeftFee: 100, RefundFee: 100, ReqFrom: 1})
		if err == nil {
			t.Fatal("accepted response omitted original WeChat payment ID")
		}
	})
}

func TestEmptyRefundBizMetaStillAppearsOnWire(t *testing.T) {
	body, err := json.Marshal(RefundOrderRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["biz_meta"] != "" {
		t.Fatal("empty biz_meta is a required signed field")
	}
}
