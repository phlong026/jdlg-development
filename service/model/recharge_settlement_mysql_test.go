package model

import (
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"service/internal/testmysql"

	"github.com/go-sql-driver/mysql"
)

func resetRechargeSettlementTables(t *testing.T, db *sql.DB) {
	t.Helper()
	testmysql.InstallRechargeMembershipSnapshots(t, db)
	statements := []string{
		`DROP TRIGGER IF EXISTS reject_success`,
		`DROP TABLE IF EXISTS user_memberships`,
		`DROP TABLE IF EXISTS xpay_message_logs`,
		`DROP TABLE IF EXISTS membership_plans`,
		`DROP TABLE IF EXISTS stone_records`,
		`DROP TABLE IF EXISTS user_orders`,
		`DROP TABLE IF EXISTS users`,
		`CREATE TABLE users (id BIGINT UNSIGNED PRIMARY KEY, stones BIGINT UNSIGNED NOT NULL) ENGINE=InnoDB`,
		`CREATE TABLE user_orders (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
			user_id BIGINT UNSIGNED NOT NULL,
			designer_user_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
			template_id BIGINT UNSIGNED NULL,
			order_no VARCHAR(64) NOT NULL UNIQUE,
			type VARCHAR(32) NOT NULL,
			order_category VARCHAR(32) NOT NULL DEFAULT '',
			amount BIGINT NOT NULL,
			status VARCHAR(32) NOT NULL,
			review_status VARCHAR(32) NOT NULL DEFAULT 'not_applicable',
			title VARCHAR(255) NOT NULL DEFAULT '',
			description VARCHAR(512) NOT NULL DEFAULT '',
			pay_channel VARCHAR(16) NOT NULL DEFAULT 'wechatpay',
			pay_mode VARCHAR(32) NULL,
			product_id VARCHAR(64) NULL,
			xpay_attach VARCHAR(128) NULL,
			xpay_env TINYINT NULL,
			openid VARCHAR(64) NULL,
			amount_fen BIGINT NULL,
			deliver_reported TINYINT(1) NOT NULL DEFAULT 0,
			deliver_report_attempts INT NOT NULL DEFAULT 0,
			settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0,
			user_deleted TINYINT(1) NOT NULL DEFAULT 0,
			completed_at DATETIME NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
		`CREATE TABLE xpay_message_logs (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
			event VARCHAR(64) NOT NULL,
			out_trade_no VARCHAR(64) NOT NULL,
			processed TINYINT(1) NOT NULL DEFAULT 0,
			UNIQUE KEY uk_trade_event (out_trade_no,event)
		) ENGINE=InnoDB`,
		`CREATE TABLE stone_records (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
			user_id BIGINT UNSIGNED NOT NULL,
			type VARCHAR(32) NOT NULL,
			amount BIGINT UNSIGNED NOT NULL,
			scene_desc VARCHAR(255) NOT NULL DEFAULT '',
			remark VARCHAR(255) NOT NULL DEFAULT '',
			template_id BIGINT UNSIGNED NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
		`CREATE TABLE membership_plans (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
			plan_code VARCHAR(64) NOT NULL,
			title VARCHAR(128) NOT NULL DEFAULT '',
			description VARCHAR(255) NOT NULL DEFAULT '',
			badge_text VARCHAR(64) NOT NULL DEFAULT '',
			recharge_amount_fen BIGINT NOT NULL,
			duration_days INT NOT NULL,
			template_download_enabled TINYINT(1) NOT NULL DEFAULT 1,
			is_enabled TINYINT(1) NOT NULL DEFAULT 1,
			sort_order INT NOT NULL DEFAULT 0,
			download_validity_days INT NOT NULL DEFAULT 0,
			max_total_downloads INT NOT NULL DEFAULT 0,
			daily_download_limit INT NOT NULL DEFAULT 0,
			rate_limit_per_minute INT NOT NULL DEFAULT 0,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
		`CREATE TABLE user_memberships (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
			user_id BIGINT UNSIGNED NOT NULL UNIQUE,
			plan_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
			plan_code VARCHAR(64) NOT NULL DEFAULT '',
			plan_title VARCHAR(128) NOT NULL DEFAULT '',
			source_order_no VARCHAR(64) NOT NULL DEFAULT '',
			status VARCHAR(32) NOT NULL DEFAULT 'inactive',
			template_download_enabled TINYINT(1) NOT NULL DEFAULT 1,
			started_at DATETIME NOT NULL,
			granted_at DATETIME NOT NULL,
			expired_at DATETIME NOT NULL,
			prev_expired_at DATETIME NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("fixture statement failed: %v", err)
		}
	}
}

func insertRechargeSettlementOrder(t *testing.T, db *sql.DB, orderNo, status, category, channel string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO users(id, stones) VALUES(41, 10)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_orders(user_id, order_no, type, order_category, amount, status, pay_channel, settlement_version) VALUES(41, ?, 'recharge', ?, 100, ?, ?, ?)`, orderNo, category, status, channel, RechargeSettlementVersionAtomicEligible); err != nil {
		t.Fatal(err)
	}
}

func TestSettleRechargeOrderCommitsWalletLedgerMembershipAndStatusOnce(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "pay-once", "pending", "recharge", "virtualpay")
	if _, err := db.Exec(`INSERT INTO membership_plans(plan_code,title,recharge_amount_fen,duration_days) VALUES('month','月卡',1000,30)`); err != nil {
		t.Fatal(err)
	}

	input := RechargeSettlementInput{OrderNo: "pay-once", PayChannel: "virtualpay", AmountFen: 1000, SceneDesc: "虚拟支付充值"}
	result, err := SettleRechargeOrder(db, input, time.Date(2026, 12, 3, 10, 0, 0, 0, time.Local))
	if err != nil || !result.Settled {
		t.Fatalf("first settlement: result=%+v err=%v", result, err)
	}
	result, err = SettleRechargeOrder(db, input, time.Date(2026, 12, 3, 10, 1, 0, 0, time.Local))
	if err != nil || !result.AlreadySettled {
		t.Fatalf("duplicate settlement: result=%+v err=%v", result, err)
	}

	var stones, ledgerCount, memberCount, version int64
	var status, source string
	if err := db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE remark='pay-once' AND type='recharge' AND amount=100`).Scan(&ledgerCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(source_order_no),'') FROM user_memberships WHERE user_id=41`).Scan(&memberCount, &source); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT status, settlement_version FROM user_orders WHERE order_no='pay-once'`).Scan(&status, &version); err != nil {
		t.Fatal(err)
	}
	if stones != 110 || ledgerCount != 1 || memberCount != 1 || source != "pay-once" || status != "success" || version != 1 {
		t.Fatalf("inconsistent settlement: stones=%d ledger=%d membership=%d source=%q status=%q version=%d", stones, ledgerCount, memberCount, source, status, version)
	}
}

