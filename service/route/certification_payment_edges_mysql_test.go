package route

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/component/virtualpay"
	"service/config"
	"service/model"
)

func TestCertificationLegacyOrderMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	app := &model.CertificationApplication{UserID: 1, Type: "enterprise", Status: "pending_payment", AliyunPassed: true, CreditCode: "fixture"}
	f.exec(t, "CREATE TRIGGER stop_prepay BEFORE INSERT ON user_orders FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
	if err := f.cert.CreateWithPaymentOrder(app, f.orders, "cert-wx", "企业认证", 500); err == nil || app.ID != 0 {
		t.Fatal("partial legacy payment submission")
	}
	f.check(t, "SELECT COUNT(*) FROM certification_applications", "0")
	f.exec(t, "DROP TRIGGER stop_prepay")
	if err := f.cert.CreateWithPaymentOrder(app, f.orders, "cert-wx", "企业认证", 500); err != nil {
		t.Fatal(err)
	}
	f.check(t, "SELECT CONCAT(amount,':',description) FROM user_orders", fmt.Sprintf("5:certification:%d", app.ID))
	if err := f.cert.SetJSAPIPrepayStatus("cert-wx", 1, "failed"); err != nil {
		t.Fatal(err)
	}
	f.wechat(t, 500, 200)
	if err := f.cert.UpdateReview(app.ID, "approved", "verified", 42); err != nil {
		t.Fatal(err)
	}
	if err := f.cert.SetJSAPIPrepayStatus("cert-wx", 1, "pending"); err == nil {
		t.Error("prepay must fail after successful payment")
	}
	f.check(t, "SELECT status FROM user_orders", "success")
	f.check(t, checkEligibility, "1:1")
	f.wechat(t, 500, 200)
	f.check(t, "SELECT status FROM certification_applications", "approved")
}

func TestCertificationLegacyMismatchMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	for _, status := range []string{"success", "delivering", "refunded"} {
		f.exec(t, "UPDATE user_orders SET status=?", status)
		meta, err := f.orders.GetVirtualPayOrderMeta("cert-vp")
		if err != nil {
			t.Fatal(err)
		}
		deps := f.virtualDeps()
		// A local success with no verifiable provider order ID remains held.
		// Verified recovery has its own positive and conflict tests.
		deps.QueryVirtualPayOrder = func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStatePaid, Raw: []byte(`{"order":{"order_fee":245,"paid_fee":245}}`)}, nil
		}
		if _, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, ""); err == nil {
			t.Errorf("expected review of %s", status)
		}
		f.check(t, checkCertificationPayment, status+":pending_payment:0")
	}
	f.exec(t, "UPDATE user_orders SET status='pending'")
	f.seed(t, 2, "approved")
	f.exec(t, "INSERT INTO user_profiles(user_id,designer_visible) VALUES(1,0)")
	if err := model.NewSupportTicketModel(f.db).InitTable(); err != nil {
		t.Fatal(err)
	}
	f.exec(t, "CREATE TRIGGER no_ticket BEFORE INSERT ON support_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='stop'")
	if err := f.settle(); err == nil {
		t.Error("no ticket on verified payment with conflicting identity")
	}
	f.check(t, checkCertificationPayment, "pending:pending_payment:0")
	f.exec(t, "DROP TRIGGER no_ticket")
	if err := f.settle(); err != nil {
		t.Fatal(err)
	}
	f.check(t, checkCertificationPayment, "success:rejected:1")
	f.check(t, "SELECT reviewed_by=0 AND reviewed_at IS NOT NULL AND admin_remark LIKE '系统自动关闭%' FROM certification_applications WHERE id=1", "1")
	f.check(t, checkEligibility, "1:0")
	if err := f.settle(); err != nil {
		t.Fatal(err)
	}
	f.check(t, `SELECT COUNT(*) FROM support_tickets WHERE type='certification' AND source_type='payment_conflict' AND source_id='cert-vp' AND priority='high' AND status='open' AND JSON_EXTRACT(source_payload,'$.application_id')=1 AND JSON_EXTRACT(source_payload,'$.paid_fen')=245`, "1")
}

