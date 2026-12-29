package route

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"service/component/virtualpay"
	"service/config"
	"service/internal/testmysql"
	"service/model"
	"service/officialaccount"
)

func setupPaymentRouteTables(t *testing.T, db *sql.DB) {
	t.Helper()
	testmysql.InstallRechargeMembershipSnapshots(t, db)
	statements := []string{
		`CREATE TABLE users (id BIGINT UNSIGNED PRIMARY KEY, stones BIGINT UNSIGNED NOT NULL) ENGINE=InnoDB`,
		`CREATE TABLE user_orders (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, user_id BIGINT UNSIGNED NOT NULL,
			designer_user_id BIGINT UNSIGNED NOT NULL DEFAULT 0, template_id BIGINT UNSIGNED NULL,
			order_no VARCHAR(64) NOT NULL UNIQUE, type VARCHAR(32) NOT NULL,
			order_category VARCHAR(32) NOT NULL DEFAULT '', amount BIGINT NOT NULL, status VARCHAR(32) NOT NULL,
			review_status VARCHAR(32) NOT NULL DEFAULT 'not_applicable', title VARCHAR(255) NOT NULL DEFAULT '',
			description VARCHAR(512) NOT NULL DEFAULT '', pay_channel VARCHAR(16) NOT NULL,
			pay_mode VARCHAR(32) NULL, product_id VARCHAR(64) NULL, amount_fen BIGINT NULL,
			deliver_reported TINYINT(1) NOT NULL DEFAULT 0, deliver_report_attempts INT NOT NULL DEFAULT 0,
			openid VARCHAR(64) NULL, xpay_env TINYINT UNSIGNED NULL, settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0,
			completed_at DATETIME NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
		`CREATE TABLE stone_records (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, user_id BIGINT UNSIGNED NOT NULL,
			type VARCHAR(32) NOT NULL, amount BIGINT UNSIGNED NOT NULL, scene_desc VARCHAR(255) NOT NULL DEFAULT '',
			remark VARCHAR(255) NOT NULL DEFAULT '', template_id BIGINT UNSIGNED NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
		`CREATE TABLE membership_plans (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, plan_code VARCHAR(64) NOT NULL,
			title VARCHAR(128) NOT NULL DEFAULT '', recharge_amount_fen BIGINT NOT NULL,
			duration_days INT NOT NULL, template_download_enabled TINYINT(1) NOT NULL DEFAULT 1,
			is_enabled TINYINT(1) NOT NULL DEFAULT 1, sort_order INT NOT NULL DEFAULT 0
		) ENGINE=InnoDB`,
		`CREATE TABLE user_memberships (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, user_id BIGINT UNSIGNED NOT NULL UNIQUE,
			plan_id BIGINT UNSIGNED NOT NULL DEFAULT 0, plan_code VARCHAR(64) NOT NULL DEFAULT '',
			plan_title VARCHAR(128) NOT NULL DEFAULT '', source_order_no VARCHAR(64) NOT NULL DEFAULT '',
			status VARCHAR(32) NOT NULL DEFAULT 'inactive', template_download_enabled TINYINT(1) NOT NULL DEFAULT 1,
			started_at DATETIME NOT NULL, granted_at DATETIME NOT NULL, expired_at DATETIME NOT NULL,
			prev_expired_at DATETIME NULL,created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
		`INSERT INTO users(id,stones) VALUES(41,10)`,
	}
	if err := model.NewXPayMessageLogModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("fixture statement failed: %v", err)
		}
	}
}

func insertVirtualRecharge(t *testing.T, db *sql.DB, orderNo string, createdAt time.Time) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO user_orders
		(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,amount_fen,openid,settlement_version,created_at)
		VALUES(41,?,'recharge','recharge',100,'pending','virtualpay','short_series_goods',1000,'openid-41',5,?)`, orderNo, createdAt)
	if err != nil {
		t.Fatal(err)
	}
}

func paidVirtualPayDeps(orderModel *model.UserOrderModel) VirtualPayDeps {
	return VirtualPayDeps{
		UserOrderModel: orderModel,
		GetAccessToken: func(string, string) (string, error) { return "test-token", nil },
		QueryVirtualPayOrder: func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStatePaid}, nil
		},
	}
}

func TestAdvanceVirtualPayPaidRetriesAfterMembershipFailure(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "vp-retry", time.Now())
	if _, err := db.Exec(`CREATE TRIGGER reject_membership BEFORE INSERT ON user_memberships FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='reject membership'`); err != nil {
		t.Fatal(err)
	}
	orderModel := model.NewUserOrderModel(db)
	deps := paidVirtualPayDeps(orderModel)
	meta, err := orderModel.GetVirtualPayOrderMeta("vp-retry")
	if err != nil {
		t.Fatal(err)
	}

	state, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, "")
	if err == nil || state != string(virtualpay.OrderStatePaid) {
		t.Fatalf("expected paid settlement failure, state=%q err=%v", state, err)
	}
	var stones, ledgers int64
	var status string
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE remark='vp-retry'`).Scan(&ledgers)
	_ = db.QueryRow(`SELECT status FROM user_orders WHERE order_no='vp-retry'`).Scan(&status)
	if stones != 10 || ledgers != 0 || status != "pending" {
		t.Fatalf("failed adapter attempt was not rolled back: stones=%d ledgers=%d status=%q", stones, ledgers, status)
	}
	if _, err := db.Exec(`DROP TRIGGER reject_membership`); err != nil {
		t.Fatal(err)
	}
	state, err = advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, "")
	if err != nil || state != string(virtualpay.OrderStatePaid) {
		t.Fatalf("retry did not settle: state=%q err=%v", state, err)
	}
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE remark='vp-retry'`).Scan(&ledgers)
	if stones != 110 || ledgers != 1 {
		t.Fatalf("retry did not settle exactly once: stones=%d ledgers=%d", stones, ledgers)
	}
}