func TestSettleRechargeOrderSerializesConcurrentDuplicates(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "pay-race", "pending", "recharge", "virtualpay")

	input := RechargeSettlementInput{OrderNo: "pay-race", PayChannel: "virtualpay", AmountFen: 1000, SceneDesc: "虚拟支付充值"}
	var wg sync.WaitGroup
	errCh := make(chan error, 12)
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := SettleRechargeOrder(db, input, time.Now())
			errCh <- err
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent settlement failed: %v", err)
		}
	}
	var stones, ledgerCount int64
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE remark='pay-race'`).Scan(&ledgerCount)
	if stones != 110 || ledgerCount != 1 {
		t.Fatalf("duplicate credit: stones=%d ledger=%d", stones, ledgerCount)
	}
}

func TestSettleRechargeOrderRollsBackEveryWriteOnIntermediateFailure(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "pay-rollback", "pending", "recharge", "virtualpay")
	if _, err := db.Exec(`DROP TABLE membership_plans`); err != nil {
		t.Fatal(err)
	}

	_, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "pay-rollback", PayChannel: "virtualpay", AmountFen: 1000, SceneDesc: "虚拟支付充值"}, time.Now())
	if err == nil {
		t.Fatal("expected plan lookup failure")
	}
	var stones, ledgers int64
	var status string
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE remark='pay-rollback'`).Scan(&ledgers)
	_ = db.QueryRow(`SELECT status FROM user_orders WHERE order_no='pay-rollback'`).Scan(&status)
	if stones != 10 || ledgers != 0 || status != "pending" {
		t.Fatalf("partial settlement survived rollback: stones=%d ledgers=%d status=%q", stones, ledgers, status)
	}
}

