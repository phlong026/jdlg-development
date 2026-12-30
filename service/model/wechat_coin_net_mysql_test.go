package model

import (
	"testing"

	"service/internal/testmysql"
)

// Each recharge has a single mutable order row. A full refund removes
// that row's contribution, but must not subtract a second refund entry.
func TestWechatCoinMirrorNetOfWholeRefundsMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_ORDER_REVIEW_TEST_MYSQL_DSN")
	orders := NewUserOrderModel(db)
	if err := orders.InitTable(); err != nil {
		t.Fatal(err)
	}
	exec := func(s string, args ...any) {
		t.Helper()
		if _, err := db.Exec(s, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE users (id BIGINT UNSIGNED PRIMARY KEY, username VARCHAR(64),user_type VARCHAR(32),stones BIGINT NOT NULL)")
	exec("INSERT INTO users VALUES(11,'first','miniprogram',37),(12,'second','miniprogram',13),(13,'admin','management',900)")
	add := func(no string, user, amount int64, kind, channel, mode, status string) {
		t.Helper()
		exec("INSERT INTO user_orders(order_no,user_id,amount,amount_fen,type,pay_channel,pay_mode,status) VALUES(?,?,?,?,?,?,?,?)", no, user, amount, amount*10, kind, channel, mode, status)
	}
	credit := func(no string, user, amount int64) {
		add(no, user, amount, "recharge", "virtualpay", "short_series_coin", "success")
	}
	check := func(stage string, a, b int64) {
		t.Helper()
		individual, err := orders.WechatCoinMirrorByUser(11)
		if err != nil {
			t.Fatal(err)
		}
		batch, err := orders.WechatCoinMirrorByUsers([]int64{11, 12, 11, 99})
		if err != nil {
			t.Fatal(err)
		}
		stats, err := orders.FundStatsForManagement()
		if err != nil {
			t.Fatal(err)
		}
		if individual != a || batch[11] != a || batch[12] != b || batch[99] != 0 || stats.WechatMirrorTotal != a+b || stats.LocalStonesTotal != 50 {
			t.Errorf("%s single=%d batch=%v site=%d local=%d, want single=%d second=%d site=%d local=50", stage, individual, batch, stats.WechatMirrorTotal, stats.LocalStonesTotal, a, b, a+b)
		}
	}
	check("empty", 0, 0)
	credit("first", 11, 100)
	check("credited", 100, 0)
	exec("UPDATE user_orders SET status='refunding' WHERE order_no='first'")
	check("in flight", 0, 0)
	exec("UPDATE user_orders SET status='refunded' WHERE order_no='first'")
	check("full refund", 0, 0)
	credit("second", 11, 60)
	credit("third", 12, 45)
	credit("fourth", 12, 90)
	exec("UPDATE user_orders SET status='refunded' WHERE order_no='fourth'")
	add("goods", 11, 999, "recharge", "virtualpay", "short_series_goods", "success")
	add("other-provider", 11, 999, "recharge", "wechat", "short_series_coin", "success")
	add("non-recharge", 11, 999, "certification", "virtualpay", "short_series_coin", "success")
	add("failed", 12, 999, "recharge", "virtualpay", "short_series_coin", "failed")
	add("pending", 12, 999, "recharge", "virtualpay", "short_series_coin", "pending")
	check("mixed", 60, 45)
	exec("UPDATE user_orders SET status='refunded' WHERE order_no='second'")
	credit("fifth", 11, 8)
	check("credit after refund", 8, 45)
	var count, sum int64
	if err := db.QueryRow("SELECT COUNT(*),SUM(amount) FROM user_orders WHERE status='refunded'").Scan(&count, &sum); err != nil || count != 3 || sum != 250 {
		t.Fatalf("historical rows changed count=%d sum=%d err=%v", count, sum, err)
	}
}
