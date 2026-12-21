package route

import (
	"context"
	"math"
	"net/url"
	"strings"
	"testing"

	"service/config"
)

func TestExtractOuterFields_CompatLowerUpperCase(t *testing.T) {
	body := []byte(`{
		"encrypt":"ENC",
		"MsgSignature":"SIG",
		"timestamp":"1700000000",
		"Nonce":"NCE"
	}`)
	got, err := extractOuterFields(body)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if got.Encrypt != "ENC" || got.Signature != "SIG" || got.Timestamp != "1700000000" || got.Nonce != "NCE" {
		t.Fatalf("fields wrong: %+v", got)
	}
}

// Real WeChat secure-mode JSON POST keeps Encrypt in the body but sends
// msg_signature, timestamp, and nonce in the query string. Losing this fallback
// makes paid virtual-pay pushes ACK without entering the delivery path.
func TestExtractOuterFieldsWithQuery_WechatPostShape(t *testing.T) {
	body := []byte(`{"Encrypt":"ENC"}`)
	query := url.Values{
		"msg_signature": {"SIG"},
		"timestamp":     {"1700000000"},
		"nonce":         {"NCE"},
	}

	got, err := extractOuterFieldsWithQuery(body, query)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if got.Encrypt != "ENC" || got.Signature != "SIG" || got.Timestamp != "1700000000" || got.Nonce != "NCE" {
		t.Fatalf("fields wrong: %+v", got)
	}
}

// Delivery routing depends on these inner fields. This locks the accepted key
// variants so a paid push cannot be silently ignored after decrypting.
func TestExtractInnerFields_PicksKnownKeys(t *testing.T) {
	body := []byte(`{"event":"xpay_goods_deliver_notify","out_trade_no":"VP-1","openid":"o1"}`)
	got, err := extractInnerFields(body)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if got.Event != "xpay_goods_deliver_notify" || got.OutTradeNo != "VP-1" || got.OpenID != "o1" {
		t.Fatalf("fields wrong: %+v", got)
	}

	body2 := []byte(`{"Event":"xpay_refund_notify","OutTradeNo":"VP-2","OpenId":"o2"}`)
	got2, err := extractInnerFields(body2)
	if err != nil {
		t.Fatalf("extract2: %v", err)
	}
	if got2.Event != "xpay_refund_notify" || got2.OutTradeNo != "VP-2" || got2.OpenID != "o2" {
		t.Fatalf("fields2 wrong: %+v", got2)
	}
}

func TestExtractInnerFields_RefundEvidence(t *testing.T) {
	body := []byte(`{"Event":"xpay_refund_notify","MchOrderId":"VP-2","RetCode":0,"RetMsg":"ok","MchRefundId":"RFVP-2","WxRefundId":"wx-refund-2","RefundFee":100}`)
	got, err := extractInnerFields(body)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if got.OutTradeNo != "VP-2" || got.MchOrderID != "VP-2" || got.RetCode == nil || *got.RetCode != 0 || got.RetMsg != "ok" || got.MchRefundID != "RFVP-2" || got.WxRefundID != "wx-refund-2" || got.RefundFee == nil || *got.RefundFee != 100 {
		t.Fatalf("refund evidence wrong: %+v", got)
	}

	legacyCase, err := extractInnerFields([]byte(`{"event":"xpay_refund_notify","out_trade_no":"VP-3","ret_code":"5","mch_refund_id":"RFVP-3"}`))
	if err != nil {
		t.Fatalf("extract legacy case: %v", err)
	}
	if legacyCase.RetCode == nil || *legacyCase.RetCode != 5 || legacyCase.MchRefundID != "RFVP-3" {
		t.Fatalf("legacy refund evidence wrong: %+v", legacyCase)
	}
}

func TestInvalidCoinReceiptPrices(t *testing.T) {
	price := func(v int64) *int64 { return &v }
	valid := []*xpayCoinInfo{
		{Quantity: 5000, OrigPrice: price(10), ActualPrice: price(50000)},
		{Quantity: 100, OrigPrice: price(10), ActualPrice: price(1000)},
		{Quantity: 100, OrigPrice: price(10), ActualPrice: price(900)},
		{Quantity: 100},
		{Quantity: 100, OrigPrice: price(10)},
		{Quantity: 100, ActualPrice: price(1000)},
	}
	for _, info := range valid {
		if invalidCoinReceiptPrices(info) {
			t.Fatalf("valid coin receipt prices rejected: %+v", info)
		}
	}
	invalid := []*xpayCoinInfo{
		nil,
		{Quantity: 5000, OrigPrice: price(10), ActualPrice: price(50001)},
		{Quantity: 100, OrigPrice: price(0), ActualPrice: price(1000)},
		{Quantity: 100, OrigPrice: price(10), ActualPrice: price(0)},
		{Quantity: 100, OrigPrice: price(10), ActualPrice: price(-1)},
		{Quantity: math.MaxInt64, OrigPrice: price(2), ActualPrice: price(1)},
	}
	for _, info := range invalid {
		if !invalidCoinReceiptPrices(info) {
			t.Fatalf("invalid coin receipt prices accepted: %+v", info)
		}
	}
}

// The feature switch must fail closed to avoid old and new payment paths both
// issuing goods during rollback.
func TestHandleXPayPush_DisabledRejects(t *testing.T) {
	cfg := &config.Config{VirtualPay: config.VirtualPayConfig{Enabled: false}}
	_, _, _, err := handleXPayPush(context.Background(), []byte(`{}`), nil, cfg, VirtualPayDeps{})
	if err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("expected not enabled error, got: %v", err)
	}
}

// Signature verification is the first anti-forgery guard for delivery pushes.
func TestHandleXPayPush_BadSignatureRejects(t *testing.T) {
	cfg := &config.Config{
		Wechat:     config.WechatConfig{AppID: "wx-mine"},
		VirtualPay: config.VirtualPayConfig{Enabled: true, MessageToken: "tok", MessageEncodingAESKey: "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"},
	}
	body := []byte(`{"encrypt":"AAAA","MsgSignature":"WRONG","timestamp":"1","Nonce":"n"}`)
	_, _, _, err := handleXPayPush(context.Background(), body, nil, cfg, VirtualPayDeps{})
	if err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("expected signature error, got: %v", err)
	}
}