func TestSettleRechargeOrderRollsBackWhenFinalStatusWriteFails(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "pay-final-fail", "pending", "recharge", "virtualpay")
	if _, err := db.Exec(`CREATE TRIGGER reject_success BEFORE UPDATE ON user_orders FOR EACH ROW BEGIN IF NEW.status='success' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='reject success'; END IF; END`); err != nil {
		t.Fatal(err)
	}

	_, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "pay-final-fail", PayChannel: "virtualpay", AmountFen: 1000, SceneDesc: "虚拟支付充值"}, time.Now())
	if err == nil {
		t.Fatal("expected final write failure")
	}
	var stones, ledgers, members int64
	var status string
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records`).Scan(&ledgers)
	_ = db.QueryRow(`SELECT COUNT(*) FROM user_memberships`).Scan(&members)
	_ = db.QueryRow(`SELECT status FROM user_orders WHERE order_no='pay-final-fail'`).Scan(&status)
	if stones != 10 || ledgers != 0 || members != 0 || status != "pending" {
		t.Fatalf("final failure left partial data: stones=%d ledgers=%d members=%d status=%q", stones, ledgers, members, status)
	}
}

func TestSettleRechargeOrderRollsBackWhenMembershipWriteFails(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "pay-membership-fail", "pending", "recharge", "virtualpay")
	if _, err := db.Exec(`CREATE TRIGGER reject_membership BEFORE INSERT ON user_memberships FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='reject membership'`); err != nil {
		t.Fatal(err)
	}

	_, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "pay-membership-fail", PayChannel: "virtualpay", AmountFen: 1000}, time.Now())
	if err == nil {
		t.Fatal("expected membership write failure")
	}
	var stones, ledgers int64
	var status string
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records`).Scan(&ledgers)
	_ = db.QueryRow(`SELECT status FROM user_orders WHERE order_no='pay-membership-fail'`).Scan(&status)
	if stones != 10 || ledgers != 0 || status != "pending" {
		t.Fatalf("membership failure left partial data: stones=%d ledgers=%d status=%q", stones, ledgers, status)
	}
}

func TestSettleRechargeOrderRollsBackWhenLedgerWriteFails(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "pay-ledger-fail", "pending", "recharge", "virtualpay")
	if _, err := db.Exec(`CREATE TRIGGER reject_ledger BEFORE INSERT ON stone_records FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='reject ledger'`); err != nil {
		t.Fatal(err)
	}

	_, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "pay-ledger-fail", PayChannel: "virtualpay", AmountFen: 1000}, time.Now())
	if err == nil {
		t.Fatal("expected ledger write failure")
	}
	var stones, ledgers int64
	var status string
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records`).Scan(&ledgers)
	_ = db.QueryRow(`SELECT status FROM user_orders WHERE order_no='pay-ledger-fail'`).Scan(&status)
	if stones != 10 || ledgers != 0 || status != "pending" {
		t.Fatalf("ledger failure left partial data: stones=%d ledgers=%d status=%q", stones, ledgers, status)
	}
}

func TestSettleRechargeOrderSeparatesEnterpriseAndAmbiguousHistory(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "enterprise", "pending", "enterprise_recharge", "wechatpay")
	result, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "enterprise", PayChannel: "wechatpay", AmountFen: 60000, AllowFailed: true}, time.Now())
	if err != nil || !result.Settled {
		t.Fatalf("enterprise settlement: %+v %v", result, err)
	}
	var stones, ledgers, members int64
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records`).Scan(&ledgers)
	_ = db.QueryRow(`SELECT COUNT(*) FROM user_memberships`).Scan(&members)
	if stones != 10 || ledgers != 0 || members != 0 {
		t.Fatalf("enterprise order automatically granted consumer benefits: stones=%d ledgers=%d members=%d", stones, ledgers, members)
	}

	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "ambiguous", "delivering", "recharge", "virtualpay")
	_, _ = db.Exec(`UPDATE user_orders SET settlement_version=0 WHERE order_no='ambiguous'`)
	_, err = SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "ambiguous", PayChannel: "virtualpay", AmountFen: 1000}, time.Now())
	if !errors.Is(err, ErrRechargeSettlementRequiresReview) {
		t.Fatalf("ambiguous delivering order should require review, got %v", err)
	}

	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "legacy-success", "success", "recharge", "wechatpay")
	_, _ = db.Exec(`UPDATE user_orders SET settlement_version=0 WHERE order_no='legacy-success'`)
	_, err = SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "legacy-success", PayChannel: "wechatpay", AmountFen: 1000, AllowFailed: true}, time.Now())
	if !errors.Is(err, ErrRechargeSettlementRequiresReview) {
		t.Fatalf("legacy success without atomic marker should require review, got %v", err)
	}
}