func TestCompensatorQueriesPaidOrderBeforeAgeBasedExpiry(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "vp-stale-paid", time.Now().Add(-45*time.Minute))
	if _, err := db.Exec(`UPDATE user_orders SET created_at=DATE_SUB(NOW(), INTERVAL 45 MINUTE) WHERE order_no='vp-stale-paid'`); err != nil {
		t.Fatal(err)
	}
	orderModel := model.NewUserOrderModel(db)
	stale, err := orderModel.ListVirtualPayPendingForCompensation(virtualpayCompensateStaleMinutes, 10)
	if err != nil || len(stale) != 1 || stale[0] != "vp-stale-paid" {
		t.Fatalf("stale order not selected for provider query: orders=%v err=%v", stale, err)
	}
	vc := NewVirtualPayCompensator(&config.Config{VirtualPay: config.VirtualPayConfig{Enabled: true}}, paidVirtualPayDeps(orderModel))
	vc.tick()

	var stones int64
	var status string
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT status FROM user_orders WHERE order_no='vp-stale-paid'`).Scan(&status)
	if stones != 110 || status != "success" {
		t.Fatalf("stale paid order was expired instead of settled: stones=%d status=%q", stones, status)
	}
}

func TestCompensatorPersistsHistoricalDeliveringForManualReview(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "vp-old-delivering", time.Now())
	if _, err := db.Exec(`UPDATE user_orders SET status='delivering', settlement_version=0, created_at=DATE_SUB(NOW(),INTERVAL 45 MINUTE) WHERE order_no='vp-old-delivering'`); err != nil {
		t.Fatal(err)
	}
	orderModel := model.NewUserOrderModel(db)
	vc := NewVirtualPayCompensator(&config.Config{VirtualPay: config.VirtualPayConfig{Enabled: true}}, paidVirtualPayDeps(orderModel))
	vc.tick()
	var status string
	var version int
	if err := db.QueryRow(`SELECT status,settlement_version FROM user_orders WHERE order_no='vp-old-delivering'`).Scan(&status, &version); err != nil {
		t.Fatal(err)
	}
	if status != "delivering" || version != model.RechargeSettlementVersionManualReview {
		t.Fatalf("historical delivering not held for review: status=%q version=%d", status, version)
	}
}

func TestProviderClosedCannotOverwriteConcurrentSuccessfulSettlement(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "vp-close-race", time.Now())
	orderModel := model.NewUserOrderModel(db)
	staleMeta, err := orderModel.GetVirtualPayOrderMeta("vp-close-race")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE user_orders SET status='success', settlement_version=1 WHERE order_no='vp-close-race'`); err != nil {
		t.Fatal(err)
	}
	deps := VirtualPayDeps{
		UserOrderModel: orderModel,
		GetAccessToken: func(string, string) (string, error) { return "test-token", nil },
		QueryVirtualPayOrder: func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStateClosed}, nil
		},
	}
	if _, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, staleMeta, ""); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM user_orders WHERE order_no='vp-close-race'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "success" {
		t.Fatalf("late CLOSED overwrote successful settlement: %q", status)
	}
}

func TestNotPayPreservesHistoricalSourceAndLatePaidPushRequiresReview(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	if _, err := db.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,amount_fen,openid,created_at) VALUES(41,'vp-old-failed','recharge','recharge',100,'failed','virtualpay','short_series_goods',1000,'openid-41',DATE_SUB(NOW(),INTERVAL 45 MINUTE))`); err != nil {
		t.Fatal(err)
	}
	orderModel := model.NewUserOrderModel(db)
	meta, err := orderModel.GetVirtualPayOrderMeta("vp-old-failed")
	if err != nil {
		t.Fatal(err)
	}
	deps := VirtualPayDeps{
		UserOrderModel: orderModel,
		GetAccessToken: func(string, string) (string, error) { return "test-token", nil },
		QueryVirtualPayOrder: func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStateNotPay}, nil
		},
	}
	if _, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, ""); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := db.QueryRow(`SELECT settlement_version FROM user_orders WHERE order_no='vp-old-failed'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 3 {
		t.Fatalf("provider-confirmed NOTPAY was not audited: version=%d", version)
	}
	deps.QueryVirtualPayOrder = paidVirtualPayDeps(orderModel).QueryVirtualPayOrder
	if err := dispatchXPayEvent(context.Background(), &xpayInnerFields{Event: "xpay_goods_deliver_notify", OutTradeNo: "vp-old-failed", OpenID: "openid-41"}, &config.Config{}, deps); err == nil {
		t.Fatal("historical late paid push must require review")
	}
	var stones int64
	var status string
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT status FROM user_orders WHERE order_no='vp-old-failed'`).Scan(&status)
	if stones != 10 || status != "failed" {
		t.Fatalf("historical late paid push changed money or status: stones=%d status=%q", stones, status)
	}
}

func TestNotPayPreservesAtomicSourceForLateSignedPush(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "vp-new-notpay", time.Now())
	if _, err := db.Exec(`UPDATE user_orders SET created_at=DATE_SUB(NOW(),INTERVAL 45 MINUTE) WHERE order_no='vp-new-notpay'`); err != nil {
		t.Fatal(err)
	}
	orderModel := model.NewUserOrderModel(db)
	meta, err := orderModel.GetVirtualPayOrderMeta("vp-new-notpay")
	if err != nil {
		t.Fatal(err)
	}
	deps := VirtualPayDeps{
		UserOrderModel: orderModel,
		GetAccessToken: func(string, string) (string, error) { return "test-token", nil },
		QueryVirtualPayOrder: func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStateNotPay}, nil
		},
	}
	if _, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, ""); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := db.QueryRow(`SELECT settlement_version FROM user_orders WHERE order_no='vp-new-notpay'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != model.RechargeSettlementVersionAtomicTerminal {
		t.Fatalf("atomic source marker lost after NOTPAY: %d", version)
	}
	deps.QueryVirtualPayOrder = paidVirtualPayDeps(orderModel).QueryVirtualPayOrder
	if err := dispatchXPayEvent(context.Background(), &xpayInnerFields{Event: "xpay_goods_deliver_notify", OutTradeNo: "vp-new-notpay", OpenID: "openid-41"}, &config.Config{}, deps); err != nil {
		t.Fatal(err)
	}
	var stones int64
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	if stones != 110 {
		t.Fatalf("late signed push did not recover source-marked order: %d", stones)
	}
}

func TestSignedLegacyAdapterSettlesFailedOrderExactlyOnce(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	if _, err := db.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,amount_fen,settlement_version) VALUES(41,'legacy-adapter','recharge','recharge',100,'failed','wechatpay',1000,5)`); err != nil {
		t.Fatal(err)
	}
	orderModel := model.NewUserOrderModel(db)
	for i := 0; i < 2; i++ {
		if _, err := settleLegacyWechatRecharge(orderModel, "legacy-adapter", 1000, time.Now()); err != nil {
			t.Fatalf("legacy adapter attempt %d: %v", i+1, err)
		}
	}
	var stones, ledgers int64
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE remark='legacy-adapter'`).Scan(&ledgers)
	if stones != 110 || ledgers != 1 {
		t.Fatalf("legacy adapter was not idempotent: stones=%d ledgers=%d", stones, ledgers)
	}
}

