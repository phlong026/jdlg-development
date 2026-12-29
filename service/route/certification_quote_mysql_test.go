package route

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"service/component/virtualpay"
	"service/config"
	"service/function"
	"service/model"
)

const certApplyBody = `{"type":"designer","real_name":"fixture","id_card_no":"test","virtual_only":true}`
const certResumeBody = `{"application_id":1,"code":"fixture","virtual_only":true}`

func certResult(t *testing.T, w *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	var result struct{ Data map[string]any }
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Errorf("HTTP %d %s, wanted %d", w.Code, w.Body.String(), status)
	}
	return result.Data
}

func (f *certificationFixture) certGet(path, token string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("token", token)
	f.router.ServeHTTP(w, req)
	return w
}

func certQuoteFixture(t *testing.T, price int64, setup func(*VirtualPayDeps)) (*certificationFixture, *config.Config, *model.PricingConfigModel) {
	t.Helper()
	f := newCertificationFixture(t, true)
	cfg := &config.Config{}
	cfg.VirtualPay.Enabled = true
	cfg.VirtualPay.CertDesignerFen = price
	cfg.VirtualPay.CertEnterpriseFen = 600
	cfg.VirtualPay.OfferID = "test"
	cfg.WechatPay.Enabled = true
	pricing := model.NewPricingConfigModel(f.db)
	if err := pricing.InitTable(); err != nil {
		t.Fatal(err)
	}
	deps := f.virtualDeps()
	deps.PricingConfigModel = pricing
	deps.Code2Session = func(ctx context.Context, _, _, code string) (*function.WechatCode2SessionResponse, error) {
		if code != "fake" {
			return nil, errors.New("invalid test code")
		}
		return &function.WechatCode2SessionResponse{OpenID: "fixture", SessionKey: "fixture"}, nil
	}
	c := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { c.Close() })
	deps.SessionKeyModel = model.NewSessionKeyRedisModel(c)
	if setup != nil {
		setup(&deps)
	}
	r := f.router.Group("/quote", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) })
	registerCertificationRoutes(r, cfg, deps, func(context.Context, *model.CertificationApplication) (bool, string, error) { return true, "", nil })
	RegisterVirtualPayRoutes(r, cfg, f.orders, deps)
	return f, cfg, pricing
}

func saveCertQuote(t *testing.T, p *model.PricingConfigModel, price int64) {
	t.Helper()
	_, revision, err := p.ManagementSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.SaveRevision(t.Context(), &model.PricingData{RechargePlans: []model.PricingRechargePlan{{Title: "fixture", AmountFen: 100}}, CertPrices: []model.PricingCertPrice{{ProductID: "cert_designer", PriceFen: price}, {ProductID: "cert_enterprise", PriceFen: 600}}}, revision, "fixture"); err != nil {
		t.Fatal(err)
	}
}

