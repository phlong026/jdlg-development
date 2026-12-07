package main

import (
	"context"
	"testing"

	"service/internal/testmysql"
)

func TestLegacyDownloadEntitlementMigrationsFreezeOnce(t *testing.T) {
	db := testmysql.Open(t, "MEMBERSHIP_MYSQL_TEST_DSN")
	for _, statement := range []string{
		`CREATE TABLE user_memberships(user_id BIGINT UNSIGNED NOT NULL PRIMARY KEY) ENGINE=InnoDB`,
		`CREATE TABLE user_orders(id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, order_no VARCHAR(64) NOT NULL UNIQUE, user_id BIGINT UNSIGNED NOT NULL, type VARCHAR(32) NOT NULL, status VARCHAR(32) NOT NULL, amount BIGINT NOT NULL, settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0, order_category VARCHAR(32) NOT NULL DEFAULT '') ENGINE=InnoDB`,
		`CREATE TABLE IF NOT EXISTS app_data_migrations(name VARCHAR(255) NOT NULL PRIMARY KEY, executed_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP) ENGINE=InnoDB`,
		`INSERT INTO user_orders(order_no,user_id,type,status,amount,order_category) VALUES('eligible-before',501,'recharge','success',100,'recharge'),('zero-before',502,'recharge','success',0,'recharge'),('enterprise-before',503,'recharge','success',100,'enterprise')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	ctx := context.Background()
	if applied, err := runEmbeddedDataMigration(ctx, db, legacyDownloadEntitlementsSchemaUpFile); err != nil || !applied {
		t.Fatalf("schema migration applied=%v err=%v", applied, err)
	}
	if applied, err := runEmbeddedDataMigration(ctx, db, "legacy_download_entitlements_snapshot.sql"); err != nil || !applied {
		t.Fatalf("snapshot migration applied=%v err=%v", applied, err)
	}
	if _, err := db.Exec(`INSERT INTO user_orders(order_no,user_id,type,status,amount,order_category) VALUES('eligible-after',504,'recharge','success',100,'recharge')`); err != nil {
		t.Fatal(err)
	}
	if applied, err := runEmbeddedDataMigration(ctx, db, "legacy_download_entitlements_snapshot.sql"); err != nil || applied {
		t.Fatalf("snapshot retry applied=%v err=%v", applied, err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM legacy_download_entitlements`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("frozen rows=%d, want only the one eligible pre-snapshot order", count)
	}
}
