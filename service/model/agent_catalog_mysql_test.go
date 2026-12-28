package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func agentCatalogTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := agentAttachmentTestDB(t)
	if err := NewAIAPIConfigModel(db, nil).InitTable(); err != nil {
		t.Fatal(err)
	}
	return db
}

func agentCatalogProviderFixture(t *testing.T, db *sql.DB, code string, active bool) *AIAPIConfig {
	t.Helper()
	cfg := &AIAPIConfig{TaskType: "ai_agent", ProviderCode: code, ProviderName: "测试供应商", ProtocolType: "openai_responses", IsActive: active,
		APIEndpoint: "https://api.example.test/v1", Method: "POST", APIKey: "env:AGENT_PROVIDER_KEY_TEST", APIKeyLocation: "header_bearer", APIKeyName: "Authorization", Headers: "{}"}
	if err := NewAgentProviderModel(db).Save(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func agentCatalogFixture(code string, provider *AIAPIConfig) *AgentModelCatalog {
	return &AgentModelCatalog{ModelCode: code, DisplayName: "灵光模型", ProviderCode: provider.ProviderCode, APIConfigID: &provider.ID, ModelID: "gpt-test",
		CapabilityJSON: `["text","image_input","pdf_input","function_call"]`, IsEnabled: true, IsDefault: true, Currency: "USD",
		InputPricePerMillion: 2500000, CachedInputPricePerMillion: 1250000, OutputPricePerMillion: 10000000}
}

func TestAgentCatalogMySQLDefaultsAndFilters(t *testing.T) {
	db := agentCatalogTestDB(t)
	m := NewAgentCatalogModel(db)
	ctx := context.Background()
	p := agentCatalogProviderFixture(t, db, "provider_a", true)
	a, b := agentCatalogFixture("model_a", p), agentCatalogFixture("model_b", p)
	a.SortOrder = 20
	b.SortOrder = 10
	for _, c := range []*AgentModelCatalog{a, b} {
		if err := m.Save(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	old, err := m.Get(ctx, "model_a")
	if err != nil || old.IsDefault {
		t.Fatalf("previous default not cleared: %+v %v", old, err)
	}
	active, err := m.List(ctx, true)
	if err != nil || len(active) != 2 || active[0].ModelCode != "model_b" || !active[0].IsDefault {
		t.Fatalf("sorted enabled catalog: %+v %v", active, err)
	}
	c := agentCatalogFixture("disabled", p)
	c.IsEnabled = false
	c.IsDefault = false
	if err := m.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	all, err := m.List(ctx, false)
	if err != nil || len(all) != 3 {
		t.Fatalf("full catalog: %+v %v", all, err)
	}
	active, err = m.List(ctx, true)
	if err != nil || len(active) != 2 {
		t.Fatalf("disabled model exposed: %+v %v", active, err)
	}
	encoded, err := json.Marshal(all)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), p.APIKey) || strings.Contains(string(encoded), p.APIEndpoint) || strings.Contains(string(encoded), "api_key") {
		t.Fatal("provider secret/reference leaked in catalog")
	}
	bad := *b
	bad.IsEnabled = false
	if err := m.Save(ctx, &bad); !errors.Is(err, ErrAgentCatalogInvalid) {
		t.Fatalf("disabled default accepted: %v", err)
	}
	bad = *b
	bad.ID = a.ID
	if err := m.Save(ctx, &bad); !errors.Is(err, ErrAgentCatalogConflict) {
		t.Fatalf("mismatched identity accepted: %v", err)
	}
	// Nullable pre-existing capability JSON must not crash a read.
	if _, err := db.Exec("UPDATE agent_model_catalog SET capability_json=NULL WHERE id=?", c.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := m.Get(ctx, c.ModelCode)
	if err != nil || loaded.CapabilityJSON != "[]" {
		t.Fatalf("nullable capability scan: %+v %v", loaded, err)
	}
	if _, err := m.Get(ctx, "MODEL_A"); !errors.Is(err, ErrAgentCatalogNotFound) {
		t.Fatalf("noncanonical code accepted: %v", err)
	}
}

func TestAgentCatalogMySQLConcurrentDefaultSelection(t *testing.T) {
	db := agentCatalogTestDB(t)
	m := NewAgentCatalogModel(db)
	p := agentCatalogProviderFixture(t, db, "provider_a", true)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	start := make(chan struct{})
	results := make(chan error, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results <- m.Save(ctx, agentCatalogFixture(fmt.Sprintf("model_%d", i), p))
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	var total, defaults int
	if err := db.QueryRow("SELECT COUNT(*),SUM(is_default) FROM agent_model_catalog").Scan(&total, &defaults); err != nil || total != 8 || defaults != 1 {
		t.Fatalf("competing defaults: total=%d defaults=%d err=%v", total, defaults, err)
	}
}

func TestAgentCatalogMySQLProviderBindingAndRunSnapshot(t *testing.T) {
	db := agentCatalogTestDB(t)
	m := NewAgentCatalogModel(db)
	ctx := context.Background()
	a := agentCatalogProviderFixture(t, db, "provider_a", true)
	b := agentCatalogProviderFixture(t, db, "provider_b", true)
	inactive := agentCatalogProviderFixture(t, db, "inactive", false)
	c := agentCatalogFixture("model_a", a)
	c.APIConfigID = nil
	if err := m.Save(ctx, c); err != nil {
		t.Fatalf("provider-code lookup without ID: %v", err)
	}
	bad := *c
	bad.APIConfigID = &b.ID
	if err := m.Save(ctx, &bad); !errors.Is(err, ErrAgentCatalogInvalid) {
		t.Fatalf("wrong provider ID accepted: %v", err)
	}
	bad = *agentCatalogFixture("inactive_model", inactive)
	if err := m.Save(ctx, &bad); !errors.Is(err, ErrAgentCatalogInvalid) {
		t.Fatalf("inactive enabled provider accepted: %v", err)
	}
	bad.IsEnabled = false
	bad.IsDefault = false
	if err := m.Save(ctx, &bad); err != nil {
		t.Fatalf("disabled configuration cannot be prepared: %v", err)
	}
	// An ai_chat configuration must never become an Agent fallback.
	res, err := db.Exec(`INSERT INTO ai_api_config(task_type,provider_code,provider_name,protocol_type,api_endpoint,api_key)
		VALUES('ai_chat','provider_a','legacy','chat_sync','https://legacy.example.test','legacy-placeholder')`)
	if err != nil {
		t.Fatal(err)
	}
	legacyID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	bad = *c
	bad.APIConfigID = &legacyID
	if err := m.Save(ctx, &bad); !errors.Is(err, ErrAgentCatalogInvalid) {
		t.Fatalf("legacy fallback accepted: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO agent_runs(task_no,conversation_id,user_id,model_code,provider_code,model_id,user_prompt,idempotency_key)
		VALUES('run_snapshot',1,1,?,'provider_a','gpt-test','test','snapshot-key')`, c.ModelCode); err != nil {
		t.Fatal(err)
	}
	c.ProviderCode = b.ProviderCode
	c.APIConfigID = &b.ID
	c.ModelID = "gpt-test-new"
	if err := m.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	var provider, modelID string
	if err := db.QueryRow("SELECT provider_code,model_id FROM agent_runs WHERE task_no='run_snapshot'").Scan(&provider, &modelID); err != nil || provider != "provider_a" || modelID != "gpt-test" {
		t.Fatalf("catalog update rewrote existing Run identity: %s %s %v", provider, modelID, err)
	}
	if _, err := db.Exec("UPDATE ai_api_config SET api_key='raw-key-must-not-bind' WHERE id=?", b.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Save(ctx, c); !errors.Is(err, ErrAgentCatalogInvalid) {
		t.Fatalf("plaintext credential binding accepted: %v", err)
	}
}

func TestAgentCatalogMySQLHomePolicyAtomicAndStaleEdit(t *testing.T) {
	db := agentCatalogTestDB(t)
	ctx := context.Background()
	m := NewAgentCatalogModel(db)
	p := agentCatalogProviderFixture(t, db, "provider_a", true)
	a, b := agentCatalogFixture("home_a", p), agentCatalogFixture("home_b", p)
	b.IsDefault = false
	b.ReasoningEffortsJSON = `["low","high"]`
	for _, entry := range []*AgentModelCatalog{a, b} {
		if err := m.Save(ctx, entry); err != nil {
			t.Fatal(err)
		}
	}
	before, err := m.Get(ctx, b.ModelCode)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.SetHome(ctx, *before, "low"); err != nil {
		t.Fatal(err)
	}
	selected, err := m.Get(ctx, b.ModelCode)
	if err != nil || !selected.IsDefault || selected.ReasoningEffort != "low" {
		t.Fatal(selected, err)
	}
	beforeB := *selected
	selected.InputPricePerMillion++
	if err = m.Save(ctx, selected); err != nil {
		t.Fatal(err)
	}
	if err = m.SetHome(ctx, beforeB, "high"); !errors.Is(err, ErrAgentCatalogConflict) {
		t.Fatalf("stale catalog accepted: %v", err)
	}
	got, err := m.Get(ctx, b.ModelCode)
	if err != nil || got.InputPricePerMillion != beforeB.InputPricePerMillion+1 || got.ReasoningEffort != "low" {
		t.Fatal(got, err)
	}
	old, err := m.Get(ctx, a.ModelCode)
	if err != nil || old.IsDefault {
		t.Fatal("two effective defaults", old, err)
	}
}