func TestCertificationFrozenQuoteMySQL(t *testing.T) {
	f, cfg, p := certQuoteFixture(t, 275, nil)
	saveCertQuote(t, p, 300)
	apply := certResult(t, f.post("/quote/certification/apply", certApplyBody), 200)
	no, _ := apply["order_no"].(string)
	if no == "" || apply["amount_fen"] != float64(300) || apply["pay_channel"] != "virtualpay" || apply["product_id"] != "cert_designer" {
		t.Errorf("wrong initial quote %v", apply)
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE amount_fen=300 AND openid IS NULL AND xpay_env IS NULL", "1")
	saveCertQuote(t, p, 400)
	cfg.VirtualPay.CertDesignerFen = 0
	status := certResult(t, f.certGet("/quote/certification/status", ""), 200)
	if status["can_continue_pay"] != true || status["pending_order_no"] != no || status["pending_amount_fen"] != float64(300) {
		t.Errorf("lost ACK not recoverable %v", status)
	}
	resumed := certResult(t, f.post("/quote/certification/continue-pay", certResumeBody), 200)
	if resumed["order_no"] != no || resumed["amount_fen"] != float64(300) {
		t.Errorf("changed quote on resume %v", resumed)
	}
	if no == "" {
		return
	}
	body := fmt.Sprintf(`{"code":"fake","plan_type":"certification","application_id":1,"product_id":"cert_designer","order_no":%q,"amount_fen":300}`, no)
	sign := certResult(t, f.post("/quote/virtualpay/prepare", body), 200)
	var details struct {
		ProductID, OutTradeNo   string
		GoodsPrice, BuyQuantity int64
	}
	raw, _ := sign["signData"].(string)
	if err := json.Unmarshal([]byte(raw), &details); err != nil || details.OutTradeNo != no || details.ProductID != "cert_designer" || details.GoodsPrice != 300 || details.BuyQuantity != 1 {
		t.Fatalf("incorrect provider charge %v %v", details, err)
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE openid='fixture' AND xpay_env=0 AND amount_fen=300", "1")
}

func TestCertificationQuoteRecoveryMySQL(t *testing.T) {
	t.Run("no valid price", func(t *testing.T) {
		f, _, _ := certQuoteFixture(t, 0, nil)
		certResult(t, f.post("/quote/certification/apply", certApplyBody), 503)
		f.check(t, "SELECT COUNT(*) FROM certification_applications", "0")
	})
	t.Run("order creation aborts application", func(t *testing.T) {
		f, _, _ := certQuoteFixture(t, 245, nil)
		f.exec(t, "CREATE TRIGGER fail_reservation BEFORE INSERT ON user_orders FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
		certResult(t, f.post("/quote/certification/apply", certApplyBody), 500)
		f.check(t, "SELECT COUNT(*) FROM certification_applications", "0")
	})
	t.Run("legacy gap", func(t *testing.T) {
		f, _, _ := certQuoteFixture(t, 245, nil)
		f.seed(t, 1, "pending_payment")
		status := certResult(t, f.certGet("/quote/certification/status", ""), 200)
		if status["can_continue_pay"] != true {
			t.Errorf("cannot recover old application %v", status)
		}
		got := make(chan *httptest.ResponseRecorder, 8)
		for i := 0; i < 8; i++ {
			go func() { got <- f.post("/quote/certification/continue-pay", certResumeBody) }()
		}
		var first any
		for i := 0; i < 8; i++ {
			data := certResult(t, <-got, 200)
			if i == 0 {
				first = data["order_no"]
			}
			if first == nil || data["order_no"] != first || data["amount_fen"] != float64(245) {
				t.Errorf("inconsistent order %v", data)
			}
		}
		f.check(t, "SELECT COUNT(*) FROM user_orders", "1")
	})
	t.Run("old JSAPI never switched", func(t *testing.T) {
		f, _, _ := certQuoteFixture(t, 245, nil)
		f.seed(t, 1, "pending_payment")
		if err := f.orders.Create(1, "cert-wx", "certification", 2, "pending", "fixture", "certification:1"); err != nil {
			t.Fatal(err)
		}
		data := certResult(t, f.post("/quote/certification/continue-pay", certResumeBody), 409)
		if data["state"] != "REVIEW" {
			t.Errorf("missing review %v", data)
		}
		f.check(t, "SELECT COUNT(*) FROM user_orders", "1")
		f.wechat(t, 200, 200)
		f.check(t, checkCertificationPayment, "success:pending_review:1")
	})
}

func TestCertificationVerifiedRecoveryMySQL(t *testing.T) {
	t.Run("virtualpay recovers only on real evidence", func(t *testing.T) {
		f := newCertificationFixture(t, true)
		f.seed(t, 1, "pending_payment")
		f.virtual(t, 1, "cert_designer")
		f.exec(t, "UPDATE user_orders SET status='success',completed_at='2026-01-01 00:00:00'")
		meta, err := f.orders.GetVirtualPayOrderMeta("cert-vp")
		if err != nil {
			t.Fatal(err)
		}
		deps := f.virtualDeps()
		deps.QueryVirtualPayOrder = func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			return nil, errors.New("unavailable")
		}
		if state, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, ""); err == nil || state != "REVIEW" {
			t.Errorf("missing evidence %s %v", state, err)
		}
		f.check(t, checkCertificationPayment, "success:pending_payment:1")
		f.exec(t, "CREATE TRIGGER fail_recovery BEFORE UPDATE ON certification_applications FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
		if err := f.settle(); err == nil {
			t.Error("expected atomic rollback")
		}
		f.check(t, checkCertificationPayment, "success:pending_payment:1")
		f.exec(t, "DROP TRIGGER fail_recovery")
		if err := f.settle(); err != nil {
			t.Error(err)
		}
		f.check(t, checkCertificationPayment, "success:pending_review:1")
		f.check(t, "SELECT completed_at='2026-01-01 00:00:00' FROM user_orders", "1")
	})
	t.Run("verified JSAPI notice", func(t *testing.T) {
		f := newCertificationFixture(t, true)
		f.seed(t, 1, "pending_payment")
		if err := f.orders.Create(1, "cert-wx", "certification", 2, "success", "fixture", "certification:1"); err != nil {
			t.Fatal(err)
		}
		f.wechat(t, 199, 400)
		f.check(t, "SELECT status FROM certification_applications", "pending_payment")
		f.wechat(t, 200, 200)
		f.check(t, "SELECT status FROM certification_applications", "pending_review")
	})
	for _, name := range []string{"two receipts", "conflicting subject"} {
		t.Run(name, func(t *testing.T) {
			f := newCertificationFixture(t, true)
			f.seed(t, 1, "pending_payment")
			f.virtual(t, 1, "cert_designer")
			f.exec(t, "UPDATE user_orders SET status='success',completed_at=NOW()")
			if name == "two receipts" {
				if err := f.orders.Create(1, "cert-wx", "certification", 2, "success", "fixture", "certification:1"); err != nil {
					t.Fatal(err)
				}
			} else {
				f.seed(t, 2, "approved")
			}
			if err := f.settle(); !errors.Is(err, model.ErrCertificationPaymentReview) {
				t.Errorf("expected review, got %v", err)
			}
			f.check(t, "SELECT status FROM certification_applications WHERE id=1", "pending_payment")
		})
	}
}

func TestCertificationOrderVisibilityMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	f.exec(t, "UPDATE user_orders SET status='payment_review'")
	if err := model.NewWechatOrderEvidenceModel(f.db).InitTable(); err != nil {
		t.Fatal(err)
	}
	list, total, err := f.orders.ListForManagement("", "all", "all", "exception", "all", "", "", 20, 0)
	if err != nil || total != 1 || len(list) != 1 || list[0].Status != "payment_review" {
		t.Errorf("missing exception %d %v", total, err)
	}
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	cli := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { cli.Close() })
	raw, _ := json.Marshal(model.CodeSession{SessionID: "fixture", UserID: 1})
	if err := cli.HSet(context.Background(), "code_session:session:fixture", "data", raw).Err(); err != nil {
		t.Fatal(err)
	}
	token, err := function.GenerateToken("fixture")
	if err != nil {
		t.Fatal(err)
	}
	RegisterUserDataRoutes(f.router.Group("/data"), model.NewCodeSessionRedisModel(f.db, cli), nil, nil, nil, nil, nil, f.orders, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	req := httptest.NewRequest("POST", "/data/user/orders", strings.NewReader("{}"))
	req.Header.Set("token", token)
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	data := certResult(t, w, 200)
	rows, ok := data["list"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("order list %v", data)
	}
	for _, item := range []map[string]any{rows[0].(map[string]any), certResult(t, f.certGet("/data/user/orders/1", token), 200)} {
		if item["amount_fen"] != float64(245) || item["pay_channel"] != "virtualpay" || item["amount_stones"] != 24.5 || item["can_continue_pay"] != false {
			t.Errorf("incorrect data %v", item)
		}
	}
}

func TestCertificationProviderRetryMySQL(t *testing.T) {
	for _, tc := range []struct {
		state  virtualpay.OrderState
		status int
	}{
		{virtualpay.OrderStatePaying, 409}, {virtualpay.OrderStateClosed, 200}, {virtualpay.OrderStateRevoked, 200}, {virtualpay.OrderStatePaid, 200}, {virtualpay.OrderStateNotPay, 409}, {"unknown", 409},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			queried := 0
			f, _, _ := certQuoteFixture(t, 350, func(d *VirtualPayDeps) {
				d.QueryVirtualPayOrder = func(ctx context.Context, _ string, req virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
					queried++
					if _, ok := ctx.Deadline(); !ok || req.OutTradeNo != "cert-vp" || req.OpenID != "fixture" {
						t.Errorf("unsafe query %v", req)
					}
					if tc.state == "unknown" {
						return nil, context.DeadlineExceeded
					}
					return &virtualpay.QueryOrderResponse{OrderID: req.OutTradeNo, OpenID: req.OpenID, State: tc.state, Raw: []byte(`{"order":{"order_fee":245,"paid_fee":245}}`)}, nil
				}
			})
			f.seed(t, 1, "pending_payment")
			f.virtual(t, 1, "cert_designer")
			data := certResult(t, f.post("/quote/certification/continue-pay", certResumeBody), tc.status)
			if queried != 1 {
				t.Errorf("got %d provider checks", queried)
			}
			switch tc.state {
			case virtualpay.OrderStateClosed, virtualpay.OrderStateRevoked:
				if data["order_no"] == nil || data["order_no"] == "cert-vp" || data["replaced_order_no"] != "cert-vp" || data["amount_fen"] != float64(245) {
					t.Errorf("unsafe replacement %v", data)
				}
				f.check(t, "SELECT COUNT(*) FROM user_orders WHERE status='payment_closed' AND order_no='cert-vp'", "1")
				f.check(t, "SELECT COUNT(*) FROM user_orders WHERE status='pending' AND amount_fen=245 AND openid IS NULL", "1")
			case virtualpay.OrderStatePaid:
				if data["need_payment"] != false || data["state"] != "PAID" {
					t.Errorf("paid order offered again %v", data)
				}
				f.check(t, checkCertificationPayment, "success:pending_review:1")
			default:
				f.check(t, "SELECT COUNT(*) FROM user_orders", "1")
				if data["state"] != "REVIEW" {
					t.Errorf("unsafe state %v", data)
				}
			}
		})
	}
}

