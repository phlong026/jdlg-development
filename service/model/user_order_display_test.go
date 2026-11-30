package model

import (
	"database/sql"
	"net"
	"os"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestUserOrderAmountInStones(t *testing.T) {
	for _, tc := range []struct {
		name  string
		order UserOrder
		want  float64
	}{
		{"stored recharge stones", UserOrder{Type: "recharge", Amount: 500, AmountFen: 5000}, 500},
		{"consumption keeps its sign", UserOrder{Type: "consume", Amount: -20}, -20},
		{"withdrawal keeps its sign", UserOrder{Type: "withdraw", Amount: -100}, -100},
		{"legacy cash certification uses yuan", UserOrder{Type: "certification", Amount: 109}, 1090},
		{"virtual cash certification uses exact fen", UserOrder{OrderCategory: "certification", AmountFen: 1999}, 199.9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.order.AmountInStones(10); got != tc.want {
				t.Fatalf("amount in stones = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUserOrderSummaryNormalizesMixedAmountsMySQL(t *testing.T) {
	dsn := os.Getenv("JDLG_ORDER_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires a disposable local order test schema")
	}
	config, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	host, _, err := net.SplitHostPort(config.Addr)
	if err != nil || config.DBName != "jdlg_order_feedback_test" || host != "127.0.0.1" {
		t.Fatal("expected disposable local jdlg_order_feedback_test schema")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// A temporary table pins all operations to this connection and disappears on close.
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TEMPORARY TABLE user_orders (
        user_id BIGINT, type VARCHAR(32), order_category VARCHAR(32), amount BIGINT,
        amount_fen BIGINT NULL, created_at DATETIME, user_deleted BOOL
    )`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO user_orders VALUES
        (1, 'recharge', 'recharge', 500, 5000, NOW() - INTERVAL 2 MONTH, FALSE),
        (1, 'consume', 'ai', -20, NULL, NOW(), FALSE),
        (1, 'certification', 'certification', 0, 1999, NOW(), FALSE),
        (1, 'certification', 'certification', 109, NULL, NOW(), FALSE),
        (1, 'recharge', 'recharge', 3000, NULL, NOW(), TRUE),
        (2, 'recharge', 'recharge', 3000, NULL, NOW(), FALSE)`)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := NewUserOrderModel(db).Summary(1, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := UserOrderSummary{TotalOrders: 4, TotalAmount: 629, MonthOrders: 3, MonthAmount: 129, TotalStones: 1809.9, MonthStones: 1309.9}
	if summary != want {
		t.Fatalf("summary = %+v, want %+v", summary, want)
	}
}
