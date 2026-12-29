package route

import (
	"context"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"service/agent"
	"service/model"
	"strings"
	"testing"
)

type personalPreferenceStore struct {
	agent.ProjectContextStore
	rows map[int64][]model.AgentProjectPreference
}

func (s *personalPreferenceStore) PutPreference(_ context.Context, user int64, project, key string, value json.RawMessage, source string) (*model.AgentProjectPreference, error) {
	if project != "@personal" || source != "user" {
		return nil, model.ErrAgentRunInvalid
	}
	p := model.AgentProjectPreference{Key: key, Value: value, Source: source}
	s.rows[user] = []model.AgentProjectPreference{p}
	return &p, nil
}
func (s *personalPreferenceStore) Preferences(_ context.Context, user int64, project string) ([]model.AgentProjectPreference, error) {
	if project != "@personal" {
		return nil, model.ErrAgentRunInvalid
	}
	return s.rows[user], nil
}
func (s *personalPreferenceStore) DeletePreference(_ context.Context, user int64, project, key string) error {
	if project != "@personal" || key != "personal_preference" {
		return model.ErrAgentRunInvalid
	}
	delete(s.rows, user)
	return nil
}

func TestAgentPersonalPreferencesAreExplicitAndAccountScoped(t *testing.T) {
	svc := agent.NewProjectContextService(&personalPreferenceStore{rows: map[int64][]model.AgentProjectPreference{}})
	svc.SetProjectResolver(func(context.Context, int64, string) (agent.ProjectBindingInput, error) {
		t.Fatal("private scope resolved as a public project")
		return agent.ProjectBindingInput{}, nil
	})
	if _, err := svc.Preferences(context.Background(), 41, "@personal"); err == nil {
		t.Fatal("project API accepted personal scope")
	}
	user := int64(0)
	router := gin.New()
	registerAgentPersonalRoutes(router.Group("/agent", func(c *gin.Context) { c.Set("user_id", user); c.Next() }), svc)
	query := func(method, tail, body string, expected int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/agent/preferences"+tail, strings.NewReader(body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != expected || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %s returned %d %s", method, tail, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	query("GET", "", "", 401)
	user = 41
	for _, bad := range []string{`{"key":"other","value":{"text":"abc"}}`, `{"key":"personal_preference","value":{"text":""}}`, `{"key":"personal_preference","value":{"text":"x","project_id":"fake"}}`, `{"key":"personal_preference","value":{"text":"` + strings.Repeat("字", 513) + `"}}`} {
		query("PUT", "", bad, 400)
	}
	query("PUT", "", `{"key":"personal_preference","value":{"text":"偏好甲"}}`, 200)
	if !strings.Contains(query("GET", "", "", 200), "偏好甲") {
		t.Fatal("own data disappeared")
	}
	user = 42
	if strings.Contains(query("GET", "", "", 200), "偏好甲") {
		t.Fatal("cross-user data")
	}
	user = 41
	query("DELETE", "/fake", "", 400)
	query("DELETE", "/personal_preference", "", 200)
	if strings.Contains(query("GET", "", "", 200), "偏好甲") {
		t.Fatal("deleted data restored")
	}
}
