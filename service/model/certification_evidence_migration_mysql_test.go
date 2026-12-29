package model

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"service/internal/testmysql"
)

func TestCertificationEvidenceMigrationMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE user_orders (id BIGINT PRIMARY KEY, status VARCHAR(32) NOT NULL) ENGINE=InnoDB")
	exec("CREATE TABLE xpay_message_logs (id BIGINT PRIMARY KEY, processed TINYINT(1) NOT NULL, raw_payload MEDIUMTEXT) ENGINE=InnoDB")
	exec("INSERT INTO user_orders VALUES (1,'refunded'),(2,'success')")
	exec("INSERT INTO xpay_message_logs VALUES (1,1,'old'),(2,0,'pending')")
	script, err := os.ReadFile("../sql/certification_payment_evidence_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, ddl := range strings.Split(string(script), ";") {
		if strings.TrimSpace(ddl) != "" {
			exec(ddl)
		}
	}
	for _, q := range []string{
		"SELECT COUNT(*) FROM user_orders WHERE (id,status) IN ((1,'refunded'),(2,'success')) AND updated_at IS NOT NULL AND settlement_version=0 AND xpay_env IS NULL AND xpay_refund_id IS NULL AND xpay_refund_wx_id IS NULL",
		"SELECT COUNT(*) FROM xpay_message_logs WHERE (id,processed,raw_payload) IN ((1,1,'old'),(2,0,'pending')) AND pinned_success=0",
	} {
		var n int
		if err := db.QueryRowContext(ctx, q).Scan(&n); err != nil || n != 2 {
			t.Fatalf("migration changed historical evidence: got %d, error %v", n, err)
		}
	}
}
