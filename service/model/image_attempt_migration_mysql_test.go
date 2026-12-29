package model

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"service/internal/testmysql"
)

// Manual migration scripts must run on one connection, including their
// rollback guard. Return SQL errors so refused rollbacks can be asserted.
func runImageBatchMigration(t *testing.T, db *sql.DB, direction string) error {
	t.Helper()
	raw, err := os.ReadFile("../sql/manual/image_attempt_batch_slots_" + direction + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer conn.ExecContext(t.Context(), "UNLOCK TABLES")
	for _, q := range strings.Split(string(raw), ";") {
		if strings.TrimSpace(q) == "" {
			continue
		}
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			return err
		}
	}
	return nil
}

func TestImageBatchSlotsMigrationMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	m := NewAITaskModel(db)
	if err := m.InitTable(); err != nil {
		t.Fatal(err)
	}
	must := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	check := func(q string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRowContext(t.Context(), q).Scan(&n); err != nil || n != want {
			t.Fatalf("got %d want %d (%s): %v", n, want, q, err)
		}
	}
	apply := func(direction string) {
		t.Helper()
		if err := runImageBatchMigration(t, db, direction); err != nil {
			t.Fatal(err)
		}
	}
	const column = "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_image_attempts' AND column_name='batch_slots' AND column_type='tinyint unsigned' AND is_nullable='YES' AND column_default IS NULL"
	const unique = "SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='ai_image_attempts' AND index_name='uq_image_request' AND column_name='request_id' AND non_unique=0"
	check(column, 1)
	apply("up")
	apply("down")
	apply("down")
	check(column, 0)
	must(`INSERT INTO ai_image_attempts(task_no,slot,attempt,model,quality,estimated_usd,request_id,actual_usd,finished_at,reconciled_at)
	       VALUES('legacy',1,1,'seedream-4-5-251128','2K',0,'prior',0.067123,NOW(3),NOW(3)),
	       ('legacy',2,1,'seedream-4-5-251128','2K',0,NULL,NULL,NOW(3),NULL)`)
	if err := m.InitTable(); err != nil {
		t.Fatal(err)
	}
	check(column, 0)
	check(unique, 1)
	if rows, err := m.ImageAttempts(t.Context(), "legacy"); err != nil || len(rows) != 2 {
		t.Fatalf("pre-migration history unavailable: %v", err)
	}
	apply("up")
	apply("up")
	check(column, 1)
	check(unique, 1)
	check("SELECT COUNT(*) FROM ai_image_attempts WHERE batch_slots IS NOT NULL", 0)
	check("SELECT COUNT(*) FROM ai_image_attempts WHERE request_id='prior' AND actual_usd=0.067123", 1)
	apply("down")
	check(column, 0)
	check(unique, 1)
	apply("up")
	must(`INSERT INTO ai_image_attempts(task_no,slot,attempt,model,quality,estimated_usd,batch_slots)
	       VALUES('new-batch',1,1,'seedream-4-5-251128','2K',0,3), ('new-batch',2,1,'seedream-4-5-251128','2K',0,3)`)
	if err := runImageBatchMigration(t, db, "down"); err == nil || !strings.Contains(err.Error(), "image_batch_evidence") {
		t.Fatalf("rollback should explicitly refuse evidence: %v", err)
	}
	check(column, 1)
	check(unique, 1)
	check("SELECT COUNT(*) FROM ai_image_attempts WHERE batch_slots=3", 2)
}
