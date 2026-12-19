package route

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

type myScopeDriver struct{}
type myScopeConn struct{}

func (myScopeDriver) Open(string) (driver.Conn, error)  { return myScopeConn{}, nil }
func (myScopeConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (myScopeConn) Close() error                        { return nil }
func (myScopeConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

// Actor 22 has an institution license but explicit view denials for both its
// personal owner and company owner. A manage flag cannot override those denials.
func (myScopeConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "workbench_organization_members") && !strings.Contains(query, "tracking_access") {
		return workbenchAuthorizationFixtureRows("miniprogram", "active", true), nil
	}

	for _, predicate := range []string{"t.can_view=TRUE", "u.user_type='miniprogram'", "COALESCE(u.status,'active')='active'"} {
		if !strings.Contains(query, predicate) {
			return nil, errors.New("missing predicate: " + predicate)
		}
	}
	if strings.Contains(query, "t.can_manage=TRUE OR") || strings.Contains(query, "OR t.can_manage=TRUE") {
		return nil, errors.New("manage grant widened visitor access")
	}
	if args[0].Value.(int64) == 11 {
		return &myScopeOwnerRows{values: []myScopeOwner{{"company", false}}}, nil
	}
	return &myScopeOwnerRows{}, nil
}

func init() { sql.Register("tracking-my-scope", myScopeDriver{}) }

type myRouteStore struct {
	mu   sync.Mutex
	rows map[string]tracking.Record
}

type myRouteRepo struct{ rows map[string]tracking.Record }

func (s *myRouteStore) Transaction(_ context.Context, _ string, fn func(tracking.Repository) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn(myRouteRepo{s.rows})
}

func (s *myRouteStore) ReadTransaction(_ context.Context, _ string, fn func(tracking.Repository) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn(myRouteRepo{s.rows})
}

func (r myRouteRepo) Get(kind, id string) (tracking.Record, error) {
	row, ok := r.rows[kind+":"+id]
	if !ok {
		return row, tracking.ErrNotFound
	}
	return row, nil
}
func (r myRouteRepo) List(kind string) ([]tracking.Record, error) {
	rows := []tracking.Record{}
	for _, row := range r.rows {
		if row.Kind == kind {
			rows = append(rows, row)
		}
	}
	return rows, nil
}
func (r myRouteRepo) Put(row tracking.Record) error {
	r.rows[row.Kind+":"+row.ID] = row
	return nil
}
func (r myRouteRepo) Insert(row tracking.Record) error {
	if _, ok := r.rows[row.Kind+":"+row.ID]; ok {
		return errors.New("duplicate")
	}
	return r.Put(row)
}
func (r myRouteRepo) Remove(kind, id string) error {
	delete(r.rows, kind+":"+id)
	return nil
}

func myRouteShare(id, sharer string, at time.Time) tracking.Record {
	share := tracking.Share{ID: id, Route: "page", Owner: "company", Sharer: sharer, Origin: "miniprogram", Expires: at.Add(30 * 24 * time.Hour)}
	payload, _ := json.Marshal(share)
	return tracking.Record{Kind: "share", ID: "token-" + id, Owner: "company", Visitor: sharer, Share: id, At: at, Payload: payload}
}

func TestMySharesRejectMetricVersionBeforeServiceRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/api/v1/miniprogram/tracking/my-shares")
	group.Use(func(c *gin.Context) {
		c.Set("tracking.my.scope", tracking.Scope{Tenant: "tenant", Actor: 11, Owners: []string{"company"}, View: true})
		c.Next()
	})
	registerTrackingMyHandlers(group, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/tracking/my-shares?metric_version=old", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d body=%s, want 409", response.Code, response.Body.String())
	}
}