func TestCoinPayPushRecoversCleanFailedRecharge(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	if _, err := db.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,amount_fen,openid,settlement_version) VALUES(41,'push-retry','recharge','recharge',100,'failed','virtualpay','short_series_coin',1000,'openid-41',6)`); err != nil {
		t.Fatal(err)
	}
	deps := paidVirtualPayDeps(model.NewUserOrderModel(db))
	if err := dispatchXPayEvent(context.Background(), testCoinReceipt("push-retry", 100, 0), &config.Config{}, deps); err != nil {
		t.Fatal(err)
	}
	if err := dispatchXPayEvent(context.Background(), testCoinReceipt("push-retry", 100, 0), &config.Config{}, deps); err != nil {
		t.Fatal(err)
	}
	var stones, ledgers int64
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE remark='push-retry'`).Scan(&ledgers)
	if stones != 110 || ledgers != 1 {
		t.Fatalf("coin push retry was not idempotent: stones=%d ledgers=%d", stones, ledgers)
	}
}

func TestAdvanceVirtualPayRejectsExplicitAmountMismatchAndPushCannotBypass(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "vp-amount-mismatch", time.Now())
	if _, err := db.Exec(`UPDATE user_orders SET settlement_version=5 WHERE order_no='vp-amount-mismatch'`); err != nil {
		t.Fatal(err)
	}
	orderModel := model.NewUserOrderModel(db)
	meta, err := orderModel.GetVirtualPayOrderMeta("vp-amount-mismatch")
	if err != nil {
		t.Fatal(err)
	}
	deps := VirtualPayDeps{
		UserOrderModel: orderModel,
		GetAccessToken: func(string, string) (string, error) { return "test-token", nil },
		QueryVirtualPayOrder: func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStatePaid, Raw: []byte(`{"state":"PAID","order_fee":900,"paid_fee":900}`)}, nil
		},
	}
	if _, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, ""); err == nil {
		t.Fatal("explicit amount mismatch must block fulfillment")
	}
	if err := dispatchXPayEvent(context.Background(), &xpayInnerFields{Event: "xpay_goods_deliver_notify", OutTradeNo: "vp-amount-mismatch", OpenID: "openid-41"}, &config.Config{}, deps); err == nil {
		t.Fatal("signed push must not bypass persisted amount anomaly")
	}
	var stones int64
	var version int
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT settlement_version FROM user_orders WHERE order_no='vp-amount-mismatch'`).Scan(&version)
	if stones != 10 || version != 4 {
		t.Fatalf("amount mismatch was not held for review: stones=%d version=%d", stones, version)
	}
}

func TestAdvanceVirtualPayAcceptsDocumentedCouponArithmetic(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "vp-coupon", time.Now())
	if _, err := db.Exec(`UPDATE user_orders SET settlement_version=5 WHERE order_no='vp-coupon'`); err != nil {
		t.Fatal(err)
	}
	orderModel := model.NewUserOrderModel(db)
	meta, err := orderModel.GetVirtualPayOrderMeta("vp-coupon")
	if err != nil {
		t.Fatal(err)
	}
	deps := VirtualPayDeps{
		UserOrderModel: orderModel,
		GetAccessToken: func(string, string) (string, error) { return "test-token", nil },
		QueryVirtualPayOrder: func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStatePaid, Raw: []byte(`{"state":"PAID","order":{"order_type":0,"order_fee":1000,"coupon_fee":100,"paid_fee":900}}`)}, nil
		},
	}
	if _, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, ""); err != nil {
		t.Fatal(err)
	}
	var stones int64
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	if stones != 110 {
		t.Fatalf("valid discounted payment not fulfilled: %d", stones)
	}
}

func TestAdvanceVirtualPaySuccessWithReviewMarkerDoesNotReturnPaid(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "vp-review-success", time.Now())
	if _, err := db.Exec(`UPDATE user_orders SET status='success', settlement_version=4 WHERE order_no='vp-review-success'`); err != nil {
		t.Fatal(err)
	}
	orderModel := model.NewUserOrderModel(db)
	meta, err := orderModel.GetVirtualPayOrderMeta("vp-review-success")
	if err != nil {
		t.Fatal(err)
	}
	if state, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, VirtualPayDeps{UserOrderModel: orderModel}, meta, ""); err == nil || state == string(virtualpay.OrderStatePaid) {
		t.Fatalf("review-marked success reported as paid: state=%q err=%v", state, err)
	}
}

func TestIncompleteMismatchRemainsVisibleWithoutCreditingWallet(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "partial-fee-report", time.Now())
	orders := model.NewUserOrderModel(db)
	deps := paidVirtualPayDeps(orders)
	deps.WechatOrderEvidenceModel = model.NewWechatOrderEvidenceModel(db)
	deps.SupportTicketModel = model.NewSupportTicketModel(db)
	if err := deps.WechatOrderEvidenceModel.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := deps.SupportTicketModel.InitTable(); err != nil {
		t.Fatal(err)
	}
	deps.QueryVirtualPayOrder = func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
		return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStatePaid, Raw: []byte(`{"state":"PAID","order":{"order_fee":1100}}`)}, nil
	}
	meta, err := orders.GetVirtualPayOrderMeta("partial-fee-report")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, ""); err == nil {
		t.Fatal("mismatching order total should require review")
	}
	var wallet, review, tickets int
	if err := db.QueryRow("SELECT stones,(SELECT settlement_version FROM user_orders WHERE order_no=?),(SELECT COUNT(*) FROM support_tickets WHERE source_id=?) FROM users WHERE id=41", meta.OrderNo, meta.OrderNo).Scan(&wallet, &review, &tickets); err != nil {
		t.Fatal(err)
	}
	if wallet != 10 || review != model.RechargeSettlementVersionManualReview || tickets != 1 {
		t.Fatalf("wallet=%d review=%d tickets=%d", wallet, review, tickets)
	}
}

func TestPaymentPushFirstChecksProviderBeforeDelivery(t *testing.T) {
	const event = "xpay_goods_deliver_notify"
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "first-push", time.Now())
	orders := model.NewUserOrderModel(db)
	deps := paidVirtualPayDeps(orders)
	probes := 0
	deps.QueryVirtualPayOrder = func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
		probes++
		if probes == 1 {
			return nil, context.DeadlineExceeded
		}
		return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStatePaid, Raw: []byte(`{"state":"PAID","order_fee":1000,"paid_fee":700}`)}, nil
	}
	for i := 0; i < 2; i++ {
		if err := dispatchXPayEvent(context.Background(), &xpayInnerFields{Event: event, OutTradeNo: "first-push", OpenID: "openid-41"}, &config.Config{}, deps); err == nil {
			t.Errorf("attempt %d must wait for reliable payment evidence", i+1)
		}
	}
	var balance, ledger, member, version int
	if err := db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM stone_records),(SELECT COUNT(*) FROM user_memberships),(SELECT settlement_version FROM user_orders WHERE order_no='first-push') FROM users WHERE id=41").Scan(&balance, &ledger, &member, &version); err != nil {
		t.Fatal(err)
	}
	if probes != 2 || balance != 10 || ledger != 0 || member != 0 || version != model.RechargeSettlementVersionManualReview {
		t.Fatalf("probes=%d wallet=%d ledger=%d membership=%d review=%d", probes, balance, ledger, member, version)
	}
}

func TestEncryptedRechargePushAcknowledgesOnlyCommittedDelivery(t *testing.T) {
	testRechargeAndAvatarAcknowledgements(t, false)
}

func TestEncryptedRechargeAndAvatarShareListenerWithoutCrossAcknowledgement(t *testing.T) {
	testRechargeAndAvatarAcknowledgements(t, true)
}

func testRechargeAndAvatarAcknowledgements(t *testing.T, withAvatar bool) {
	t.Helper()
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "notify-retry", time.Now())
	deps := paidVirtualPayDeps(model.NewUserOrderModel(db))
	if _, err := db.Exec("UPDATE user_orders SET pay_mode='short_series_coin', xpay_env=0 WHERE order_no='notify-retry'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TRIGGER reject_incoming BEFORE INSERT ON stone_records FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='unavailable'"); err != nil {
		t.Fatal(err)
	}
	deps.XPayMessageLogModel = model.NewXPayMessageLogModel(db)
	deps.QueryVirtualPayOrder = func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
		t.Fatal("coin recharge cannot use cash-order lookup")
		return nil, nil
	}
	keys := enabledOfficialConfig(t)
	cfg := &config.Config{
		Wechat:     config.WechatConfig{AppID: keys.AppID},
		VirtualPay: config.VirtualPayConfig{Enabled: true, MessageToken: keys.CallbackToken, MessageEncodingAESKey: keys.EncodingAESKey},
	}
	mediaCalls := 0
	if withAvatar {
		deps.ReceiveAvatarReview = func(ctx context.Context, plain []byte) error {
			mediaCalls++
			if _, ok := ctx.Deadline(); !ok || !bytes.Contains(plain, []byte("wxa_media_check")) {
				t.Fatal("unexpected callback delivered to avatar review")
			}
			return nil
		}
	}
	router := gin.New()
	RegisterWXMsgRoutes(router.Group("/api/v1"), cfg, deps)
	plain := []byte(`{"Event":"xpay_coin_pay_notify","OutTradeNo":"notify-retry","OpenId":"openid-41","Env":0,"CoinInfo":{"Quantity":100,"OrigPrice":10,"ActualPrice":1000}}`)
	encrypted := encryptOfficialRouteEvent(t, keys, plain)
	body, err := json.Marshal(map[string]string{"Encrypt": encrypted})
	if err != nil {
		t.Fatal(err)
	}
	signature := officialaccount.SignCallback(keys.CallbackToken, "1700000000", "nonce", encrypted)
	path := "/api/v1/wxmsg/push?timestamp=1700000000&nonce=nonce&msg_signature=" + signature
	if withAvatar {
		media := encryptOfficialRouteEvent(t, keys, []byte(`{"Event":"wxa_media_check","trace_id":"receipt-listener"}`))
		envelope, err := json.Marshal(map[string]string{"Encrypt": media})
		if err != nil {
			t.Fatal(err)
		}
		mediaSig := officialaccount.SignCallback(keys.CallbackToken, "1700000000", "nonce", media)
		mediaPath := "/api/v1/wxmsg/push?timestamp=1700000000&nonce=nonce&msg_signature=" + mediaSig
		for _, tc := range []struct {
			path string
			body []byte
		}{{mediaPath, body}, {path, envelope}} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(tc.body)))
			if w.Code != http.StatusBadRequest || mediaCalls != 0 || !bytes.Contains(w.Body.Bytes(), []byte(`"ErrCode":1`)) {
				t.Fatalf("invalid signature acknowledged: %d %s", w.Code, w.Body)
			}
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, mediaPath, bytes.NewReader(envelope)))
		if w.Code != http.StatusOK || w.Body.String() != "success" || mediaCalls != 1 {
			t.Fatalf("avatar acknowledgement: %d %s", w.Code, w.Body)
		}
	}
	for i := 0; i < 3; i++ {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)))
		var ack struct {
			Code int `json:"ErrCode"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &ack); err != nil {
			t.Fatal(err)
		}
		var balance, entries int
		if err := db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM stone_records) FROM users WHERE id=41").Scan(&balance, &entries); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if w.Code < 400 || ack.Code == 0 || balance != 10 || entries != 0 {
				t.Fatalf("premature ACK: http=%d ack=%d wallet=%d entries=%d", w.Code, ack.Code, balance, entries)
			}
			if _, err := db.Exec("DROP TRIGGER reject_incoming"); err != nil {
				t.Fatal(err)
			}
		} else if w.Code != http.StatusOK || ack.Code != 0 || w.Body.String() != `{"ErrCode":0,"ErrMsg":"ok"}` || balance != 110 || entries != 1 {
			t.Fatalf("delivery %d: http=%d ack=%d wallet=%d entries=%d", i, w.Code, ack.Code, balance, entries)
		}
	}
	if withAvatar && mediaCalls != 1 {
		t.Fatalf("payment reached avatar review %d times", mediaCalls-1)
	}
	var processed int
	if err := db.QueryRow("SELECT processed FROM xpay_message_logs WHERE out_trade_no='notify-retry'").Scan(&processed); err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v", processed, err)
	}
}
func testCoinReceipt(no string, qty int64, env int) *xpayInnerFields {
	return &xpayInnerFields{Event: "xpay_coin_pay_notify", OutTradeNo: no, OpenID: "openid-41", Env: &env, CoinInfo: &xpayCoinInfo{Quantity: qty}}
}

