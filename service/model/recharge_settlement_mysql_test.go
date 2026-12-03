package model

import (
	"database/sql"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func openRechargeSettlementTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("JDLG_PAYMENT_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable JDLG_PAYMENT_TEST_MYSQL_DSN")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func resetRechargeSettlementTables(t *testing.T, db *sql.DB) {
	t.Helper()
	statements := []string{
		`DROP TRIGGER IF EXISTS reject_success`,
		`DROP TABLE IF EXISTS user_memberships`,
		`DROP TABLE IF EXISTS membership_plans`,
		`DROP TABLE IF EXISTS stone_records`,
		`DROP TABLE IF EXISTS user_orders`,
		`DROP TABLE IF EXISTS users`,
		`CREATE TABLE users (id BIGINT UNSIGNED PRIMARY KEY, stones BIGINT UNSIGNED NOT NULL) ENGINE=InnoDB`,
		`CREATE TABLE user_orders (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
			user_id BIGINT UNSIGNED NOT NULL,
			order_no VARCHAR(64) NOT NULL UNIQUE,
			type VARCHAR(32) NOT NULL,
			order_category VARCHAR(32) NOT NULL DEFAULT '',
			amount BIGINT NOT NULL,
			status VARCHAR(32) NOT NULL,
			pay_channel VARCHAR(16) NOT NULL,
			amount_fen BIGINT NULL,
			settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0,
			completed_at DATETIME NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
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
	if _, err := db.Exec(`INSERT INTO user_orders(user_id, order_no, type, order_category, amount, status, pay_channel) VALUES(41, ?, 'recharge', ?, 100, ?, ?)`, orderNo, category, status, channel); err != nil {
		t.Fatal(err)
	}
}

func TestSettleRechargeOrderCommitsWalletLedgerMembershipAndStatusOnce(t *testing.T) {
	db := openRechargeSettlementTestDB(t)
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
	db := openRechargeSettlementTestDB(t)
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
	db := openRechargeSettlementTestDB(t)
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
	db := openRechargeSettlementTestDB(t)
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

func TestSettleRechargeOrderSeparatesEnterpriseAndAmbiguousHistory(t *testing.T) {
	db := openRechargeSettlementTestDB(t)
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
	_, err = SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "ambiguous", PayChannel: "virtualpay", AmountFen: 1000}, time.Now())
	if !errors.Is(err, ErrRechargeSettlementRequiresReview) {
		t.Fatalf("ambiguous delivering order should require review, got %v", err)
	}

	resetRechargeSettlementTables(t, db)
	insertRechargeSettlementOrder(t, db, "legacy-success", "success", "recharge", "wechatpay")
	_, err = SettleRechargeOrder(db, RechargeSettlementInput{OrderNo: "legacy-success", PayChannel: "wechatpay", AmountFen: 1000, AllowFailed: true}, time.Now())
	if !errors.Is(err, ErrRechargeSettlementRequiresReview) {
		t.Fatalf("legacy success without atomic marker should require review, got %v", err)
	}
}

func TestSettleRechargeOrderLetsSignedLegacySuccessRecoverFailedOrder(t *testing.T) {
	db := openRechargeSettlementTestDB(t)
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

func TestSettleRechargeOrderRejectsPaidAmountMismatchBeforeWriting(t *testing.T) {
	db := openRechargeSettlementTestDB(t)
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
