package route

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments"

	"service/component/virtualpay"
	"service/config"
	"service/internal/testmysql"
	"service/model"
)

type certificationFixture struct {
	db       *sql.DB
	cert     *model.CertificationApplicationModel
	users    *model.UserModel
	profiles *model.UserProfileModel
	orders   *model.UserOrderModel
	router   *gin.Engine
}

func newCertificationFixture(t *testing.T, withOrders bool) *certificationFixture {
	t.Helper()
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	f := &certificationFixture{db: db, cert: model.NewCertificationApplicationModel(db), users: model.NewUserModel(db), profiles: model.NewUserProfileModel(db), orders: model.NewUserOrderModel(db), router: gin.New()}
	inits := []func() error{f.users.InitTable, f.profiles.InitTable, f.cert.InitTable}
	if withOrders {
		inits = append(inits, f.orders.InitTable)
	}
	for _, init := range inits {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	f.exec(t, "INSERT INTO users(id,username,password,openid) VALUES(1,'fixture','','fixture'),(2,'other','','other')")
	admin := f.router.Group("/admin", sessions.Sessions("test", cookie.NewStore([]byte("fixture-cookie-key-32-byte-local"))), func(c *gin.Context) { sessions.Default(c).Set("user_id", int64(42)) }, AuthRequired)
	RegisterCertificationManagementRoutes(admin, f.cert, f.users, f.profiles)
	mini := f.router.Group("/mini", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) })
	cfg := &config.Config{}
	cfg.WechatPay.Enabled = true
	cfg.WechatPay.WithdrawEnabled = true
	RegisterCertificationRoutes(mini, cfg, f.virtualDeps())
	RegisterWechatPayRoutes(mini, f.router.Group("/api"), cfg, f.orders, nil, nil, f.users, f.cert, nil, nil)
	return f
}

func (f *certificationFixture) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *certificationFixture) seed(t *testing.T, id int, status string) {
	t.Helper()
	f.exec(t, "INSERT INTO certification_applications(id,user_id,type,real_name,id_card_no,identity_type,aliyun_passed,status) VALUES(?,1,'designer','fixture','test','设计师',1,?)", id, status)
}

func (f *certificationFixture) check(t *testing.T, q string, want string) {
	t.Helper()
	var s string
	if err := f.db.QueryRow(q).Scan(&s); err != nil || s != want {
		t.Errorf("%s = %q (%v), want %q", q, s, err, want)
	}
}

func (f *certificationFixture) post(path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	f.router.ServeHTTP(w, r)
	return w
}

func (f *certificationFixture) review(t *testing.T, action string, status int) {
	t.Helper()
	w := f.post("/admin/certification-applications/1/review", fmt.Sprintf(`{"action":%q,"admin_remark":"checked"}`, action))
	if w.Code != status || strings.Contains(w.Body.String(), "injected") {
		t.Errorf("review %s returned %d %s; want %d", action, w.Code, w.Body.String(), status)
	}
}

const checkDecision = "SELECT CONCAT(status,':',reviewed_by,':',IFNULL(admin_remark,''),':',reviewed_at IS NOT NULL) FROM certification_applications WHERE id=1"
const checkEligibility = "SELECT CONCAT(can_withdraw,':',COALESCE((SELECT designer_visible FROM user_profiles WHERE user_id=1),-1)) FROM users WHERE id=1"