func TestCoinRechargeUsesSignedQuantityAndFrozenEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name                string
		qty                 int64
		env, expectedWallet int
	}{
		{"valid", 100, 0, 110}, {"wrong-quantity", 90, 0, 10}, {"sandbox-for-production", 100, 1, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
			setupPaymentRouteTables(t, db)
			insertVirtualRecharge(t, db, tc.name, time.Now())
			if _, err := db.Exec("UPDATE user_orders SET pay_mode='short_series_coin', xpay_env=0 WHERE order_no=?", tc.name); err != nil {
				t.Fatal(err)
			}
			orders := model.NewUserOrderModel(db)
			deps := VirtualPayDeps{UserOrderModel: orders, XPayMessageLogModel: model.NewXPayMessageLogModel(db), GetAccessToken: func(string, string) (string, error) { t.Fatal("coin must not use cash-order lookup"); return "", nil }}
			meta, err := orders.GetVirtualPayOrderMeta(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			if state, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, ""); err != nil || state != string(virtualpay.OrderStatePaying) {
				t.Fatalf("before push state=%s err=%v", state, err)
			}
			receipt := testCoinReceipt(tc.name, tc.qty, tc.env)
			// Emulate a verified message saved before the worker restarted.
			raw, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			if err := deps.XPayMessageLogModel.Insert(&model.XPayMessageLog{Event: receipt.Event, OutTradeNo: receipt.OutTradeNo, OpenID: receipt.OpenID, RawPayload: string(raw)}); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				_, err = advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, "")
				if (err == nil) != (tc.expectedWallet == 110) {
					t.Fatalf("replay err=%v", err)
				}
			}
			var balance, version int
			if err := db.QueryRow("SELECT stones,(SELECT settlement_version FROM user_orders WHERE order_no=?) FROM users WHERE id=41", tc.name).Scan(&balance, &version); err != nil {
				t.Fatal(err)
			}
			if balance != tc.expectedWallet || (tc.expectedWallet == 10 && version != model.RechargeSettlementVersionManualReview) {
				t.Fatalf("wallet=%d version=%d", balance, version)
			}
		})
	}
}

