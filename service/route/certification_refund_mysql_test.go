package route

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"os"
	"service/component/wechatpay"
	"service/config"
	"strings"
	"testing"
	"time"

	"service/model"
)

func certificationRefundFixture(t *testing.T) (*certificationFixture, VirtualPayDeps) {
	t.Helper()
	f := newCertificationFixture(t, true)
	deps := f.virtualDeps()
	deps.SupportTicketModel = model.NewSupportTicketModel(f.db)
	for _, init := range []func() error{deps.SupportTicketModel.InitTable, func() error { _, err := f.db.Exec(certificationLegacyRefundSchema); return err }, model.NewUserMembershipModel(f.db).InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	f.seed(t, 1, "pending_payment")
	f.virtual(t, 1, "cert_designer")
	if err := f.settle(); err != nil {
		t.Fatal(err)
	}
	return f, deps
}

func certificationRefund() *xpayInnerFields {
	ok, env, fee := 0, 0, int64(245)
	return &xpayInnerFields{Event: "xpay_refund_notify", OutTradeNo: "cert-vp", OpenID: "fixture", Env: &env, RetCode: &ok, RefundFee: &fee, WxRefundID: "provider-refund"}
}

func TestCertificationRefundHoldMySQL(t *testing.T) {
	for _, state := range []string{"pending_review", "approved", "approved_with_another_approval"} {
		t.Run(state, func(t *testing.T) {
			f, deps := certificationRefundFixture(t)
			decision := "pending_review:0::0"
			canWithdraw := "0:-1"
			if state != "pending_review" {
				f.review(t, "approve", 200)
				f.exec(t, "UPDATE user_profiles SET designer_visible=0 WHERE user_id=1")
				decision = "approved:42:checked:1"
				canWithdraw = "0:0"
			}
			another := state == "approved_with_another_approval"
			if another {
				f.seed(t, 2, "approved")
				canWithdraw = "1:0"
			}
			for i := 0; i < 2; i++ {
				receipt := certificationRefund()
				if err := settleVerifiedRefundReceipt(context.Background(), deps, receipt); err != nil || !receipt.RefundProcessed {
					t.Fatalf("refund not acknowledged: %v", err)
				}
			}
			f.check(t, checkDecision, decision)
			f.check(t, checkEligibility, canWithdraw)
			f.check(t, "SELECT status FROM user_orders WHERE order_no='cert-vp'", "refunded")
			f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE type='certification' AND status='open' AND priority='high' AND source_id='cert-vp'", "1")
			f.check(t, "SELECT refund_review FROM certification_applications WHERE id=1", "1")
			f.review(t, "approve", 400)
			f.review(t, "reject", 400)
			f.check(t, checkDecision, decision)
			status := certResult(t, f.certGet("/mini/certification/status", ""), 200)
			if status["has_refund_review"] != true || status["refund_application_id"] != float64(1) || status["can_withdraw"] != another || (!another && status["status"] != "refund_review") || (another && (status["status"] != "approved" || status["application_id"] != float64(2))) {
				t.Errorf("incorrect refund projection %v", status)
			}
			held, count, err := f.cert.List("refund_review", "", 10, 0)
			if err != nil || count != 1 || len(held) != 1 || held[0].ID != 1 {
				t.Errorf("missing refund review: %d %v", count, err)
			}
			stats, err := f.cert.Stats()
			if err != nil || stats.PendingReview != 0 {
				t.Errorf("held order left in actionable queue: %+v %v", stats, err)
			}
			if err := f.settle(); err == nil {
				t.Error("payment replay reopened refund")
			}
		})
	}
}

func TestCertificationRefundAtomicMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	f.review(t, "approve", 200)
	for _, column := range []string{"UPDATE ON certification_applications", "UPDATE ON users", "UPDATE ON user_orders", "INSERT ON support_tickets"} {
		f.exec(t, "CREATE TRIGGER stop_refund BEFORE "+column+" FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='stop'")
		if err := settleVerifiedRefundReceipt(context.Background(), deps, certificationRefund()); err == nil {
			t.Errorf("refund reported success despite %s failure", column)
		}
		f.check(t, checkCertificationPayment, "success:approved:1")
		f.check(t, checkEligibility, "1:1")
		f.check(t, "SELECT COUNT(*) FROM support_tickets", "0")
		f.exec(t, "DROP TRIGGER stop_refund")
	}
	for _, set := range []func(*xpayInnerFields){func(r *xpayInnerFields) { r.OpenID = "other" }, func(r *xpayInnerFields) { *r.Env = 1 }, func(r *xpayInnerFields) { *r.RefundFee = 1 }, func(r *xpayInnerFields) { r.WxRefundID = "" }} {
		receipt := certificationRefund()
		set(receipt)
		if err := settleVerifiedRefundReceipt(context.Background(), deps, receipt); err == nil || receipt.RefundProcessed {
			t.Error("wrong refund receipt accepted")
		}
		f.check(t, checkCertificationPayment, "success:approved:1")
		f.check(t, checkEligibility, "1:1")
	}
	if err := settleVerifiedRefundReceipt(context.Background(), deps, certificationRefund()); err != nil {
		t.Fatal(err)
	}
	f.check(t, checkEligibility, "0:1")
}

func TestCertificationConcurrentRefundMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	start := make(chan struct{})
	results := make(chan error, 10)
	for i := 0; i < 5; i++ {
		go func() {
			<-start
			results <- settleVerifiedRefundReceipt(context.Background(), deps, certificationRefund())
		}()
		go func() { <-start; _, err := f.cert.SyncUserCanWithdraw(f.users, 1); results <- err }()
	}
	review := make(chan error, 1)
	go func() { <-start; review <- f.cert.UpdateReview(1, "approved", "checked", 42) }()
	close(start)
	for i := 0; i < 10; i++ {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if err := <-review; err == nil {
		f.check(t, checkDecision, "approved:42:checked:1")
	} else {
		var conflict model.CertificationConflict
		if !errors.As(err, &conflict) {
			t.Error(err)
		}
		f.check(t, checkDecision, "pending_review:0::0")
	}
	f.check(t, "SELECT can_withdraw FROM users WHERE id=1", "0")
	f.check(t, "SELECT status FROM user_orders WHERE order_no='cert-vp'", "refunded")
	f.check(t, "SELECT COUNT(*) FROM support_tickets", "1")
}

type afterEligibilityCheck struct {
	reader *strings.Reader
	onRead func()
}

func (b *afterEligibilityCheck) Read(p []byte) (int, error) {
	if b.onRead != nil {
		b.onRead()
		b.onRead = nil
	}
	return b.reader.Read(p)
}

func TestCertificationRefundBeforeWithdrawalMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	f.review(t, "approve", 200)
	records := model.NewStoneRecordModel(f.db)
	if err := records.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := model.NewUserRedisModel(f.db, nil).InitStonesColumn(); err != nil {
		t.Fatal(err)
	}
	f.exec(t, "UPDATE users SET stones=100 WHERE id=1")
	// Never reach the external transfer client, even if the eligibility check is broken.
	f.exec(t, "CREATE TRIGGER stop_transfer BEFORE INSERT ON user_orders FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='stop'")
	cfg := &config.Config{}
	cfg.WechatPay.Enabled = true
	cfg.WechatPay.WithdrawEnabled = true
	cfg.WechatPay.MchID = "merchant"
	cfg.Wechat.AppID = "app"
	cfg.WechatPay.TransferSceneId = "1000"
	cfg.WechatPay.WithdrawStoneToFen = 1
	if err := f.orders.InitWithdrawalTransfers(); err != nil {
		t.Fatal(err)
	}
	group := f.router.Group("/withdraw", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) })
	registerWithdrawalRoute(group, cfg, f.users, testWithdrawalProcessor(f, model.NewUserRedisModel(f.db, nil), records))
	cfg.VirtualPay.Enabled = true
	if w := f.post("/withdraw/wechatpay/withdraw", `{"amount_fen":10,"expected_stones":10,"request_id":"refund-test-request"}`); w.Code != 403 || !strings.Contains(w.Body.String(), "维护") {
		t.Fatal("maintenance gate lost")
	}
	cfg.VirtualPay.Enabled = false
	b := &afterEligibilityCheck{strings.NewReader(`{"amount_fen":10,"expected_stones":10,"request_id":"refund-test-request"}`), func() {
		if err := settleVerifiedRefundReceipt(context.Background(), deps, certificationRefund()); err != nil {
			t.Fatal(err)
		}
	}}
	request := httptest.NewRequest("POST", "/withdraw/wechatpay/withdraw", b)
	request.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, request)
	if b.onRead != nil || w.Code != 403 {
		t.Errorf("withdrawal after refund HTTP %d", w.Code)
	}
	f.check(t, "SELECT COUNT(*) FROM stone_records", "0")
	f.check(t, "SELECT CONCAT(stones,':',can_withdraw) FROM users WHERE id=1", "100:0")
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE type='withdraw'", "0")
	f.seed(t, 2, "approved")
	if w := f.post("/withdraw/wechatpay/withdraw", `{"amount_fen":10,"expected_stones":10,"request_id":"refund-test-request"}`); w.Code != 500 {
		t.Errorf("withdrawal should reach injected failure HTTP %d", w.Code)
	}
	f.check(t, "SELECT COUNT(*) FROM stone_records", "0")
	f.check(t, "SELECT CONCAT(stones,':',can_withdraw) FROM users WHERE id=1", "100:1")
	f.exec(t, "DROP TRIGGER stop_transfer")
	wallet := model.NewUserRedisModel(f.db, nil)
	reserve := func(openid string) error {
		w := testWithdrawal("localwithdraw", 10)
		w.OpenID = openid
		w.Stones = 10
		_, err := f.cert.ReserveWithdrawal(w, 1, 1, wallet, records, f.orders)
		return err
	}
	if err := reserve("another"); err == nil {
		t.Fatal("alternate receiver allowed")
	}
	f.exec(t, "CREATE TRIGGER stop_record BEFORE INSERT ON stone_records FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='stop'")
	if err := reserve("fixture"); err == nil {
		t.Fatal("missing withdrawal ledger")
	}
	f.check(t, "SELECT stones FROM users WHERE id=1", "100")
	f.exec(t, "DROP TRIGGER stop_record")
	if err := reserve("fixture"); err != nil {
		t.Fatal(err)
	}
	f.check(t, "SELECT stones FROM users WHERE id=1", "90")
	f.check(t, "SELECT COUNT(*) FROM stone_records WHERE remark='localwithdraw' AND amount=10", "1")
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE type='withdraw' AND amount=-10 AND amount_fen=10 AND status='pending'", "1")
	failed := testWithdrawal("localwithdraw", 10)
	failed.BillNo = "transfer"
	failed.State = "FAIL"
	if err := f.cert.ApplyWithdrawalReceipt(failed, wallet, records); !errors.Is(err, model.ErrWithdrawalReview) {
		t.Fatalf("wrong exchange ratio accepted: %v", err)
	}
	f.check(t, "SELECT stones FROM users WHERE id=1", "90")
	failed.Stones = 10 // This request froze the 1:1 conversion above.
	if err := f.cert.ApplyWithdrawalReceipt(failed, wallet, records); err != nil {
		t.Fatal(err)
	}
	if err := f.cert.ApplyWithdrawalReceipt(failed, wallet, records); err != nil {
		t.Fatal(err)
	}
	f.check(t, "SELECT stones FROM users WHERE id=1", "100")
	f.check(t, "SELECT COUNT(*) FROM stone_records WHERE remark='localwithdraw'", "2")
}

