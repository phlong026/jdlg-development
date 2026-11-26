package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"service/model"
)

type agentCatalogFixture struct {
	entries   []model.AgentModelCatalog
	providers []model.AIAPIConfig
	err       error
}

type catalogFixtureRepo struct{ f *agentCatalogFixture }

func (r catalogFixtureRepo) List(_ context.Context, enabled bool) ([]model.AgentModelCatalog, error) {
	out := []model.AgentModelCatalog{}
	for _, entry := range r.f.entries {
		if !enabled || entry.IsEnabled {
			out = append(out, entry)
		}
	}
	return out, r.f.err
}
func (r catalogFixtureRepo) Get(_ context.Context, code string) (*model.AgentModelCatalog, error) {
	for _, entry := range r.f.entries {
		if entry.ModelCode == code {
			return &entry, r.f.err
		}
	}
	return nil, sql.ErrNoRows
}
func (r catalogFixtureRepo) Save(_ context.Context, entry *model.AgentModelCatalog) error {
	entry.ID = 11
	r.f.entries = append(r.f.entries, *entry)
	return r.f.err
}

type providerFixtureRepo struct{ f *agentCatalogFixture }

func (r providerFixtureRepo) Get(_ context.Context, id *int64, code string) (*model.AIAPIConfig, error) {
	for _, entry := range r.f.providers {
		if entry.ProviderCode == code && (id == nil || *id == entry.ID) {
			return &entry, r.f.err
		}
	}
	return nil, sql.ErrNoRows
}
func (r providerFixtureRepo) List(context.Context) ([]model.AIAPIConfig, error) {
	return r.f.providers, r.f.err
}
func (r providerFixtureRepo) Save(_ context.Context, entry *model.AIAPIConfig) error {
	entry.ID = 12
	r.f.providers = append(r.f.providers, *entry)
	return r.f.err
}

func agentCatalogTestService() (*CatalogService, *agentCatalogFixture) {
	id := int64(1)
	f := &agentCatalogFixture{
		entries:   []model.AgentModelCatalog{{ID: 1, ModelCode: "design_pro", DisplayName: "设计 Pro", ProviderCode: "primary", APIConfigID: &id, ModelID: "actual-model-id", CapabilityJSON: `["text","image_input","pdf_input","function_call"]`, IsEnabled: true, IsDefault: true, Currency: "USD"}},
		providers: []model.AIAPIConfig{{ID: 1, TaskType: "ai_agent", ProviderCode: "primary", ProviderName: "主接口", ProtocolType: "openai_responses", IsActive: true, APIEndpoint: "https://api.example.com/v1/responses", Method: "POST", APIKey: "env:AGENT_PROVIDER_KEY_PRIMARY", APIKeyLocation: "header_bearer", APIKeyName: "Authorization", Headers: `{"OpenAI-Project":"proj-test"}`}},
	}
	s := NewCatalogService(catalogFixtureRepo{f}, providerFixtureRepo{f})
	s.lookup = func(name string) (string, bool) {
		return "fixture-not-a-live-key", name == "AGENT_PROVIDER_KEY_PRIMARY"
	}
	return s, f
}

func TestAgentCatalogExactSelectionAndPrivateConnection(t *testing.T) {
	s, f := agentCatalogTestService()
	ctx := context.Background()
	models, err := s.Models(ctx)
	if err != nil || len(models.Models) != 1 || models.DefaultModelCode != "design_pro" {
		t.Fatalf("models: %+v %v", models, err)
	}
	data, _ := json.Marshal(models)
	for _, secret := range []string{"primary", "actual-model-id", "api_config", "api.example.com", "fixture-not-a-live-key", "AGENT_PROVIDER"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("public model metadata leaked %q", secret)
		}
	}
	selection, err := s.Resolve(ctx, "design_pro", []string{"pdf_input", "function_call"})
	if err != nil {
		t.Fatal(err)
	}
	connection, err := s.Connection(ctx, selection)
	if err != nil || connection.BaseURL != "https://api.example.com/v1/" || connection.APIKey != "fixture-not-a-live-key" {
		t.Fatal("explicit provider connection failed")
	}
	encoded, _ := json.Marshal(connection)
	if string(encoded) != "{}" {
		t.Fatalf("connection must not serialize: %s", encoded)
	}
	// A configured but inactive alternative is never selected as fallback.
	f.providers[0].IsActive = false
	if _, err = s.Connection(ctx, selection); !errors.Is(err, ErrModelUnavailable) {
		t.Fatal("disabled provider accepted")
	}
	f.providers[0].IsActive = true
	f.providers[0].APIEndpoint = "https://other.example.com/v1/responses"
	if _, err = s.Connection(ctx, selection); !errors.Is(err, ErrModelUnavailable) {
		t.Fatal("in-flight provider identity silently changed")
	}
}

