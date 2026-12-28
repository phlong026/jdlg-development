package route

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/agent"
	"service/model"
)

type testBookAPI struct{ reads, changes, files int }

func (a *testBookAPI) Read(_ context.Context, u int64, no string) (agent.PageBook, error) {
	a.reads++
	return agent.PageBook{TaskNo: no}, nil
}
func (a *testBookAPI) Change(_ context.Context, u int64, no string, c agent.BookCommand) (agent.PageBook, error) {
	a.changes++
	return agent.PageBook{TaskNo: no}, nil
}
func (a *testBookAPI) File(_ context.Context, u int64, no string, p, v int) ([]byte, error) {
	a.files++
	return []byte("private"), nil
}

func TestPageBookHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var uid int64
	eligible := false
	r.Use(func(c *gin.Context) { c.Set("user_id", uid); c.Next() })
	svc := &testBookAPI{}
	registerPageBookRoutes(r.Group("/agent"), svc, func(context.Context, int64) bool { return eligible })
	req := func(path, body string, want int) {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		rr := httptest.NewRecorder()
		q := httptest.NewRequest(method, "/agent/runs/r/page-book"+path, strings.NewReader(body))
		q.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rr, q)
		if rr.Code != want || rr.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("status %d want %d: %s", rr.Code, want, rr.Body.String())
		}
	}
	req("", "", 401)
	req("/pages/1?version=1", "", 401)
	uid = 7
	req("", "", 200)
	req("", `{"action":"start","revision":1,"path":"file"}`, 400)
	req("", `{"action":"start","revision":1}{}`, 400)
	req("", `{"action":"start","revision":1}`, 200)
	req("/pages/0?version=1", "", 400)
	req("/pages/1?version=0", "", 400)
	req("/pages/1?version=2&version=1", "", 400)
	req("/pages/257?version=1", "", 400)
	req("", `{"action":"pause","revision":0}`, 400)
	req("/pages/1?version=1", "", 200)
	req("/pdf?revision=1", "", 403)
	eligible = true
	req("/pdf?revision=1&revision=2", "", 400)
	req("/pdf?revision=1", "", 200)
	if svc.reads != 1 || svc.changes != 1 || svc.files != 2 {
		t.Fatal(svc)
	}
}

func TestAgentPageBookRouteFailsClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	if agentDownloadAuthorized(nil)(t.Context(), 7) || agentDownloadAuthorized(&model.UserModel{})(t.Context(), 7) {
		t.Fatal("an unavailable account store authorized a private document")
	}
	router := gin.New()
	if svc := registerConfiguredPageBook(t.Context(), router.Group(queryTestBase), nil, nil, nil, agent.ProposalPDFConfig{}); svc != nil || len(router.Routes()) != 0 {
		t.Fatal("incomplete configuration exposed the page book")
	}
	for _, available := range []bool{false, true} {
		svc := &testBookAPI{}
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Set("user_id", int64(7)); c.Next() })
		var authorize func(context.Context, int64) bool
		probes := 0
		if available {
			authorize = func(ctx context.Context, uid int64) bool {
				probes++
				return uid == 7 && probes == 1
			}
		}
		registerPageBookRoutes(r.Group(queryTestBase), svc, authorize)
		for _, route := range r.Routes() {
			if isMiniprogramProfilePublicTransport(route.Method, route.Path) || isMiniprogramProfileAuthOnly(route.Method, route.Path) {
				t.Fatal("page book bypassed profile gate", route.Method, route.Path)
			}
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", queryTestBase+"/runs/r/page-book/pdf?revision=1", nil))
		if w.Code != 403 || strings.Contains(w.Body.String(), "private") || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("missing or withdrawn eligibility leaked a document", w.Code)
		}
		if (!available && svc.files != 0) || (available && (svc.files != 1 || probes != 2)) {
			t.Fatal("eligibility must be checked before and after the private read", probes, svc.files)
		}
	}
}

