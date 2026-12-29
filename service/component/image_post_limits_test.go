package component

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Inspect the bytes that reach a provider, after expansion, credentials and
// per-slot cloning. A complete rejection avoids any downloads or storage.
func TestImageProviderPostLimits(t *testing.T) {
	const seedream = "seedream-4-5-251128"
	const stale = `"n":9,"batch_size":9,"generate_count":9,"max_images":9,"sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":9}`
	const custom = `{"model":"custom-image","prompt":"{{prompt}}",` + stale + `}`
	const native = `{"model":"` + seedream + `","prompt":"{{prompt}}",` + stale + `}`
	for _, tc := range []struct {
		name, protocol, template, model string
		count, posts                    int
		batch                           bool
	}{
		{"async_seedream", "toapis_async", native, seedream, 3, 3, false},
		{"single_seedream", "sync", native, seedream, 1, 1, false},
		{"native_seedream", "openai_image_sync", native, seedream, 3, 1, true},
		{"parallel_custom", "sync", custom, "custom-image", 3, 3, false},
		{"single_custom", "sync", custom, "custom-image", 1, 1, false},
		{"seedream_in_note", "sync", `{"model":"custom-image","note":"seedream-4-5"}`, "custom-image", 3, 3, false},
		{"model_alias", "sync", `{"model":"custom-image","MODEL":"seedream-4-5"}`, "custom-image", 3, 3, false},
		{"gemini_path", "gemini_sync", `{"model":"seedream-not-the-model","contents":[],"generationConfig":{"candidateCount":9}}`, "gemini-3-pro-image-preview", 3, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var bodies []map[string]any
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid provider POST")
				}
				mu.Lock()
				bodies = append(bodies, body)
				mu.Unlock()
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"invalid input"}`)
			}))
			defer s.Close()
			endpoint := s.URL + "/v1/images/generations"
			if tc.protocol == "gemini_sync" {
				endpoint = s.URL + "/v1beta/models/" + tc.model + ":generateContent"
			}
			cfg := &AIAPIConfigData{TaskType: "ai_draw", ProviderCode: "custom", ProtocolType: tc.protocol, Method: "POST", APIEndpoint: endpoint, BodyTemplate: tc.template}
			payload := map[string]any{"model": "user-changed", "generate_count": tc.count, "seed": 77, "n": 9, "batch_size": 9, "max_images": 9, "sequential_image_generation": "auto", "sequential_image_generation_options": map[string]any{"max_images": 9}}
			task := CreateAITaskContext("fixture", 1, "ai_draw", cfg, nil, payload, "render", "", nil)
			defer task.Cancel()
			result := (&RequestPool{}).executeAITask(task)
			if result.Success || result.UsedModel != tc.model || newImageReceipt(task, 1, 1).row.Model != tc.model {
				t.Errorf("selected model %q, receipt %q, want %q", result.UsedModel, newImageReceipt(task, 1, 1).row.Model, tc.model)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(bodies) != tc.posts {
				t.Errorf("sent %d POSTs, want %d", len(bodies), tc.posts)
			}
			for i, body := range bodies {
				if tc.protocol == "gemini_sync" {
					gen, _ := body["generationConfig"].(map[string]any)
					if body["model"] != nil || gen["candidateCount"] != nil && gen["candidateCount"] != float64(1) {
						t.Errorf("post %d: Gemini path overwritten or multiple candidates", i)
					}
				} else if body["model"] != tc.model {
					t.Errorf("post %d changed model to %v", i, body["model"])
				}
				for _, field := range []string{"n", "batch_size", "generate_count", "max_images"} {
					if x := body[field]; x != nil && x != float64(1) {
						t.Errorf("post %d: %s=%v, want unset or one", i, field, x)
					}
				}
				if tc.protocol == "sync" || tc.protocol == "openai_image_sync" {
					if body["seed"] != float64(77) {
						t.Errorf("post %d lost valid seed", i)
					}
				}
				options, _ := body["sequential_image_generation_options"].(map[string]any)
				if tc.batch {
					if body["sequential_image_generation"] != "auto" || options["max_images"] != float64(tc.count) {
						t.Errorf("post %d: native limit not bound to quote", i)
					}
				} else if body["sequential_image_generation"] == "auto" || options["max_images"] != nil {
					t.Errorf("post %d: nested batch still enabled, maximum=%v", i, options["max_images"])
				}
			}
			if payload["batch_size"] != 9 || payload["model"] != "user-changed" {
				t.Error("changed frozen payload")
			}
		})
	}
}

func TestImageCustomBodyCredentialCannotReplaceDispatchFields(t *testing.T) {
	for _, key := range []string{"model", "n", "batch_size", "generate_count", "max_images", "sequential_image_generation", "sequential_image_generation_options", "custom_key"} {
		t.Run(key, func(t *testing.T) {
			called := make(chan bool, 1)
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				called <- body["custom_key"] == "fixture" && body["model"] == "custom-image"
				w.WriteHeader(400)
			}))
			defer s.Close()
			cfg := &AIAPIConfigData{TaskType: "ai_draw", ProviderCode: "custom", ProtocolType: "sync", Method: "POST", APIEndpoint: s.URL, BodyTemplate: `{"model":"custom-image"}`, APIKeyLocation: "body", APIKeyName: key, APIKey: "fixture"}
			task := CreateAITaskContext("custom-credential", 1, "ai_draw", cfg, nil, nil, "render", "", nil)
			defer task.Cancel()
			(&RequestPool{}).executeAITask(task)
			if key == "custom_key" {
				if len(called) != 1 || !<-called {
					t.Fatal("valid credential missing")
				}
			} else if len(called) != 0 {
				t.Fatal("conflicting credential reached generation endpoint")
			}
		})
	}
}

func TestAgentDrawAsyncSeedreamStaysPerSlot(t *testing.T) {
	pool, task, _ := agentDrawFixture(t)
	task.agentTask.RequestedCount = 3
	task.APIConfig.ProviderCode = "seedream"
	task.APIConfig.ProtocolType = "toapis_async"
	task.APIConfig.BodyTemplate = `{"model":"seedream-4-5-251128","prompt":"{{prompt}}","batch_size":9,"n":9,"sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":9}}`
	calls := 0
	pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["n"] != float64(1) || body["batch_size"] == float64(9) || body["sequential_image_generation"] == "auto" || body["sequential_image_generation_options"] != nil {
			t.Error("agent requested an extra batch")
		}
		return agentDrawHTTPResponse(400, []byte(`{"error":"invalid input"}`)), nil
	})}
	result := pool.executeAITask(task)
	if calls != 3 || result.Success || !strings.EqualFold(result.AgentOutcome, "failed") {
		t.Errorf("agent made %d calls, outcome=%s", calls, result.AgentOutcome)
	}
}

func TestImageDrawTemplateCannotSourceModelFromPrompt(t *testing.T) {
	called := make(chan bool, 1)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called <- true; w.WriteHeader(400) }))
	defer s.Close()
	cfg := &AIAPIConfigData{TaskType: "ai_draw", ProviderCode: "custom", ProtocolType: "sync", Method: "POST", APIEndpoint: s.URL, BodyTemplate: `{"model":"{{prompt}}","prompt":"{{prompt}}"}`}
	task := CreateAITaskContext("dynamic-model", 1, "ai_draw", cfg, nil, nil, "other-model", "", nil)
	defer task.Cancel()
	result := (&RequestPool{}).executeAITask(task)
	if len(called) != 0 || result.Success {
		t.Error("dynamic model reached provider before validation")
	}
}