func TestCertificationConcurrentPaymentAndReviewMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	if err := f.settle(); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	done := make(chan error, 17)
	for i := 0; i < 8; i++ {
		go func() { <-start; done <- f.settle() }()
		go func() { <-start; _, err := f.cert.SyncUserCanWithdraw(f.users, 1); done <- err }()
	}
	go func() { <-start; done <- f.cert.UpdateReview(1, "approved", "checked", 42) }()
	close(start)
	for i := 0; i < 17; i++ {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	f.check(t, checkCertificationPayment, "success:approved:1")
	f.check(t, checkDecision, "approved:42:checked:1")
	f.check(t, checkEligibility, "1:1")
}

func TestCertificationPrepareMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.seed(t, 2, "pending_review")
	f.seed(t, 3, "pending_payment")
	f.exec(t, "UPDATE certification_applications SET user_id=2 WHERE id=3")
	cfg := &config.Config{}
	cfg.VirtualPay.Enabled = true
	cfg.VirtualPay.CertDesignerFen = 245
	cfg.VirtualPay.CertEnterpriseFen = 500
	r := gin.New()
	auth := r.Group("", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) })
	RegisterVirtualPayRoutes(auth, cfg, f.orders, f.virtualDeps())
	for _, tc := range []struct {
		id      int
		product string
	}{{1, "cert_enterprise"}, {2, "cert_designer"}, {3, "cert_designer"}, {4, "cert_designer"}} {
		body := fmt.Sprintf(`{"code":"fixture","plan_type":"certification","application_id":%d,"product_id":%q}`, tc.id, tc.product)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/virtualpay/prepare", strings.NewReader(body)))
		if w.Code != 400 || !strings.Contains(w.Body.String(), "认证申请与当前账号") {
			t.Fatalf("unexpected prepare response %d %s", w.Code, w.Body.String())
		}
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders", "0")
}

func TestCertificationEvidenceRejectsConflictingOrderMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	meta, err := f.orders.GetVirtualPayOrderMeta("cert-vp")
	if err != nil {
		t.Fatal(err)
	}
	deps := f.virtualDeps()
	ctx := context.Background()
	wrongEnv := 2
	deps.QueryVirtualPayOrder = func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
		return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStatePaid, EnvType: &wrongEnv, Raw: []byte(`{"order_fee":245,"paid_fee":245}`)}, nil
	}
	if _, err := advanceVirtualPayOrder(ctx, &config.Config{}, deps, meta, ""); err == nil {
		t.Error("wrong environment")
	}
	if err := applyVirtualPayOrderSuccess(deps, "cert-vp"); err == nil {
		t.Error("generic callback bypass")
	}
	f.exec(t, "UPDATE user_orders SET amount_fen=290")
	if _, err := advanceVirtualPayOrder(ctx, &config.Config{}, f.virtualDeps(), meta, ""); err == nil {
		t.Error("updated amount must not settle")
	}
	f.check(t, checkCertificationPayment, "pending:pending_payment:0")
}

func TestCertificationPaymentEvidence(t *testing.T) {
	meta := &model.VirtualPayOrderMeta{OrderNo: "certification-order", OpenID: "payer", AmountFen: 245}
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{`{"state":"PAID","order_fee":245,"paid_fee":245}`, true},
		{`{"order":{"status":2,"order_fee":245,"paid_fee":200,"coupon_fee":45}}`, true},
		{`{"order":{"status":2,"order_fee":245,"paid_fee":200,"coupon_fee":44}}`, false},
		{`{"order":{"status":2,"order_fee":240,"paid_fee":245}}`, false},
		{`{"state":"PAID","paid_fee":0}`, false},
		{`{"state":"PAID","paid_fee":245.8}`, false},
		{`{"state":"PAID","order_id":"other","paid_fee":245}`, false},
		{`{"state":"PAID","paid_fee":245,"order":{"status":2,"paid_fee":1}}`, false},
		{`{"state":"PAID","order_type":8,"paid_fee":245}`, false},
		{`{"state":"PAID"}`, false},
	} {
		resp := &virtualpay.QueryOrderResponse{State: virtualpay.OrderStatePaid, Raw: []byte(tc.raw)}
		if got := checkCertificationPaymentEvidence(meta, resp, 0) == nil; got != tc.ok {
			t.Errorf("accepted=%t for %s", got, tc.raw)
		}
	}
}