func TestCoinRechargeAcceptsActualTotalEqualToUnitPriceTimesQuantity(t *testing.T) {
	for _, tc := range []struct {
		name           string
		origPrice      int64
		actualPrice    int64
		expectedWallet int64
		expectedReview int
	}{
		{"production-receipt", 10, 1000, 110, model.RechargeSettlementVersionAtomic},
		{"actual-above-unit-times-quantity", 10, 1001, 10, model.RechargeSettlementVersionManualReview},
		{"non-positive-orig-price", 0, 1000, 10, model.RechargeSettlementVersionManualReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
			setupPaymentRouteTables(t, db)
			insertVirtualRecharge(t, db, tc.name, time.Now())
			if _, err := db.Exec("UPDATE user_orders SET pay_mode='short_series_coin', xpay_env=0 WHERE order_no=?", tc.name); err != nil {
				t.Fatal(err)
			}
			orders := model.NewUserOrderModel(db)
			deps := VirtualPayDeps{UserOrderModel: orders, XPayMessageLogModel: model.NewXPayMessageLogModel(db), GetAccessToken: func(string, string) (string, error) { t.Fatal("coin must not use cash-order lookup"); return "", nil }}
			meta, err := orders.GetVirtualPayOrderMeta(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			env := 0
			receipt := &xpayInnerFields{
				Event: "xpay_coin_pay_notify", OutTradeNo: tc.name, OpenID: "openid-41", Env: &env,
				CoinInfo: &xpayCoinInfo{Quantity: 100, OrigPrice: &tc.origPrice, ActualPrice: &tc.actualPrice},
			}
			raw, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			if err := deps.XPayMessageLogModel.Insert(&model.XPayMessageLog{Event: receipt.Event, OutTradeNo: receipt.OutTradeNo, OpenID: receipt.OpenID, RawPayload: string(raw)}); err != nil {
				t.Fatal(err)
			}
			state, settleErr := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, "")
			if tc.expectedWallet == 110 {
				if settleErr != nil || state != string(virtualpay.OrderStatePaid) {
					t.Fatalf("state=%s err=%v", state, settleErr)
				}
			} else if settleErr == nil || state == string(virtualpay.OrderStatePaid) {
				t.Fatalf("contradictory price must require review: state=%s err=%v", state, settleErr)
			}
			var balance, version int
			if err := db.QueryRow("SELECT stones,(SELECT settlement_version FROM user_orders WHERE order_no=?) FROM users WHERE id=41", tc.name).Scan(&balance, &version); err != nil {
				t.Fatal(err)
			}
			if int64(balance) != tc.expectedWallet || version != tc.expectedReview {
				t.Fatalf("wallet=%d version=%d", balance, version)
			}
		})
	}
}

func TestCashRechargeOnlyPendingDeliveryMayCreditWallet(t *testing.T) {
	for _, tc := range []struct {
		status virtualpay.OrderState
		credit bool
	}{
		{virtualpay.OrderStatePaid, true}, {"DELIVERING", false}, {"DELIVERED", false},
		{"REFUND_RECORDED", false}, {virtualpay.OrderStateClosed, false}, {"REFUND_FAILED", false},
		{"USER_REFUNDED", false}, {"AD_RECOVERED", false}, {"SHARE_REVERSED", false},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
			setupPaymentRouteTables(t, db)
			insertVirtualRecharge(t, db, "cash-status", time.Now())
			orders := model.NewUserOrderModel(db)
			meta, err := orders.GetVirtualPayOrderMeta("cash-status")
			if err != nil {
				t.Fatal(err)
			}
			deps := paidVirtualPayDeps(orders)
			deps.QueryVirtualPayOrder = func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
				return &virtualpay.QueryOrderResponse{State: tc.status, Raw: []byte(`{"order":{"paid_fee":1000,"order_type":0}}`)}, nil
			}
			state, err := advanceVirtualPayOrder(context.Background(), &config.Config{}, deps, meta, "")
			var stones, ledger, version int
			if qerr := db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM stone_records),(SELECT settlement_version FROM user_orders WHERE order_no='cash-status') FROM users WHERE id=41").Scan(&stones, &ledger, &version); qerr != nil {
				t.Fatal(qerr)
			}
			if tc.credit {
				if err != nil || state != "PAID" || stones != 110 || ledger != 1 {
					t.Fatalf("state=%s err=%v wallet=%d ledger=%d", state, err, stones, ledger)
				}
			} else if state == "PAID" || stones != 10 || ledger != 0 {
				t.Fatalf("state=%s err=%v wallet=%d ledger=%d", state, err, stones, ledger)
			}
			if tc.status == "DELIVERED" && (version != model.RechargeSettlementVersionManualReview || err == nil) {
				t.Fatalf("provider recorded delivery while local still pending, require review: version=%d err=%v", version, err)
			}
		})
	}
}

