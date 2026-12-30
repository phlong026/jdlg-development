package component

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"service/config"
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

func TestAIRequestDoesNotLogCredentialOrPrompt(t *testing.T) {
	const fixtureKey = "unit-query-credential"
	const privatePrompt = "unit-private-chat-input"
	for _, disconnect := range []bool{false, true} {
		testAIRequestPrivacy(t, disconnect, fixtureKey, privatePrompt)
	}
}

func testAIRequestPrivacy(t *testing.T, disconnect bool, fixtureKey, privatePrompt string) {
	t.Helper()
	var captured bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&captured)
	defer log.SetOutput(previous)
	var received atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		if r.URL.Query().Get("key") != fixtureKey {
			t.Error("provider credential was lost")
		}
		if disconnect {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(403)
		_, _ = io.WriteString(w, fixtureKey)
	}))
	defer s.Close()
	provider := &AIAPIConfigData{TaskType: "ai_chat", ProviderCode: "custom", Method: "POST", APIEndpoint: s.URL + "/chat", APIKey: fixtureKey, APIKeyLocation: "query", APIKeyName: "key", BodyTemplate: `{"model":"custom","prompt":"{{prompt}}"}`}
	task := CreateAITaskContext("fixture", 1, "ai_chat", provider, nil, nil, privatePrompt, "", nil)
	defer task.Cancel()
	got := (&RequestPool{}).executeAITask(task)
	if received.Load() != 1 || got.Success {
		t.Fatal("expected a single failed request")
	}
	for _, private := range []string{fixtureKey, privatePrompt} {
		if strings.Contains(captured.String(), private) || strings.Contains(got.Error, private) || strings.Contains(got.APIEndpoint, private) || strings.Contains(provider.APIEndpoint, private) {
			t.Errorf("request details leaked to logs, metadata or errors (disconnect=%v)", disconnect)
		}
	}
}

func TestAIProviderRequestIsolatesCredentialPlacement(t *testing.T) {
	const endpoint = "https://fixture.example/v1/post?tenant=one"
	const fixtureKey = "fixture+/&="
	for _, location := range []string{"header_bearer", "header_custom", "query", "body", "none"} {
		t.Run(location, func(t *testing.T) {
			cfg := &AIAPIConfigData{APIEndpoint: endpoint, Method: "POST", APIKey: fixtureKey, APIKeyLocation: location}
			if location == "header_bearer" {
				cfg.Headers = `{"authorization":"stale"}`
			}
			task := &AITaskContext{APIConfig: cfg, TaskType: "ai_chat"}
			body := map[string]any{"model": "test"}
			req, err := (&RequestPool{}).providerHTTPRequest(task, body)
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(req.URL)
			if err != nil || cfg.APIEndpoint != endpoint || u.Query().Get("tenant") != "one" {
				t.Fatal("credential injection mutated the configured endpoint")
			}
			if (req.Headers["Authorization"] == "Bearer "+fixtureKey) != (location == "header_bearer") || (req.Headers["X-API-Key"] == fixtureKey) != (location == "header_custom") || (u.Query().Get("api_key") == fixtureKey) != (location == "query") || (body["api_key"] == fixtureKey) != (location == "body") || req.Headers["authorization"] != "" {
				t.Fatal("credential did not stay in the configured location")
			}
		})
	}
}
