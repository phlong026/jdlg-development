package main

import (
	"slices"
	"testing"

	"service/internal/testmysql"
	"service/model"
)

func TestEightRankPageMigrationMySQL(t *testing.T) {
	const up = "template_rank_pages_up.sql"
	const down = "template_rank_pages_down.sql"
	if slices.Contains(autoStartupMigrations, up) || slices.Contains(autoStartupMigrations, down) {
		t.Fatal("rank rebuild must be explicit")
	}
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	ctx := t.Context()
	if err := model.NewTemplateModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO templates (id,name,category,main_tab,like_count,status,publish_scope,creator,created_at)
    VALUES (1,'a','villa','home',5,'published','square','aa','2026-01-02'),
           (2,'b','villa','home',5,'published','square','bb','2026-01-02'),
           (3,'c','villa','home',999,'published','homepage_only','cc','2026-01-03'),
           (4,'d','villa','home',999,'draft','square','dd','2026-01-03'),
           (5,'e','villa','other',999,'published','square','ee','2026-01-03')`)
	check := func(threshold int) {
		t.Helper()
		var actual int
		if err := db.QueryRowContext(ctx, `SELECT i.merge_threshold FROM information_schema.innodb_indexes i JOIN information_schema.innodb_tables t USING(table_id)
        WHERE t.name=CONCAT(DATABASE(),'/templates') AND i.name='idx_public_tab_rank'`).Scan(&actual); err != nil || actual != threshold {
			t.Fatalf("got threshold %d want %d err=%v", actual, threshold, err)
		}
		var parts int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='templates' AND index_name='idx_public_latest'").Scan(&parts); err != nil || (threshold == 50 && parts != 0) || (threshold == 10 && parts != 4) {
			t.Fatalf("latest index columns=%d err=%v", parts, err)
		}
		var ids string
		if err := db.QueryRowContext(ctx, `SELECT GROUP_CONCAT(id ORDER BY like_count DESC,created_at DESC,id DESC)
        FROM templates FORCE INDEX(idx_public_tab_rank) WHERE status='published' AND main_tab='home' AND publish_scope='square'`).Scan(&ids); err != nil || ids != "2,1" {
			t.Fatalf("ranked IDs %s err=%v", ids, err)
		}
		var rows, likes int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*),SUM(like_count) FROM templates").Scan(&rows, &likes); err != nil || rows != 5 || likes != 3007 {
			t.Fatalf("migration changed counters rows=%d likes=%d err=%v", rows, likes, err)
		}
	}
	run := func(name string, applied bool, threshold int) {
		t.Helper()
		if ok, err := runEmbeddedDataMigration(ctx, db, name); err != nil || ok != applied {
			t.Fatalf("%s applied=%v want=%v err=%v", name, ok, applied, err)
		}
		check(threshold)
	}
	check(50)
	run(up, true, 10)
	run(up, false, 10)
	exec("DELETE FROM app_data_migrations WHERE name='template_rank_pages_up.sql'")
	run(up, true, 10)
	run(down, true, 50)
	run(down, false, 50)
	// Simulate a stale completion marker on the default layout.
	exec("INSERT INTO app_data_migrations(name) VALUES ('template_rank_pages_up.sql')")
	run(up, true, 10)
	run(down, true, 50)
	if ok, err := runAgentSchemaMigration(ctx, db, up, []string{"SELECT 1"}); err == nil || ok {
		t.Fatal("unapplied change recorded")
	}
	exec("ALTER TABLE templates COMMENT='MERGE_THRESHOLD=35'")
	if ok, err := runEmbeddedDataMigration(ctx, db, up); ok || err == nil {
		t.Fatal("overrode table policy")
	}
	exec("ALTER TABLE templates COMMENT=''")
	run("template_rank_consolidate_down.sql", true, 50)
	if ok, err := runEmbeddedDataMigration(ctx, db, up); ok || err == nil {
		t.Fatal("accepted unconsolidated indexes")
	}
	run("template_rank_consolidate_up.sql", true, 50)
	run(up, true, 10)
	run("template_rank_consolidate_down.sql", true, 10)
	if ok, err := runEmbeddedDataMigration(ctx, db, "template_public_tab_rank_down.sql"); ok || err == nil {
		t.Fatal("rank removal orphaned the latest index")
	}
	check(10)
	var registered string
	if err := db.QueryRowContext(ctx, "SELECT name FROM app_data_migrations WHERE name=?", up).Scan(&registered); err != nil || registered != up {
		t.Fatal("page migration receipt lost on rejected rollback", err)
	}
	run(down, true, 50)
	if ok, err := runEmbeddedDataMigration(ctx, db, "template_public_tab_rank_down.sql"); !ok || err != nil {
		t.Fatal("clean rank rollback", err)
	}
	run("template_public_tab_rank_up.sql", true, 50)
	run("template_rank_consolidate_up.sql", true, 50)
	for _, spec := range []string{"(status,publish_scope,created_at,id)", "(status,created_at,id) COMMENT 'template_rank_pages_v1'", "(status,publish_scope,created_at,id) COMMENT 'template_rank_pages_v1'"} {
		exec("ALTER TABLE templates ADD INDEX idx_public_latest " + spec)
		for _, name := range []string{up, down} {
			if ok, err := runEmbeddedDataMigration(ctx, db, name); ok || err == nil {
				t.Fatal("accepted unowned or partial latest index", name, spec)
			}
		}
		exec("ALTER TABLE templates DROP INDEX idx_public_latest")
	}
	const alter = "ALTER TABLE templates DROP INDEX idx_public_tab_rank, ADD INDEX idx_public_tab_rank "
	const rank = "(main_tab,status,publish_scope,like_count DESC,created_at DESC,id DESC)"
	for _, def := range []string{rank + " COMMENT 'owned elsewhere'", rank + " COMMENT 'MERGE_THRESHOLD=20'", "(main_tab,status,publish_scope,like_count DESC,created_at DESC,id)"} {
		exec(alter + def)
		for _, name := range []string{up, down} {
			if ok, err := runEmbeddedDataMigration(ctx, db, name); ok || err == nil {
				t.Fatalf("unsafe %s accepted for %s", name, def)
			}
		}
	}
	exec("ALTER TABLE templates DROP INDEX idx_public_tab_rank")
	if ok, err := runEmbeddedDataMigration(ctx, db, up); ok || err == nil {
		t.Fatal("created missing key")
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM app_data_migrations WHERE name=?", up).Scan(&n); err != nil || n != 0 {
		t.Fatalf("invalid success record count=%d err=%v", n, err)
	}
}