func TestAgentPageBookCommandRequiresActualSignedBody(t *testing.T) {
	for _, gate := range []string{"off", "on"} {
		t.Run(gate, func(t *testing.T) {
			f := newAgentAuthFixture(t, gate)
			svc := &testBookAPI{}
			registerPageBookRoutes(f.agent, svc, nil)
			const body = `{"action":"start","revision":1}`
			for _, test := range []struct {
				signed string
				status int
			}{{"{}", 401}, {body, 200}} {
				req := httptest.NewRequest("POST", queryTestBase+"/runs/r/page-book", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				f.sign(t, req, []byte(test.signed))
				w := httptest.NewRecorder()
				f.router.ServeHTTP(w, req)
				if w.Code != test.status || w.Header().Get("Cache-Control") != "private, no-store" {
					t.Fatalf("signed command: got %d, want %d", w.Code, test.status)
				}
			}
			if svc.changes != 1 {
				t.Fatal("unsigned page change reached the service")
			}
		})
	}
}

func TestAgentPageBookKeepsOrdinaryPublicationIndependent(t *testing.T) {
	// Existing documents can predate the frozen plan bindings. Registering
	// the editor must not change the build_document tool already in use.
	ordinary := agent.NewBuildDocumentTool(nil)
	ordinary.ImageSource = func(context.Context, int64, int64, string) ([]byte, error) {
		return []byte("preview"), nil
	}
	book := newPageBookTool(ordinary, model.NewAgentDocumentModel(nil), model.NewAgentArtifactModel(nil), nil)
	if ordinary == book || ordinary.VerifyPlanGeometry || ordinary.RawImageSource != nil || ordinary.FindParent != nil {
		t.Fatal("page book registration mutated ordinary document requirements")
	}
	if !book.VerifyPlanGeometry || book.FindParent == nil || book.RawImageSource == nil {
		t.Fatal("page book missing its private quality gate")
	}
	if data, err := book.RawImageSource(t.Context(), 1, 2, "invalid"); err == nil || len(data) != 0 {
		t.Fatal("private original fell back to the preview reader")
	}
	for _, tool := range []*agent.BuildDocumentTool{ordinary, book} {
		if data, err := tool.ImageSource(t.Context(), 1, 2, "existing"); err != nil || string(data) != "preview" {
			t.Fatal("ordinary preview reader was replaced")
		}
	}
}

func TestAgentPageBookMigrationGate(t *testing.T) {
	for _, tc := range []struct {
		name, flag string
		enabled    bool
	}{
		{"default", "", false},
		{"pending", "0", false},
		{"boolean", "true", false},
		{"padded", " 1 ", false},
		{"complete", "1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AGENT_PAGE_BOOK_MIGRATION_COMPLETE", tc.flag)
			f := newAgentAuthFixture(t, "on")
			svc := &testBookAPI{}
			exposed := registerMigratedPageBookRoutes(f.agent, svc, nil)
			req := httptest.NewRequest("GET", queryTestBase+"/runs/r/page-book", nil)
			f.sign(t, req, []byte("{}"))
			rec := httptest.NewRecorder()
			f.router.ServeHTTP(rec, req)
			if tc.enabled {
				if !exposed || rec.Code != 200 || svc.reads != 1 || len(f.router.Routes()) != 4 {
					t.Fatalf("completed migration: exposed=%v GET=%d reads=%d routes=%d", exposed, rec.Code, svc.reads, len(f.router.Routes()))
				}
				return
			}
			// Even a signed GET can create a new outline on a different node.
			// It must not reach Read while old drafts are still being imported.
			if exposed || rec.Code != 404 || svc.reads != 0 || len(f.router.Routes()) != 0 {
				t.Fatalf("migration in progress: exposed=%v GET=%d reads=%d routes=%d", exposed, rec.Code, svc.reads, len(f.router.Routes()))
			}
		})
	}
}
