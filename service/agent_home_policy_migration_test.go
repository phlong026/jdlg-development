package main

import (
	"context"
	"slices"
	"testing"
)

func TestAgentHomeModelPolicyMigrationManual(t *testing.T) {
	for _, n := range []string{agentHomePolicyUpFile, agentHomePolicyDownFile} {
		if slices.Contains(autoStartupMigrations, n) {
			t.Fatal("must never auto-apply", n)
		}
		if len(agentMigrationStatements(t, n)) != 8 {
			t.Fatal("missing idempotent migration statements", n)
		}
	}
}
func TestAgentHomeModelPolicyMigrationMySQL(t *testing.T) {
	db := agentMigrationTestDB(t)
	ctx := context.Background()
	if _, err := runEmbeddedDataMigration(ctx, db, agentSchemaUpFile); err != nil {
		t.Fatal(err)
	}
	// Fresh, legacy/reverted and repeated deployment; base data must stay in place.
	if _, err := db.Exec(`INSERT INTO agent_model_catalog(model_code,display_name,provider_code,model_id) VALUES ('legacy','Legacy','provider','actual')`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{agentHomePolicyUpFile, agentHomePolicyDownFile, agentHomePolicyUpFile, agentHomePolicyUpFile} {
		if _, err := runEmbeddedDataMigration(ctx, db, name); err != nil {
			t.Fatal(name, err)
		}
	}
	var code, effort string
	if err := db.QueryRow("SELECT model_code,reasoning_effort FROM agent_model_catalog WHERE model_code='legacy'").Scan(&code, &effort); err != nil || code != "legacy" || effort != "" {
		t.Fatal(code, effort, err)
	}
}