func TestMySharesScopePreservesExplicitOwnerViewDenials(t *testing.T) {
	db, err := sql.Open("tracking-my-scope", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	allowed, err := loadMiniTrackingMyScope(context.Background(), db, "tenant", 11)
	if err != nil || !allowed.View || !allowed.Allows("company") {
		t.Fatalf("view grant = %+v err=%v", allowed, err)
	}
	if _, err = loadMiniTrackingMyScope(context.Background(), db, "tenant", 22); err == nil {
		t.Fatal("explicit owner view denials were bypassed")
	} else {
		var denied *tracking.Error
		if !errors.As(err, &denied) || denied.Status != http.StatusForbidden {
			t.Fatalf("owner-denied error = %v, want 403", err)
		}
	}
	router := gin.New()
	router.GET("/my-shares", func(c *gin.Context) {
		_, err := loadMiniTrackingMyScope(c.Request.Context(), db, "tenant", 22)
		trackingResponse(c, nil, err)
	})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/my-shares", nil))
	if response.Code != http.StatusForbidden {
		t.Fatalf("owner-denied route status = %d body=%s", response.Code, response.Body.String())
	}
}

func TestMySharesCapabilityDenialDoesNotBecomeDataAccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := sql.Open("tracking-my-scope", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, test := range []struct {
		actor  int64
		path   string
		status int
	}{
		{22, "/context", 200},
		{22, "", 403},
		{22, "/someone-elses-share/visits", 403},
		{0, "/context", 401},
		{11, "/context", 200},
	} {
		router := gin.New()
		g := router.Group("/api/v1/miniprogram/tracking/my-shares", func(c *gin.Context) {
			c.Set("user_id", test.actor)
			c.Next()
		}, miniTrackingMyScopeMiddleware(db, "tenant"))
		registerTrackingMyHandlers(g, nil)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/tracking/my-shares"+test.path+"?can_view=true&owner=company&user_id=11", nil))
		if response.Code != test.status {
			t.Fatalf("actor=%d path=%s got=%d body=%s", test.actor, test.path, response.Code, response.Body.String())
		}
		if test.actor == 22 && test.path == "/context" {
			var result struct {
				Data struct {
					CanView bool     `json:"can_view"`
					Owners  []string `json:"owners"`
				} `json:"data"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Data.CanView || result.Data.Owners == nil || len(result.Data.Owners) != 0 {
				t.Fatalf("denied capability disclosed a scope: %s", response.Body.String())
			}
		}
		if response.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("capability response must not be cached")
		}
	}
	router := gin.New()
	g := router.Group("/api/v1/miniprogram/tracking/my-shares", func(c *gin.Context) { c.Set("user_id", int64(11)); c.Next() }, miniTrackingMyScopeMiddleware(nil, "tenant"))
	registerTrackingMyHandlers(g, nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/tracking/my-shares/context", nil))
	if response.Code != 503 {
		t.Fatalf("backend failure became no permission: %d %s", response.Code, response.Body.String())
	}
}

func TestMySharesContextRequiresRealSignedMiniSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	svc := tracking.New(nil, tracking.Config{Tenant: "tenant"})
	registerTrackingMyRoutes(router.Group("/api/v1/miniprogram/tracking"), svc, &model.UserModel{}, nil)
	for _, token := range []string{"", "client-asserted-token"} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/tracking/my-shares/context?user_id=11&can_view=true", nil)
		request.Header.Set("token", token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("unsigned context status=%d body=%s", response.Code, response.Body.String())
		}
	}
}

func TestMySharesContextReportsOnlyExplicitViewScopeWithoutReadingRecords(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := sql.Open("tracking-my-scope", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, test := range []struct {
		actor  int64
		status int
	}{{0, http.StatusUnauthorized}, {22, http.StatusForbidden}, {11, http.StatusOK}} {
		router := gin.New()
		group := router.Group("/api/v1/miniprogram/tracking/my-shares", func(c *gin.Context) {
			scope, err := loadMiniTrackingMyScope(c.Request.Context(), db, "tenant", test.actor)
			if err != nil {
				trackingResponse(c, nil, err)
				return
			}
			c.Set("tracking.my.scope", scope)
			c.Next()
		})
		// 权限探测不应调用记录服务；nil 可防止它悄悄变成分享列表读取。
		registerTrackingMyHandlers(group, nil)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/tracking/my-shares/context?owner=other&user_id=11&can_manage=true", nil))
		if response.Code != test.status {
			t.Fatalf("actor=%d status=%d body=%s", test.actor, response.Code, response.Body.String())
		}
		if test.status != http.StatusOK {
			continue
		}
		var result struct {
			Data map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Data) != 2 || string(result.Data["can_view"]) != "true" || string(result.Data["owners"]) != `["company"]` {
			t.Fatalf("context must contain only server-owned view capability: %s", response.Body.String())
		}
	}
}

func TestMySharesHTTPAlwaysUsesAuthenticatedActor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
	store := &myRouteStore{rows: map[string]tracking.Record{}}
	for _, row := range []tracking.Record{
		myRouteShare("share-b-0001", "u:11", now.Add(-2*time.Hour)),
		myRouteShare("share-d-0001", "u:22", now.Add(-time.Hour)),
	} {
		store.rows[row.Kind+":"+row.ID] = row
	}
	svc := tracking.New(store, tracking.Config{Tenant: "tenant", Routes: map[string]tracking.Route{"page": {Title: "页面", Public: true}}, RetentionDays: 180})
	svc.Now = func() time.Time { return now }
	router := gin.New()
	group := router.Group("/api/v1/miniprogram/tracking/my-shares")
	group.Use(func(c *gin.Context) {
		c.Set("tracking.my.scope", tracking.Scope{Tenant: "tenant", Actor: 11, Owners: []string{"company"}, View: true})
		c.Next()
	})
	registerTrackingMyHandlers(group, svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/tracking/my-shares?sharer_id=u:22", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	if !strings.Contains(body, "share-b-0001") || strings.Contains(body, "share-d-0001") {
		t.Fatalf("authenticated actor isolation failed: %s", body)
	}
}

func TestMyCustomerReadsWithNullableLegacyMaterial(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	const route = "pages/inspirationdetail/inspirationdetail"
	const version = 7
	store := &myRouteStore{rows: map[string]tracking.Record{}}
	seed := func(row tracking.Record, payload any) {
		t.Helper()
		var err error
		row.Payload, err = json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		store.rows[row.Kind+":"+row.ID] = row
	}
	seedShare := func(id int, owner, sharer string, created time.Time) string {
		contentID := tracking.LegacyID(route, int64(id))
		shareID := fmt.Sprintf("share-%d", id)
		seed(tracking.Record{Kind: "share", ID: "token-" + shareID, Owner: owner, Visitor: sharer, Share: shareID, At: created},
			tracking.Share{ID: shareID, Owner: owner, Sharer: sharer, Route: route, Content: contentID, Version: version, Channel: "app_message", Expires: now.Add(time.Hour)})
		seed(tracking.Record{Kind: "version", ID: fmt.Sprintf("%s:%d", contentID, version), At: created},
			tracking.Content{ID: contentID, Version: version, Route: route, Title: fmt.Sprintf("冻结标题%d", id), Status: "published"})
		return shareID
	}
	seedView := func(id int, owner, visitor, shareID string) {
		viewID := fmt.Sprintf("view-%d", id)
		session := fmt.Sprintf("session-%d", id)
		at := now.Add(-time.Minute)
		contentID := tracking.LegacyID(route, int64(id))
		seed(tracking.Record{Kind: "event", ID: viewID, Owner: owner, Session: session, Visitor: visitor, Content: contentID, Share: shareID, At: at},
			tracking.Event{ID: viewID, Type: "page_view", Route: route, Content: contentID, Version: version, View: viewID, Session: session, Share: shareID, Occurred: at, Received: at})
	}
	for id := 1; id <= 55; id++ {
		shareID := seedShare(id, "company", "u:11", now.Add(-time.Duration(id)*time.Hour))
		if id == 1 {
			seedView(id, "company", "u:77", shareID)
		}
	}
	seedView(9001, "company", "a:old-device", seedShare(9001, "company", "u:11", now.AddDate(0, 0, -7)))
	seed(tracking.Record{Kind: "identity", ID: "session-9001", Owner: "company", At: now.Add(-time.Second)},
		map[string]string{"visitor_key": "u:88", "original_visitor_key": "a:old-device"})
	seedView(9018, "company", "u:99", seedShare(9018, "company", "u:22", now.Add(-time.Hour)))
	seedView(9019, "other-company", "u:99", seedShare(9019, "other-company", "u:11", now.Add(-time.Hour)))

	connector := &legacyBatchConnector{}
	db := sql.OpenDB(connector)
	defer db.Close()
	service := tracking.New(store, tracking.Config{Tenant: "tenant", RetentionDays: 180})
	service.Now = func() time.Time { return now }
	service.ResolveLegacyBatchContext = makeTrackingLegacyBatchResolver(db)
	scope := tracking.Scope{Tenant: "tenant", Actor: 11, Owners: []string{"company"}, View: true}
	for _, days := range []int{3, 30} {
		t.Run(fmt.Sprintf("last-%d-days", days), func(t *testing.T) {
			filter := tracking.Filter{AsOf: now, Start: now.AddDate(0, 0, -days), Limit: 20}
			ctx := context.Background()
			visitors, err := service.MyVisitors(ctx, scope, scope.Actor, filter)
			// u:77（我的分享）、u:88（匿名历史并入）、u:99（同事分享了我的内容）；other-company 不在范围内。
			if err != nil || len(visitors.Items.([]tracking.MyVisitor)) != 3 {
				t.Fatalf("customer summary: err=%v items=%+v", err, visitors.Items)
			}
			shareFilter := filter
			shareFilter.CreatedWindow = true
			shares, err := service.MyShares(ctx, scope, scope.Actor, shareFilter)
			if err != nil || len(shares.Items.([]tracking.MyShare)) != 20 {
				t.Fatalf("first share page: err=%v", err)
			}
			feed, err := service.MyVisitFeed(ctx, scope, scope.Actor, filter)
			if err != nil {
				t.Errorf("visit feed: %v", err)
			} else {
				items := feed.Items.([]tracking.MyVisitFeedItem)
				if len(items) != 3 || items[0].Title != "冻结标题1" || items[1].Title != "冻结标题9001" || items[1].Visitor.Key != "u:88" || items[2].Title != "冻结标题9018" || items[2].SharedByMe {
					t.Errorf("visit list must hold my content's three visits and nothing from another owner: %+v", items)
				}
			}
			stats, err := service.MyContentStats(ctx, scope, scope.Actor, filter)
			if err != nil {
				t.Errorf("content stats: %v", err)
			} else {
				items := stats.Items.([]tracking.MyContentStat)
				found := false
				for _, item := range items {
					if item.Version == version && item.Title == "冻结标题9001" && item.Views == 1 {
						found = true
					}
				}
				if len(items) != 3 || !found {
					t.Errorf("materials of another owner or missing visit: %+v", items)
				}
			}
		})
	}
	// 只批量解析实际需要的素材，逐次列表不为当页以外的分享补取封面。
	if connector.queries != 6 || connector.largestBatch != 20 {
		t.Fatalf("legacy material queries = %d largest batch = %d, want 6 batched queries and at most 20 materials per page", connector.queries, connector.largestBatch)
	}
}

// share_cursor 已停用，trackingFilter 不再解析它；entry 分页游标必须照读。
func TestTrackingFilterReadsEntryCursorAndIgnoresShareCursor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/?cursor=entry-page&share_cursor=stale&q=%E5%BA%AD%E9%99%A2", nil)
	f, err := trackingFilter(c)
	if err != nil || f.Cursor != "entry-page" || f.Search != "庭院" {
		t.Fatalf("filter = %+v err = %v", f, err)
	}
}

// 9.6 策略：客户视图路由由 TRACKING_MY_CUSTOMER_VIEW_ENABLED 门控，默认不注册。
func TestMyCustomerViewRoutesGateBehindEnvSwitch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := tracking.New(nil, tracking.Config{Tenant: "tenant"})
	for _, test := range []struct {
		enabled bool
		want    int
	}{
		{false, http.StatusNotFound},
		{true, http.StatusUnauthorized},
	} {
		if test.enabled {
			t.Setenv("TRACKING_MY_CUSTOMER_VIEW_ENABLED", "true")
		} else {
			t.Setenv("TRACKING_MY_CUSTOMER_VIEW_ENABLED", "")
		}
		for _, path := range []string{"/api/v1/miniprogram/tracking/my-visits", "/api/v1/miniprogram/tracking/my-visitors", "/api/v1/miniprogram/tracking/my-content-stats"} {
			router := gin.New()
			registerTrackingMyRoutes(router.Group("/api/v1/miniprogram/tracking"), svc, &model.UserModel{}, nil)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			if response.Code != test.want {
				t.Fatalf("enabled=%v path=%s status=%d body=%s", test.enabled, path, response.Code, response.Body.String())
			}
		}
	}
}

// An actor may distribute the same material for two organizations. The first
// page and direct share lookup must both check the card, not just the owner.
func TestMySharesScopeSeparatesOrganizationsBeforePaging(t *testing.T) {
	db, state := designerScopeDB(t, map[int64]designerScopeAccount{41: {userType: "miniprogram", status: "active", licensed: true}})
	state.shares = map[int64][]string{41: {"company"}}
	scope, err := loadMiniTrackingMyScope(t.Context(), db, "tenant-a", 41)
	if err != nil {
		t.Fatal(err)
	}
	store := &myRouteStore{rows: map[string]tracking.Record{}}
	svc := tracking.New(store, tracking.Config{Tenant: scope.Tenant, Enabled: true, Routes: map[string]tracking.Route{"page": {Public: true, Title: "作品"}}})
	for i, organization := range []int{1, 2, 2, 0} {
		share := myRouteShare(fmt.Sprintf("issued-card-%d", i), "u:41", time.Now().Add(time.Duration(i-10)*time.Minute))
		var fields map[string]any
		if err := json.Unmarshal(share.Payload, &fields); err != nil {
			t.Fatal(err)
		}
		fields["issuer_organization_id"] = organization
		share.Payload, err = json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		store.rows["share:"+share.ID] = share
	}
	list, err := svc.MyShares(t.Context(), scope, 41, tracking.Filter{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := list.Items.([]tracking.MyShare); len(got) != 1 || got[0].ID != "issued-card-0" || list.Cursor != "" {
		t.Errorf("expected only the current institution card on page one, got %+v, has cursor=%v", got, list.Cursor != "")
	}
	if _, err := svc.MyShareVisits(t.Context(), scope, 41, "issued-card-1", tracking.Filter{}); err == nil {
		t.Error("foreign institution visit detail was available by share ID")
	}
}

func TestMyVisitHTTPIndependentPagesAndSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, 12, 13, 2, 30, 0, 0, time.UTC)
	store := &myRouteStore{rows: map[string]tracking.Record{}}
	for i := 0; i < 24; i++ {
		id := fmt.Sprintf("event-%04d", i)
		at := now.Add(-time.Duration(i+1) * time.Minute)
		e := tracking.Event{ID: id, View: id, Session: "session-" + id, Type: "page_view", Route: "page", Occurred: at, Received: at}
		payload, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		store.rows["event:"+id] = tracking.Record{ID: id, Owner: "company", Visitor: "u:22", Session: e.Session, Kind: "event", At: at, Payload: payload}
	}
	svc := tracking.New(store, tracking.Config{Tenant: "tenant", Routes: map[string]tracking.Route{"page": {Title: "页面", Public: true}}, VisitFeedEventCap: 5})
	svc.Now = func() time.Time { return now }
	router := gin.New()
	actor := int64(11)
	router.GET("/my-visits", func(c *gin.Context) {
		c.Set("tracking.my.scope", tracking.Scope{Tenant: "tenant", Actor: actor, Owners: []string{"company"}, View: true})
	}, myVisitListHandler(svc))
	get := func(q string, want int) tracking.List {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/my-visits?"+q, nil))
		if w.Code != want {
			t.Fatalf("status %d want %d: %.250s", w.Code, want, w.Body.String())
		}
		var body struct{ Data tracking.List }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Data
	}
	first := get("preview=1&read_page=1&limit=20&user_id=22", 200)
	if !first.ReadPage || !first.SummaryPending || first.Cursor == "" || len(first.Items.([]any)) != 20 {
		t.Fatal("missing first page")
	}
	snap := "&as_of=" + first.AsOf.Format(time.RFC3339Nano)
	sum := get("read_summary=1&limit=20"+snap, 200)
	if !sum.ReadSummary || !sum.EventsTruncated || sum.ViewCount != 5 || sum.SummaryPending || sum.Cursor != "" {
		t.Fatal("partial summary did not report the cap")
	}
	next := "read_page=1&limit=20&cursor=" + first.Cursor + snap
	now = now.Add(time.Second)
	last := get(next, 200)
	if !last.ReadPage || last.Cursor != "" || len(last.Items.([]any)) != 4 || !last.AsOf.Equal(first.AsOf) {
		t.Fatal("summary cap affected continuation")
	}
	get("read_page=1&read_summary=1", 400)
	get("read_summary=1&intent=high", 400)
	get("read_page=1&q=abc", 400)
	actor = 22
	get(next, 400)
}
