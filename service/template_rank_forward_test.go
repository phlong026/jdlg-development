package main

import (
	"slices"
	"strings"
	"testing"

	"service/internal/testmysql"
	"service/model"
)

func TestTemplateRankForwardMySQL(t *testing.T) {
	const up, down = "template_rank_forward_up.sql", "template_rank_forward_down.sql"
	const prefixUp, prefixDown = "template_rank_forward_prefix_up.sql", "template_rank_forward_prefix_down.sql"
	for _, name := range []string{up, down, prefixUp, prefixDown} {
		if slices.Contains(autoStartupMigrations, name) {
			t.Fatal("download rank replacement must be explicit", name)
		}
	}
	ctx := t.Context()
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	if err := model.NewTemplateModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, want bool) {
		t.Helper()
		if applied, err := runEmbeddedDataMigration(ctx, db, name); err != nil || applied != want {
			t.Fatalf("%s applied=%v want=%v err=%v", name, applied, want, err)
		}
	}
	reject := func(name string) {
		t.Helper()
		if ok, err := runEmbeddedDataMigration(ctx, db, name); ok || err == nil {
			t.Fatal("accepted incompatible rank", name)
		}
	}
	exec(`INSERT INTO templates (id,name,category,download_count,like_count,status,publish_scope,creator,created_at)
        WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM s WHERE n<502)
        SELECT n,CONCAT('villa',n),'villa',10,10,IF(n=502,'draft','published'),
          IF(n=501,'homepage_only','square'),'author','2026-01-01 12:00:00' FROM s`)
	check := func(direction, marker string, status int) {
		t.Helper()
		var order, note string
		var standalone int
		if err := db.QueryRowContext(ctx, `SELECT
            GROUP_CONCAT(IF(index_name='idx_public_download_rank',collation,NULL) ORDER BY seq_in_index SEPARATOR ''),
            MAX(IF(index_name='idx_public_download_rank',index_comment,NULL)),SUM(index_name='idx_status')
            FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='templates'`).Scan(&order, &note, &standalone); err != nil || order != direction || note != marker || standalone != status {
			t.Fatalf("order=%s marker=%q idx_status=%d err=%v", order, note, standalone, err)
		}
		var n, likes, downloads int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*),SUM(like_count),SUM(download_count) FROM templates").Scan(&n, &likes, &downloads); err != nil || n != 502 || likes != 5020 || downloads != 5020 {
			t.Fatalf("unexpected counters %d %d %d err=%v", n, likes, downloads, err)
		}
		if direction != "AADDD" && direction != "ADDDD" {
			return
		}
		const page = `SELECT id FROM templates FORCE INDEX(idx_public_download_rank)
            WHERE status='published' AND publish_scope='square' AND (name LIKE '%villa%' OR description LIKE '%villa%')
            ORDER BY download_count DESC,created_at DESC,id DESC LIMIT 24`
		var plan string
		if err := db.QueryRowContext(ctx, "EXPLAIN FORMAT=TREE "+page).Scan(&plan); err != nil || !strings.Contains(plan, "idx_public_download_rank") || strings.Contains(plan, "(reverse)") || strings.Contains(plan, "Sort:") {
			t.Fatalf("not a forward index read: %s err=%v", plan, err)
		}
		rows, err := db.QueryContext(ctx, page)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for want := 500; want > 476; want-- {
			var id int
			if !rows.Next() || rows.Scan(&id) != nil || id != want {
				t.Fatalf("got %d want %d", id, want)
			}
		}
		if rows.Next() || rows.Err() != nil {
			t.Fatal("unexpected page", rows.Err())
		}
	}
	const replace = "ALTER TABLE templates DROP INDEX idx_public_download_rank, ADD INDEX idx_public_download_rank "
	const legacy = "(status,publish_scope,download_count,created_at,id)"
	const native = "(status,publish_scope,download_count DESC,created_at DESC,id DESC)"
	const prefix = "template_rank_prefix_v1"
	check("AADDD", "", 1)
	reject(up)
	reject(down)
	run(templateConsolidateDown, true)
	reject(up)
	run(templateConsolidateUp, true)
	check("AADDD", "", 1)

	// A native descending index is not a rollback target. Even an obsolete
	// receipt must not authorize replacing it with an ascending index.
	exec("INSERT INTO app_data_migrations(name) VALUES (?)", up)
	reject(down)
	check("AADDD", "", 1)
	exec(replace + legacy)
	reject(prefixUp)
	if ok, err := runAgentSchemaMigration(ctx, db, up, []string{"SELECT 1"}); ok || err == nil {
		t.Fatal("recorded a migration without the DDL")
	}
	if ok, err := runAgentSchemaMigration(ctx, db, up, []string{replace + native}); ok || err == nil {
		t.Fatal("recorded a migration without the ownership marker")
	}
	reject(down)
	exec(replace + legacy)
	run(up, true)
	check("AADDD", "template_rank_forward_v1", 1)
	run(up, false)
	exec("DELETE FROM app_data_migrations WHERE name=?", up)
	run(up, true)
	run(down, true)
	check("AAAAA", "", 1)
	run(down, false)

	run(templatePagesUp, true)
	run(templatePrefixUp, true)
	check("ADDDD", prefix, 0)
	reject(prefixDown)
	exec(replace + native + " COMMENT 'template_rank_prefix_v1'")
	reject(prefixUp)
	reject(templatePrefixDown)
	exec(replace + legacy + " COMMENT 'template_rank_prefix_v1'")
	run(templatePrefixUp, false)
	check("AAAAA", prefix, 0)
	reject(up)
	run(prefixUp, true)
	check("ADDDD", "template_rank_prefix_forward_v1", 0)
	run(prefixUp, false)
	run(templatePrefixUp, false)
	exec("ALTER TABLE templates ADD INDEX idx_status(status)")
	reject(prefixDown)
	exec("ALTER TABLE templates DROP INDEX idx_status")
	reject(down)
	reject(templatePagesDown)
	reject(templateConsolidateDown)
	run(prefixDown, true)
	check("AAAAA", prefix, 0)
	run(prefixDown, false)
	run(prefixUp, true)
	run(templatePrefixDown, true)
	check("AADDD", "", 1)
	reject(prefixDown)
	reject(down)
	run(templatePagesDown, true)

	exec(replace + legacy)
	exec("INSERT INTO app_data_migrations(name) VALUES (?)", templatePrefixUp)
	reject(up)
	exec("DELETE FROM app_data_migrations WHERE name=?", templatePrefixUp)
	exec("ALTER TABLE templates COMMENT='MERGE_THRESHOLD=35'")
	reject(up)
	exec("ALTER TABLE templates COMMENT=''")
	for _, def := range []string{
		legacy + " COMMENT 'operator'", native + " COMMENT 'operator'",
		legacy + " COMMENT 'template_rank_forward_v1'", native + " COMMENT 'template_rank_prefix_forward_v1'",
		"(status,publish_scope,download_count DESC,created_at,id DESC)",
		"(status,publish_scope DESC,download_count DESC,created_at DESC,id DESC)",
		"(status(5),publish_scope,download_count,created_at,id)", legacy + " INVISIBLE",
	} {
		exec(replace + def)
		reject(up)
		reject(down)
	}
	exec(replace + legacy)
	exec("ALTER TABLE templates DROP INDEX idx_status, ADD INDEX idx_status(status) COMMENT 'operator'")
	reject(up)
	exec("ALTER TABLE templates DROP INDEX idx_status")
	reject(up)
}

