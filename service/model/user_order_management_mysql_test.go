package model

import (
	"encoding/json"
	"testing"

	"service/internal/testmysql"
)

func TestManagementExceptionIncludesPersistedManualReviewOrders(t *testing.T) {
	db := testmysql.Open(t, "JDLG_ORDER_REVIEW_TEST_MYSQL_DSN")
	for _, statement := range []string{
		`CREATE TABLE users(id BIGINT UNSIGNED PRIMARY KEY,username VARCHAR(64) NOT NULL,user_type VARCHAR(32) NOT NULL,stones BIGINT NOT NULL DEFAULT 0) ENGINE=InnoDB`,
		`CREATE TABLE user_profiles(user_id BIGINT UNSIGNED PRIMARY KEY,nickname VARCHAR(64) NOT NULL DEFAULT '') ENGINE=InnoDB`,
		`CREATE TABLE user_orders(
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,user_id BIGINT UNSIGNED NOT NULL,designer_user_id BIGINT UNSIGNED NOT NULL DEFAULT 0,template_id BIGINT UNSIGNED NULL,
			order_no VARCHAR(64) NOT NULL UNIQUE,type VARCHAR(32) NOT NULL,order_category VARCHAR(32) NOT NULL DEFAULT '',amount BIGINT NOT NULL DEFAULT 0,status VARCHAR(32) NOT NULL,
			review_status VARCHAR(32) NOT NULL DEFAULT 'not_applicable',title VARCHAR(255) NOT NULL DEFAULT '',description VARCHAR(512) NOT NULL DEFAULT '',pay_channel VARCHAR(16) NOT NULL DEFAULT 'wechatpay',
			pay_mode VARCHAR(32) NULL,product_id VARCHAR(64) NULL,amount_fen BIGINT NULL,deliver_reported TINYINT(1) NOT NULL DEFAULT 0,deliver_report_attempts INT NOT NULL DEFAULT 0,
			openid VARCHAR(64) NULL,xpay_env TINYINT UNSIGNED NULL,settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0,completed_at DATETIME NULL,created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
		`CREATE TABLE wechat_order_evidence(order_no VARCHAR(64) PRIMARY KEY,paid_fee_fen BIGINT NULL,amount_match VARCHAR(32) NOT NULL DEFAULT 'unknown',wxpay_order_id VARCHAR(128) NOT NULL DEFAULT '') ENGINE=InnoDB`,
		`INSERT INTO users VALUES(41,'operator-visible','miniprogram',100)`,
		`INSERT INTO user_profiles VALUES(41,'核对用户')`,
		`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,amount_fen,settlement_version,completed_at,created_at) VALUES
			(41,'review-success','recharge','recharge',100,'success','virtualpay','short_series_coin',1000,4,NOW(),DATE_SUB(NOW(),INTERVAL 1 DAY)),
			(41,'normal-success','recharge','recharge',100,'success','virtualpay','short_series_coin',1000,1,NOW(),NOW())`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	orders, total, err := NewUserOrderModel(db).ListForManagement("", "all", "all", "exception", "all", "", "", 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(orders) != 1 || orders[0].OrderNo != "review-success" {
		t.Fatalf("manual review exception missing: total=%d orders=%+v", total, orders)
	}
	payload, err := json.Marshal(orders[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) == "" || !containsJSONNumber(payload, "settlement_version", 4) {
		t.Fatalf("management item omitted settlement marker: %s", payload)
	}
	detail, err := NewUserOrderModel(db).GetByID(orders[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	detailPayload, _ := json.Marshal(detail)
	if !containsJSONNumber(detailPayload, "settlement_version", 4) {
		t.Fatalf("detail omitted settlement marker: %s", detailPayload)
	}
}

func containsJSONNumber(payload []byte, key string, want float64) bool {
	var values map[string]interface{}
	if json.Unmarshal(payload, &values) != nil {
		return false
	}
	return values[key] == want
}

func TestRefundStaleLookupWithInitializedAndUpgradedOrderTable(t *testing.T) {
	db := testmysql.Open(t, "JDLG_ORDER_REVIEW_TEST_MYSQL_DSN")
	orders := NewUserOrderModel(db)
	if err := orders.InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := orders.ListVirtualPayRefundingStale(10, 10); err != nil {
		t.Fatalf("read newly initialized order table: %v", err)
	}

	// 模拟升级前的订单表，已有一笔退款正在处理。
	if _, err := db.Exec("ALTER TABLE user_orders DROP COLUMN updated_at"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_orders
		(user_id, order_no, type, status, pay_channel, created_at)
		VALUES (1, 'in-flight', 'recharge', 'refunding', 'virtualpay', NOW() - INTERVAL 1 DAY)`); err != nil {
		t.Fatal(err)
	}
	if err := orders.InitTable(); err != nil {
		t.Fatal(err)
	}
	var nullable string
	if err := db.QueryRow(`SELECT IS_NULLABLE FROM information_schema.COLUMNS
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'user_orders' AND COLUMN_NAME = 'updated_at'`).Scan(&nullable); err != nil || nullable != "NO" {
		t.Fatalf("expected a required update time, nullable=%q, err=%v", nullable, err)
	}
	checkStale := func(want int) {
		t.Helper()
		numbers, err := orders.ListVirtualPayRefundingStale(10, 10)
		if err != nil || len(numbers) != want || (want == 1 && numbers[0] != "in-flight") {
			t.Fatalf("expected %d stale refunds, got %v, err=%v", want, numbers, err)
		}
	}
	checkStale(0)
	if _, err := db.Exec(`UPDATE user_orders SET updated_at = NOW() - INTERVAL 11 MINUTE WHERE order_no = 'in-flight'`); err != nil {
		t.Fatal(err)
	}
	if err := orders.InitTable(); err != nil {
		t.Fatal(err)
	}
	checkStale(1)
	if _, err := db.Exec(`UPDATE user_orders SET xpay_refund_wx_id = 'receipt' WHERE order_no = 'in-flight'`); err != nil {
		t.Fatal(err)
	}
	checkStale(0)
}
