package model

import "testing"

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
	for _, legacy := range []string{"", "gpt-image-2-vip", "default", "laozhang"} {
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
