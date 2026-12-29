package model

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"service/internal/testmysql"
)

// Run the actual maintenance routine in a random, loopback-only schema.
// Never send the DBA script's USE statement to a server.
func TestCertificationMaintenanceSyncMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	for _, init := range []func() error{NewUserModel(db).InitTable, NewUserOrderModel(db).InitTable, NewCertificationApplicationModel(db).InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	check := func(query, want string) {
		t.Helper()
		var got string
		if err := db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("got %q, want %q (%v)", got, want, err)
		}
	}
	raw, err := os.ReadFile("../sql/sync_users_can_withdraw_from_certifications.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(raw), "DELIMITER $$")
	proc, _, end := strings.Cut(body, "$$")
	if !ok || !end || !strings.HasPrefix(strings.TrimSpace(proc), "CREATE PROCEDURE ") || strings.Contains(proc, "USE ") {
		t.Fatal("expected only the isolated maintenance procedure")
	}
	exec(proc)
	exec(`INSERT INTO users(id,username,can_withdraw) VALUES (1,'verified',0),(2,'unverified',1),(3,'held',1),(4,'multiple',0),(5,'pending',1),(6,'legacy-refund',0)`)
	exec(`INSERT INTO certification_applications(id,user_id,type,status,aliyun_passed,refund_review) VALUES
	(1,1,'designer','approved',1,0),(2,2,'designer','approved',0,0),
	(3,3,'designer','approved',1,1),(4,4,'designer','approved',1,1),
	(5,4,'enterprise','approved',1,0),(6,5,'designer','pending_review',1,0),
	(7,6,'designer','approved',1,0)`)
	exec(`INSERT INTO user_orders(user_id,type,order_no,status,description,title) VALUES(6,'certification','old-order','refunded','certification:7','fixture')`)
	const call = "CALL sp_sync_users_can_withdraw_from_certifications()"
	const state = "SELECT GROUP_CONCAT(can_withdraw ORDER BY id) FROM users"
	const backup = "SELECT COUNT(*) FROM user_can_withdraw_sync_backup"
	rows, err := db.QueryContext(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.NextResultSet() || !rows.NextResultSet() || !rows.Next() {
		t.Fatalf("missing guarded rollback: %v", rows.Err())
	}
	var rollback string
	if err := rows.Scan(&rollback); err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	check(state, "1,0,0,1,0,0")
	exec(rollback)
	check(state, "1,0,0,1,0,0")
	check(backup, "5")
	exec(call)
	check(backup, "5")
	exec("UPDATE users SET can_withdraw=1 WHERE id=3")
	exec("CREATE TRIGGER block_repair BEFORE UPDATE ON users FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
	if _, err := db.ExecContext(ctx, call); err == nil || !strings.Contains(err.Error(), "injected") {
		t.Fatalf("missing injected error: %v", err)
	}
	check(state, "1,0,1,1,0,0")
	check(backup, "5")
	exec("DROP TRIGGER block_repair")
	exec(call)
	check(state, "1,0,0,1,0,0")
	check(backup, "6")
	// Only a newly valid approval can justify restoring the old positive
	// value. Unrelated holds and the other eligible account stay unaffected.
	exec("UPDATE certification_applications SET aliyun_passed=1 WHERE id=2")
	exec(rollback)
	check(state, "1,1,0,1,0,0")
	exec(rollback)
	check(state, "1,1,0,1,0,0")
}

// Exercise the exact ALTER on an old table. Columns representing the original
// review must survive. The restart check rejects a known historical refund
// until it is flagged, and must never invent the flag or touch the decision.
func TestCertificationRefundMigrationMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := NewUserOrderModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE certification_applications (
        id BIGINT UNSIGNED PRIMARY KEY, user_id BIGINT UNSIGNED, status VARCHAR(32),aliyun_passed TINYINT,
        reviewed_by BIGINT UNSIGNED NOT NULL DEFAULT 0, reviewed_at DATETIME, admin_remark VARCHAR(50),
        identity_type VARCHAR(64) NOT NULL DEFAULT ''
    ) ENGINE=InnoDB`)
	exec(`INSERT INTO certification_applications (id,user_id,status,aliyun_passed,reviewed_by,reviewed_at,admin_remark)
        VALUES (1,5,'approved',1,42,'2026-01-02 12:34:56','original')`)
	script, err := os.ReadFile("../sql/certification_refund_review_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(script))
	next, err := os.ReadFile("../sql/certification_refund_resolution_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(next))
	var operator int64
	if err := db.QueryRow("SELECT refund_resolved_by FROM certification_applications WHERE id=1").Scan(&operator); err != nil || operator != 0 {
		t.Fatal("unsafe refund resolution default")
	}
	m := NewCertificationApplicationModel(db)
	if err := m.InitTable(); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO user_orders(user_id,type,order_no,status,description,title) VALUES(5,'certification','original','refunded','certification:1','fixture')`)
	if err := m.InitTable(); err == nil || !strings.Contains(err.Error(), "历史认证退款") {
		t.Fatalf("missing refund guard: %v", err)
	}
	for _, held := range []bool{false, true} {
		if held {
			exec("UPDATE certification_applications SET refund_review=1 WHERE id=1")
			if err := m.InitTable(); err != nil {
				t.Fatal(err)
			}
		}
		var ok bool
		err := db.QueryRowContext(ctx, `SELECT status='approved' AND aliyun_passed=1 AND reviewed_by=42 AND reviewed_at='2026-01-02 12:34:56'
           AND admin_remark='original' AND refund_review=? FROM certification_applications WHERE id=1`, held).Scan(&ok)
		if err != nil || !ok {
			t.Fatalf("unexpected change in review audit, held=%v: %v", held, err)
		}
	}
}