func TestCertificationStaleConfirmationMySQL(t *testing.T) {
	f, _, _ := certQuoteFixture(t, 245, nil)
	applied := certResult(t, f.post("/quote/certification/apply", certApplyBody), 200)
	no, ok := applied["order_no"].(string)
	if !ok {
		t.Fatal("missing order")
	}
	for _, tc := range []struct {
		no     string
		amount int
	}{{"another-order", 245}, {no, 200}} {
		body := fmt.Sprintf(`{"code":"fake","plan_type":"certification","application_id":1,"product_id":"cert_designer","order_no":%q,"amount_fen":%d}`, tc.no, tc.amount)
		certResult(t, f.post("/quote/virtualpay/prepare", body), 409)
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE openid IS NULL AND amount_fen=245", "1")
}

func TestCertificationConcurrentProviderCloseMySQL(t *testing.T) {
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	f, _, _ := certQuoteFixture(t, 350, func(d *VirtualPayDeps) {
		d.QueryVirtualPayOrder = func(ctx context.Context, _ string, req virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			ready <- struct{}{}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
			}
			return &virtualpay.QueryOrderResponse{OrderID: req.OutTradeNo, OpenID: req.OpenID, State: virtualpay.OrderStateClosed, Raw: []byte(`{"order":{"status":6}}`)}, nil
		}
	})
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	done := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		go func() { done <- f.post("/quote/certification/continue-pay", certResumeBody) }()
	}
	<-ready
	<-ready
	close(release)
	ok := 0
	for i := 0; i < 2; i++ {
		w := <-done
		if w.Code == 200 {
			ok++
		} else if w.Code != 409 {
			t.Errorf("unexpected close %d %s", w.Code, w.Body.String())
		}
	}
	if ok != 1 {
		t.Errorf("got %d replacement orders", ok)
	}
	f.check(t, "SELECT GROUP_CONCAT(status ORDER BY id) FROM user_orders", "payment_closed,pending")
	if err := f.settle(); err != nil {
		t.Fatal(err)
	}
	f.check(t, "SELECT status FROM certification_applications WHERE id=1", "pending_review")
	f.check(t, "SELECT status FROM user_orders WHERE order_no='cert-vp'", "success")
	certResult(t, f.post("/quote/virtualpay/prepare", `{"code":"fake","plan_type":"certification","application_id":1,"product_id":"cert_designer"}`), 400)
}