// A comment-only replacement may reuse the old InnoDB tree. The prefix
// migration must really rebuild an incrementally populated descending key.
func TestTemplateRankPrefixRebuildMySQL(t *testing.T) {
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	ctx := t.Context()
	if err := model.NewTemplateModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO templates (id,name,category,download_count,status,publish_scope,creator,created_at)
		WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM s WHERE n<502)
		SELECT n,CONCAT('villa',n),'villa',n,IF(n=502,'draft','published'),
		IF(n=501,'homepage_only','square'),'author',DATE_ADD('2026-01-01',INTERVAL n SECOND) FROM s`); err != nil {
		t.Fatal(err)
	}
	physicalKey := func() int64 {
		t.Helper()
		var id int64
		if err := db.QueryRowContext(ctx, `SELECT i.index_id FROM information_schema.innodb_indexes i
			JOIN information_schema.innodb_tables t ON i.table_id=t.table_id
			WHERE t.name=CONCAT(DATABASE(),'/templates') AND i.name='idx_public_download_rank'`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for _, name := range []string{"template_rank_pages_up.sql", "template_rank_prefix_up.sql", "template_rank_prefix_down.sql"} {
		before := physicalKey()
		if ok, err := runEmbeddedDataMigration(ctx, db, name); err != nil || !ok {
			t.Fatal(name, ok, err)
		}
		after := physicalKey()
		if name != "template_rank_pages_up.sql" && before == after {
			t.Fatalf("%s reused the old download tree %d", name, before)
		}
		if ok, err := runEmbeddedDataMigration(ctx, db, name); err != nil || ok || physicalKey() != after {
			t.Fatal("retry must keep the rebuilt key", name, ok, err)
		}
	}
}
