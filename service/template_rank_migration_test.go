package main

import (
	"service/internal/testmysql"
	"service/model"
	"testing"
)

func TestSevenRankMigrationMySQL(t *testing.T) {
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	const up = "template_rank_consolidate_up.sql"
	const down = "template_rank_consolidate_down.sql"
	const rank = "template_public_tab_rank_up.sql"
	const unrank = "template_public_tab_rank_down.sql"
	ctx := t.Context()
	if err := model.NewTemplateModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	run := func(name string, want bool) {
		t.Helper()
		ok, err := runEmbeddedDataMigration(ctx, db, name)
		if err != nil || ok != want {
			t.Fatalf("%s applied=%v want=%v err=%v", name, ok, want, err)
		}
	}
	failed := func(name string) {
		t.Helper()
		if ok, err := runEmbeddedDataMigration(ctx, db, name); ok || err == nil {
			t.Fatalf("unsafe migration allowed: %s", name)
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM app_data_migrations WHERE name=?", name).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s failure recorded as success: %d %v", name, n, err)
		}
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	run(down, true)
	run(unrank, true)
	failed(up)
	run(rank, true)
	if ok, err := runAgentSchemaMigration(ctx, db, up, []string{"ALTER TABLE templates DROP INDEX missing_test_index"}); ok || err == nil {
		t.Fatal("failed DDL did not propagate")
	}
	var recorded int
	if err := db.QueryRow("SELECT COUNT(*) FROM app_data_migrations WHERE name=?", up).Scan(&recorded); err != nil || recorded != 0 {
		t.Fatalf("failed DDL incorrectly recorded: %d %v", recorded, err)
	}
	exec("ALTER TABLE templates DROP INDEX idx_like_count, ADD UNIQUE INDEX idx_like_count (like_count)")
	failed(up)
	exec("ALTER TABLE templates DROP INDEX idx_like_count, ADD INDEX idx_like_count (like_count)")
	type result struct {
		ok  bool
		err error
	}
	done := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() { ok, err := runEmbeddedDataMigration(ctx, db, up); done <- result{ok, err} }()
	}
	a, b := <-done, <-done
	if a.err != nil || b.err != nil || a.ok == b.ok {
		t.Fatalf("concurrent apply: %v %v %v %v", a.ok, a.err, b.ok, b.err)
	}
	run(up, false)
	failed(unrank)
	// Simulate interruption after DDL but before the completion receipt.
	exec("DELETE FROM app_data_migrations WHERE name='template_rank_consolidate_up.sql'")
	run(up, true)
	run(down, true)
	run(unrank, true)
	run(rank, true)
	run(up, true)
	run(up, false)
}