func refundReviewFixture(t *testing.T, version int) (VirtualPayDeps, int64) {
	t.Helper()
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	insertVirtualRecharge(t, db, "guard-refund", time.Now())
	for _, init := range []func() error{model.NewSupportTicketModel(db).InitTable, model.NewUserOrderModel(db).InitTable, model.NewXPayMessageLogModel(db).InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	for _, stmt := range []string{
		"UPDATE users SET stones=250",
		"UPDATE user_orders SET status='success', pay_mode='short_series_coin', xpay_env=1",
		"CREATE TRIGGER prohibit_debit BEFORE UPDATE ON users FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='unexpected debit'",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("UPDATE user_orders SET settlement_version=?", version); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.QueryRow("SELECT id FROM user_orders").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return VirtualPayDeps{UserOrderModel: model.NewUserOrderModel(db), UserModel: model.NewUserRedisModel(db, nil),
		QueryVirtualPayOrder: func(_ context.Context, _ string, r virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			if r.OpenID != "openid-41" || r.OutTradeNo != "guard-refund" {
				return nil, fmt.Errorf("wrong original payment: %+v", r)
			}
			return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStateDelivered, ProviderStatus: refundNumber(4), EnvType: refundNumber(r.Env + 1), OrderType: refundNumber(0), OrderID: r.OutTradeNo, WxOrderID: "wx-guard-payment", PayTime: time.Now().Add(-time.Hour).Unix(), OpenID: r.OpenID, OrderFee: refundNumber[int64](1000), PaidFee: refundNumber[int64](1000), LeftFee: refundNumber[int64](1000)}, nil
		}, GetAccessToken: func(string, string) (string, error) { return "fixture", nil }, SubmitVirtualPayRefund: func(context.Context, string, virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
			return nil, fmt.Errorf("unexpected provider request")
		}}, id
}

func checkRefundGuard(t *testing.T, deps VirtualPayDeps) {
	t.Helper()
	var status string
	var stones, marker int
	if err := deps.UserOrderModel.DB.QueryRow("SELECT status, settlement_version, stones FROM user_orders JOIN users ON users.id=user_orders.user_id").Scan(&status, &marker, &stones); err != nil {
		t.Fatal(err)
	}
	if status != "success" || marker != model.RechargeSettlementVersionManualReview || stones != 250 {
		t.Fatalf("status=%q marker=%d stones=%d", status, marker, stones)
	}
}

func TestRechargeRefundManualReviewMySQL(t *testing.T) {
	deps, id := refundReviewFixture(t, 0)
	if changed, err := deps.UserOrderModel.MarkRechargeSettlementReview("guard-refund"); err != nil || !changed {
		t.Fatalf("mark review: %v %v", changed, err)
	}
	for _, get := range []func() (*model.UserOrder, error){
		func() (*model.UserOrder, error) { return deps.UserOrderModel.GetByID(id) },
		func() (*model.UserOrder, error) { return deps.UserOrderModel.GetByOrderNo("guard-refund") },
	} {
		order, err := get()
		if err != nil || order.SettlementVersion != model.RechargeSettlementVersionManualReview {
			t.Errorf("review marker hidden in detail: order=%+v err=%v", order, err)
		}
	}
	if p, err := buildVirtualPayRefundPreview(t.Context(), adminRefundEnabledConfig(), deps, id); p != nil || !isVirtualPayRefundBadRequest(err) || !strings.Contains(err.Error(), "人工对账") {
		t.Errorf("preview=%v err=%v", p, err)
	}
	if _, err := refundVirtualPayRechargeOrder(t.Context(), adminRefundEnabledConfig(), deps, id, adminRefundInput{}); !isVirtualPayRefundBadRequest(err) || !strings.Contains(err.Error(), "人工对账") {
		t.Errorf("refund not stopped before debit: %v", err)
	}
	checkRefundGuard(t, deps)
}

func TestRechargeRefundConcurrentReviewMySQL(t *testing.T) {
	deps, id := refundReviewFixture(t, 0)
	db := deps.UserOrderModel.DB
	if _, err := buildVirtualPayRefundPreview(t.Context(), adminRefundEnabledConfig(), deps, id); !isVirtualPayRefundBadRequest(err) {
		t.Fatalf("unreconciled preview unexpectedly available: %v", err)
	}
	if _, err := db.Exec("UPDATE user_orders SET settlement_version=?", model.RechargeSettlementVersionLegacyVerified); err != nil {
		t.Fatal(err)
	}
	if _, err := buildVirtualPayRefundPreview(t.Context(), adminRefundEnabledConfig(), deps, id); err != nil {
		t.Fatal(err)
	}
	// Hold the order lock while the request reads the last committed order.
	// Committing the review marker must invalidate that stale authorization.
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE user_orders SET settlement_version=4 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := refundVirtualPayRechargeOrder(t.Context(), adminRefundEnabledConfig(), deps, id, adminRefundInput{})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := tx.QueryRow("SELECT COUNT(*) FROM information_schema.processlist WHERE db=DATABASE() AND id<>CONNECTION_ID() AND LOWER(info) LIKE '%user_orders%for update%'").Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("refund never reached the locked order")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !isVirtualPayRefundBadRequest(err) {
		t.Errorf("stale refund reached wallet: %v", err)
	}
	checkRefundGuard(t, deps)
}

func TestCancelledCoinReceiptCompensationMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	orders := model.NewUserOrderModel(db)
	logs := model.NewXPayMessageLogModel(db)
	for _, no := range []string{"recover", "no-receipt", "processed", "other-mode", "on-hold"} {
		insertVirtualRecharge(t, db, no, time.Now().Add(-time.Hour))
		if _, err := db.Exec("UPDATE user_orders SET status='cancelled', xpay_env=1, pay_mode=IF(order_no='other-mode','short_series_goods','short_series_coin'), settlement_version=IF(order_no='on-hold',4,5) WHERE order_no=?", no); err != nil {
			t.Fatal(err)
		}
		if no == "no-receipt" {
			continue
		}
		// The signed payload is durable, but the process stops before dispatch.
		payload := `{"Event":"xpay_coin_pay_notify","OutTradeNo":"` + no + `","OpenId":"openid-41","Env":1,"CoinInfo":{"Quantity":100,"OrigPrice":10,"ActualPrice":1000}}`
		if no == "recover" {
			if _, err := db.Exec("CREATE TRIGGER interrupt_coin BEFORE INSERT ON stone_records FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='interrupted'"); err != nil {
				t.Fatal(err)
			}
			keys := enabledOfficialConfig(t)
			cfg := &config.Config{Wechat: config.WechatConfig{AppID: keys.AppID}, VirtualPay: config.VirtualPayConfig{Enabled: true, MessageToken: keys.CallbackToken, MessageEncodingAESKey: keys.EncodingAESKey}}
			router := gin.New()
			RegisterWXMsgRoutes(router.Group("/api/v1"), cfg, VirtualPayDeps{UserOrderModel: orders, XPayMessageLogModel: logs})
			encrypted := encryptOfficialRouteEvent(t, keys, []byte(payload))
			body, err := json.Marshal(map[string]string{"Encrypt": encrypted})
			if err != nil {
				t.Fatal(err)
			}
			signature := officialaccount.SignCallback(keys.CallbackToken, "1700000000", "nonce", encrypted)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/wxmsg/push?timestamp=1700000000&nonce=nonce&msg_signature="+signature, bytes.NewReader(body)))
			if saved, err := logs.PendingCoinReceipt(no, "openid-41"); w.Code != http.StatusServiceUnavailable || err != nil || saved != payload {
				t.Fatalf("http=%d pending receipt error=%v", w.Code, err)
			}
			if _, err := db.Exec("DROP TRIGGER interrupt_coin"); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := logs.SaveVerifiedCoinReceipt(no, "openid-41", payload); err != nil {
			t.Fatal(err)
		}
		if no == "processed" {
			if err := logs.MarkProcessed(no, "xpay_coin_pay_notify"); err != nil {
				t.Fatal(err)
			}
		}
	}
	deps := VirtualPayDeps{UserOrderModel: orders, XPayMessageLogModel: logs, GetAccessToken: func(string, string) (string, error) {
		t.Fatal("coin compensation contacted cash-order API")
		return "", nil
	}}
	if list, err := orders.ListVirtualPayPendingForCompensation(1, 10); err != nil || len(list) != 1 || list[0] != "recover" {
		t.Errorf("candidates=%v err=%v", list, err)
	}
	vc := NewVirtualPayCompensator(&config.Config{VirtualPay: config.VirtualPayConfig{Enabled: true}}, deps)
	vc.tick()
	vc.tick()
	var balance, ledger, paid, processed int
	if err := db.QueryRow(`SELECT stones,(SELECT COUNT(*) FROM stone_records),(SELECT COUNT(*) FROM user_orders WHERE status='success' AND order_no='recover'),(SELECT processed FROM xpay_message_logs WHERE out_trade_no='recover') FROM users`).Scan(&balance, &ledger, &paid, &processed); err != nil {
		t.Fatal(err)
	}
	if balance != 110 || ledger != 1 || paid != 1 || processed != 1 {
		t.Errorf("balance=%d ledger=%d paid=%d processed=%d", balance, ledger, paid, processed)
	}
	if list, err := orders.ListVirtualPayPendingForCompensation(1, 10); err != nil || len(list) != 0 {
		t.Errorf("unexpected retry candidates=%v err=%v", list, err)
	}
}

func TestVirtualPayGoodsDeliveryOriginalEnvironmentMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	for _, no := range []string{"prod", "sandbox", "unknown"} {
		insertVirtualRecharge(t, db, no, time.Now())
	}
	if _, err := db.Exec("UPDATE user_orders SET type='certification', status='success', xpay_env=CASE order_no WHEN 'prod' THEN 0 WHEN 'sandbox' THEN 1 END"); err != nil {
		t.Fatal(err)
	}
	orders := model.NewUserOrderModel(db)
	items, err := orders.ListVirtualPayGoodsDeliverReportPending(10)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, item := range items {
		if item.XPayEnv == nil {
			t.Errorf("delivery without frozen environment: %q", item.OrderNo)
			continue
		}
		seen[item.OrderNo] = *item.XPayEnv
	}
	if len(items) != 2 || len(seen) != 2 || seen["prod"] != 0 || seen["sandbox"] != 1 {
		t.Errorf("unexpected retry candidates=%v", seen)
	}
	for _, sandbox := range []bool{false, true} {
		if _, err := db.Exec("UPDATE user_orders SET deliver_reported=0"); err != nil {
			t.Fatal(err)
		}
		calls := map[string]int{}
		deps := VirtualPayDeps{
			UserOrderModel: orders,
			GetAccessToken: func(string, string) (string, error) { return "fixture", nil },
			NotifyProvideGoods: func(_ context.Context, _ string, req virtualpay.NotifyProvideGoodsRequest) error {
				calls[req.OutTradeNo] = req.Env
				return nil
			},
		}
		cfg := &config.Config{VirtualPay: config.VirtualPayConfig{Enabled: true, SandboxMode: sandbox}}
		NewVirtualPayCompensator(cfg, deps).retryGoodsDeliverReports()
		if len(calls) != 2 || calls["prod"] != 0 || calls["sandbox"] != 1 {
			t.Errorf("sandbox=%v deliveries=%v", sandbox, calls)
		}
		meta, err := orders.GetVirtualPayOrderMeta("unknown")
		if err != nil {
			t.Fatal(err)
		}
		if err = reportVirtualPayGoodsDelivered(t.Context(), cfg, deps, meta, ""); err != model.ErrCertificationPaymentReview || len(calls) != 2 {
			t.Fatalf("unknown original environment allowed: err=%v calls=%v", err, calls)
		}
	}

}