func TestSettleRechargeOrderLetsSignedLegacySuccessRecoverFailedOrder(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "legacy-retry", "failed", "recharge", "wechatpay")

	result, err := SettleRechargeOrder(db, RechargeSettlementInput{
		OrderNo:     "legacy-retry",
		PayChannel:  "wechatpay",
		AmountFen:   1000,
		SceneDesc:   "微信支付充值",
		AllowFailed: true,
	}, time.Now())
	if err != nil || !result.Settled {
		t.Fatalf("signed legacy retry did not settle: result=%+v err=%v", result, err)
	}
	var stones int64
	var status string
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT status FROM user_orders WHERE order_no='legacy-retry'`).Scan(&status)
	if stones != 110 || status != "success" {
		t.Fatalf("legacy retry inconsistent: stones=%d status=%q", stones, status)
	}
}

func TestSettleRechargeOrderAcknowledgesOnlyCompleteLegacyEvidence(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "legacy-complete", "delivering", "recharge", "virtualpay")
	_, _ = db.Exec(`UPDATE user_orders SET settlement_version=0 WHERE order_no='legacy-complete'`)
	if _, err := db.Exec(`UPDATE users SET stones=110 WHERE id=41`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO stone_records(user_id,type,amount,remark) VALUES(41,'recharge',100,'legacy-complete')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_memberships(user_id,source_order_no,status,started_at,granted_at,expired_at) VALUES(41,'legacy-complete','active',NOW(),NOW(),DATE_ADD(NOW(), INTERVAL 30 DAY))`); err != nil {
		t.Fatal(err)
	}

	result, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "legacy-complete", PayChannel: "virtualpay", AmountFen: 1000}, time.Now())
	if err != nil || !result.AlreadySettled {
		t.Fatalf("complete legacy evidence not acknowledged: result=%+v err=%v", result, err)
	}
	var stones, ledgers, version int64
	var status string
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	_ = db.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE remark='legacy-complete'`).Scan(&ledgers)
	_ = db.QueryRow(`SELECT status,settlement_version FROM user_orders WHERE order_no='legacy-complete'`).Scan(&status, &version)
	if stones != 110 || ledgers != 1 || status != "success" || version != RechargeSettlementVersionLegacyVerified {
		t.Fatalf("legacy acknowledgement changed entitlements: stones=%d ledgers=%d status=%q version=%d", stones, ledgers, status, version)
	}
}

func TestSettleRechargeOrderPreservesExistingLifetimeMembership(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "lifetime-renewal", "pending", "recharge", "virtualpay")
	if _, err := db.Exec(`INSERT INTO membership_plans(plan_code,title,recharge_amount_fen,duration_days) VALUES('month','月卡',1000,30)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_memberships(user_id,plan_code,plan_title,source_order_no,status,started_at,granted_at,expired_at) VALUES(41,?,?,'old-lifetime','active',DATE_SUB(NOW(),INTERVAL 1 YEAR),DATE_SUB(NOW(),INTERVAL 1 YEAR),?)`, DefaultRechargePermanentPlanCode, DefaultRechargePermanentPlanTitle, LifetimeMembershipExpiredAt()); err != nil {
		t.Fatal(err)
	}
	if _, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "lifetime-renewal", PayChannel: "virtualpay", AmountFen: 1000}, time.Now()); err != nil {
		t.Fatal(err)
	}
	var planCode, source string
	var expiredAt time.Time
	if err := db.QueryRow(`SELECT plan_code,source_order_no,expired_at FROM user_memberships WHERE user_id=41`).Scan(&planCode, &source, &expiredAt); err != nil {
		t.Fatal(err)
	}
	if planCode != DefaultRechargePermanentPlanCode || source != "old-lifetime" || !IsLifetimeMembership(&UserMembership{PlanCode: planCode, ExpiredAt: expiredAt}) {
		t.Fatalf("lifetime entitlement was downgraded: plan=%q source=%q expired=%v", planCode, source, expiredAt)
	}
}

func TestSettleRechargeOrderPersistsManualReviewForPartialLegacyEvidence(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "legacy-partial", "pending", "recharge", "virtualpay")
	_, _ = db.Exec(`UPDATE user_orders SET settlement_version=0 WHERE order_no='legacy-partial'`)
	if _, err := db.Exec(`INSERT INTO stone_records(user_id,type,amount,remark) VALUES(41,'recharge',100,'legacy-partial')`); err != nil {
		t.Fatal(err)
	}

	_, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "legacy-partial", PayChannel: "virtualpay", AmountFen: 1000}, time.Now())
	if !errors.Is(err, ErrRechargeSettlementRequiresReview) {
		t.Fatalf("partial legacy evidence should require review, got %v", err)
	}
	var version int
	if err := db.QueryRow(`SELECT settlement_version FROM user_orders WHERE order_no='legacy-partial'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != RechargeSettlementVersionManualReview {
		t.Fatalf("manual review marker not persisted: %d", version)
	}
}