func TestAgentCatalogRejectsWrongProviderAndCapabilities(t *testing.T) {
	tests := []struct {
		name   string
		change func(*agentCatalogFixture)
	}{
		{"disabled model", func(f *agentCatalogFixture) { f.entries[0].IsEnabled = false }},
		{"wrong id", func(f *agentCatalogFixture) { id := int64(2); f.entries[0].APIConfigID = &id }},
		{"wrong provider", func(f *agentCatalogFixture) { f.entries[0].ProviderCode = "different" }},
		{"legacy config", func(f *agentCatalogFixture) { f.providers[0].TaskType = "ai_chat" }},
		{"plaintext key", func(f *agentCatalogFixture) { f.providers[0].APIKey = "fixture-plaintext-secret" }},
		{"unknown secret ref", func(f *agentCatalogFixture) { f.providers[0].APIKey = "env:AGENT_PROVIDER_KEY_UNKNOWN" }},
		{"unsupported PDF", func(f *agentCatalogFixture) { f.entries[0].CapabilityJSON = `["text"]` }},
		{"malformed capabilities", func(f *agentCatalogFixture) { f.entries[0].CapabilityJSON = `["text","pdf_input"]` }},
		{"unsafe auth header", func(f *agentCatalogFixture) { f.providers[0].Headers = `{"Authorization":"secret"}` }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, f := agentCatalogTestService()
			tt.change(f)
			if _, err := s.Resolve(context.Background(), "design_pro", []string{"pdf_input"}); err == nil {
				t.Fatal("unsafe selection accepted")
			}
		})
	}
	s, f := agentCatalogTestService()
	f.entries[0].APIConfigID = nil
	selection, err := s.Resolve(context.Background(), "design_pro", nil)
	if err != nil || selection.Catalog.APIConfigID == nil || *selection.Catalog.APIConfigID != 1 {
		t.Fatal("provider-code resolution not frozen to ID")
	}
}

func TestAgentCatalogConfigurationSecretsAndValidation(t *testing.T) {
	s, f := agentCatalogTestService()
	ctx := context.Background()
	view, err := s.SaveProvider(ctx, ProviderInput{ProviderCode: "new_provider", DisplayName: "新接口", Endpoint: "https://api.example.com/v1/responses", SecretRef: "env:AGENT_PROVIDER_KEY_PRIMARY", Enabled: true})
	if err != nil || !view.SecretConfigured || view.ID != 12 {
		t.Fatalf("save: %+v %v", view, err)
	}
	f.providers[0].APIKey = "manually-inserted-secret"
	f.providers[0].Headers = `{"Authorization":"manual-secret-header"}`
	views, err := s.Providers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(views)
	if strings.Contains(string(data), "manually-inserted-secret") || strings.Contains(string(data), "manual-secret-header") {
		t.Fatal("legacy/manually inserted credential leaked")
	}
	for _, ref := range []string{"plain-key", "env:HOME", "env:OPENAI_API_KEY", "env:AGENT_PROVIDER_KEY_", "env:AGENT_PROVIDER_KEY_X\n"} {
		_, err = s.SaveProvider(ctx, ProviderInput{ProviderCode: "x", DisplayName: "接口", Endpoint: "https://api.example.com/v1/", SecretRef: ref})
		if !errors.Is(err, ErrModelInvalid) {
			t.Fatalf("invalid ref accepted %q", ref)
		}
	}
	if _, err = s.SaveModel(ctx, ModelInput{ModelCode: "shown", DisplayName: "显示名", ProviderCode: "primary", ModelID: "actual", Capabilities: []string{"text", "web_search"}}); err == nil {
		t.Fatal("unapproved capability accepted")
	}
}

func TestAgentProviderEndpointAndSocketBoundary(t *testing.T) {
	for _, raw := range []string{"http://api.example.com/v1/", "https://user:key@api.example.com/", "https://127.0.0.1/v1/", "https://[::1]/v1/", "https://api.example.com/?key=x", "https://api.example.com/?", "https://api.example.com:8443/", "https://api.example.com/../v1/", "https://api.example.com/%2e%2e/v1/", "https://localhost/", "https://api.example.com./", "https://api.example.com//v1/"} {
		t.Run(raw, func(t *testing.T) {
			if _, err := normalizeResponsesEndpoint(raw); err == nil {
				t.Fatal("unsafe endpoint accepted")
			}
		})
	}
	for _, address := range []string{"127.0.0.1:443", "10.0.0.1:443", "169.254.169.254:443", "100.64.0.1:443", "0.1.2.3:443", "192.0.2.1:443", "[::1]:443", "[::ffff:127.0.0.1]:443", "[64:ff9b::a00:1]:443", "[2001:db8::1]:443", "[2002:7f00:1::]:443", "[2001:0:1::1]:443"} {
		if err := agentPublicSocket("tcp", address, nil); err == nil {
			t.Errorf("private/reserved socket accepted: %s", address)
		}
	}
	for _, address := range []string{"1.1.1.1:443", "[2606:4700:4700::1111]:443"} {
		if err := agentPublicSocket("tcp", address, nil); err != nil {
			t.Errorf("public socket refused: %s", address)
		}
	}
	client := newAgentProviderHTTPClient()
	transport := client.Transport.(*http.Transport)
	if transport.Proxy != nil || transport.DialContext == nil || transport.DialTLSContext != nil || !transport.DisableCompression {
		t.Fatal("transport bypasses socket guard")
	}
	if client.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Fatal("redirects enabled")
	}
}
