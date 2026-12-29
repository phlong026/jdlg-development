package route

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"github.com/wechatpay-apiv3/wechatpay-go/core/auth/verifiers"
	"github.com/wechatpay-apiv3/wechatpay-go/core/notify"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments"
	"github.com/wechatpay-apiv3/wechatpay-go/services/refunddomestic"
	"github.com/wechatpay-apiv3/wechatpay-go/utils"

	"service/config"
	"service/model"
)

func TestCertificationWechatRefundRouteMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	w := f.post("/api/wechatpay/certification-refund-notify", `{"event_type":"REFUND.SUCCESS"}`)
	if w.Code != 401 && w.Code != 503 {
		t.Fatalf("missing or unprotected refund route %d", w.Code)
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders", "0")
}

// Exercise the real SDK with ephemeral test credentials, never a platform key.
func signedRefundFixture(t *testing.T) *wechatCertificationRefund {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	certs := core.NewCertificateMap(map[string]*x509.Certificate{"82": {PublicKey: &private.PublicKey}})
	handler, err := notify.NewRSANotifyHandler(string(key), verifiers.NewSHA256WithRSAVerifier(certs))
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte(`{"mchid":"merchant","transaction_id":"transaction","out_trade_no":"local-jsapi","refund_id":"provider","out_refund_no":"merchant-return","refund_status":"SUCCESS","amount":{"total":245,"refund":245,"payer_total":200,"payer_refund":200}}`)
	nonce := "fixture-only"
	encrypted := aead.Seal(nil, []byte(nonce), plain, []byte("refund"))
	event := notify.Request{ID: "one", EventType: "REFUND.SUCCESS", ResourceType: "encrypt-resource", Resource: &notify.EncryptedResource{OriginalType: "refund", Algorithm: "AEAD_AES_256_GCM", Ciphertext: base64.StdEncoding.EncodeToString(encrypted), Nonce: nonce, AssociatedData: "refund"}}
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	signature, err := utils.SignSHA256WithRSA(ts+"\nrequest\n"+string(encoded)+"\n", private)
	if err != nil {
		t.Fatal(err)
	}
	makeRequest := func(body string) *http.Request {
		request := httptest.NewRequest(http.MethodPost, "/refund", strings.NewReader(body))
		request.Header.Set("Wechatpay-Serial", "82")
		request.Header.Set("Wechatpay-Timestamp", ts)
		request.Header.Set("Wechatpay-Nonce", "request")
		request.Header.Set("Wechatpay-Signature", signature)
		return request
	}
	if _, err := readCertificationRefund(context.Background(), handler, makeRequest(string(encoded)+" ")); err == nil {
		t.Fatal("altered notification accepted")
	}
	notice, err := readCertificationRefund(context.Background(), handler, makeRequest(string(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	return notice
}

func TestCertificationWechatRefundEvidenceMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	if err := model.NewSupportTicketModel(f.db).InitTable(); err != nil {
		t.Fatal(err)
	}
	f.seed(t, 1, "pending_review")
	f.review(t, "approve", 200)
	f.exec(t, `INSERT INTO user_orders(user_id,order_no,type,description,status,amount_fen,pay_channel,openid) VALUES(1,'local-jsapi','certification','certification:1','success',245,'wechatpay',NULL)`)
	cfg := &config.Config{}
	cfg.WechatPay.MchID = "merchant"
	cfg.Wechat.AppID = "fixture-app"
	notice := signedRefundFixture(t)
	tx := &payments.Transaction{Mchid: core.String("merchant"), Appid: core.String("fixture-app"), OutTradeNo: core.String("local-jsapi"), TransactionId: core.String("transaction"), TradeState: core.String("REFUND"), TradeType: core.String("JSAPI"), Payer: &payments.TransactionPayer{Openid: core.String("fixture")}, Amount: &payments.TransactionAmount{Total: core.Int64(245), PayerTotal: core.Int64(200), Currency: core.String("CNY")}}
	apply := func(n *wechatCertificationRefund, original *payments.Transaction) error {
		return applyWechatCertificationRefund(context.Background(), cfg, f.orders, f.cert, n, func(ctx context.Context, mch, number string) (*payments.Transaction, error) {
			if mch != "merchant" || number != "local-jsapi" {
				t.Error("incorrect original order query")
			}
			return original, nil
		})
	}
	for _, alter := range []func(*wechatCertificationRefund, *payments.Transaction){
		func(n *wechatCertificationRefund, p *payments.Transaction) { n.Status = "PROCESSING" },
		func(n *wechatCertificationRefund, p *payments.Transaction) { n.Amount.Refund = core.Int64(244) },
		func(n *wechatCertificationRefund, p *payments.Transaction) { n.Amount.PayerRefund = core.Int64(199) },
		func(n *wechatCertificationRefund, p *payments.Transaction) { n.Provider = "" },
		func(n *wechatCertificationRefund, p *payments.Transaction) { n.Transaction = "unrelated" },
		func(n *wechatCertificationRefund, p *payments.Transaction) { p.TradeState = core.String("SUCCESS") },
		func(n *wechatCertificationRefund, p *payments.Transaction) {
			p.Payer = &payments.TransactionPayer{Openid: core.String("different")}
		},
		func(n *wechatCertificationRefund, p *payments.Transaction) { p.Appid = core.String("other") },
		func(n *wechatCertificationRefund, p *payments.Transaction) { p.Amount = nil },
	} {
		n, a, original := *notice, *notice.Amount, *tx
		n.Amount = &a
		alter(&n, &original)
		if err := apply(&n, &original); err == nil {
			t.Fatal("accepted conflicting receipt")
		}
		f.check(t, checkEligibility, "1:1")
	}
	f.exec(t, "CREATE TRIGGER stop_refund BEFORE INSERT ON support_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
	if err := apply(notice, tx); err == nil {
		t.Fatal("missing ticket accepted")
	}
	f.check(t, checkEligibility, "1:1")
	f.check(t, "SELECT status FROM user_orders", "success")
	f.exec(t, "DROP TRIGGER stop_refund")
	status := refunddomestic.Status("SUCCESS")
	result := &refunddomestic.Refund{OutRefundNo: &notice.Reference, RefundId: &notice.Provider, OutTradeNo: &notice.Order, TransactionId: &notice.Transaction, Status: &status, Amount: notice.Amount}
	result.Amount.Currency = core.String("CNY")
	if _, err := verifiedLookupRefund("merchant", notice.Order, "other", result); err == nil {
		t.Fatal("wrong refund reference accepted")
	}
	lookup, err := verifiedLookupRefund("merchant", notice.Order, notice.Reference, result)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 8)
	for i := 0; i < 4; i++ {
		go func() { results <- apply(lookup, tx) }()
		go func() { results <- apply(notice, tx) }()
	}
	for i := 0; i < 8; i++ {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	f.check(t, checkDecision, "approved:42:checked:1")
	f.check(t, checkEligibility, "0:1")
	f.check(t, "SELECT CONCAT(status,':',openid) FROM user_orders", "refunded:fixture")
	f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE status='open' AND source_id='local-jsapi'", "1")
	f.check(t, "SELECT refund_review FROM certification_applications WHERE id=1", "1")
	f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE JSON_EXTRACT(source_payload,'$.order_fee_fen')=245 AND JSON_EXTRACT(source_payload,'$.refund_fee_fen')=200 AND JSON_EXTRACT(source_payload,'$.coupon_fee_fen')=45", "1")
	if err := f.cert.ResolveRefund(1, 42, "核对"); err != nil {
		t.Fatal(err)
	}
	f.check(t, checkEligibility, "0:1")
	// An entirely coupon-funded order has zero cash returned. Both the
	// original transaction query and the signed refund must agree.
	f.seed(t, 2, "pending_review")
	f.exec(t, `INSERT INTO user_orders(user_id,order_no,type,description,status,amount_fen,pay_channel,openid) VALUES(1,'coupon-only','certification','certification:2','success',245,'wechatpay','fixture')`)
	n, a, other := *notice, *notice.Amount, *tx
	n.Order, n.Reference, n.Provider, n.Transaction = "coupon-only", "return-2", "provider-2", "transaction-2"
	a.PayerTotal, a.PayerRefund = core.Int64(0), core.Int64(0)
	n.Amount = &a
	other.OutTradeNo, other.TransactionId = &n.Order, &n.Transaction
	other.Amount = &payments.TransactionAmount{Total: core.Int64(245), PayerTotal: core.Int64(0), Currency: core.String("CNY")}
	if err := applyWechatCertificationRefund(context.Background(), cfg, f.orders, f.cert, &n, func(_ context.Context, mch, no string) (*payments.Transaction, error) {
		if mch != "merchant" || no != n.Order {
			t.Fatal("wrong order")
		}
		return &other, nil
	}); err != nil {
		t.Fatal(err)
	}
	f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE source_id='coupon-only' AND JSON_EXTRACT(source_payload,'$.refund_fee_fen')=0 AND JSON_EXTRACT(source_payload,'$.coupon_fee_fen')=245", "1")
	if err := f.cert.ResolveRefund(2, 42, "核对"); err != nil {
		t.Fatal(err)
	}
}