func TestCertificationRefundStartupMySQL(t *testing.T) {
	for _, manual := range []bool{false, true} {
		f, _ := certificationRefundFixture(t)
		f.review(t, "approve", 200)
		f.exec(t, "UPDATE user_orders SET status='refunded'")
		f.exec(t, "ALTER TABLE certification_applications DROP COLUMN refund_review")
		if manual {
			migration, err := os.ReadFile("../sql/certification_refund_review_up.sql")
			if err != nil {
				t.Fatal(err)
			}
			f.exec(t, string(migration))
		}
		if err := f.cert.InitTable(); err == nil {
			t.Fatal("unreviewed legacy refund was reactivated")
		}
		f.check(t, checkDecision, "approved:42:checked:1")
		if !manual {
			f.check(t, "SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='certification_applications' AND COLUMN_NAME='refund_review'", "0")
			migration, err := os.ReadFile("../sql/certification_refund_review_up.sql")
			if err != nil {
				t.Fatal(err)
			}
			f.exec(t, string(migration))
		}
		f.check(t, "SELECT refund_review FROM certification_applications", "0")
		f.exec(t, "UPDATE certification_applications SET refund_review=1")
		for i := 0; i < 2; i++ {
			if err := f.cert.InitTable(); err != nil {
				t.Fatal(err)
			}
		}
		f.check(t, checkDecision, "approved:42:checked:1")
		if allowed, err := f.cert.SyncUserCanWithdraw(f.users, 1); err != nil || allowed {
			t.Fatalf("invalid migration %v %v", allowed, err)
		}
		for _, record := range []string{"certification:999", "CERTIFICATION:1", "certification:1 ", "", "certification:x"} {
			f.exec(t, "UPDATE user_orders SET description=?", record)
			if err := f.cert.InitTable(); err == nil {
				t.Errorf("orphan refund not blocked %s", record)
			}
		}
		f.exec(t, "UPDATE user_orders SET description='certification:1',user_id=2")
		if err := f.cert.InitTable(); err == nil {
			t.Fatal("wrong refund owner not blocked")
		}
	}
}

func TestCertificationAdminFilterMySQL(t *testing.T) {
	f := newCertificationFixture(t, false)
	f.seed(t, 1, "pending_review")
	f.exec(t, `INSERT INTO certification_applications(user_id,type,aliyun_passed,status,created_at)
 WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM s WHERE n<101)
 SELECT 2,'designer',1,'pending_review',NOW()+INTERVAL n SECOND FROM s`)
	var response struct {
		Total int
		Data  []model.CertificationApplication
	}
	w := f.certGet("/admin/certification-applications?user_id=1&limit=1", "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Total != 1 || len(response.Data) != 1 || response.Data[0].ID != 1 {
		t.Errorf("customer record not selected before pagination: HTTP %d total=%d", w.Code, response.Total)
	}
	if w := f.certGet("/admin/certification-applications?user_id=0", ""); w.Code != 400 {
		t.Errorf("invalid id ignored HTTP %d", w.Code)
	}
	if w := f.post("/admin/certification-applications/1/review", `{"action":"reject","admin_remark":"   "}`); w.Code != 400 {
		t.Errorf("blank rejection accepted HTTP %d", w.Code)
	}
	f.check(t, checkDecision, "pending_review:0::0")
}

func TestCertificationWithdrawalProviderStates(t *testing.T) {
	if withdrawalOutcome("bill", nil, context.DeadlineExceeded) != "review" {
		t.Fatal("timeout released funds")
	}
	pkg := "local"
	for _, tc := range []struct{ state, expected string }{{"ACCEPTED", "accepted"}, {"PROCESSING", "accepted"}, {"WAIT_USER_CONFIRM", "accepted"}, {"TRANSFERING", "accepted"}, {"SUCCESS", "accepted"}, {"FAIL", "failed"}, {"CANCELLED", "failed"}, {"CANCELING", "review"}, {"", "review"}, {"UNKNOWN", "review"}} {
		resp := &wechatpay.TransferBillResponse{OutBillNo: "bill", TransferBillNo: "wx", State: tc.state, PackageInfo: &pkg}
		if got := withdrawalOutcome("bill", resp, nil); got != tc.expected {
			t.Errorf("%s outcome %s", tc.state, got)
		}
		if withdrawalOutcome("other", resp, nil) != "review" || withdrawalOutcome("bill", resp, context.DeadlineExceeded) != "review" {
			t.Fatal("unknown or mismatched response considered final")
		}
	}
}