func TestCertificationManagementSnapshotMySQL(t *testing.T) {
	f := newCertificationFixture(t, false)
	f.seed(t, 1, "approved")
	f.seed(t, 2, "pending_review")
	f.exec(t, "INSERT INTO user_profiles(user_id,designer_visible) VALUES(1,0)")
	user, err := f.users.GetByID(1)
	if err != nil {
		t.Fatal(err)
	}
	app, err := designerCertification(f.cert, user)
	if err != nil || app == nil || app.ID != 1 {
		t.Fatalf("approved record not found: %v", err)
	}
	f.check(t, checkEligibility, "1:0")
	f.exec(t, "CREATE TRIGGER reject_mutation BEFORE UPDATE ON users FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='unexpected read mutation'")
	user.CanWithdraw = true
	app, err = designerCertification(f.cert, user)
	if err != nil || app == nil || app.ID != 1 {
		t.Fatalf("unexpected mutation: %v", err)
	}
	f.exec(t, "RENAME TABLE certification_applications TO unavailable")
	if _, err := designerCertification(f.cert, user); err == nil {
		t.Error("certification failure silently treated as rejection")
	}
	f.check(t, checkEligibility, "1:0")
	f.exec(t, "RENAME TABLE unavailable TO certification_applications")
	app, err = designerCertification(f.cert, user)
	if err != nil || app == nil || app.ID != 1 {
		t.Fatalf("read failed after recovery: %v", err)
	}
	f.check(t, checkEligibility, "1:0")
	f.check(t, checkDecision, "approved:0::0")
	f.check(t, "SELECT status FROM certification_applications WHERE id=2", "pending_review")
}

func certificateOrderInput(no string) *model.VirtualPayOrderInput {
	env := 0
	return &model.VirtualPayOrderInput{UserID: 1, OpenID: "fixture", Type: "certification", OrderCategory: "certification", OrderNo: no, Description: "certification:1", ProductID: "cert_designer", AmountFen: 245, PayMode: "short_series_goods", XPayEnv: &env, XPayAttach: "frozen"}
}

func TestCertificationPrepareReplayMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	start := make(chan struct{})
	done := make(chan string, 8)
	for i := 0; i < 8; i++ {
		in := certificateOrderInput(fmt.Sprintf("cert-vp-%d", i))
		go func() {
			<-start
			if err := f.orders.CreateVirtualPayOrder(in); err != nil {
				done <- "ERROR"
				return
			}
			done <- in.OrderNo
		}()
	}
	close(start)
	first := <-done
	if first == "ERROR" {
		t.Error("first prepare failed")
	}
	for i := 0; i < 7; i++ {
		if no := <-done; no != first {
			t.Errorf("prepared %s and %s", first, no)
		}
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders", "1")
	next := certificateOrderInput("ack-lost")
	next.AmountFen = 325
	next.XPayAttach = "changed"
	if err := f.orders.CreateVirtualPayOrder(next); err != nil || next.OrderNo != first || next.AmountFen != 245 || next.XPayAttach != "frozen" {
		t.Errorf("replay failed to use the frozen order: %v", err)
	}
	next.OpenID = "other"
	next.OrderNo = "mismatch"
	if err := f.orders.CreateVirtualPayOrder(next); err == nil {
		t.Error("different payer accepted")
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders", "1")
}

func TestCertificationPaymentChannelConflictMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	if err := f.orders.Create(1, "cert-wx", "certification", 2, "pending", "认证", "certification:1"); err != nil {
		t.Fatal(err)
	}
	if err := f.orders.CreateVirtualPayOrder(certificateOrderInput("cert-vp")); err == nil {
		t.Error("created virtual payment alongside JSAPI")
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders", "1")
}

func TestCertificationDuplicatePaidOrdersMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	if err := f.orders.Create(1, "cert-wx", "certification", 2, "pending", "认证", "certification:1"); err != nil {
		t.Fatal(err)
	}
	if err := f.settle(); err != nil {
		t.Fatal(err)
	}
	f.review(t, "approve", 200)
	for i := 0; i < 2; i++ {
		f.wechat(t, 200, 500)
	}
	f.check(t, "SELECT GROUP_CONCAT(status ORDER BY id) FROM user_orders", "success,payment_review")
	f.check(t, checkDecision, "approved:42:checked:1")
	f.check(t, checkEligibility, "1:1")
	if err := f.settle(); err != nil {
		t.Error(err)
	}
	order, err := f.orders.GetByOrderNo("cert-wx")
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"failed", "pending", "success"} {
		_ = f.orders.UpdateStatus(order.OrderNo, status)
		_ = f.orders.UpdateStatusByID(order.ID, status)
	}
	_ = f.cert.SetJSAPIPrepayStatus(order.OrderNo, 1, "pending")
	f.check(t, "SELECT status FROM user_orders WHERE order_no='cert-wx'", "payment_review")
	if err := f.orders.CreateVirtualPayOrder(certificateOrderInput("more")); err == nil {
		t.Error("additional order created after review")
	}
}