func TestCertificationReviewAtomicMySQL(t *testing.T) {
	for _, tc := range []struct {
		operation string
		profile   bool
	}{
		{"UPDATE ON certification_applications", false}, {"UPDATE ON users", false}, {"INSERT ON user_profiles", false}, {"UPDATE ON user_profiles", true},
	} {
		t.Run(tc.operation, func(t *testing.T) {
			f := newCertificationFixture(t, false)
			f.seed(t, 1, "pending_review")
			original := "0:-1"
			if tc.profile {
				f.exec(t, "INSERT INTO user_profiles(user_id,nickname,designer_visible) VALUES(1,'preserved',0)")
				original = "0:0"
			}
			f.exec(t, "CREATE TRIGGER stop_review BEFORE "+tc.operation+" FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
			f.review(t, "approve", 500)
			f.check(t, checkDecision, "pending_review:0::0")
			f.check(t, checkEligibility, original)
			f.exec(t, "DROP TRIGGER stop_review")
			f.review(t, "approve", 200)
			f.check(t, checkDecision, "approved:42:checked:1")
			f.check(t, checkEligibility, "1:1")
			if tc.profile {
				f.check(t, "SELECT nickname FROM user_profiles WHERE user_id=1", "preserved")
			} else {
				f.check(t, "SELECT device_bind_time IS NOT NULL FROM user_profiles WHERE user_id=1", "1")
			}
			f.review(t, "reject", 400)
			f.check(t, checkDecision, "approved:42:checked:1")
		})
	}
}

func TestCertificationConcurrentReviewMySQL(t *testing.T) {
	f := newCertificationFixture(t, false)
	for round := 1; round <= 8; round++ {
		f.exec(t, "DELETE FROM certification_applications")
		f.exec(t, "DELETE FROM user_profiles")
		f.exec(t, "UPDATE users SET can_withdraw=0 WHERE id=1")
		f.seed(t, 1, "pending_review")
		start := make(chan struct{})
		responses := make(chan int, 8)
		for i := 0; i < 8; i++ {
			action := []string{"approve", "reject"}[i%2]
			go func() {
				<-start
				responses <- f.post("/admin/certification-applications/1/review", fmt.Sprintf(`{"action":%q,"admin_remark":"checked"}`, action)).Code
			}()
		}
		close(start)
		success := 0
		for i := 0; i < 8; i++ {
			code := <-responses
			if code == http.StatusOK {
				success++
			} else if code != 400 {
				t.Errorf("unexpected HTTP %d", code)
			}
		}
		if success != 1 {
			t.Errorf("round %d accepted %d/8 concurrent reviews", round, success)
		}
		f.check(t, "SELECT IF(a.status='approved',can_withdraw=1 AND IFNULL(designer_visible,0)=1,a.status='rejected' AND can_withdraw=0 AND p.id IS NULL) FROM certification_applications a JOIN users u ON u.id=a.user_id LEFT JOIN user_profiles p ON p.user_id=u.id WHERE a.id=1", "1")
	}
}

func TestCertificationAccountAndTransitionMySQL(t *testing.T) {
	t.Run("pending cannot bypass payment", func(t *testing.T) {
		f := newCertificationFixture(t, false)
		f.seed(t, 1, "pending_payment")
		f.review(t, "approve", 400)
		if err := f.cert.UpdateReview(1, "approved", "direct", 42); err == nil {
			t.Error("model allowed approval without payment")
		}
		f.check(t, checkDecision, "pending_payment:0::0")
	})
	t.Run("missing user", func(t *testing.T) {
		f := newCertificationFixture(t, false)
		f.seed(t, 1, "pending_review")
		f.exec(t, "DELETE FROM users WHERE id=1")
		f.review(t, "approve", 500)
		f.check(t, checkDecision, "pending_review:0::0")
		f.check(t, "SELECT COUNT(*) FROM user_profiles", "0")
	})
	t.Run("reviewer identity is mandatory", func(t *testing.T) {
		f := newCertificationFixture(t, false)
		f.seed(t, 1, "pending_review")
		if err := f.cert.UpdateReview(1, "approved", "direct", 0); err == nil {
			t.Error("approved without reviewer")
		}
		f.check(t, checkDecision, "pending_review:0::0")
	})
	t.Run("conflicting subjects cannot be approved by direct write", func(t *testing.T) {
		f := newCertificationFixture(t, false)
		f.seed(t, 1, "pending_review")
		f.seed(t, 2, "pending_payment")
		f.exec(t, "UPDATE certification_applications SET type='enterprise',credit_code='entity' WHERE id=2")
		if err := f.cert.UpdateReview(1, "approved", "direct", 42); err == nil {
			t.Error("allowed conflicting subjects")
		}
		f.check(t, checkDecision, "pending_review:0::0")
	})
	t.Run("other approval survives rejection", func(t *testing.T) {
		f := newCertificationFixture(t, false)
		f.seed(t, 1, "pending_review")
		f.seed(t, 2, "approved")
		f.exec(t, "INSERT INTO user_profiles(user_id,designer_visible) VALUES(1,0)")
		f.review(t, "approve", 400)
		f.review(t, "reject", 200)
		f.check(t, checkDecision, "rejected:42:checked:1")
		f.check(t, checkEligibility, "1:0")
	})
	t.Run("late payment cannot undo review", func(t *testing.T) {
		for _, status := range []string{"approved", "rejected", "pending_review"} {
			f := newCertificationFixture(t, true)
			f.seed(t, 1, status)
			f.exec(t, "UPDATE certification_applications SET reviewed_by=42,admin_remark='preserved',reviewed_at=NOW() WHERE id=1")
			f.virtual(t, 1, "cert_designer")
			if err := f.settle(); err != nil {
				t.Error(err)
			}
			f.check(t, checkDecision, status+":42:preserved:1")
		}
	})
	t.Run("concurrent submissions recheck subject", func(t *testing.T) {
		f := newCertificationFixture(t, true)
		start := make(chan struct{})
		results := make(chan error, 8)
		for i := 0; i < 8; i++ {
			go func() {
				<-start
				results <- f.cert.CreateWithVirtualPaymentOrder(&model.CertificationApplication{UserID: 1, Type: "designer", Status: "pending_payment", RealName: "fixture", IDCardNo: "test", AliyunPassed: true}, newCertificationQuote(1, "cert_designer", 245))
			}()
		}
		close(start)
		accepted := 0
		for i := 0; i < 8; i++ {
			if <-results == nil {
				accepted++
			}
		}
		if accepted != 1 {
			t.Errorf("accepted %d/8 submissions", accepted)
		}
		f.check(t, "SELECT COUNT(*) FROM certification_applications", "1")
		f.check(t, "SELECT COUNT(*) FROM user_orders WHERE type='certification'", "1")
	})
	t.Run("withdraw and status fail closed", func(t *testing.T) {
		f := newCertificationFixture(t, false)
		f.exec(t, "UPDATE users SET can_withdraw=1 WHERE id=1")
		f.exec(t, "RENAME TABLE certification_applications TO unavailable")
		w := f.post("/mini/wechatpay/withdraw", "{}")
		if w.Code != 500 {
			t.Errorf("withdraw returned %d %s", w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		f.router.ServeHTTP(w, httptest.NewRequest("GET", "/mini/certification/status", nil))
		if w.Code != 500 {
			t.Errorf("status returned %d %s", w.Code, w.Body.String())
		}
	})
}

func (f *certificationFixture) wechat(t *testing.T, paid int64, want int) {
	t.Helper()
	f.wechatAs(t, paid, want, "fixture")
}

func (f *certificationFixture) wechatAs(t *testing.T, paid int64, want int, payer string) {
	t.Helper()
	cfg := &config.Config{}
	cfg.WechatPay.MchID = "fixture-merchant"
	cfg.Wechat.AppID = "fixture-app"
	number, state := "cert-wx", "SUCCESS"
	notice := &payments.Transaction{Appid: &cfg.Wechat.AppID, Mchid: &cfg.WechatPay.MchID, OutTradeNo: &number, TradeState: &state, Amount: &payments.TransactionAmount{Total: &paid}}
	if payer != "" {
		notice.Payer = &payments.TransactionPayer{Openid: &payer}
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/fixture", nil)
	handleVerifiedWechatPayment(c, cfg, notice, f.orders, f.cert)
	if w.Code != want {
		t.Errorf("wechat callback returned %d %s; want %d", w.Code, w.Body.String(), want)
	}
}

func (f *certificationFixture) virtual(t *testing.T, uid int64, product string) {
	t.Helper()
	// Seed historical, even inconsistent, orders independently of the
	// production reservation guard. Settlement must validate them again.
	f.exec(t, `INSERT INTO user_orders(user_id,order_no,type,order_category,status,pay_channel,pay_mode,product_id,amount_fen,description,openid,xpay_env)
        VALUES (?,'cert-vp','certification','certification','pending','virtualpay','short_series_goods',?,245,'certification:1','fixture',0)`, uid, product)
}

func (f *certificationFixture) virtualDeps() VirtualPayDeps {
	return VirtualPayDeps{
		UserOrderModel: f.orders, CertificationModel: f.cert,
		GetAccessToken: func(string, string) (string, error) { return "fixture", nil },
		QueryVirtualPayOrder: func(ctx context.Context, _ string, req virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return &virtualpay.QueryOrderResponse{OrderID: req.OutTradeNo, OpenID: req.OpenID, State: virtualpay.OrderStatePaid, Raw: []byte(`{"order":{"status":2,"order_fee":245,"paid_fee":200,"coupon_fee":45}}`)}, nil
		},
	}
}

func (f *certificationFixture) settle() error {
	meta, err := f.orders.GetVirtualPayOrderMeta("cert-vp")
	if err != nil {
		return err
	}
	_, err = advanceVirtualPayOrder(context.Background(), &config.Config{}, f.virtualDeps(), meta, "")
	return err
}

const checkCertificationPayment = "SELECT CONCAT(o.status,':',a.status,':',o.completed_at IS NOT NULL) FROM user_orders o CROSS JOIN certification_applications a WHERE a.id=1"

func TestCertificationPaymentAtomicMySQL(t *testing.T) {
	t.Run("legacy paid amount", func(t *testing.T) {
		f := newCertificationFixture(t, true)
		f.seed(t, 1, "pending_payment")
		if err := f.orders.Create(1, "cert-wx", "certification", 2, "pending", "认证", "certification:1"); err != nil {
			t.Fatal(err)
		}
		f.wechat(t, 199, 400)
		f.check(t, checkCertificationPayment, "pending:pending_payment:0")
	})
	t.Run("legacy rollback and retry", func(t *testing.T) {
		f := newCertificationFixture(t, true)
		f.seed(t, 1, "pending_payment")
		if err := f.orders.Create(1, "cert-wx", "certification", 2, "pending", "认证", "certification:1"); err != nil {
			t.Fatal(err)
		}
		f.exec(t, "CREATE TRIGGER stop_advance BEFORE UPDATE ON certification_applications FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
		f.wechat(t, 200, 500)
		f.check(t, checkCertificationPayment, "pending:pending_payment:0")
		f.exec(t, "DROP TRIGGER stop_advance")
		f.wechat(t, 200, 200)
		f.check(t, checkCertificationPayment, "success:pending_review:1")
		f.review(t, "approve", 200)
		f.wechat(t, 200, 200)
		f.check(t, checkCertificationPayment, "success:approved:1")
	})
	t.Run("virtual order failure and retry", func(t *testing.T) {
		f := newCertificationFixture(t, true)
		f.seed(t, 1, "pending_payment")
		f.virtual(t, 1, "cert_designer")
		f.exec(t, "CREATE TRIGGER stop_order BEFORE UPDATE ON user_orders FOR EACH ROW BEGIN IF NEW.status='success' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'; END IF; END")
		if err := f.settle(); err == nil {
			t.Error("ignored order failure")
		}
		f.check(t, checkCertificationPayment, "pending:pending_payment:0")
		f.exec(t, "DROP TRIGGER stop_order")
		if err := f.settle(); err != nil {
			t.Error(err)
		}
		f.check(t, checkCertificationPayment, "success:pending_review:1")
		f.review(t, "reject", 200)
		if err := f.settle(); err != nil {
			t.Error(err)
		}
		f.check(t, checkCertificationPayment, "success:rejected:1")
	})
	for _, tc := range []struct {
		uid     int64
		product string
	}{{2, "cert_designer"}, {1, "cert_enterprise"}} {
		t.Run("reject mismatch "+tc.product, func(t *testing.T) {
			f := newCertificationFixture(t, true)
			f.seed(t, 1, "pending_payment")
			f.virtual(t, tc.uid, tc.product)
			if err := f.settle(); err == nil {
				t.Error("mismatched order delivered")
			}
			f.check(t, checkCertificationPayment, "pending:pending_payment:0")
		})
	}
}

func TestCertificationPaymentEvidenceMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	cfg := &config.Config{}
	deps := f.virtualDeps()
	receipt := &xpayInnerFields{Event: "xpay_goods_deliver_notify", OutTradeNo: "cert-vp", OpenID: "fixture"}
	meta, err := f.orders.GetVirtualPayOrderMeta(receipt.OutTradeNo)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := dispatchXPayEvent(ctx, receipt, cfg, deps); !errors.Is(err, context.Canceled) {
		t.Errorf("lookup cancellation error=%v", err)
	}
	f.check(t, checkCertificationPayment, "pending:pending_payment:0")
	for _, result := range []*virtualpay.QueryOrderResponse{
		{State: virtualpay.OrderStatePaid, Raw: []byte(`{"order_fee":245,"paid_fee":1}`)},
		{State: virtualpay.OrderStatePaid, Raw: []byte(`{"state":"PAID"}`)},
		{State: virtualpay.OrderStatePaid, OpenID: "another", Raw: []byte(`{"order_fee":245,"paid_fee":245}`)},
		{State: virtualpay.OrderStatePaid, OrderID: "another", Raw: []byte(`{"order_fee":245,"paid_fee":245}`)},
	} {
		deps.QueryVirtualPayOrder = func(ctx context.Context, _ string, _ virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Error("order query has no deadline")
			}
			return result, nil
		}
		if _, err := advanceVirtualPayOrder(context.Background(), cfg, deps, meta, ""); err == nil {
			t.Error("invalid provider evidence allowed")
		}
		if err := dispatchXPayEvent(context.Background(), receipt, cfg, deps); err == nil {
			t.Error("push bypassed provider evidence")
		}
		f.check(t, checkCertificationPayment, "pending:pending_payment:0")
	}
	deps = f.virtualDeps()
	if err := dispatchXPayEvent(context.Background(), receipt, cfg, deps); err != nil {
		t.Error(err)
	}
	f.check(t, checkCertificationPayment, "success:pending_review:1")
	f.review(t, "approve", 200)
	if err := dispatchXPayEvent(context.Background(), receipt, cfg, deps); err != nil {
		t.Error(err)
	}
	f.check(t, checkCertificationPayment, "success:approved:1")
}

func TestCertificationWechatPayerMySQL(t *testing.T) {
	for _, tc := range []struct{ payer, account, order string }{
		{"another", "fixture", "fixture"}, {"", "fixture", "fixture"}, {"another", "fixture", ""}, {"fixture", "", ""},
	} {
		t.Run(tc.payer+"-"+tc.account+"-"+tc.order, func(t *testing.T) {
			f := newCertificationFixture(t, true)
			f.seed(t, 1, "pending_payment")
			f.exec(t, "UPDATE users SET openid=? WHERE id=1", tc.account)
			if err := f.orders.Create(1, "cert-wx", "certification", 2, "pending", "fixture", "certification:1"); err != nil {
				t.Fatal(err)
			}
			f.exec(t, "UPDATE user_orders SET openid=?", tc.order)
			f.wechatAs(t, 200, 500, tc.payer)
			f.check(t, checkCertificationPayment, "payment_review:pending_payment:0")
		})
	}
}