func TestCreateDetailedLeavesAbsentAmountFenNullWithoutChangingSummaries(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	model := NewUserOrderModel(db)
	if err := model.CreateDetailed(&UserOrder{UserID: 41, OrderNo: "ordinary", Type: "consume", OrderCategory: "template", Amount: -9, Status: "success"}); err != nil {
		t.Fatal(err)
	}
	var isNull bool
	if err := db.QueryRow(`SELECT amount_fen IS NULL FROM user_orders WHERE order_no='ordinary'`).Scan(&isNull); err != nil {
		t.Fatal(err)
	}
	if !isNull {
		t.Fatal("ordinary non-payment order persisted a synthetic amount_fen")
	}
	summary, err := model.Summary(41, 10)
	if err != nil {
		t.Fatal(err)
	}
	if summary.TotalOrders != 1 || summary.TotalAmount != 9 || summary.TotalStones != 9 {
		t.Fatalf("unexpected money summary after NULL amount_fen: %+v", summary)
	}
}

func TestRechargeOrderCreationMarksAtomicEligibleSource(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	model := NewUserOrderModel(db)
	if err := model.CreateDetailed(&UserOrder{UserID: 41, OrderNo: "legacy-new", Type: "recharge", OrderCategory: "recharge", Amount: 100, AmountFen: 1000, Status: "pending"}); err != nil {
		t.Fatal(err)
	}
	if err := model.CreateVirtualPayOrder(&VirtualPayOrderInput{UserID: 41, OrderNo: "virtual-new", Type: "recharge", OrderCategory: "recharge", Amount: 100, AmountFen: 1000, PayMode: "short_series_coin"}); err != nil {
		t.Fatal(err)
	}
	for _, orderNo := range []string{"legacy-new", "virtual-new"} {
		var version int
		if err := db.QueryRow(`SELECT settlement_version FROM user_orders WHERE order_no=?`, orderNo).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != RechargeSettlementVersionAtomicEligible {
			t.Fatalf("order %s missing atomic source marker: %d", orderNo, version)
		}
	}
}

func TestVirtualPayOrderPersistsAndReadsFrozenEnvironmentAndAmount(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	orders := NewUserOrderModel(db)
	prodEnv, sandboxEnv := 0, 1
	for _, input := range []*VirtualPayOrderInput{
		{UserID: 41, OrderNo: "virtual-prod", Type: "recharge", OrderCategory: "recharge", Amount: 100, AmountFen: 1000, PayMode: "short_series_coin", XPayEnv: &prodEnv},
		{UserID: 41, OrderNo: "virtual-sandbox", Type: "recharge", OrderCategory: "recharge", Amount: 200, AmountFen: 2000, PayMode: "short_series_coin", XPayEnv: &sandboxEnv},
		{UserID: 41, OrderNo: "virtual-legacy", Type: "recharge", OrderCategory: "recharge", Amount: 300, AmountFen: 3000, PayMode: "short_series_coin"},
	} {
		if err := orders.CreateVirtualPayOrder(input); err != nil {
			t.Fatal(err)
		}
	}

	for _, want := range []struct {
		orderNo string
		amount  int64
		env     *int
	}{
		{orderNo: "virtual-prod", amount: 100, env: &prodEnv},
		{orderNo: "virtual-sandbox", amount: 200, env: &sandboxEnv},
		{orderNo: "virtual-legacy", amount: 300, env: nil},
	} {
		meta, err := orders.GetVirtualPayOrderMeta(want.orderNo)
		if err != nil {
			t.Fatal(err)
		}
		if meta.Amount != want.amount {
			t.Fatalf("order %s amount=%d want=%d", want.orderNo, meta.Amount, want.amount)
		}
		if (meta.XPayEnv == nil) != (want.env == nil) {
			t.Fatalf("order %s xpay_env=%v want=%v", want.orderNo, meta.XPayEnv, want.env)
		}
		if want.env != nil && *meta.XPayEnv != *want.env {
			t.Fatalf("order %s xpay_env=%d want=%d", want.orderNo, *meta.XPayEnv, *want.env)
		}
	}
}

func TestDuplicateColumnDetectionIsNarrow(t *testing.T) {
	if !isMySQLDuplicateColumn(&mysql.MySQLError{Number: 1060}) {
		t.Fatal("duplicate column must be ignored")
	}
	if isMySQLDuplicateColumn(&mysql.MySQLError{Number: 1142}) || isMySQLDuplicateColumn(errors.New("duplicate column")) {
		t.Fatal("non-1060 startup errors must not be ignored")
	}
}

