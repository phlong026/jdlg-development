package component

import (
	"service/config"
	"testing"
)

func TestRuntimeLaoZhangChatUsesEnvironmentKey(t *testing.T) {
	processor := &AITaskProcessor{cfg: &config.Config{}}
	processor.cfg.AI.LaoZhangAPIKey = "environment-test-key"
	const template = `{"model":"existing-text-model","messages":[{"role":"user","content":"{{prompt}}"}]}`
	for _, test := range []struct {
		name     string
		endpoint string
		stored   string
		want     string
	}{
		{"configured endpoint with empty key", "https://api2.laozhang.ai/v1/chat/completions", "", "environment-test-key"},
		{"official endpoint prefers env", "https://api.laozhang.ai/v1/chat/completions", "legacy-test-key", "environment-test-key"},
		{"custom endpoint retains stored key", "https://example.com/v1/chat/completions", "custom-test-key", "custom-test-key"},
		{"credential stays off lookalike domains", "https://api2.laozhang.ai.example.com/v1/chat/completions", "", ""},
		{"credential stays off plain HTTP", "http://api2.laozhang.ai/v1/chat/completions", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := &AIAPIConfigData{APIEndpoint: test.endpoint, APIKey: test.stored, BodyTemplate: template}
			got := processor.normalizeRuntimeAIConfigData(in, "ai_chat", false)
			if got.APIKey != test.want || got.APIEndpoint != test.endpoint || got.BodyTemplate != template || in.APIKey != test.stored {
				t.Fatal("unexpected credential selection or mutation of the saved configuration")
			}
			if test.want == processor.cfg.AI.LaoZhangAPIKey && (got.APIKeyLocation != "header_bearer" || got.APIKeyName != "Authorization") {
				t.Fatal("environment key must use Bearer authorization")
			}
		})
	}
}