func TestCertificationMissingVerifierMySQL(t *testing.T) {
	for _, test := range []struct{ name, body string }{
		{"designer", certApplyBody},
		{"enterprise", `{"type":"enterprise","real_name":"fixture","id_card_no":"test","company_name":"fixture","credit_code":"test","legal_person":"fixture","virtual_only":true}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			f, cfg, _ := certQuoteFixture(t, 245, nil)
			r := f.router.Group("/missing", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) })
			RegisterCertificationRoutes(r, cfg, f.virtualDeps())
			certResult(t, f.post("/missing/certification/apply", test.body), 503)
			f.check(t, "SELECT COUNT(*) FROM certification_applications", "0")
			f.check(t, "SELECT COUNT(*) FROM user_orders", "0")
		})
	}
}

func TestCertificationEligibilityGuardMySQL(t *testing.T) {
	t.Run("unverified application cannot be approved", func(t *testing.T) {
		f := newCertificationFixture(t, true)
		f.seed(t, 1, "pending_review")
		f.exec(t, "UPDATE certification_applications SET aliyun_passed=0")
		f.review(t, "approve", 400)
		f.check(t, checkDecision, "pending_review:0::0")
		f.check(t, checkEligibility, "0:-1")
		f.review(t, "reject", 200)
	})
	t.Run("unverified historical decision cannot release funds", func(t *testing.T) {
		f := newCertificationFixture(t, true)
		f.seed(t, 1, "approved")
		f.exec(t, "UPDATE certification_applications SET aliyun_passed=0")
		f.exec(t, "UPDATE users SET can_withdraw=1 WHERE id=1")
		certResult(t, f.post("/mini/wechatpay/withdraw", "{}"), 403)
		status := certResult(t, f.certGet("/mini/certification/status", ""), 200)
		if status["can_withdraw"] != false {
			t.Error("unverified application enabled withdrawal")
		}
		f.check(t, checkEligibility, "0:-1")
		f.seed(t, 2, "approved")
		f.seed(t, 3, "approved")
		f.exec(t, "UPDATE certification_applications SET aliyun_passed=0 WHERE id=3")
		status = certResult(t, f.certGet("/mini/certification/status", ""), 200)
		if status["can_withdraw"] != true {
			t.Error("a valid older approval was revoked")
		}
		f.check(t, checkEligibility, "1:-1")
	})
	t.Run("unavailable certification is not a stale decision", func(t *testing.T) {
		f := newCertificationFixture(t, true)
		f.virtual(t, 1, "cert_designer")
		f.exec(t, "UPDATE users SET can_withdraw=1 WHERE id=1")
		if _, err := buildDesignerCenterPayload(1, f.users, nil, nil, f.cert, nil, nil, nil); err != nil {
			t.Fatalf("absent certification should be normal: %v", err)
		}
		RegisterOrderManagementRoutes(f.router.Group("/ops"), f.orders, f.users, f.cert, nil, nil, nil, nil)
		f.exec(t, "RENAME TABLE certification_applications TO unavailable")
		if _, err := buildDesignerCenterPayload(1, f.users, nil, nil, f.cert, nil, nil, nil); err == nil {
			t.Error("designer detail hid query failure")
		}
		w := f.certGet("/ops/orders/1", "")
		if w.Code != 500 || strings.Contains(w.Body.String(), "can_withdraw") {
			t.Errorf("order detail returned stale eligibility: %d", w.Code)
		}
	})
}

func TestCertificationVerificationErrorsMySQL(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		err    error
	}{
		{"issuer rejected", 400, nil}, {"SDK unavailable", 503, errors.New("private-material")}, {"deadline", 503, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCertificationFixture(t, true)
			cfg := &config.Config{}
			cfg.VirtualPay.Enabled = true
			cfg.VirtualPay.CertDesignerFen = 245
			r := f.router.Group("/verify", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) })
			registerCertificationRoutes(r, cfg, f.virtualDeps(), func(ctx context.Context, app *model.CertificationApplication) (bool, string, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("missing provider timeout")
				}
				return false, "核验未通过", tc.err
			})
			w := f.post("/verify/certification/apply", certApplyBody)
			if w.Code != tc.status || strings.Contains(w.Body.String(), "private-material") {
				t.Errorf("unsafe SDK failure HTTP %d", w.Code)
			}
			f.check(t, "SELECT COUNT(*) FROM certification_applications", "0")
			f.check(t, "SELECT COUNT(*) FROM user_orders", "0")
		})
	}
}

func TestCertificationCannotBypassPaymentStateMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	if err := f.orders.UpdateStatus("cert-vp", "success"); err == nil {
		t.Error("status bypass reported success")
	}
	if err := f.orders.UpdateStatusByID(1, "success"); err == nil {
		t.Error("id bypass reported success")
	}
	if err := f.orders.CancelPendingByID(1, 1); err == nil {
		t.Error("cancelled an unsettled certification")
	}
	f.check(t, checkCertificationPayment, "pending:pending_payment:0")
}

func TestCertificationUnsignedOrderCompensationMySQL(t *testing.T) {
	f, _, _ := certQuoteFixture(t, 245, nil)
	if err := model.NewXPayMessageLogModel(f.db).InitTable(); err != nil {
		t.Fatal(err)
	}
	applied := certResult(t, f.post("/quote/certification/apply", certApplyBody), 200)
	no, ok := applied["order_no"].(string)
	if !ok {
		t.Fatal("missing order")
	}
	f.exec(t, "UPDATE user_orders SET created_at=NOW()-INTERVAL 12 MINUTE")
	candidates, err := f.orders.ListVirtualPayPendingForCompensation(2, 5)
	if err != nil || len(candidates) > 0 {
		t.Fatalf("unsigned quote sent for compensation %v %v", candidates, err)
	}
	body := fmt.Sprintf(`{"code":"fake","plan_type":"certification","application_id":1,"product_id":"cert_designer","order_no":%q,"amount_fen":245}`, no)
	ready := make(chan struct{})
	done := make(chan *httptest.ResponseRecorder, 8)
	for i := 0; i < 8; i++ {
		go func() { <-ready; done <- f.post("/quote/virtualpay/prepare", body) }()
	}
	close(ready)
	issued := 0
	for i := 0; i < 8; i++ {
		w := <-done
		if w.Code == 200 {
			issued++
		} else if w.Code != 409 {
			t.Errorf("unexpected prepare result %d", w.Code)
		}
	}
	if issued != 1 {
		t.Errorf("issued %d signatures for same order", issued)
	}
	candidates, err = f.orders.ListVirtualPayPendingForCompensation(2, 5)
	if err != nil || len(candidates) != 1 || candidates[0] != no {
		t.Fatalf("issued order missing from compensation %v %v", candidates, err)
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE settlement_version=0 AND openid='fixture' AND amount_fen=245", "1")
	f.exec(t, "UPDATE user_orders SET openid=NULL,xpay_env=NULL")
	certResult(t, f.post("/quote/virtualpay/prepare", body), 409)
	candidates, err = f.orders.ListVirtualPayPendingForCompensation(2, 5)
	if err != nil || len(candidates) != 1 || candidates[0] != no {
		t.Fatal("ambiguous historical order dropped from compensation")
	}
	meta, err := f.orders.GetVirtualPayOrderMeta(no)
	if err != nil {
		t.Fatal(err)
	}
	if state, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, f.virtualDeps(), meta, ""); err == nil || state != "REVIEW" {
		t.Errorf("missing payer: %s %v", state, err)
	}
	f.check(t, "SELECT status FROM user_orders", "payment_review")
	candidates, err = f.orders.ListVirtualPayPendingForCompensation(2, 5)
	if err != nil || len(candidates) != 0 {
		t.Errorf("ambiguous order blocks later compensation: %v %v", candidates, err)
	}
}

func TestCertificationVerifiedReceiptWithFailedIdentityMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	f.exec(t, "UPDATE certification_applications SET aliyun_passed=0")
	if err := f.settle(); !errors.Is(err, model.ErrCertificationPaymentReview) {
		t.Errorf("payment with invalid identity: %v", err)
	}
	f.check(t, checkCertificationPayment, "payment_review:pending_payment:0")
	f.check(t, checkEligibility, "0:-1")
}

func TestCertificationPublicAndVideoAccessMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	if err := model.NewTemplateModel(f.db).InitTable(); err != nil {
		t.Fatal(err)
	}
	studio := model.NewAIVideoStudioStore(f.db)
	if err := studio.InitTables(); err != nil {
		t.Fatal(err)
	}
	group := f.router.Group("/video", func(c *gin.Context) { c.Set("user_id", int64(1)) })
	RegisterAIVideoStudioRoutes(group, studio, nil, nil, f.users)
	f.seed(t, 1, "approved")
	f.exec(t, "UPDATE certification_applications SET aliyun_passed=0")
	for _, valid := range []bool{false, true} {
		if valid {
			f.seed(t, 2, "approved")
			f.seed(t, 3, "approved")
			f.exec(t, "UPDATE certification_applications SET aliyun_passed=0 WHERE id=3")
		}
		expected := 403
		if valid {
			expected = 200
		}
		w := f.certGet("/video/ai-video-studio/capabilities", "")
		if w.Code != expected {
			t.Errorf("video access verified=%t got %d want %d", valid, w.Code, expected)
		}
		page, err := f.users.DesignerPage(context.Background(), []int64{1})
		if err != nil || page[1] == nil {
			t.Fatalf("designer projection %v", err)
		}
		public := designerProfileFields(&page[1].User, nil, page[1].Certification)
		if (public["cert_status"] == "approved") != valid {
			t.Errorf("public badge verified=%t got %v", valid, public["cert_status"])
		}
		current, err := f.cert.GetLatestByUser(1)
		if err != nil {
			t.Fatal(err)
		}
		if (designerProfileFields(&page[1].User, nil, current)["cert_status"] == "approved") != valid {
			t.Errorf("designer page accepted invalid history verified=%t", valid)
		}
		var first int
		if err := f.db.QueryRow("SELECT u.id FROM users u ORDER BY " + publicDesignerOrderBy("comprehensive") + " LIMIT 1").Scan(&first); err != nil {
			t.Fatal(err)
		}
		if (first == 1) != valid {
			t.Errorf("directory gave wrong certification ranking verified=%t first=%d", valid, first)
		}
	}
	f.check(t, "SELECT COUNT(*) FROM certification_applications WHERE status='approved'", "3")
}

func TestCertificationUnboundPayerMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.exec(t, "UPDATE users SET openid=NULL WHERE id=1")
	if err := f.orders.CreateVirtualPayOrder(certificateOrderInput("unbound")); err == nil {
		t.Error("unbound account can charge a different payer")
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders", "0")
}

func TestCertificationConsentRequiredMySQL(t *testing.T) {
	for _, missing := range []string{"order", "price"} {
		t.Run(missing, func(t *testing.T) {
			f, _, _ := certQuoteFixture(t, 245, nil)
			apply := certResult(t, f.post("/quote/certification/apply", certApplyBody), 200)
			req := prepareRequest{PlanType: "certification", Code: "fake", ApplicationID: 1, ProductID: "cert_designer", AmountFen: 245, OrderNo: apply["order_no"].(string)}
			if missing == "order" {
				req.OrderNo = ""
			} else {
				req.AmountFen = 0
			}
			raw, _ := json.Marshal(req)
			w := f.post("/quote/virtualpay/prepare", string(raw))
			if w.Code != 409 || !strings.Contains(w.Body.String(), "刷新") || !strings.Contains(w.Body.String(), "consent_required") {
				t.Errorf("missing confirmation %s HTTP %d", missing, w.Code)
			}
			f.check(t, "SELECT COUNT(*) FROM user_orders WHERE openid IS NULL AND settlement_version=7", "1")
		})
	}
}

func TestCertificationLegacyJSAPIControlsMySQL(t *testing.T) {
	f, cfg, _ := certQuoteFixture(t, 245, func(d *VirtualPayDeps) {
		d.Code2Session = func(context.Context, string, string, string) (*function.WechatCode2SessionResponse, error) {
			return &function.WechatCode2SessionResponse{OpenID: "other"}, nil
		}
	})
	cfg.VirtualPay.Enabled = false
	certResult(t, f.post("/quote/certification/apply", certApplyBody), 503)
	f.check(t, "SELECT COUNT(*) FROM user_orders", "0")
	apply := certResult(t, f.post("/quote/certification/apply", strings.Replace(certApplyBody, "true", "false", 1)), 200)
	if apply["pay_channel"] != "wechatpay" || apply["amount_fen"] != float64(245) || apply["payment"] != nil {
		t.Errorf("JSAPI quote %v", apply)
	}
	f.check(t, "SELECT amount_fen FROM user_orders", "245")
	// The login code belongs to a different account. No provider call allowed.
	no := apply["order_no"].(string)
	body := fmt.Sprintf(`{"order_no":%q,"code":"fake","amount_fen":245}`, no)
	certResult(t, f.post("/quote/certification/continue-pay", body), 409)
	f.check(t, "SELECT COALESCE(openid,'') FROM user_orders", "")
}