func TestUserOrderInitTableCreatesSettlementVersionAndNullableXPayEnvOnFreshSchema(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	if err := NewUserOrderModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	var columnType, nullable, defaultValue string
	if err := db.QueryRow(`SELECT COLUMN_TYPE,IS_NULLABLE,COLUMN_DEFAULT FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='user_orders' AND COLUMN_NAME='settlement_version'`).Scan(&columnType, &nullable, &defaultValue); err != nil {
		t.Fatal(err)
	}
	if columnType != "tinyint unsigned" || nullable != "NO" || defaultValue != "0" {
		t.Fatalf("unexpected settlement_version schema: type=%q nullable=%q default=%q", columnType, nullable, defaultValue)
	}
	var envColumnType, envNullable string
	var envDefault sql.NullString
	if err := db.QueryRow(`SELECT COLUMN_TYPE,IS_NULLABLE,COLUMN_DEFAULT FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='user_orders' AND COLUMN_NAME='xpay_env'`).Scan(&envColumnType, &envNullable, &envDefault); err != nil {
		t.Fatal(err)
	}
	if envColumnType != "tinyint unsigned" || envNullable != "YES" || envDefault.Valid {
		t.Fatalf("unexpected xpay_env schema: type=%q nullable=%q default=%v", envColumnType, envNullable, envDefault)
	}
}

func TestCompensationSelectionPreservesNonRechargeAndSkipsAuditedRecharge(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	if _, err := db.Exec(`INSERT INTO users(id,stones) VALUES(41,10)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,settlement_version,created_at) VALUES
		(41,'cert-delivering','certification','certification',0,'delivering','virtualpay',0,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'recharge-failed-unknown','recharge','recharge',100,'failed','virtualpay',0,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'recharge-delivering','recharge','recharge',100,'delivering','virtualpay',0,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'recharge-review','recharge','recharge',100,'pending','virtualpay',4,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'recharge-provider-closed','recharge','recharge',100,'failed','virtualpay',3,DATE_SUB(NOW(),INTERVAL 10 MINUTE))`); err != nil {
		t.Fatal(err)
	}
	orders, err := NewUserOrderModel(db).ListVirtualPayPendingForCompensation(2, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]bool, len(orders))
	for _, orderNo := range orders {
		got[orderNo] = true
	}
	if len(orders) != 3 || !got["cert-delivering"] || !got["recharge-failed-unknown"] || !got["recharge-delivering"] {
		t.Fatalf("unexpected compensation candidates: %v", orders)
	}
}

