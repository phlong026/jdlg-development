package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

func TestAgentProviderMySQLExplicitIdentityAndLegacyIsolation(t *testing.T) {
	db := agentAttachmentTestDB(t)
	legacy := NewAIAPIConfigModel(db, nil)
	if err := legacy.InitTable(); err != nil {
		t.Fatal(err)
	}
	repo := NewAgentProviderModel(db)
	ctx := context.Background()
	first := &AIAPIConfig{TaskType: "ai_agent", ProviderCode: "first", ProviderName: "一号接口", ProtocolType: "openai_responses", IsActive: true, APIEndpoint: "https://api.example.com/v1/responses", Method: "POST", APIKey: "env:AGENT_PROVIDER_KEY_FIRST", APIKeyLocation: "header_bearer", APIKeyName: "Authorization"}
	if err := repo.Save(ctx, first); err != nil {
		t.Fatal(err)
	}
	second := *first
	second.ID = 0
	second.ProviderCode = "second"
	second.APIKey = "env:AGENT_PROVIDER_KEY_SECOND"
	if err := repo.Save(ctx, &second); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, &first.ID, "first")
	if err != nil || !got.IsActive || got.APIKey != first.APIKey {
		t.Fatal("second provider deactivated or changed first")
	}
	if _, err = repo.Get(ctx, &first.ID, "second"); err == nil {
		t.Fatal("wrong provider accepted")
	}
	if _, err = legacy.GetByTaskType("ai_agent"); !errors.Is(err, ErrAgentProviderInvalid) {
		t.Fatal("legacy active fallback accepted Agent task type")
	}
	list, err := legacy.GetAll()
	if err != nil || len(list) != 0 {
		t.Fatalf("legacy list includes Agent %d %v", len(list), err)
	}
	if _, err = db.Exec(`INSERT INTO ai_api_config(task_type,provider_code,protocol_type,api_endpoint,method) VALUES('ai_chat','chat','chat_sync','https://example.com/','POST')`); err != nil {
		t.Fatal(err)
	}
	list, err = legacy.GetAll()
	if err != nil || len(list) != 1 || list[0].TaskType != "ai_chat" {
		t.Fatal("legacy list regression")
	}
	attack := *first
	attack.TaskType = "ai_chat"
	attack.ProviderCode = "rewritten"
	if err = legacy.Upsert(&attack); !errors.Is(err, ErrAgentProviderInvalid) {
		t.Fatal("legacy route rewrote Agent ID")
	}
	got, err = repo.Get(ctx, &first.ID, "first")
	if err != nil || got.APIKey != first.APIKey || got.TaskType != "ai_agent" {
		t.Fatal("Agent provider changed via legacy operation")
	}
	attack = *first
	attack.ProviderCode = "different"
	if err = repo.Save(ctx, &attack); !errors.Is(err, ErrAgentProviderInvalid) {
		t.Fatal("stable provider code changed")
	}
	attack = *first
	attack.APIKey = "test-plaintext-key"
	if err = repo.Save(ctx, &attack); !errors.Is(err, ErrAgentProviderInvalid) {
		t.Fatal("plaintext Agent credential persisted")
	}
	first.IsActive = false
	if err = repo.Save(ctx, first); err != nil {
		t.Fatal(err)
	}
	items, err := repo.List(ctx)
	if err != nil || len(items) != 2 || items[0].IsActive || !items[1].IsActive {
		t.Fatal("provider enable/disable not independent")
	}
}

func TestAgentProviderLegacyCanonicalRejection(t *testing.T) {
	legacy := NewAIAPIConfigModel(nil, nil)
	for _, taskType := range []string{"ai_agent", " ai_agent ", "AI_AGENT", " Ai_Agent\n"} {
		if err := legacy.Upsert(&AIAPIConfig{TaskType: taskType}); !errors.Is(err, ErrAgentProviderInvalid) {
			t.Fatalf("legacy upsert did not reject canonical Agent type %q", taskType)
		}
		if _, err := legacy.GetByTaskType(taskType); !errors.Is(err, ErrAgentProviderInvalid) {
			t.Fatalf("legacy active selector did not reject canonical Agent type %q", taskType)
		}
	}
}

func TestAgentProviderMySQLConcurrentCapacityKeepsListReadable(t *testing.T) {
	db := agentAttachmentTestDB(t)
	if err := NewAIAPIConfigModel(db, nil).InitTable(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 99; i++ {
		if _, err := db.Exec(`INSERT INTO ai_api_config(task_type,provider_code,protocol_type,api_endpoint,method) VALUES('ai_agent',?,'openai_responses','https://api.example.com/v1/responses','POST')`, fmt.Sprintf("seed_%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	repo := NewAgentProviderModel(db)
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results <- repo.Save(context.Background(), &AIAPIConfig{TaskType: "ai_agent", ProviderCode: fmt.Sprintf("new_%d", i), ProviderName: "新增", ProtocolType: "openai_responses", APIEndpoint: "https://api.example.com/v1/responses", Method: "POST", APIKey: "env:AGENT_PROVIDER_KEY_TEST", APIKeyLocation: "header_bearer", APIKeyName: "Authorization"})
		}(i)
	}
	wg.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if !errors.Is(err, ErrAgentProviderInvalid) {
			t.Fatal(err)
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted %d providers into one remaining slot", accepted)
	}
	items, err := repo.List(context.Background())
	if err != nil || len(items) != 100 {
		t.Fatalf("list unreadable at capacity: count=%d error=%v", len(items), err)
	}
}
