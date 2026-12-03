package route

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

// Only the contact read uses this database. The route's real tracking service
// below verifies each visitor against a separate in-memory event store first.
type visitContactDB struct {
	legacyTestConn
	queries       int
	accept, phone bool
	version       string
}

func (db *visitContactDB) Connect(context.Context) (driver.Conn, error) { return db, nil }
func (*visitContactDB) Driver() driver.Driver                           { return legacyTestDriver{} }
func (db *visitContactDB) QueryContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Rows, error) {
	db.queries++
	if len(args) != 1 || args[0].Value != int64(41) {
		return nil, errors.New("unexpected contact account")
	}
	return &legacyTestRows{
		columns: []string{"accepted", "revision", "purpose", "version", "has_phone"},
		values:  []driver.Value{db.accept, int64(1), model.BusinessContactConsentPurpose, db.version, db.phone},
	}, nil
}

func TestSessionsReturnsCurrentContactReadinessOnlyForAuthorizedVisitor(t *testing.T) {
	dbState := &visitContactDB{}
	db := sql.OpenDB(dbState)
	defer db.Close()
	registered := gin.New()
	svc := RegisterTrackingRoutes(registered.Group("/api/v1"), &model.UserModel{}, nil, model.NewCustomerServiceModel(db))
	now := time.Date(2026, 12, 3, 4, 0, 0, 0, time.UTC)
	store := &governanceTestStore{records: map[string]tracking.Record{}}
	svc.Store, svc.Now, svc.ResolveVisitorProfiles = store, func() time.Time { return now }, nil
	svc.Config.Tenant = "tracking-test"
	for _, visit := range []struct{ key, owner string }{{"u:41", "owned"}, {"u:99", "other"}, {"a:guest", "owned"}} {
		id := "view-" + visit.key
		ev := tracking.Event{ID: id, View: id, Session: id, Type: "page_view", Route: "pages/index/index", Occurred: now.Add(-time.Hour), Received: now.Add(-time.Hour)}
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		store.seed(tracking.Record{Tenant: svc.Config.Tenant, Kind: "event", ID: id, Owner: visit.owner, Visitor: visit.key, Session: id, At: ev.Occurred, Payload: raw})
	}
	scope := tracking.Scope{Tenant: svc.Config.Tenant, Actor: 7, Owners: []string{"owned"}, View: true}
	router := gin.New()
	for _, registeredRoute := range registered.Routes() {
		if registeredRoute.Path == "/api/v1/management/tracking/visitors/:id/sessions" {
			router.GET(registeredRoute.Path, func(c *gin.Context) { c.Set("tracking.scope", scope); c.Next() }, registeredRoute.HandlerFunc)
		}
	}
	for _, tc := range []struct {
		name, visitor       string
		crm, consent, phone bool
		version, want       string
		httpStatus, reads   int
	}{
		{"ready", "u:41", true, true, true, model.BusinessContactConsentVersion, "ready", 200, 1},
		{"withdrawn", "u:41", true, false, true, model.BusinessContactConsentVersion, "not_ready", 200, 1},
		{"no phone", "u:41", true, true, false, model.BusinessContactConsentVersion, "not_ready", 200, 1},
		{"old consent", "u:41", true, true, true, "old-version", "not_ready", 200, 1},
		{"read only", "u:41", false, true, true, model.BusinessContactConsentVersion, "", 200, 0},
		{"anonymous", "a:guest", true, true, true, model.BusinessContactConsentVersion, "", 200, 0},
		{"out of scope", "u:99", true, true, true, model.BusinessContactConsentVersion, "", 404, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope.CRM = tc.crm
			dbState.accept, dbState.phone, dbState.version, dbState.queries = tc.consent, tc.phone, tc.version, 0
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/v1/management/tracking/visitors/"+tc.visitor+"/sessions", nil))
			var body struct {
				Data struct {
					Contact string `json:"contact_status"`
				} `json:"data"`
			}
			if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if resp.Code != tc.httpStatus || body.Data.Contact != tc.want || dbState.queries != tc.reads {
				t.Fatalf("HTTP %d, contact %q, contact reads %d, want %d, %q, %d", resp.Code, body.Data.Contact, dbState.queries, tc.httpStatus, tc.want, tc.reads)
			}
		})
	}
}

// The visit timeline sits inside the auth-protected, no-store management
// group like the customer list it replaces.
func TestTrackingVisitsEndpointRegisteredBehindAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(sessions.Sessions("test", cookie.NewStore([]byte("test-only-cookie-signing-key-32-bytes"))))
	RegisterTrackingRoutes(router.Group("/api/v1"), &model.UserModel{}, nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/management/tracking/visits?channel=timeline", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("cache header %q", got)
	}
}

func TestTrackingFilterReadsVisitChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/visits?channel=code_link&intent=high&group=day", nil)
	f, e := trackingFilter(c)
	if e != nil {
		t.Fatal(e)
	}
	if f.Channel != "code_link" || f.Intent != "high" || f.Group != "day" {
		t.Fatalf("filter = %+v, want channel code_link, intent high and group day", f)
	}
}

func TestAnnotateVisitRiskTagsWithoutUserStoreKeepsList(t *testing.T) {
	list, e := annotateVisitRiskTags(nil, tracking.List{Items: []map[string]any{{"visit_id": "s:c:1", "visitor": map[string]any{"visitor_key": "u:1", "identity_state": "identified"}}}})
	if e != nil {
		t.Fatal(e)
	}
	items, ok := list.Items.([]map[string]any)
	if !ok || len(items) != 1 || items[0]["visit_id"] != "s:c:1" {
		t.Fatalf("items = %#v, want unchanged visit", list.Items)
	}
}
