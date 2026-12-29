package route

import (
	"context"
	"errors"
	"net/http/httptest"
	"service/agent"
	"service/model"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/config"
)

func TestMaterialHistoryDefaultsAndConfiguration(t *testing.T) {
	cfg := &config.Config{COS: config.COSConfig{Bucket: "generic-12345678"}}
	settings := map[string]string{
		"AGENT_MATERIAL_HISTORY_BUCKET":             "history-12345678",
		"AGENT_MATERIAL_HISTORY_REGION":             "ap-guangzhou",
		"AGENT_MATERIAL_HISTORY_CURSOR_KEY":         strings.Repeat("01", 32),
		"AGENT_MATERIAL_HISTORY_VERSIONS_PER_OWNER": "32",
		"AGENT_MATERIAL_HISTORY_BYTES_PER_OWNER":    "67108864",
	}
	get := func(k string) string { return settings[k] }
	if _, ok := getMaterialHistoryConfig(get, cfg); ok {
		t.Fatal("configured bucket enabled history without mode")
	}
	for _, mode := range []string{"read-only", "write"} {
		settings["AGENT_MATERIAL_HISTORY_MODE"] = mode
		c, ok := getMaterialHistoryConfig(get, cfg)
		if !ok || (mode == "write") != c.write {
			t.Fatal("explicit mode not respected")
		}
		for k, bad := range map[string]string{
			"AGENT_MATERIAL_HISTORY_BUCKET":             "generic-12345678",
			"AGENT_MATERIAL_HISTORY_REGION":             "",
			"AGENT_MATERIAL_HISTORY_CURSOR_KEY":         "123",
			"AGENT_MATERIAL_HISTORY_VERSIONS_PER_OWNER": "65",
			"AGENT_MATERIAL_HISTORY_BYTES_PER_OWNER":    "1",
			"CONTENT_MEDIA_COS_BUCKET":                  "history-12345678",
		} {
			prior := settings[k]
			settings[k] = bad
			if _, ok := getMaterialHistoryConfig(get, cfg); ok {
				t.Fatal("incomplete or shared configuration accepted", k)
			}
			settings[k] = prior
		}
	}
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{"", "true", "write"} {
		t.Setenv("AGENT_MATERIAL_HISTORY_MODE", mode)
		r := gin.New()
		registerConfiguredMaterialHistory(r.Group(queryTestBase), nil, nil, cfg)
		if len(r.Routes()) != 0 {
			t.Fatal("registered incomplete config", mode)
		}
	}
	for _, writes := range []bool{false, true} {
		r := gin.New()
		registerAgentMaterialHistory(r.Group(queryTestBase), nil, writes)
		if len(r.Routes()) != (map[bool]int{false: 3, true: 4})[writes] {
			t.Fatal("unexpected route availability")
		}
		for _, route := range r.Routes() {
			if isMiniprogramProfilePublicTransport(route.Method, route.Path) || isMiniprogramProfileAuthOnly(route.Method, route.Path) {
				t.Fatal("history opened public or bypassed profile", route.Method, route.Path)
			}
		}
	}
}

type materialHistoryRouteFixture struct {
	authCalls     int
	observedOwner int64
	withdrawn     bool
	saveErr       error
}

