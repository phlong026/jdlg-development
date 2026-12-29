package wechatpay

import (
	"context"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"io"
	"net/http"
	"strings"
	"testing"
)

type billBody struct {
	io.Reader
	closed bool
}

func (b *billBody) Close() error { b.closed = true; return nil }

func TestWithdrawalBillResponse(t *testing.T) {
	for _, tc := range []struct {
		body  string
		err   error
		valid bool
	}{
		{`{"out_bill_no":"WD1","transfer_bill_no":"WX1","mch_id":"m","appid":"a","openid":"u","state":"SUCCESS","transfer_amount":100}`, nil, true},
		{`{"state":"SUCCESS"}`, context.DeadlineExceeded, false},
		{`{"state":"FAIL","transfer_amount":1.5}`, nil, false},
		{`{"state":"SUCCESS"`, nil, false},
	} {
		b := &billBody{Reader: strings.NewReader(tc.body)}
		r, err := transferResult(&core.APIResult{Response: &http.Response{Body: b}}, tc.err)
		if !b.closed || tc.valid != (err == nil) {
			t.Fatalf("response close=%v error=%v", b.closed, err)
		}
		if tc.valid && (r.OutBillNo != "WD1" || r.TransferBillNo != "WX1" || r.MerchantID != "m" || r.AppID != "a" || r.OpenID != "u" || r.State != "SUCCESS" || r.AmountFen != 100) {
			t.Fatal("incomplete transfer evidence")
		}
	}
	if _, err := transferResult(nil, nil); err == nil {
		t.Fatal("empty response accepted")
	}
}
