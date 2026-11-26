package main

import (
	"context"
	"testing"
)

func TestAgentDrawMigrationRunnerPartialReplayAndPair(t *testing.T) {
	db := agentMigrationTestDB(t)
	for _, statement := range []string{
		"CREATE TABLE ai_tasks(id BIGINT PRIMARY KEY AUTO_INCREMENT,task_no VARCHAR(40) NOT NULL)",
		"CREATE TABLE user_orders(id BIGINT PRIMARY KEY AUTO_INCREMENT)",
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	statements := agentMigrationStatements(t, agentDrawUpFile)
	partial := append(append([]string{}, statements[:8]...), "THIS IS AN INJECTED SQL FAILURE")
	if applied, err := runAgentSchemaMigration(ctx, db, agentDrawUpFile, partial); err == nil || applied {
		t.Fatal("partial DDL recorded as success")
	}
	assertAgentMigrationMarker(t, db, agentDrawUpFile, 0)
	if applied, err := runEmbeddedDataMigration(ctx, db, agentDrawUpFile); err != nil || !applied {
		t.Fatalf("resume on same-connection DDL runner: %v", err)
	}
	assertAgentMigrationMarker(t, db, agentDrawUpFile, 1)
	if applied, err := runEmbeddedDataMigration(ctx, db, agentDrawUpFile); err != nil || applied {
		t.Fatalf("completed migration replay: %v", err)
	}
	if applied, err := runEmbeddedDataMigration(ctx, db, agentDrawDownFile); err != nil || !applied {
		t.Fatalf("down: %v", err)
	}
	assertAgentMigrationMarker(t, db, agentDrawUpFile, 0)
	assertAgentMigrationMarker(t, db, agentDrawDownFile, 1)
	if applied, err := runEmbeddedDataMigration(ctx, db, agentDrawUpFile); err != nil || !applied {
		t.Fatalf("up after down: %v", err)
	}
	if _, err := db.Exec("INSERT INTO ai_tasks(task_no,agent_run_id) VALUES('agt_1111111111111111111111111111',1)"); err != nil {
		t.Fatal(err)
	}
	if applied, err := runEmbeddedDataMigration(ctx, db, agentDrawDownFile); err == nil || applied {
		t.Fatal("destructive rollback accepted Agent evidence")
	}
	assertAgentMigrationMarker(t, db, agentDrawDownFile, 0)
	var runID int64
	if err := db.QueryRow("SELECT agent_run_id FROM ai_tasks").Scan(&runID); err != nil || runID != 1 {
		t.Fatal("rollback guard removed evidence")
	}
}