func TestCompensationRequiresVerifiedCoinPushForPendingAndFailed(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	if _, err := db.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,settlement_version,created_at) VALUES
		(41,'coin-pending-no-push','recharge','recharge',100,'pending','virtualpay','short_series_coin',5,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'coin-pending-pushed','recharge','recharge',100,'pending','virtualpay','short_series_coin',5,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'coin-failed-no-push','recharge','recharge',100,'failed','virtualpay','short_series_coin',5,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'coin-failed-pushed','recharge','recharge',100,'failed','virtualpay','short_series_coin',5,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'coin-failed-v3-pushed','recharge','recharge',100,'failed','virtualpay','short_series_coin',3,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'coin-failed-v6-pushed','recharge','recharge',100,'failed','virtualpay','short_series_coin',6,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'coin-failed-processed','recharge','recharge',100,'failed','virtualpay','short_series_coin',5,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'coin-delivering-no-push','recharge','recharge',100,'delivering','virtualpay','short_series_coin',0,DATE_SUB(NOW(),INTERVAL 10 MINUTE)),
		(41,'goods-pending-no-push','certification','certification',0,'pending','virtualpay','short_series_goods',0,DATE_SUB(NOW(),INTERVAL 10 MINUTE))`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		if _, err := db.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,settlement_version,created_at) VALUES(41,?,'recharge','recharge',100,'pending','virtualpay','short_series_coin',5,DATE_SUB(NOW(),INTERVAL 20 MINUTE))`, fmt.Sprintf("coin-unpaid-old-%02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO xpay_message_logs(event,out_trade_no,processed) VALUES
		('xpay_coin_pay_notify','coin-pending-pushed',0),
		('xpay_coin_pay_notify','coin-failed-pushed',0),
		('xpay_coin_pay_notify','coin-failed-v3-pushed',0),
		('xpay_coin_pay_notify','coin-failed-v6-pushed',0),
		('xpay_coin_pay_notify','coin-failed-processed',1),
		('xpay_refund_notify','coin-pending-no-push',0)`); err != nil {
		t.Fatal(err)
	}
	orders, err := NewUserOrderModel(db).ListVirtualPayPendingForCompensation(2, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]bool, len(orders))
	for _, orderNo := range orders {
		got[orderNo] = true
	}
	for _, included := range []string{"coin-pending-pushed", "coin-failed-pushed", "coin-failed-v3-pushed", "coin-failed-v6-pushed", "coin-delivering-no-push", "goods-pending-no-push"} {
		if !got[included] {
			t.Fatalf("expected %s in compensation candidates: %v", included, orders)
		}
	}
	for _, excluded := range []string{"coin-pending-no-push", "coin-failed-no-push", "coin-failed-processed", "coin-unpaid-old-00"} {
		if got[excluded] {
			t.Fatalf("unexpected unpaid coin order %s in compensation candidates: %v", excluded, orders)
		}
	}
}

func TestSettleRechargeOrderRejectsPaidAmountMismatchBeforeWriting(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "amount-mismatch", "pending", "recharge", "wechatpay")
	if _, err := db.Exec(`UPDATE user_orders SET amount_fen=1000 WHERE order_no='amount-mismatch'`); err != nil {
		t.Fatal(err)
	}

	_, err := SettleRechargeOrder(db, RechargeSettlementInput{
		OrderNo: "amount-mismatch", PayChannel: "wechatpay", AmountFen: 900, AllowFailed: true,
	}, time.Now())
	if err == nil {
		t.Fatal("expected payment amount mismatch")
	}
	var stones int64
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	if stones != 10 {
		t.Fatalf("mismatched payment changed wallet: %d", stones)
	}
	if _, err := db.Exec(`UPDATE user_orders SET status='success', settlement_version=1 WHERE order_no='amount-mismatch'`); err != nil {
		t.Fatal(err)
	}
	_, err = SettleRechargeOrder(db, RechargeSettlementInput{
		OrderNo: "amount-mismatch", PayChannel: "wechatpay", AmountFen: 900, AllowFailed: true,
	}, time.Now())
	if err == nil {
		t.Fatal("duplicate notification must still validate paid amount")
	}
}

func TestSettleRechargeOrderNeverRevivesRefundTerminalEvenWithCompleteEvidence(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "refunded-terminal", "refunded", "recharge", "virtualpay")
	if _, err := db.Exec(`UPDATE user_orders SET settlement_version=0 WHERE order_no='refunded-terminal'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO stone_records(user_id,type,amount,remark) VALUES(41,'recharge',100,'refunded-terminal')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_memberships(user_id,source_order_no,status,started_at,granted_at,expired_at) VALUES(41,'refunded-terminal','active',NOW(),NOW(),DATE_ADD(NOW(),INTERVAL 30 DAY))`); err != nil {
		t.Fatal(err)
	}
	_, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "refunded-terminal", PayChannel: "virtualpay", AmountFen: 1000, AllowFailed: true}, time.Now())
	if err == nil {
		t.Fatal("refunded order must never be revived")
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM user_orders WHERE order_no='refunded-terminal'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "refunded" {
		t.Fatalf("terminal order changed: %q", status)
	}
	if _, err := db.Exec(`UPDATE user_orders SET status='refunding' WHERE order_no='refunded-terminal'`); err != nil {
		t.Fatal(err)
	}
	if _, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "refunded-terminal", PayChannel: "virtualpay", AmountFen: 1000, AllowFailed: true}, time.Now()); err == nil {
		t.Fatal("refunding order must never be revived")
	}
}

func TestSettleRechargeOrderRequiresSourceMarkerForEmptyHistoricalRows(t *testing.T) {
	for _, status := range []string{"pending", "failed", "delivering"} {
		t.Run(status, func(t *testing.T) {
			db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
			resetRechargeSettlementTables(t, db)
			insertRechargeSettlementOrder(t, db, "historical-empty-"+status, status, "recharge", "virtualpay")
			if _, err := db.Exec(`UPDATE user_orders SET settlement_version=0 WHERE order_no=?`, "historical-empty-"+status); err != nil {
				t.Fatal(err)
			}
			_, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "historical-empty-" + status, PayChannel: "virtualpay", AmountFen: 1000, AllowFailed: true}, time.Now())
			if !errors.Is(err, ErrRechargeSettlementRequiresReview) {
				t.Fatalf("historical %s without evidence should require review, got %v", status, err)
			}
			var version int
			_ = db.QueryRow(`SELECT settlement_version FROM user_orders WHERE order_no=?`, "historical-empty-"+status).Scan(&version)
			if version != 4 {
				t.Fatalf("review marker not persisted: %d", version)
			}
		})
	}
}

func TestSettleRechargeOrderTreatsWrongLedgerAsAmbiguousEvidence(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "wrong-ledger", "failed", "recharge", "virtualpay")
	if _, err := db.Exec(`UPDATE user_orders SET settlement_version=0 WHERE order_no='wrong-ledger'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO stone_records(user_id,type,amount,remark) VALUES(41,'recharge',99,'wrong-ledger'),(99,'recharge',100,'wrong-ledger')`); err != nil {
		t.Fatal(err)
	}
	_, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "wrong-ledger", PayChannel: "virtualpay", AmountFen: 1000, AllowFailed: true}, time.Now())
	if !errors.Is(err, ErrRechargeSettlementRequiresReview) {
		t.Fatalf("wrong ledger must not be treated as no evidence: %v", err)
	}
	var stones int64
	_ = db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones)
	if stones != 10 {
		t.Fatalf("ambiguous wrong ledger caused credit: %d", stones)
	}
}

// A reader can cancel a pending recharge that WeChat has already been paid
// for, because the payment notice arrives late. The attested payment must
// still be honoured, exactly as for a locally timed-out order.
func TestSettleRechargeOrderHonoursAttestedPaymentForACancelledOrder(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "pay-cancelled", "cancelled", "recharge", "virtualpay")
	if _, err := db.Exec(`INSERT INTO membership_plans(plan_code,title,recharge_amount_fen,duration_days) VALUES('month','月卡',1000,30)`); err != nil {
		t.Fatal(err)
	}

	input := RechargeSettlementInput{OrderNo: "pay-cancelled", PayChannel: "virtualpay", AmountFen: 1000, SceneDesc: "虚拟支付充值", AllowFailed: true}
	result, err := SettleRechargeOrder(db, input, time.Date(2026, 12, 8, 5, 0, 0, 0, time.Local))
	if err != nil || !result.Settled {
		t.Fatalf("cancelled settlement: result=%+v err=%v", result, err)
	}
	result, err = SettleRechargeOrder(db, input, time.Date(2026, 12, 8, 5, 1, 0, 0, time.Local))
	if err != nil || !result.AlreadySettled {
		t.Fatalf("duplicate settlement: result=%+v err=%v", result, err)
	}

	var stones, ledgerCount, memberCount int64
	var status string
	var version int
	if err := db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE remark='pay-cancelled' AND type='recharge' AND amount=100`).Scan(&ledgerCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM user_memberships WHERE user_id=41 AND source_order_no='pay-cancelled'`).Scan(&memberCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT status, settlement_version FROM user_orders WHERE order_no='pay-cancelled'`).Scan(&status, &version); err != nil {
		t.Fatal(err)
	}
	if stones != 110 || ledgerCount != 1 || memberCount != 1 || status != "success" || version != RechargeSettlementVersionAtomic {
		t.Fatalf("inconsistent settlement: stones=%d ledger=%d membership=%d status=%q version=%d", stones, ledgerCount, memberCount, status, version)
	}
}

