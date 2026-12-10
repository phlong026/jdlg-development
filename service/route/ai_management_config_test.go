package route

import (
	"context"
	"testing"

	"service/model"
)

func TestAIAPIConfigProbeSendsConfiguredCredential(t *testing.T) {
	for _, tt := range []struct {
		name          string
		endpoint      string
		envKey        string
		location      string
		keyName       string
		wantBearer    string
		wantCustomKey string
		wantQueryKey  string
	}{
		{
			name:       "official LaoZhang uses environment bearer",
			endpoint:   "https://api2.laozhang.ai/v1/chat/completions?mode=test",
			envKey:     "unit-environment-key",
			location:   "query",
			keyName:    "api_key",
			wantBearer: "Bearer unit-environment-key",
		},
		{
			name:          "other provider retains stored header credential",
			endpoint:      "https://api2.laozhang.ai.example.org/v1/chat/completions?mode=test",
			envKey:        "unit-environment-key",
			location:      "header_custom",
			keyName:       "X-API-Key",
			wantCustomKey: "unit-stored-key",
		},
		{
			name:         "official LaoZhang retains stored credential without environment",
			endpoint:     "https://api.laozhang.ai/v1/chat/completions?mode=test",
			location:     "query",
			keyName:      "api_key",
			wantQueryKey: "unit-stored-key",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("LAOZHANG_API_KEY", tt.envKey)
			req, err := newAIAPIConfigProbeRequest(context.Background(), &model.AIAPIConfig{
				APIEndpoint:    tt.endpoint,
				APIKey:         "unit-stored-key",
				APIKeyLocation: tt.location,
				APIKeyName:     tt.keyName,
			})
			if err != nil {
				t.Fatal(err)
			}
			if req.Header.Get("Authorization") != tt.wantBearer ||
				req.Header.Get("X-API-Key") != tt.wantCustomKey ||
				req.URL.Query().Get("api_key") != tt.wantQueryKey ||
				req.URL.Query().Get("mode") != "test" {
				t.Fatalf("probe sent incorrect credential or changed the existing query")
			}
		})
	}
}

func TestAIAPIConfigKeyDisplayReportsEnvironmentWithoutMask(t *testing.T) {
	t.Setenv("LAOZHANG_API_KEY", "unit-environment-key")
	envConfig := &model.AIAPIConfig{
		APIEndpoint: "https://api2.laozhang.ai/v1/chat/completions",
		APIKey:      "unit-stored-key",
	}
	mask, configured := aiAPIConfigKeyDisplay(envConfig)
	if !configured || mask != "" {
		t.Fatalf("environment-backed provider must show configured with an empty key display")
	}

	otherConfig := &model.AIAPIConfig{
		APIEndpoint: "https://toapis.com/v1/images/generations",
		APIKey:      "unit-stored-key",
	}
	mask, configured = aiAPIConfigKeyDisplay(otherConfig)
	if !configured || mask != model.MaskAPIKey(otherConfig.APIKey) {
		t.Fatalf("stored provider should continue showing the stored key mask")
	}
}