func TestRechargeRefundOriginalEnvironmentMySQL(t *testing.T) {
	deps, id := refundReviewFixture(t, model.RechargeSettlementVersionAtomic)
	db := deps.UserOrderModel.DB
	for _, value := range []any{nil, 2} {
		if _, err := db.Exec("UPDATE user_orders SET xpay_env=?", value); err != nil {
			t.Fatal(err)
		}
		if preview, err := buildVirtualPayRefundPreview(t.Context(), adminRefundEnabledConfig(), deps, id); preview != nil || !isVirtualPayRefundBadRequest(err) || !strings.Contains(err.Error(), "环境") {
			t.Errorf("env=%v preview=%v err=%v", value, preview, err)
		}
		if _, err := refundVirtualPayRechargeOrder(t.Context(), adminRefundEnabledConfig(), deps, id, adminRefundInput{}); !isVirtualPayRefundBadRequest(err) || !strings.Contains(err.Error(), "环境") {
			t.Errorf("env=%v refund reached wallet: %v", value, err)
		}
	}
	if _, err := db.Exec("DROP TRIGGER prohibit_debit"); err != nil {
		t.Fatal(err)
	}
	for _, env := range []int{1, 0} {
		deps, id := refundReviewFixture(t, model.RechargeSettlementVersionAtomic)
		db := deps.UserOrderModel.DB
		if _, err := db.Exec("DROP TRIGGER prohibit_debit"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE user_orders SET status='success', xpay_env=?", env); err != nil {
			t.Fatal(err)
		}
		if p, err := buildVirtualPayRefundPreview(t.Context(), adminRefundEnabledConfig(), deps, id); err != nil || p["xpay_env"] != env {
			t.Fatalf("env=%d preview=%v err=%v", env, p, err)
		}
		cfg := &config.Config{VirtualPay: config.VirtualPayConfig{Enabled: true, AdminRefundEnabled: true, SandboxMode: env == 0}}
		deps.GetAccessToken = func(string, string) (string, error) { return "fixture", nil }
		calls := 0
		deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, req virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
			calls++
			if req.Env != env || req.OpenID != "openid-41" || req.OrderID != "guard-refund" || req.RefundFee != 1000 || req.LeftFee != 1000 || req.RefundOrderID == "" {
				t.Errorf("wrong refund request: %+v", req)
			}
			return &virtualpay.RefundOrderResponse{RefundOrderID: req.RefundOrderID, RefundWxOrderID: "wx-guard-refund", PayOrderID: req.OrderID, PayWxOrderID: "wx-guard-payment"}, nil
		}
		if _, err := refundVirtualPayRechargeOrder(t.Context(), cfg, deps, id, adminRefundInput{ExpectedFee: refundNumber[int64](1000)}); err != nil || calls != 1 {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
		deps.QueryVirtualPayOrder = func(_ context.Context, _ string, req virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			if req.Env != env {
				t.Errorf("query env=%d want=%d", req.Env, env)
			}
			calls++
			return &virtualpay.QueryOrderResponse{State: virtualpay.OrderStatePaying}, nil
		}
		if _, err := verifyRefundingOrderAgainstWechat(t.Context(), cfg, deps, "guard-refund"); err != nil || calls != 2 {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
	}
}

func TestRechargeRefundWalletRollbackMySQL(t *testing.T) {
	deps, id := refundReviewFixture(t, model.RechargeSettlementVersionAtomic)
	db := deps.UserOrderModel.DB
	for _, stmt := range []string{"DROP TRIGGER prohibit_debit", "CREATE TRIGGER interrupt_ledger BEFORE INSERT ON stone_records FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ledger unavailable'"} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	deps.SubmitVirtualPayRefund = func(context.Context, string, virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		t.Fatal("called provider before committing the debit and ledger")
		return nil, nil
	}
	if _, err := refundVirtualPayRechargeOrder(t.Context(), adminRefundEnabledConfig(), deps, id, adminRefundInput{}); err == nil || !strings.Contains(err.Error(), "ledger unavailable") {
		t.Fatalf("wallet failure=%v", err)
	}
	var status string
	var stones, records int
	if err := db.QueryRow("SELECT status,stones,(SELECT COUNT(*) FROM stone_records) FROM user_orders JOIN users ON users.id=user_orders.user_id").Scan(&status, &stones, &records); err != nil || status != "success" || stones != 250 || records != 0 {
		t.Fatalf("status=%s balance=%d entries=%d err=%v", status, stones, records, err)
	}
}

func TestRechargeRefundUnavailableChannelMySQL(t *testing.T) {
	previous := virtualpay.Get()
	t.Cleanup(func() { virtualpay.Init(previous) })
	for _, tc := range []struct {
		name    string
		env     int
		channel virtualpay.Config
	}{
		{"disabled", 1, virtualpay.Config{AppKeySandbox: "fixture"}},
		{"sandbox-without-key", 1, virtualpay.Config{Enabled: true, AppKeyProd: "fixture"}},
		{"production-without-key", 0, virtualpay.Config{Enabled: true, AppKeySandbox: "fixture", SandboxMode: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, id := refundReviewFixture(t, model.RechargeSettlementVersionAtomic)
			db := deps.UserOrderModel.DB
			if _, err := db.Exec("DROP TRIGGER prohibit_debit"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("UPDATE user_orders SET xpay_env=?", tc.env); err != nil {
				t.Fatal(err)
			}
			virtualpay.Init(tc.channel)
			deps.SubmitVirtualPayRefund = nil
			tokenCalls := 0
			deps.GetAccessToken = func(string, string) (string, error) {
				tokenCalls++
				return "fixture", nil
			}
			if _, err := refundVirtualPayRechargeOrder(t.Context(), adminRefundEnabledConfig(), deps, id, adminRefundInput{}); err == nil {
				t.Fatal("refund accepted despite unavailable channel")
			}
			var status string
			var balance, entries int
			if err := db.QueryRow("SELECT status,stones,(SELECT COUNT(*) FROM stone_records) FROM user_orders JOIN users ON users.id=user_orders.user_id").Scan(&status, &balance, &entries); err != nil {
				t.Fatal(err)
			}
			if status != "success" || balance != 250 || entries != 0 || tokenCalls != 0 {
				t.Fatalf("status=%s balance=%d entries=%d tokenCalls=%d", status, balance, entries, tokenCalls)
			}
		})
	}
}
