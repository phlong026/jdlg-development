package main

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"

	"service/model"
)

func openLegacyCutoverTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("MEMBERSHIP_MYSQL_TEST_DSN"))
	if dsn == "" {
		t.Skip("requires disposable MEMBERSHIP_MYSQL_TEST_DSN")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func execLegacyCutoverSQL(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("exec failed: %v\n%s", err, statement)
		}
	}
}

func TestLegacyDownloadCutoverRollsBackFailureAndKeepsWatermark(t *testing.T) {
	db := openLegacyCutoverTestDB(t)
	execLegacyCutoverSQL(t, db,
		`DROP TRIGGER IF EXISTS fail_legacy_entitlement_insert`,
		`DROP TABLE IF EXISTS legacy_download_entitlements`,
		`DROP TABLE IF EXISTS legacy_download_entitlement_snapshots`,
		`DROP TABLE IF EXISTS user_memberships`,
		`DROP TABLE IF EXISTS user_orders`,
		`CREATE TABLE user_memberships(user_id BIGINT UNSIGNED NOT NULL PRIMARY KEY) ENGINE=InnoDB`,
		`CREATE TABLE user_orders(
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			order_no VARCHAR(64) NOT NULL UNIQUE,
			user_id BIGINT UNSIGNED NOT NULL,
			type VARCHAR(32) NOT NULL,
			status VARCHAR(32) NOT NULL,
			amount BIGINT NOT NULL,
			order_category VARCHAR(32) NOT NULL DEFAULT ''
		) ENGINE=InnoDB`,
		`CREATE TABLE IF NOT EXISTS app_data_migrations(name VARCHAR(255) NOT NULL PRIMARY KEY, executed_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP) ENGINE=InnoDB`,
		`DELETE FROM app_data_migrations WHERE name IN ('legacy_download_entitlements_schema_up.sql','legacy_download_entitlements_watermark_up.sql','legacy_download_entitlements_snapshot.sql')`,
		`INSERT INTO user_orders(order_no,user_id,type,status,amount,order_category) VALUES
			('before-legacy',601,'recharge','success',100,'recharge'),
			('before-managed',602,'recharge','success',100,'recharge')`,
		`INSERT INTO user_memberships(user_id) VALUES(602)`,
	)

	ctx := context.Background()
	if applied, err := runEmbeddedDataMigration(ctx, db, legacyDownloadEntitlementsSchemaUpFile); err != nil || !applied {
		t.Fatalf("schema applied=%v err=%v", applied, err)
	}
	// Recreate the schema shape from the first local P05 commit to prove the
	// watermark upgrade is safe for an environment that already ran schema_up.
	execLegacyCutoverSQL(t, db,
		`ALTER TABLE legacy_download_entitlement_snapshots DROP COLUMN max_order_id`,
		`ALTER TABLE legacy_download_entitlement_snapshots MODIFY COLUMN completed_at DATETIME NOT NULL`,
	)
	if applied, err := runEmbeddedDataMigration(ctx, db, legacyDownloadEntitlementsWatermarkUpFile); err != nil || !applied {
		t.Fatalf("watermark schema applied=%v err=%v", applied, err)
	}
	execLegacyCutoverSQL(t, db, `DELETE FROM app_data_migrations WHERE name='legacy_download_entitlements_watermark_up.sql'`)
	if applied, err := runEmbeddedDataMigration(ctx, db, legacyDownloadEntitlementsWatermarkUpFile); err != nil || !applied {
		t.Fatalf("watermark schema rerun applied=%v err=%v", applied, err)
	}
	execLegacyCutoverSQL(t, db, `
		CREATE TRIGGER fail_legacy_entitlement_insert
		BEFORE INSERT ON legacy_download_entitlements
		FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='forced snapshot failure'
	`)
	if applied, err := runEmbeddedDataMigration(ctx, db, "legacy_download_entitlements_snapshot.sql"); err == nil || applied {
		t.Fatalf("forced failure applied=%v err=%v", applied, err)
	}
	for _, check := range []struct {
		query string
		args  []any
	}{
		{`SELECT COUNT(*) FROM legacy_download_entitlement_snapshots`, nil},
		{`SELECT COUNT(*) FROM legacy_download_entitlements`, nil},
		{`SELECT COUNT(*) FROM app_data_migrations WHERE name=?`, []any{"legacy_download_entitlements_snapshot.sql"}},
	} {
		var count int
		if err := db.QueryRow(check.query, check.args...).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("failed snapshot left committed state: query=%s count=%d", check.query, count)
		}
	}

	execLegacyCutoverSQL(t, db, `DROP TRIGGER fail_legacy_entitlement_insert`)
	if applied, err := runEmbeddedDataMigration(ctx, db, "legacy_download_entitlements_snapshot.sql"); err != nil || !applied {
		t.Fatalf("retry applied=%v err=%v", applied, err)
	}

	var watermark, eligibleCount int64
	var completed int
	if err := db.QueryRow(`
		SELECT max_order_id, eligible_order_count, completed_at IS NOT NULL
		FROM legacy_download_entitlement_snapshots
		WHERE snapshot_key='pre_managed_membership_v1'
	`).Scan(&watermark, &eligibleCount, &completed); err != nil {
		t.Fatal(err)
	}
	if watermark != 2 || eligibleCount != 1 || completed != 1 {
		t.Fatalf("watermark=%d eligible=%d completed=%d", watermark, eligibleCount, completed)
	}

	execLegacyCutoverSQL(t, db,
		`INSERT INTO user_orders(order_no,user_id,type,status,amount,order_category) VALUES
			('after-unmanaged',603,'recharge','success',100,'recharge'),
			('after-managed',604,'recharge','success',100,'recharge')`,
		`INSERT INTO user_memberships(user_id) VALUES(604)`,
		`DELETE FROM app_data_migrations WHERE name='legacy_download_entitlements_snapshot.sql'`,
	)
	if applied, err := runEmbeddedDataMigration(ctx, db, "legacy_download_entitlements_snapshot.sql"); err != nil || !applied {
		t.Fatalf("explicit rerun applied=%v err=%v", applied, err)
	}

	var frozenRows int64
	if err := db.QueryRow(`SELECT COUNT(*) FROM legacy_download_entitlements`).Scan(&frozenRows); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT max_order_id FROM legacy_download_entitlement_snapshots WHERE snapshot_key='pre_managed_membership_v1'`).Scan(&watermark); err != nil {
		t.Fatal(err)
	}
	if frozenRows != 1 || watermark != 2 {
		t.Fatalf("rerun moved frozen set: rows=%d watermark=%d", frozenRows, watermark)
	}

	orders := model.NewUserOrderModel(db)
	legacyBefore, ready, err := orders.LegacyDownloadEntitlement(601)
	if err != nil || !ready || !legacyBefore {
		t.Fatalf("pre-cutover legacy lost: eligible=%v ready=%v err=%v", legacyBefore, ready, err)
	}
	legacyAfter, ready, err := orders.LegacyDownloadEntitlement(603)
	if err != nil || !ready || legacyAfter {
		t.Fatalf("post-cutover unmanaged order entered legacy: eligible=%v ready=%v err=%v", legacyAfter, ready, err)
	}

	var postCutoverGap int64
	if err := db.QueryRow(`
		SELECT COUNT(*)
		FROM user_orders uo
		LEFT JOIN user_memberships um ON um.user_id=uo.user_id
		WHERE uo.id > ? AND uo.type='recharge' AND uo.status='success' AND uo.amount>0
		  AND COALESCE(uo.order_category,'') IN ('','recharge') AND um.user_id IS NULL
	`, watermark).Scan(&postCutoverGap); err != nil {
		t.Fatal(err)
	}
	if postCutoverGap != 1 {
		t.Fatalf("post-cutover audit must expose the unmanaged writer, gaps=%d", postCutoverGap)
	}
}