func TestCertificationRefundFirstMySQL(t *testing.T) {
	for _, channel := range []string{"wechatpay", "virtualpay"} {
		for _, state := range []string{"pending", "failed", "cancelled", "payment_closed"} {
			t.Run(channel+"_"+state, func(t *testing.T) {
				f := newCertificationFixture(t, true)
				if err := model.NewSupportTicketModel(f.db).InitTable(); err != nil {
					t.Fatal(err)
				}
				f.seed(t, 1, "pending_payment")
				f.virtual(t, 1, "cert_designer")
				f.exec(t, "UPDATE user_orders SET status=?,pay_channel=? WHERE order_no='cert-vp'", state, channel)
				o, err := f.orders.GetByOrderNo("cert-vp")
				if err != nil {
					t.Fatal(err)
				}
				o.OpenID = "fixture"
				for i := 0; i < 2; i++ {
					if channel == "wechatpay" {
						err = f.cert.CompleteWechatRefund(o, 1, 245, 245, "fixture", "merchant-refund", "provider-refund")
					} else {
						err = settleVerifiedRefundReceipt(context.Background(), f.virtualDeps(), certificationRefund())
					}
					if err != nil {
						t.Fatal(err)
					}
					if err = f.cert.SettlePayment(o, 1, channel, 245); err == nil {
						t.Fatal("late payment accepted")
					}
					f.review(t, "approve", 400)
				}
				f.check(t, checkCertificationPayment, "refunded:pending_payment:0")
				f.check(t, "SELECT refund_review FROM certification_applications", "1")
				f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE source_id='cert-vp' AND status='open'", "1")
			})
		}
	}
	t.Run("competing_payment", func(t *testing.T) {
		f, deps := certificationRefundFixture(t)
		f.review(t, "approve", 200)
		f.exec(t, "INSERT INTO user_orders(user_id,order_no,type,status,description,pay_channel,openid,amount_fen) VALUES(1,'second','certification','success','certification:1','wechatpay','fixture',245)")
		if err := settleVerifiedRefundReceipt(context.Background(), deps, certificationRefund()); err == nil {
			t.Error("ambiguous refund silently revoked an independently paid qualification")
		}
		f.check(t, checkEligibility, "1:1")
		f.check(t, "SELECT refund_review FROM certification_applications", "0")
		f.check(t, "SELECT COUNT(*) FROM user_orders WHERE status='success'", "2")
	})
}

func TestCertificationRejectedRefundBlocksNewChargeMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	f.review(t, "reject", 200)
	if err := settleVerifiedRefundReceipt(context.Background(), deps, certificationRefund()); err != nil {
		t.Fatal(err)
	}
	next := &model.CertificationApplication{UserID: 1, Type: "designer", RealName: "fixture", IDCardNo: "test", Status: "pending_payment", AliyunPassed: true}
	if err := f.cert.CreateWithVirtualPaymentOrder(next, newCertificationQuote(1, "cert_designer", 245)); !errors.Is(err, model.ErrCertificationPaymentReview) {
		t.Errorf("new charge not blocked: %v", err)
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders", "1")
	f.check(t, checkDecision, "rejected:42:checked:1")
}

