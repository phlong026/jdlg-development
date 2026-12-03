package route

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"service/component/virtualpay"
	"service/config"
	"service/model"
)

func openPaymentRouteTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("JDLG_PAYMENT_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable JDLG_PAYMENT_TEST_MYSQL_DSN")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	adminCfg := cfg.Clone()
	adminCfg.DBName = ""
	adminDB, err := sql.Open("mysql", adminCfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("jdlg_route_pay_%d", time.Now().UnixNano())
	if _, err := adminDB.Exec("CREATE DATABASE `" + schema + "` CHARACTER SET utf8mb4"); err != nil {
		adminDB.Close()
		t.Fatal(err)
	}
	testCfg := cfg.Clone()
	testCfg.DBName = schema
	db, err := sql.Open("mysql", testCfg.FormatDSN())
	if err != nil {
		_, _ = adminDB.Exec("DROP DATABASE `" + schema + "`")
		adminDB.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, _ = adminDB.Exec("DROP DATABASE `" + schema + "`")
		adminDB.Close()
	})
	return db
}

func setupPaymentRouteTables(t *testing.T, db *sql.DB) {
	t.Helper()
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
			openid VARCHAR(64) NULL, settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0,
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
			prev_expired_at DATETIME NULL, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
		`INSERT INTO users(id,stones) VALUES(41,10)`,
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
		(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,amount_fen,openid,created_at)
		VALUES(41,?,'recharge','recharge',100,'pending','virtualpay','short_series_coin',1000,'openid-41',?)`, orderNo, createdAt)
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
	db := openPaymentRouteTestDB(t)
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
	db := openPaymentRouteTestDB(t)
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

func TestProviderClosedCannotOverwriteConcurrentSuccessfulSettlement(t *testing.T) {
	db := openPaymentRouteTestDB(t)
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

func TestNotPayAuditsPreviouslyAgeFailedOrderWithoutLosingLatePaidPush(t *testing.T) {
	db := openPaymentRouteTestDB(t)
	setupPaymentRouteTables(t, db)
	if _, err := db.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,amount_fen,openid,created_at) VALUES(41,'vp-old-failed','recharge','recharge',100,'failed','virtualpay','short_series_coin',1000,'openid-41',DATE_SUB(NOW(),INTERVAL 45 MINUTE))`); err != nil {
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
	if err := dispatchXPayEvent("xpay_coin_pay_notify", "vp-old-failed", "openid-41", &config.Config{}, deps); err != nil {
		t.Fatal(err)
	}
	var stones int64
	var status string
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT status FROM user_orders WHERE order_no='vp-old-failed'`).Scan(&status)
	if stones != 110 || status != "success" {
		t.Fatalf("late paid push did not recover provider-terminal order: stones=%d status=%q", stones, status)
	}
}

func TestSignedLegacyAdapterSettlesFailedOrderExactlyOnce(t *testing.T) {
	db := openPaymentRouteTestDB(t)
	setupPaymentRouteTables(t, db)
	if _, err := db.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,amount_fen) VALUES(41,'legacy-adapter','recharge','recharge',100,'failed','wechatpay',1000)`); err != nil {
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
	db := openPaymentRouteTestDB(t)
	setupPaymentRouteTables(t, db)
	if _, err := db.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,amount_fen,openid,settlement_version) VALUES(41,'push-retry','recharge','recharge',100,'failed','virtualpay','short_series_coin',1000,'openid-41',3)`); err != nil {
		t.Fatal(err)
	}
	deps := VirtualPayDeps{UserOrderModel: model.NewUserOrderModel(db)}
	if err := dispatchXPayEvent("xpay_coin_pay_notify", "push-retry", "openid-41", &config.Config{}, deps); err != nil {
		t.Fatal(err)
	}
	if err := dispatchXPayEvent("xpay_coin_pay_notify", "push-retry", "openid-41", &config.Config{}, deps); err != nil {
		t.Fatal(err)
	}
	var stones, ledgers int64
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE remark='push-retry'`).Scan(&ledgers)
	if stones != 110 || ledgers != 1 {
		t.Fatalf("coin push retry was not idempotent: stones=%d ledgers=%d", stones, ledgers)
	}
}