// Operators reconcile exactly one verified receipt at a time. The installer
// itself cannot change eligibility or assume every old order is valid.
func TestCertificationHistoricalRefundMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	model := NewCertificationApplicationModel(db)
	for _, init := range []func() error{NewUserModel(db).InitTable, NewUserOrderModel(db).InitTable, NewSupportTicketModel(db).InitTable, model.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,username,can_withdraw) VALUES (1,'one',1),(2,'two',1)`)
	exec(`INSERT INTO certification_applications(id,user_id,type,status,aliyun_passed,reviewed_by,admin_remark) VALUES
   (10,1,'designer','approved',1,53,'original'),(20,2,'designer','approved',1,54,'preserved'),(21,2,'enterprise','approved',1,55,'valid')`)
	exec(`INSERT INTO user_orders(user_id,type,order_no,status,amount_fen,description,title,xpay_refund_wx_id) VALUES
   (1,'certification','ord1','refunded',245,'certification:10','fixture','refund1'),
   (2,'certification','ord2','refunded',246,'certification:20','fixture','refund2'),
   (2,'certification','ord3','success',247,'certification:21','fixture',NULL)`)
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile("../sql/certification_refund_" + name + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	check := func(want string) {
		t.Helper()
		var got string
		if err := db.QueryRowContext(ctx, `SELECT CONCAT(
     (SELECT GROUP_CONCAT(can_withdraw ORDER BY id) FROM users),':',
     (SELECT GROUP_CONCAT(refund_review ORDER BY id) FROM certification_applications),':',
     (SELECT COUNT(*) FROM support_tickets WHERE source_type='external_refund' AND priority='high'),':',
     (SELECT COUNT(*) FROM certification_applications WHERE status='approved' AND reviewed_by IN (53,54,55) AND admin_remark IN ('original','preserved','valid')))`).Scan(&got); err != nil || got != want {
			t.Fatalf("got %s want %s: %v", got, want, err)
		}
	}
	inventory, err := os.ReadFile("../sql/certification_payment_inventory.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range []struct{ after, n int }{{0, 3}, {1, 2}, {3, 0}} {
		entries, err := db.QueryContext(ctx, string(inventory), page.after)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for entries.Next() {
			count++
		}
		if err := entries.Err(); err != nil || count != page.n {
			t.Fatalf("missing reconciliation inventory: %d after %d: %v", count, page.after, err)
		}
		entries.Close()
	}
	preview := read("preflight")
	rows, err := db.QueryContext(ctx, preview)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil || n != 2 {
		t.Fatalf("preflight count %d: %v", n, err)
	}
	rows.Close()
	raw := read("reconcile")
	_, body, ok := strings.Cut(raw, "DELIMITER $$")
	proc, tail, end := strings.Cut(body, "$$")
	if !ok || !end || !strings.HasPrefix(strings.TrimSpace(proc), "CREATE PROCEDURE ") || strings.Contains(strings.ToUpper(tail), "CALL ") {
		t.Fatal("expected installer only")
	}
	exec(proc)
	const call = "CALL sp_reconcile_certification_refund"
	const one = call + "(1,10,'ord1',245,245,0,'refund1')"
	for _, args := range []string{"(2,10,'ord1',245,245,0,'refund1')", "(1,10,'ORD1',245,245,0,'refund1')", "(1,10,'ord1',245,245,0,'bogus')", "(1,10,'ord1',244,244,0,'refund1')", "(1,10,'ord1',NULL,NULL,0,'refund1')", "(2,21,'ord3',247,247,0,'refund3')", "(2,20,'ord2',246,246,0,'')",
		"(1,10,'ord1',245,244,0,'refund1')", "(1,10,'ord1',245,246,-1,'refund1')",
		"(1,10,'ord1',245,NULL,0,'refund1')", "(1,10,'ord1',245,245,NULL,'refund1')",
		"(1,10,'ord1',245,-1,246,'refund1')", "(1,10,'ord1',245,'refund1')"} {
		if _, err := db.ExecContext(ctx, call+args); err == nil {
			t.Fatal("accepted mismatched receipt")
		}
		check("1,1:0,0,0:0:3")
	}
	exec("INSERT INTO user_orders(user_id,type,order_no,status,amount_fen,description,title) VALUES(1,'certification','second','success',245,'certification:10','fixture')")
	if _, err := db.ExecContext(ctx, one); err == nil {
		t.Fatal("a second payment must be reconciled before freezing a historical approval")
	}
	check("1,1:0,0,0:0:3")
	exec("UPDATE user_orders SET status='failed' WHERE order_no='second'")
	exec("CREATE TRIGGER fail_reconcile BEFORE INSERT ON support_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
	if _, err := db.ExecContext(ctx, one); err == nil || !strings.Contains(err.Error(), "injected") {
		t.Fatal(err)
	}
	check("1,1:0,0,0:0:3")
	exec("DROP TRIGGER fail_reconcile")
	exec(one)
	exec("UPDATE support_tickets SET source_payload=JSON_SET(source_payload,'$.refund_fee_fen',199) WHERE source_id='ord1'")
	if _, err := db.ExecContext(ctx, one); err == nil {
		t.Fatal("reconciliation must not replace a conflicting receipt")
	}
	check("0,1:1,0,0:1:3")
	exec("UPDATE support_tickets SET source_payload=JSON_SET(source_payload,'$.refund_fee_fen',245) WHERE source_id='ord1'")
	exec(one)
	check("0,1:1,0,0:1:3")
	if err := model.InitTable(); err == nil {
		t.Fatal("partial reconciliation accepted")
	}
	exec(call + "(2,20,'ord2',246,0,246,'refund2')")
	exec(call + "(2,20,'ord2',246,0,246,'refund2')")
	if _, err := db.ExecContext(ctx, call+"(2,20,'ord2',246,246,0,'refund2')"); err == nil {
		t.Fatal("accepted a different split on replay")
	}
	check("0,1:1,1,0:2:3")
	if err := model.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := model.ResolveRefund(10, 64, "人工核对完成"); err != nil {
		t.Fatal(err)
	}
	exec(one)
	check("0,1:1,1,0:2:3")

	exec("INSERT INTO user_orders(user_id,type,order_no,status,amount_fen,description,title,xpay_refund_wx_id,pay_channel,xpay_env) VALUES(2,'certification','ord4','refunded',100,'certification:21','fixture','refund4','virtualpay',0)")
	exec("UPDATE user_orders SET status='failed' WHERE order_no='ord3'")
	if _, err := db.ExecContext(ctx, call+"(2,21,'ord4',100,0,100,'refund4')"); err == nil {
		t.Fatal("accepted zero-cash virtual payment")
	}
	exec(call + "(2,21,'ord4',100,80,20,'refund4')")
	exec(call + "(2,21,'ord4',100,80,20,'refund4')")
	var split string
	if err := db.QueryRowContext(ctx, `SELECT GROUP_CONCAT(CONCAT_WS('/',source_payload->>'$.order_fee_fen',source_payload->>'$.refund_fee_fen',source_payload->>'$.coupon_fee_fen') ORDER BY source_id) FROM support_tickets WHERE source_type='external_refund'`).Scan(&split); err != nil || split != "245/245/0,246/0/246,100/80/20" {
		t.Fatalf("missing or invented cash or coupon amount: %q %v", split, err)
	}
	check("0,0:1,1,1:3:3")
}

func TestCertificationLegacyReadinessMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, init := range []func() error{NewUserModel(db).InitTable, NewUserOrderModel(db).InitTable, NewCertificationApplicationModel(db).InitTable, NewXPayMessageLogModel(db).InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		"INSERT INTO users(id,username) VALUES(12,'prior')",
		"INSERT INTO certification_applications(id,user_id,type,status,aliyun_passed) VALUES(8,12,'designer','approved',1)",
		"INSERT INTO user_orders(id,user_id,type,order_no,status,amount_fen,description,title,pay_channel,xpay_env) VALUES(1,12,'certification','history','refunded',100,'certification:8','fixture','virtualpay',NULL),(2,12,'certification','paid','success',100,'certification:8','fixture','virtualpay',NULL),(3,12,'certification','known','success',100,'certification:8','fixture','virtualpay',0),(4,12,'recharge','other','success',100,'','fixture','virtualpay',NULL)",
		"INSERT INTO xpay_message_logs(out_trade_no,event,processed,pinned_success,raw_payload) VALUES('history','xpay_refund_notify',1,0,'do-not-expose')",
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile("../sql/certification_legacy_readiness.sql")
	if err != nil {
		t.Fatal(err)
	}
	for offset := 0; offset <= 2; offset++ {
		rows, err := db.QueryContext(ctx, string(raw), offset)
		if err != nil {
			t.Fatal(err)
		}
		id := offset
		for rows.Next() {
			id++
			var order int
			var env, receipt, unpinned, unreviewed bool
			if err := rows.Scan(&order, &env, &receipt, &unpinned, &unreviewed); err != nil {
				t.Fatal(err)
			}
			if order != id || !env || receipt != (id == 1) || unpinned != (id == 1) || unreviewed != (id == 1) {
				t.Fatalf("unexpected evidence for %d: %t %t %t %t", order, env, receipt, unpinned, unreviewed)
			}
		}
		if err := rows.Err(); err != nil || id != 2 {
			t.Fatalf("last order %d: %v", id, err)
		}
		rows.Close()
	}
	if err := NewCertificationApplicationModel(db).InitTable(); err == nil {
		t.Fatal("preflight must not unfreeze historical refunds or permit startup")
	}
	var unchanged bool
	if err := db.QueryRowContext(ctx, "SELECT processed=1 AND pinned_success=0 AND raw_payload='do-not-expose' FROM xpay_message_logs WHERE out_trade_no='history'").Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("preflight mutated callback evidence: %v", err)
	}
}
