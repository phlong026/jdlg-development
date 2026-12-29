package notification

import (
	"database/sql"
	"testing"

	"service/internal/testmysql"
)

func TestNotificationRecoveryErasedEvidenceMigrationMySQL(t *testing.T) {
	schema := func(db *sql.DB) string {
		t.Helper()
		var name, definition string
		if err := db.QueryRowContext(t.Context(), "SHOW CREATE TABLE mini_notification_erased_evidence").Scan(&name, &definition); err != nil {
			t.Fatal(err)
		}
		return definition
	}
	fresh := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	testmysql.Apply(t, fresh, "share_tracking_up.sql", "phase3_notifications_up.sql")
	expected := schema(fresh)
	upgraded := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	const migration = "phase3_notification_erased_evidence_up.sql"
	testmysql.Apply(t, upgraded, migration)
	if schema(upgraded) != expected {
		t.Fatal("existing and fresh databases disagree on anonymous receipt storage")
	}
	if _, err := upgraded.ExecContext(t.Context(), "INSERT INTO mini_notification_erased_evidence(tenant_id,attempt_hash,dispatch_state,created_at) VALUES('test',REPEAT('a',64),'unknown',UTC_TIMESTAMP(6))"); err != nil {
		t.Fatal(err)
	}
	testmysql.Apply(t, upgraded, migration)
	var count int
	if err := upgraded.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM mini_notification_erased_evidence WHERE tenant_id='test' AND attempt_hash=REPEAT('a',64) AND dispatch_state='unknown'").Scan(&count); err != nil || count != 1 || schema(upgraded) != expected {
		t.Fatalf("reapplying migration changed existing evidence or schema: count=%d err=%v", count, err)
	}
}
