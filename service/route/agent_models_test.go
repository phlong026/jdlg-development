package route

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/agent"
)

type agentModelAPIFixture struct {
	calls    int
	err      error
	deadline bool
}

func (f *agentModelAPIFixture) mark(ctx context.Context) { f.calls++; _, f.deadline = ctx.Deadline() }
func (f *agentModelAPIFixture) Models(ctx context.Context) (agent.ModelList, error) {
	f.mark(ctx)
	return agent.ModelList{Models: []agent.ModelView{{ModelCode: "design", DisplayName: "设计助手", Capabilities: []string{"text", "image_input"}}}, DefaultModelCode: "design"}, f.err
}
func (f *agentModelAPIFixture) Catalog(ctx context.Context) ([]agent.ModelInput, error) {
	f.mark(ctx)
	return []agent.ModelInput{}, f.err
}
func (f *agentModelAPIFixture) SaveModel(ctx context.Context, in agent.ModelInput) (agent.ModelInput, error) {
	f.mark(ctx)
	in.ID = 5
	return in, f.err
}
func (f *agentModelAPIFixture) Providers(ctx context.Context) ([]agent.ProviderView, error) {
	f.mark(ctx)
	return []agent.ProviderView{}, f.err
}
func (f *agentModelAPIFixture) SaveProvider(ctx context.Context, in agent.ProviderInput) (agent.ProviderView, error) {
	f.mark(ctx)
	in.ID = 6
	return agent.ProviderView{ProviderInput: in}, f.err
}

func TestAgentModelPublicRouteAuthenticationAndSafeErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, user := range []int64{0, 8} {
		f := &agentModelAPIFixture{}
		r := gin.New()
		g := r.Group("/api/v1/miniprogram/agent", func(c *gin.Context) {
			if user > 0 {
				c.Set("user_id", user)
			}
		})
		registerAgentModelRoutes(g, f)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/agent/models", nil))
		if user == 0 {
			if w.Code != 401 || f.calls != 0 {
				t.Fatal("unauthenticated model request processed")
			}
			continue
		}
		if w.Code != 200 || !f.deadline || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("model list failed %d", w.Code)
		}
		var body map[string]any
		if json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != float64(0) {
			t.Fatal("invalid envelope")
		}
		f.err = errors.New("provider key=not-a-real-secret sql=private")
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/agent/models", nil))
		if w.Code != 503 || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "not-a-real-secret") {
			t.Fatal("internal model failure leaked")
		}
	}
	if !isMiniprogramProfileAuthOnly("GET", "/api/v1/miniprogram/agent/models") || isMiniprogramProfileAuthOnly("POST", "/api/v1/miniprogram/agent/models") || isMiniprogramProfileAuthOnly("GET", "/api/v1/miniprogram/agent/models/private") {
		t.Fatal("model profile exception not exact")
	}
}

func TestAgentModelManagementPlatformScopeAndBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, scope := range []string{"", "crm_only", "disabled", "platform_admin"} {
		f := &agentModelAPIFixture{}
		r := gin.New()
		g := r.Group("/api/v1/management", func(c *gin.Context) {
			if scope != "" {
				c.Set("management.access", managementAccess{Scope: scope, Enabled: scope != "disabled"})
			}
		})
		registerAgentModelManagementRoutes(g, f)
		request := func(path, body string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/management/ai/agent/"+path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			return w
		}
		w := request("providers", `{"provider_code":"primary","display_name":"主接口","endpoint":"https://api.example.com/v1/","secret_ref":"env:AGENT_PROVIDER_KEY_MAIN","enabled":false}`)
		if scope != "platform_admin" {
			if w.Code != 403 || f.calls != 0 {
				t.Fatalf("configuration allowed for scope=%q", scope)
			}
			continue
		}
		if w.Code != 200 || f.calls != 1 || !f.deadline {
			t.Fatal("authorized provider save failed")
		}
		for _, body := range []string{`{"api_key":"must-not-be-accepted"}`, `{"model_code":"a"} {"model_code":"b"}`, `{"model_code":"` + strings.Repeat("a", 17<<10) + `"}`} {
			before := f.calls
			w = request("models", body)
			if w.Code != 400 || f.calls != before {
				t.Fatal("invalid configuration body reached service")
			}
		}
		f.err = agent.ErrModelInvalid
		w = request("models", `{"model_code":"x"}`)
		if w.Code != 400 {
			t.Fatal("invalid model not reported")
		}
	}
}

func (f *agentModelAPIFixture) HomePolicy(ctx context.Context) (agent.HomePolicyView, error) {
	f.mark(ctx)
	return agent.HomePolicyView{}, f.err
}
func (f *agentModelAPIFixture) SetHomePolicy(ctx context.Context, in agent.HomePolicyInput) (agent.HomePolicyView, error) {
	f.mark(ctx)
	return agent.HomePolicyView{HomePolicyInput: in}, f.err
}
func TestAgentHomePolicyOnlyPlatformAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, scope := range []string{"", "crm_only", "disabled", "platform_admin"} {
		f := &agentModelAPIFixture{}
		r := gin.New()
		g := r.Group("/api/v1/management", func(c *gin.Context) {
			if scope != "" {
				c.Set("management.access", managementAccess{Scope: scope, Enabled: scope != "disabled"})
			}
		})
		registerAgentModelManagementRoutes(g, f)
		for _, method := range []string{"GET", "PUT"} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(method, "/api/v1/management/ai/agent/home-policy", strings.NewReader(`{"model_code":"design","reasoning_effort":"high"}`))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			if scope == "platform_admin" {
				if w.Code != 200 || !f.deadline {
					t.Fatal(method, w.Code)
				}
			} else if w.Code != 403 || f.calls != 0 {
				t.Fatal("unauthorized policy access", scope, method)
			}
		}
	}
}
