package main

import (
	"path/filepath"
	"strings"
	"testing"
)

const agentMigrationUp = "agent_assistant_v1_up.sql"
const agentMigrationDown = "agent_assistant_v1_down.sql"

var agentTables = []string{
	"agent_conversations",
	"agent_runs",
	"agent_messages",
	"agent_run_steps",
	"agent_attachments",
	"agent_artifacts",
	"agent_run_events",
	"agent_model_catalog",
	"agent_model_usage",
}

func TestAgentMigrationsAreEmbeddedAndManualOnly(t *testing.T) {
	files, err := listEmbeddedMigrationFiles()
	if err != nil {
		t.Fatalf("list embedded migrations: %v", err)
	}
	found := map[string]bool{}
	for _, name := range files {
		found[name] = true
	}
	for _, name := range []string{agentMigrationUp, agentMigrationDown} {
		if !found[name] {
			t.Errorf("agent migration missing from embedded FS: %s", name)
		}
	}
	for _, name := range autoStartupMigrations {
		if name == agentMigrationUp || name == agentMigrationDown {
			t.Fatalf("Agent schema migrations must remain manual: %s", name)
		}
	}
}

func TestAgentUpMigrationCreatesAllExpectedTablesWithoutDestructiveSQL(t *testing.T) {
	content, err := embeddedMigrations.ReadFile(filepath.ToSlash(filepath.Join("sql", agentMigrationUp)))
	if err != nil {
		t.Fatalf("read agent up migration: %v", err)
	}
	statements, err := splitSQLStatements(string(content))
	if err != nil {
		t.Fatalf("split agent up migration: %v", err)
	}
	created := map[string]bool{}
	expected := map[string]bool{}
	for _, table := range agentTables {
		expected[strings.ToUpper(table)] = true
	}
	for _, statement := range statements {
		upper := strings.ToUpper(strings.TrimSpace(statement))
		fields := strings.Fields(upper)
		if !strings.HasPrefix(upper, "CREATE TABLE IF NOT EXISTS ") || len(fields) < 7 || fields[6] != "(" {
			t.Errorf("unexpected non-additive statement in Agent up migration: %.100s", statement)
			continue
		}
		table := fields[5]
		if !expected[table] || created[table] {
			t.Errorf("unexpected or duplicate Agent table: %s", table)
		}
		created[table] = true
	}
	if len(statements) != len(agentTables) {
		t.Fatalf("expected %d create statements, got %d", len(agentTables), len(statements))
	}
	for _, table := range agentTables {
		if !created[strings.ToUpper(table)] {
			t.Errorf("Agent up migration does not create %s", table)
		}
	}
}

func TestAgentDownMigrationDropsOnlyAgentTablesInReverseDependencyOrder(t *testing.T) {
	content, err := embeddedMigrations.ReadFile(filepath.ToSlash(filepath.Join("sql", agentMigrationDown)))
	if err != nil {
		t.Fatalf("read agent down migration: %v", err)
	}
	statements, err := splitSQLStatements(string(content))
	if err != nil {
		t.Fatalf("split agent down migration: %v", err)
	}
	if len(statements) != len(agentTables) {
		t.Fatalf("expected %d drop statements, got %d", len(agentTables), len(statements))
	}
	for i, statement := range statements {
		upper := strings.ToUpper(strings.TrimSpace(statement))
		expected := strings.ToUpper(agentTables[len(agentTables)-1-i])
		if upper != "DROP TABLE IF EXISTS "+expected {
			t.Errorf("down migration statement %d should drop %s: %s", i, expected, statement)
		}
	}
}
