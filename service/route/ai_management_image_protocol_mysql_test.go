package route

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"service/internal/testmysql"
	"service/model"
)

func TestAIAPIConfigOpenAIImageProtocolMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	providers := model.NewAIAPIConfigModel(db, nil)
	if err := providers.InitTable(); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE users(id BIGINT PRIMARY KEY,user_type VARCHAR(16) NOT NULL)")
	exec("INSERT INTO users VALUES(7,'management')")
	exec("CREATE TABLE management_access(user_id BIGINT PRIMARY KEY,scope VARCHAR(32) NOT NULL,enabled BOOLEAN NOT NULL,version BIGINT NOT NULL)")
	exec("INSERT INTO management_access VALUES(7,'crm_only',true,1)")
	t.Setenv("LAOZHANG_API_KEY", "fixture-env-only")
	r, _, _ := managementSessionRouter(t, true)
	admin := r.Group("/api/v1/management", AuthRequired, ManagementAccessRequired(model.NewUserModel(db)))
	RegisterAIManagementRoutes(admin, nil, providers, nil)
	session := managementSessionLogin(t, r, "", nil)
	server := httptest.NewServer(r)
	defer server.Close()
	req := func(method string, form map[string]any, login bool, want int) []byte {
		t.Helper()
		b, err := json.Marshal(form)
		if err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequestWithContext(t.Context(), method, server.URL+"/api/v1/management/ai/api/config", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		if login {
			request.AddCookie(session)
		}
		resp, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			t.Errorf("%s got HTTP %d, want %d", method, resp.StatusCode, want)
		}
		if bytes.Contains(data, []byte("fixture-stored-only")) || bytes.Contains(data, []byte("fixture-env-only")) {
			t.Error("configuration returned unmasked credential")
		}
		return data
	}
	// A documentation-only numeric address exercises the full public HTTPS
	// check without any DNS traffic. The configuration route never calls it.
	form := func() map[string]any {
		return map[string]any{
			"provider_code": "gpt-image-2-web", "task_type": "ai_draw", "provider_name": "GPT Image 2.5 Web / Nano Banana 3",
			"protocol_type": "openai_image_sync", "is_active": true, "method": "POST", "api_endpoint": "https://192.0.2.8/v1/images/generations",
			"api_key_location": "header_bearer", "api_key": "fixture-stored-only", "headers": map[string]string{"Content-Type": "application/json"},
			"body_template": map[string]any{"model": "gpt-image-2.5-web", "prompt": "{{prompt}}", "size": "{{image_size}}", "n": 1},
		}
	}
	if msg := validateAIAPIConfigRequest("ai_draw", "https://api2.laozhang.ai/v1/images/generations", "openai_image_sync", form()["body_template"].(map[string]any)); msg != "" {
		t.Fatal(msg)
	}
	req("POST", form(), false, 401)
	req("POST", form(), true, 403)
	exec("UPDATE management_access SET scope='platform_admin',enabled=false")
	req("POST", form(), true, 403)
	exec("UPDATE management_access SET enabled=true")
	for _, tc := range []struct {
		name, key string
		value     any
	}{
		{"unknown_protocol", "protocol_type", "unknown"},
		{"wrong_role_of_protocol", "task_type", "ai_chat"},
		{"invalid_type", "task_type", "ai_agent"},
		{"wrong_method", "method", "GET"},
		{"private", "api_endpoint", "https://127.0.0.1/v1/images/generations"},
		{"http", "api_endpoint", "http://192.0.2.8/v1/images/generations"},
		{"wrong_path", "api_endpoint", "https://192.0.2.8/v1/chat/completions?redirect=/v1/images/generations"},
		{"not_a_generation_path", "api_endpoint", "https://192.0.2.8/v1/users"},
		{"bad_key_location", "api_key_location", "raw"},
		{"chat_template", "body_template", map[string]any{"model": "gpt-image-2.5-web", "messages": []any{}}},
		{"missing_model", "body_template", map[string]any{"prompt": "{{prompt}}"}},
		{"invalid_model", "body_template", map[string]any{"model": "  "}},
		{"missing_template", "body_template", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { bad := form(); bad[tc.key] = tc.value; req("POST", bad, true, 400) })
	}
	if all, err := providers.GetAll(); err != nil || len(all) != 0 {
		t.Fatal("unauthorized or invalid update changed provider state")
	}
	req("POST", form(), true, 200)
	row, err := providers.GetByTaskType("ai_draw")
	if err != nil || row == nil || row.ProtocolType != "openai_image_sync" || row.ProviderCode != "gpt-image-2-web" || !strings.Contains(row.BodyTemplate, "gpt-image-2.5-web") || row.APIKey != "fixture-stored-only" {
		t.Fatal("default Web form was not persisted with its own key")
	}
	edit := form()
	edit["id"], edit["api_key"], edit["provider_name"] = row.ID, "", "renamed"
	req("POST", edit, true, 200)
	updated, err := providers.GetByTaskType("ai_draw")
	if err != nil || updated == nil || updated.ID != row.ID || updated.ProviderName != "renamed" || updated.APIKey != row.APIKey || updated.APIKeyName != "Authorization" {
		t.Fatal("edit changed provider identity or lost its key")
	}
	list := req("GET", nil, true, 200)
	if !bytes.Contains(list, []byte(model.MaskAPIKey(row.APIKey))) || !bytes.Contains(list, []byte("openai_image_sync")) {
		t.Fatal("missing masked credential or protocol")
	}
}