func (f *materialHistoryRouteFixture) authorize(c context.Context, owner int64, conv string) error {
	f.authCalls++
	f.observedOwner = owner
	if _, ok := c.Deadline(); !ok {
		return errors.New("handler did not bound request")
	}
	if owner != 7 || conv != queryTestConversation {
		return model.ErrAgentRunNotFound
	}
	return nil
}
func (f *materialHistoryRouteFixture) List(c context.Context, uid int64, cv, cursor string) (agent.MaterialVersionPage, error) {
	return agent.MaterialVersionPage{Versions: []model.MaterialVersionListItem{{Version: 7}}}, f.authorize(c, uid, cv)
}
func (f *materialHistoryRouteFixture) Detail(c context.Context, uid int64, cv string, v uint32) (agent.MaterialVersionView, error) {
	e := f.authorize(c, uid, cv)
	if f.withdrawn {
		return agent.MaterialVersionView{MaterialVersionListItem: model.MaterialVersionListItem{Version: v, SourceStatus: "needs_review"}, Slots: []agent.MaterialVersionSlot{}}, e
	}
	return agent.MaterialVersionView{MaterialVersionListItem: model.MaterialVersionListItem{Version: v}}, e
}
func (f *materialHistoryRouteFixture) PDF(c context.Context, uid int64, cv string, v uint32) ([]byte, error) {
	e := f.authorize(c, uid, cv)
	if e != nil {
		return nil, e
	}
	if f.withdrawn {
		return nil, agent.ErrMaterialArchiveSource
	}
	return []byte("%PDF-fixture"), nil
}
func (f *materialHistoryRouteFixture) Save(c context.Context, uid int64, cv string, b []byte) (agent.MaterialVersionView, error) {
	if err := f.authorize(c, uid, cv); err != nil {
		return agent.MaterialVersionView{}, err
	}
	return agent.MaterialVersionView{}, f.saveErr
}
func TestMaterialHistoryHTTPBoundary(t *testing.T) {
	f := &materialHistoryRouteFixture{}
	router := func(write bool) *gin.Engine {
		r := gin.New()
		registerAgentMaterialHistory(r.Group(queryTestBase, func(c *gin.Context) {
			// Transport stand-in: mirror the already verified token's actor.
			// The handler never takes owner identity from lookup path, query or body.
			if h := c.GetHeader("Fixture-Verified-Actor"); h != "" {
				u, _ := strconv.ParseInt(h, 10, 64)
				c.Set("user_id", u)
			}
		}), f, write)
		return r
	}
	path := queryTestBase + "/conversations/" + queryTestConversation + "/material-versions"
	call := func(r *gin.Engine, method, p, actor, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		q := httptest.NewRequest(method, p, strings.NewReader(body))
		q.Header.Set("Fixture-Verified-Actor", actor)
		q.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		if w.Code != status {
			t.Fatalf("%s %s: %d want %d; %s", method, p, w.Code, status, w.Body)
		}
		return w
	}
	r := router(true)
	call(r, "GET", path+"/7/pdf", "", "", 401)
	call(r, "GET", path+"?owner=7", "2", "", 400)
	call(r, "GET", path+"?cursor=x&cursor=y", "2", "", 400)
	call(r, "GET", path+"?cursor=%ZZ", "7", "", 400)
	call(r, "GET", path+"/07", "7", "", 400)
	call(r, "POST", path, "7", strings.Repeat("x", (16<<10)+1), 413)
	if f.authCalls != 0 {
		t.Fatal("invalid/anonymous request reached history service")
	}
	w := call(r, "GET", path+"/7/pdf", "2", "", 404)
	if strings.Contains(w.Body.String(), "%PDF") || w.Header().Get("Cache-Control") != "private, no-store" || f.observedOwner != 2 {
		t.Fatal("foreign request emitted archived content", w.Header())
	}
	w = call(r, "GET", path+"/7/pdf", "7", "", 200)
	if w.Body.String() != "%PDF-fixture" || w.Header().Get("Content-Type") != "application/pdf" ||
		w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
		w.Header().Get("Location") != "" {
		t.Fatal("wrong private response semantics", w.Header())
	}
	if got := call(r, "GET", path, "7", "", 200).Body.String(); !strings.Contains(got, `"version":7`) {
		t.Fatal("V7 omitted", got)
	}
	if got := call(r, "GET", path+"/7", "7", "", 200).Body.String(); !strings.Contains(got, `"version":7`) {
		t.Fatal("V7 detail missing", got)
	}
	w = call(router(false), "POST", path, "7", "{}", 404)
	call(router(false), "GET", path+"/7", "7", "", 200)
	if got := call(r, "GET", path, "7", "", 200).Body.String(); !strings.Contains(got, `"can_save":true`) {
		t.Fatal("write capability omitted", got)
	}
	if got := call(router(false), "GET", path, "7", "", 200).Body.String(); strings.Contains(got, "can_save") {
		t.Fatal("read-only response advertised writes", got)
	}
	f.saveErr = model.ErrMaterialVersionStale
	body := call(r, "POST", path, "7", "{}", 409).Body.String()
	if !strings.Contains(body, `"code":40917`) || !strings.Contains(body, `"reason":"stale_unreserved"`) {
		t.Fatal("missing typed confirmation that nothing was reserved", body)
	}
	body = call(r, "POST", path, "2", "{}", 404).Body.String()
	if strings.Contains(body, "stale_unreserved") {
		t.Fatal("other owners saw a stale archive detail", body)
	}
	f.saveErr = model.ErrMaterialVersionConflict
	body = call(r, "POST", path, "7", "{}", 409).Body.String()
	if strings.Contains(body, "stale_unreserved") || strings.Contains(body, `"code":40917`) {
		t.Fatal("ambiguous conflicts must not look safely replaceable", body)
	}
	f.withdrawn = true
	info := call(r, "GET", path+"/7", "7", "", 200)
	if !strings.Contains(info.Body.String(), `"source_status":"needs_review"`) || !strings.Contains(info.Body.String(), `"slots":[]`) ||
		strings.Contains(info.Body.String(), "image_id") {
		t.Fatal("revealed withdrawn metadata", info.Body)
	}
	denied := call(r, "GET", path+"/7/pdf", "7", "", 409)
	if !strings.Contains(denied.Body.String(), "来源待核") || strings.Contains(denied.Body.String(), "%PDF") {
		t.Fatal("withdrawal leaked PDF", denied.Body)
	}

}
