package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

const agentNoticeUp = "agent_run_subscriptions_v1_up.sql"
const agentNoticeDown = "agent_run_subscriptions_v1_down.sql"

func TestAgentNotificationSchemaManual(t *testing.T) {
	for _, name := range autoStartupMigrations {
		if name == agentNoticeUp || name == agentNoticeDown {
			t.Fatal("Agent notification schema must remain manual")
		}
	}
	for name, prefix := range map[string]string{agentNoticeUp: "CREATE TABLE IF NOT EXISTS agent_run_subscriptions (", agentNoticeDown: "DROP TABLE IF EXISTS agent_run_subscriptions"} {
		statements := agentMigrationStatements(t, name)
		if len(statements) != 1 || !strings.HasPrefix(statements[0], prefix) {
			t.Fatalf("%s must affect only the subscription table", name)
		}
	}
}

func TestAgentNotificationSchemaMySQL(t *testing.T) {
	db := agentMigrationTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, step := range []struct {
		name  string
		apply bool
	}{{agentNoticeUp, true}, {agentNoticeUp, false}, {agentNoticeDown, true}, {agentNoticeDown, false}, {agentNoticeUp, true}} {
		applied, err := runEmbeddedDataMigration(ctx, db, step.name)
		if err != nil || applied != step.apply {
			t.Fatalf("apply %s: %v %v", step.name, applied, err)
		}
		assertAgentMigrationMarker(t, db, step.name, 1)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO agent_run_subscriptions (run_id,user_id,binding_hash) VALUES(1,2,UNHEX(SHA2('test',256)))"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO agent_run_subscriptions (run_id,user_id,binding_hash) VALUES(1,2,UNHEX(SHA2('test',256)))"); err == nil {
		t.Fatal("duplicate subscription accepted")
	}
}