func TestCertificationLateVirtualReceiptMySQL(t *testing.T) {
	for _, status := range []string{"failed", "cancelled", "pending"} {
		t.Run(status, func(t *testing.T) {
			f := newCertificationFixture(t, true)
			f.seed(t, 1, "pending_payment")
			f.virtual(t, 1, "cert_designer")
			f.exec(t, "UPDATE user_orders SET status=? WHERE order_no='cert-vp'", status)
			if err := f.orders.Create(1, "cert-wx", "certification", 2, "pending", "认证", "certification:1"); err != nil {
				t.Fatal(err)
			}
			f.wechat(t, 200, 200)
			f.review(t, "approve", 200)
			if err := f.settle(); err == nil {
				t.Error("duplicate charge not held for review")
			}
			f.check(t, "SELECT GROUP_CONCAT(status ORDER BY id) FROM user_orders", "payment_review,success")
			f.check(t, checkDecision, "approved:42:checked:1")
			f.check(t, checkEligibility, "1:1")
			if _, err := f.orders.MarkVirtualPayProviderTerminal("cert-vp"); err != nil {
				t.Fatal(err)
			}
			if _, err := f.orders.MarkVirtualPayUnpaidExpired("cert-vp", 0); err != nil {
				t.Fatal(err)
			}
			if _, err := f.orders.ClaimVirtualPayPendingOrder("cert-vp"); err != nil {
				t.Fatal(err)
			}
			if err := f.orders.ReleasePendingOrder("cert-vp"); err != nil {
				t.Fatal(err)
			}
			cfg := &config.Config{}
			cfg.VirtualPay.Enabled = true
			r := gin.New()
			RegisterVirtualPayRoutes(r.Group("", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) }), cfg, f.orders, f.virtualDeps())
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("POST", "/virtualpay/confirm", strings.NewReader(`{"order_no":"cert-vp"}`)))
			if w.Code != 409 || !strings.Contains(w.Body.String(), `"state":"REVIEW"`) {
				t.Errorf("unexpected confirmation %d %s", w.Code, w.Body.String())
			}
			f.check(t, "SELECT GROUP_CONCAT(status ORDER BY id) FROM user_orders", "payment_review,success")
			f.wechat(t, 200, 200)
		})
	}
}

func TestCertificationConcurrentPaidOrdersMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	if err := f.orders.Create(1, "cert-wx", "certification", 2, "pending", "认证", "certification:1"); err != nil {
		t.Fatal(err)
	}
	legacy, err := f.orders.GetByOrderNo("cert-wx")
	if err != nil {
		t.Fatal(err)
	}
	legacy.OpenID = "fixture" // payer from verified JSAPI notification
	other, err := f.orders.GetByOrderNo("cert-vp")
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() { <-start; results <- f.cert.SettlePayment(legacy, 1, "wechatpay", 200) }()
	go func() { <-start; results <- f.cert.SettlePayment(other, 1, "virtualpay", 245) }()
	close(start)
	ok, held := 0, 0
	for i := 0; i < 2; i++ {
		switch err := <-results; err {
		case nil:
			ok++
		case model.ErrCertificationPaymentReview:
			held++
		default:
			t.Error(err)
		}
	}
	if ok != 1 || held != 1 {
		t.Fatalf("success=%d held=%d", ok, held)
	}
	f.check(t, "SELECT GROUP_CONCAT(status ORDER BY status) FROM user_orders", "payment_review,success")
	f.check(t, checkDecision, "pending_review:0::0")
}