func TestCertificationDiscountedRefundMySQL(t *testing.T) {
	f, _ := certificationRefundFixture(t)
	f.review(t, "approve", 200)
	o, err := f.orders.GetByOrderNo("cert-vp")
	if err != nil {
		t.Fatal(err)
	}
	refund := func(expected, amount int64) error {
		return f.cert.CompleteDiscountedRefund(o, 1, expected, amount, "fixture", 0, "", "provider")
	}
	for _, fees := range [][2]int64{{245, 0}, {245, 246}, {245, 245}, {244, 200}} {
		if err := refund(fees[0], fees[1]); err == nil {
			t.Fatal("invalid amount accepted")
		}
	}
	f.check(t, checkEligibility, "1:1")
	if err := f.cert.CompleteRefund(o, 1, 200, "fixture", 0, "", "provider"); err == nil {
		t.Fatal("unverified discount accepted")
	}
	for i := 0; i < 2; i++ {
		if err := refund(245, 200); err != nil {
			t.Fatal(err)
		}
	}
	if err := refund(245, 199); err == nil {
		t.Fatal("changed amount accepted on replay")
	}
	f.check(t, checkEligibility, "0:1")
	f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE JSON_EXTRACT(source_payload,'$.order_fee_fen')=245 AND JSON_EXTRACT(source_payload,'$.refund_fee_fen')=200 AND JSON_EXTRACT(source_payload,'$.coupon_fee_fen')=45", "1")
	f.exec(t, "UPDATE support_tickets SET source_payload=JSON_SET(source_payload,'$.refund_fee_fen',199)")
	if err := f.cert.ResolveRefund(1, 42, "核对"); err == nil {
		t.Fatal("mismatched evidence accepted")
	}
	f.exec(t, "UPDATE support_tickets SET source_payload=JSON_SET(source_payload,'$.refund_fee_fen',200)")
	if err := f.cert.ResolveRefund(1, 42, "核对"); err != nil {
		t.Fatal(err)
	}
	f.check(t, checkDecision, "approved:42:checked:1")
	f.check(t, checkEligibility, "0:1")
	f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE status='closed'", "1")
}

// Mirror the isolated historical schema without enabling another refund entry point.
const certificationLegacyRefundSchema = `
		CREATE TABLE IF NOT EXISTS virtualpay_refund_attempts (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			order_id BIGINT UNSIGNED NOT NULL,
			order_no VARCHAR(64) NOT NULL,
			user_id BIGINT UNSIGNED NOT NULL,
			refund_id VARCHAR(64) NOT NULL,
			request_json MEDIUMBLOB NOT NULL,
			amount BIGINT UNSIGNED NOT NULL,
			previous_stones BIGINT UNSIGNED NOT NULL,
			remaining_stones BIGINT UNSIGNED NOT NULL,
			debit_record_id BIGINT UNSIGNED NOT NULL,
			status VARCHAR(16) NOT NULL,
			provider_refund_id VARCHAR(128) NOT NULL DEFAULT '',
			provider_order_id VARCHAR(128) NOT NULL DEFAULT '',
			failure_receipt MEDIUMBLOB NULL,
			release_reason VARCHAR(255) NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
			UNIQUE KEY uk_virtualpay_refund_id (refund_id),
			KEY idx_virtualpay_refund_order (order_id, id),
			KEY idx_virtualpay_refund_status (status, updated_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='虚拟支付退款本地资金尝试'
`

// A historical membership may still reference an unrelated order number.
// Reject the generic path before making any membership or order change.
func TestCertificationGenericRefundCannotRevokeMembershipMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	deps.UserMembershipModel = model.NewUserMembershipModel(f.db)
	if _, err := deps.UserMembershipModel.GrantPermanentDownloadMembership(1, "cert-vp", time.Now()); err != nil {
		t.Fatal(err)
	}
	order, err := deps.UserOrderModel.GetByOrderNo("cert-vp")
	if err != nil {
		t.Fatal(err)
	}
	if err := SettleVirtualPayRefundCompleted(t.Context(), deps, order, certificationRefund()); !errors.Is(err, model.ErrCertificationPaymentReview) {
		t.Errorf("generic refund accepted certification: %v", err)
	}
	f.check(t, "SELECT status FROM user_memberships WHERE source_order_no='cert-vp'", "active")
	f.check(t, "SELECT status FROM user_orders WHERE order_no='cert-vp'", "success")
	f.check(t, "SELECT refund_review FROM certification_applications WHERE id=1", "0")
	if err := settleVerifiedRefundReceipt(t.Context(), deps, certificationRefund()); err != nil {
		t.Fatal(err)
	}
	f.check(t, "SELECT status FROM user_memberships WHERE source_order_no='cert-vp'", "active")
	f.check(t, "SELECT status FROM user_orders WHERE order_no='cert-vp'", "refunded")
}
