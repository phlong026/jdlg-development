package main

import (
	"context"
	"database/sql"
	"testing"
)

const (
	agentToolsUp   = "agent_tools_v1_up.sql"
	agentToolsDown = "agent_tools_v1_down.sql"
)

func TestAgentToolsMigrationsAreEmbeddedAndManualOnly(t *testing.T) {
	files, err := listEmbeddedMigrationFiles()
	if err != nil {
		t.Fatalf("list embedded migrations: %v", err)
	}
	found := map[string]bool{}
	for _, name := range files {
		found[name] = true
	}
	for _, name := range []string{agentToolsUp, agentToolsDown} {
		if !found[name] {
			t.Errorf("agent tools migration missing from embedded FS: %s", name)
		}
	}
	for _, name := range autoStartupMigrations {
		if name == agentToolsUp || name == agentToolsDown {
			t.Fatalf("Agent tools schema migrations must remain manual: %s", name)
		}
	}
}

// agentToolsColumn reports whether the tools migration's table and columns exist.
func agentToolsColumn(t *testing.T, db *sql.DB, table, column string) bool {
	t.Helper()
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? AND column_name=?", table, column).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count == 1
}

func TestAgentToolsMigrationRunnerPartialReplayAndPair(t *testing.T) {
	db := agentMigrationTestDB(t)
	for _, statement := range []string{
		"CREATE TABLE ai_tasks(id BIGINT PRIMARY KEY AUTO_INCREMENT,task_no VARCHAR(40) NOT NULL)",
		"CREATE TABLE agent_artifacts(id BIGINT PRIMARY KEY AUTO_INCREMENT)",
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	statements := agentMigrationStatements(t, agentToolsUp)
	partial := append(append([]string{}, statements[:2]...), "THIS IS AN INJECTED SQL FAILURE")
	if applied, err := runAgentSchemaMigration(ctx, db, agentToolsUp, partial); err == nil || applied {
		t.Fatal("partial DDL recorded as success")
	}
	assertAgentMigrationMarker(t, db, agentToolsUp, 0)
	if applied, err := runEmbeddedDataMigration(ctx, db, agentToolsUp); err != nil || !applied {
		t.Fatalf("resume on same-connection DDL runner: %v", err)
	}
	assertAgentMigrationMarker(t, db, agentToolsUp, 1)
	if !agentToolsColumn(t, db, "agent_tasks", "counters_json") || !agentToolsColumn(t, db, "ai_tasks", "agent_reference_objects") || !agentToolsColumn(t, db, "agent_artifacts", "role") {
		t.Fatal("tools migration did not create its table and columns")
	}
	if applied, err := runEmbeddedDataMigration(ctx, db, agentToolsUp); err != nil || applied {
		t.Fatalf("completed migration replay: %v", err)
	}
	if applied, err := runEmbeddedDataMigration(ctx, db, agentToolsDown); err != nil || !applied {
		t.Fatalf("down: %v", err)
	}
	assertAgentMigrationMarker(t, db, agentToolsUp, 0)
	assertAgentMigrationMarker(t, db, agentToolsDown, 1)
	if agentToolsColumn(t, db, "agent_tasks", "counters_json") || agentToolsColumn(t, db, "ai_tasks", "agent_reference_objects") || agentToolsColumn(t, db, "agent_artifacts", "role") {
		t.Fatal("rollback left tools structures behind")
	}
	if applied, err := runEmbeddedDataMigration(ctx, db, agentToolsUp); err != nil || !applied {
		t.Fatalf("up after down: %v", err)
	}
	if _, err := db.Exec("INSERT INTO agent_tasks(conversation_id,user_id,goal_json) VALUES(1,1,'{}')"); err != nil {
		t.Fatal(err)
	}
	// Task progress is the user's results; rollback must refuse to discard it.
	if applied, err := runEmbeddedDataMigration(ctx, db, agentToolsDown); err == nil || applied {
		t.Fatal("destructive rollback accepted task progress")
	}
	assertAgentMigrationMarker(t, db, agentToolsDown, 0)
	if !agentToolsColumn(t, db, "agent_tasks", "goal_json") {
		t.Fatal("rollback guard removed task progress")
	}
	if _, err := db.Exec("DELETE FROM agent_tasks"); err != nil {
		t.Fatal(err)
	}
	if applied, err := runEmbeddedDataMigration(ctx, db, agentToolsDown); err != nil || !applied {
		t.Fatalf("down after clearing task progress: %v", err)
	}
}
