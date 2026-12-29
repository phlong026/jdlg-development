package model

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestDrawWebConfig(t *testing.T) {
	for _, provider := range []string{"", "gpt-image-2-web", "gpt-image-2-vip"} {
		c := &AIAPIConfig{TaskType: "ai_draw", ProviderCode: provider}
		normalizeAIAPIConfig(c)
		if c.ProtocolType != "openai_image_sync" || (provider != "gpt-image-2-vip" && c.ProviderCode != "gpt-image-2-web") {
			t.Fatalf("unexpected provider %q protocol %q", c.ProviderCode, c.ProtocolType)
		}
	}
}

func TestDrawWebConfigInitMySQL(t *testing.T) {
	for _, legacy := range []string{"", "gpt-image-2-vip", "default", "laozhang", "toapis", "runninghub", "custom"} {
		db := agentAttachmentTestDB(t)
		configs := NewAIAPIConfigModel(db, nil)
		if err := configs.InitTable(); err != nil {
			t.Fatal(err)
		}
		if legacy != "" {
			if _, err := db.Exec("INSERT INTO ai_api_config (task_type,provider_code,api_endpoint,method,is_active) VALUES ('ai_draw',?,'https://api2.laozhang.ai/v1/images/generations','POST',1)", legacy); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < 2; i++ {
			if err := configs.InitTable(); err != nil {
				t.Fatal(err)
			}
			if err := configs.InitDefaultConfigs(""); err != nil {
				t.Fatal(err)
			}
		}
		var count int
		var code string
		if err := db.QueryRow("SELECT COUNT(*), MIN(provider_code) FROM ai_api_config WHERE task_type='ai_draw' AND is_active=1").Scan(&count, &code); err != nil {
			t.Fatal(err)
		}
		expected := "gpt-image-2-web"
		if legacy != "" {
			expected = legacy
		}
		if count != 1 || code != expected {
			t.Fatalf("legacy=%q active=%d provider=%q", legacy, count, code)
		}
	}
}

func TestAIConfigInitDoesNotReactivateChatOrReplaceKeysMySQL(t *testing.T) {
	for _, storedDefault := range []bool{false, true} {
		db := agentAttachmentTestDB(t)
		configs := NewAIAPIConfigModel(db, nil)
		if err := configs.InitTable(); err != nil {
			t.Fatal(err)
		}
		if storedDefault {
			if _, err := db.Exec("INSERT INTO ai_api_config (task_type,provider_code,provider_name,protocol_type,api_endpoint,method,is_active) VALUES ('ai_chat','default','saved','chat_sync','https://api.laozhang.ai/v1/chat/completions','POST',0)"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Exec("INSERT INTO ai_api_config (task_type,provider_code,provider_name,protocol_type,api_endpoint,method,is_active,api_key) VALUES ('ai_chat','ark','selected','chat_sync','https://proxy.example/responses','POST',1,'custom-fixture')"); err != nil {
			t.Fatal(err)
		}
		for n := 0; n < 2; n++ {
			if err := configs.InitTable(); err != nil {
				t.Fatal(err)
			}
			if err := configs.InitDefaultConfigs(""); err != nil {
				t.Fatal(err)
			}
		}
		var active, correct int
		if err := db.QueryRow("SELECT SUM(is_active),SUM(is_active AND provider_code='ark' AND api_key='custom-fixture') FROM ai_api_config WHERE task_type='ai_chat'").Scan(&active, &correct); err != nil {
			t.Fatal(err)
		}
		if active != 1 || correct != 1 {
			t.Errorf("stored default=%v: active providers=%d, selected=%d", storedDefault, active, correct)
		}
		if storedDefault {
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM ai_api_config WHERE task_type='ai_chat' AND provider_code='default' AND provider_name='saved' AND is_active=0").Scan(&n); err != nil || n != 1 {
				t.Errorf("changed existing chat configuration: %v", err)
			}
		}
	}
}

// A deployment without any configuration can use defaults. A disabled row is
// an explicit decision, including after bootstrap and with an old Redis value.
func TestAIAPIConfigDisabledAndStaleCacheMySQL(t *testing.T) {
	for _, kind := range []string{"ai_draw", "ai_chat"} {
		t.Run(kind, func(t *testing.T) {
			db := agentAttachmentTestDB(t)
			cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
			defer cache.Close()
			configs := NewAIAPIConfigModel(db, cache)
			if err := configs.InitTable(); err != nil {
				t.Fatal(err)
			}
			if _, err := configs.GetByTaskType(kind); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("unconfigured %s: %v", kind, err)
			}
			selected := &AIAPIConfig{TaskType: kind, ProviderCode: "custom", APIEndpoint: "https://provider.example/generate", Method: "POST", IsActive: true}
			if err := configs.Upsert(selected); err != nil {
				t.Fatal(err)
			}
			key := "ai_api_config:task_type:" + kind
			cached, err := json.Marshal(selected)
			if err != nil {
				t.Fatal(err)
			}
			stale := func() {
				t.Helper()
				if err := cache.Set(t.Context(), key, cached, time.Hour).Err(); err != nil {
					t.Fatal(err)
				}
			}
			stale()
			selected.IsActive = false
			if err := configs.Upsert(selected); err != nil {
				t.Fatal(err)
			}
			if n, err := cache.Exists(t.Context(), key).Result(); err != nil || n != 0 {
				t.Fatal("save left the active provider cached")
			}
			for _, phase := range []string{"disabled", "stale_cache", "restart", "second_restart"} {
				if phase != "disabled" {
					stale()
				}
				if strings.HasSuffix(phase, "restart") {
					configs = NewAIAPIConfigModel(db, cache)
					if err := configs.InitTable(); err != nil {
						t.Fatal(err)
					}
					if err := configs.InitDefaultConfigs(""); err != nil {
						t.Fatal(err)
					}
				}
				if got, err := configs.GetByTaskType(kind); got != nil || !errors.Is(err, ErrAIProviderDisabled) {
					t.Errorf("%s: disabled provider treated as enabled or missing", phase)
				}
				var active int
				if err := db.QueryRow("SELECT COUNT(*) FROM ai_api_config WHERE task_type=? AND is_active=1", kind).Scan(&active); err != nil || active != 0 {
					t.Errorf("%s: unexpected active=%d err=%v", phase, active, err)
				}
			}
			selected.IsActive = true
			selected.APIEndpoint = "https://replacement.example/generate"
			if err := configs.Upsert(selected); err != nil {
				t.Fatal(err)
			}
			stale()
			if got, err := configs.GetByTaskType(kind); err != nil || got == nil || !got.IsActive || got.APIEndpoint != selected.APIEndpoint {
				t.Error("stale Redis entry overrode the active replacement")
			}
		})
	}
}