// A cancelled order from before the atomic flow has no trustworthy history:
// its attested payment goes to manual review like any other empty historical
// row instead of failing as an unknown terminal state.
func TestSettleRechargeOrderSendsACancelledLegacyOrderToReview(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "legacy-cancelled", "cancelled", "recharge", "wechatpay")
	if _, err := db.Exec(`UPDATE user_orders SET settlement_version=0 WHERE order_no='legacy-cancelled'`); err != nil {
		t.Fatal(err)
	}

	_, err := SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "legacy-cancelled", PayChannel: "wechatpay", AmountFen: 1000, AllowFailed: true}, time.Now())
	if !errors.Is(err, ErrRechargeSettlementRequiresReview) {
		t.Fatalf("cancelled legacy order without evidence should require review, got %v", err)
	}
	var version int
	var stones int64
	if err := db.QueryRow(`SELECT settlement_version FROM user_orders WHERE order_no='legacy-cancelled'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones); err != nil {
		t.Fatal(err)
	}
	if version != RechargeSettlementVersionManualReview || stones != 10 {
		t.Fatalf("review marker=%d stones=%d", version, stones)
	}
}

// A receipt that contradicts a cancelled order cannot be credited. It must
// still leave the review marker behind, or the payment leaves no trace.
func TestMarkRechargeSettlementReviewFlagsACancelledOrder(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "cancel-inconsistent", "cancelled", "recharge", "virtualpay")

	changed, err := (&UserOrderModel{DB: db}).MarkRechargeSettlementReview("cancel-inconsistent")
	if err != nil || !changed {
		t.Fatalf("cancelled order was not flagged: changed=%v err=%v", changed, err)
	}
	var version int
	var status string
	if err := db.QueryRow(`SELECT status, settlement_version FROM user_orders WHERE order_no='cancel-inconsistent'`).Scan(&status, &version); err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" || version != RechargeSettlementVersionManualReview {
		t.Fatalf("status=%q version=%d", status, version)
	}
}
