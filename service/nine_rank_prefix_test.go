package main

import (
	"slices"
	"testing"

	"service/internal/testmysql"
	"service/model"
)

func TestNineRankPrefixMigrationMySQL(t *testing.T) {
	const up, down = "template_rank_prefix_up.sql", "template_rank_prefix_down.sql"
	if slices.Contains(autoStartupMigrations, up) || slices.Contains(autoStartupMigrations, down) {
		t.Fatal("unexpected automatic index change")
	}
	ctx := t.Context()
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	initSchema := func() {
		t.Helper()
		if err := model.NewTemplateModel(db).InitTable(); err != nil {
			t.Fatal(err)
		}
	}
	initSchema()
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, applied bool) {
		t.Helper()
		if ok, err := runEmbeddedDataMigration(ctx, db, name); err != nil || ok != applied {
			t.Fatalf("%s got %t want %t err=%v", name, ok, applied, err)
		}
	}
	reject := func(name string) {
		t.Helper()
		if ok, err := runEmbeddedDataMigration(ctx, db, name); err == nil || ok {
			t.Fatal("accepted inconsistent schema", name)
		}
	}
	check := func(prefix int, tag string) {
		t.Helper()
		var keys, rank, download, latest int
		var marker string
		if err := db.QueryRowContext(ctx, `SELECT SUM(index_name='idx_status'), SUM(index_name='idx_public_tab_rank'),
            SUM(index_name='idx_public_download_rank'),SUM(index_name='idx_public_latest'),
            MAX(IF(index_name='idx_public_download_rank',index_comment,''))
            FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='templates'`).Scan(&keys, &rank, &download, &latest, &marker); err != nil || keys != prefix || marker != tag || rank != 6 || download != 5 || latest != 4 {
			t.Fatalf("keys %d %d %d %d tag %q err=%v", keys, rank, download, latest, marker, err)
		}
		var total, likes, downloads int
		var ids string
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*),SUM(like_count),SUM(download_count),
            GROUP_CONCAT(IF(status='published' AND publish_scope='square',id,NULL) ORDER BY download_count DESC,created_at DESC,id DESC)
            FROM templates FORCE INDEX(idx_public_download_rank)`).Scan(&total, &likes, &downloads, &ids); err != nil || total != 4 || likes != 12 || downloads != 24 || ids != "2,1" {
			t.Fatalf("data %d %d %d %q err=%v", total, likes, downloads, ids, err)
		}
	}
	exec(`INSERT INTO templates(id,name,category,status,publish_scope,like_count,download_count,creator,created_at) VALUES
        (1,'a','v','published','square',3,5,'aa','2026-01-02'), (2,'b','v','published','square',3,5,'bb','2026-01-02'),
        (3,'c','v','draft','square',3,7,'cc','2026-01-02'),(4,'d','v','published','homepage_only',3,7,'dd','2026-01-02')`)
	reject(up)
	run(templatePagesUp, true)
	check(1, "")
	if ok, err := runAgentSchemaMigration(ctx, db, up, []string{"SELECT 1"}); ok || err == nil {
		t.Fatal("unapplied change recorded")
	}
	run(up, true)
	const tag = "template_rank_prefix_v1"
	check(0, tag)
	initSchema()
	const ddl = "ALTER TABLE templates DROP INDEX idx_public_download_rank, ADD INDEX idx_public_download_rank (status,publish_scope,download_count,created_at,id)"
	exec(ddl)
	reject(templatePagesDown)
	reject(templateConsolidateDown)
	reject(down)
	exec(ddl + " COMMENT 'template_rank_prefix_v1'")
	check(0, tag)
	run(up, false)
	exec("DELETE FROM app_data_migrations WHERE name='template_rank_prefix_up.sql'")
	reject(templatePagesDown)
	reject(templateConsolidateDown)
	run(up, true)
	run(templatePagesUp, false)
	exec("ALTER TABLE templates ADD INDEX idx_status(status)")
	reject(down)
	reject(up)
	exec("ALTER TABLE templates DROP INDEX idx_status")
	run(down, true)
	run(down, false)
	check(1, "")
	exec("INSERT INTO app_data_migrations(name) VALUES ('template_rank_prefix_up.sql')")
	run(up, true)
	check(0, tag)
	run(down, true)
	exec("ALTER TABLE templates DROP INDEX idx_status")
	reject(up)
	reject(down)
	for _, spec := range []string{"(status) INVISIBLE", "(status(5))", "(status DESC)", "(status,id)", "(status) COMMENT 'manual'", "(publish_scope)"} {
		exec("ALTER TABLE templates ADD INDEX idx_status " + spec)
		reject(up)
		reject(down)
		exec("ALTER TABLE templates DROP INDEX idx_status")
	}
	exec("ALTER TABLE templates ADD INDEX idx_status(status)")

	exec(ddl + " COMMENT 'managed elsewhere'")
	reject(up)
	reject(down)
	exec(ddl)
	check(1, "")
	run(templatePagesDown, true)
	reject(up)
	// Legacy installations without the optional standalone key never
	// opted in to prefix removal. The two original migrations remain reversible.
	exec("ALTER TABLE templates DROP INDEX idx_status")
	run(templatePagesUp, true)
	reject(up)
	run(templatePagesDown, true)
	run(templateConsolidateDown, true)
	run(templateConsolidateUp, true)
}
