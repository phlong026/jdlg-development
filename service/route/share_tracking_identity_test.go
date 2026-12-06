package route

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

func TestWechatIdentityConsentHTTPRecoversOnlyTheAuthorizedOperation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
		Tenant: "identity-recovery-http", Enabled: true, WechatIdentityEnabled: true, WechatIdentityVersion: "identity-v1",
	})
	svc.WechatIdentityKey = []byte("fixture-only-identity-recovery-secret")
	registerWechatIdentityConsentRoutes(router.Group("/tracking"), svc, func(c *gin.Context) {
		switch c.GetHeader("token") {
		case "fixture-a":
			c.Set("user_id", int64(42))
		case "fixture-b":
			c.Set("user_id", int64(43))
		default:
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	}, func(_ context.Context, account int64) (string, error) {
		return fmt.Sprintf("fixture-openid-%d", account), nil
	})
	post := func(path, token string, in any, code int) map[string]any {
		t.Helper()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/tracking/identity-consent"+path, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("token", token)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != code {
			t.Fatalf("%s status=%d want=%d body=%s", path, out.Code, code, out.Body.String())
		}
		var payload struct{ Data map[string]any }
		if code == http.StatusOK {
			if err := json.Unmarshal(out.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
		}
		return payload.Data
	}
	const client = "fixture-client-0001"
	prepare := func() map[string]any {
		return post("/prepare", "fixture-a", map[string]string{"client_instance": client}, 200)
	}
	first := prepare()
	recoveryBody := func(state map[string]any) map[string]any {
		return map[string]any{"permit": state["recovery"], "client_instance": client}
	}
	enableBody := func(state map[string]any) map[string]any {
		return map[string]any{"enabled": true, "terms": svc.WechatIdentityTerms(), "revision": state["revision"], "client_instance": client, "recovery": state["recovery"]}
	}
	assertState := func(out, prepared map[string]any, status string) {
		t.Helper()
		if out["operation_id"] == nil || out["operation_id"] != prepared["operation_id"] || out["status"] != status {
			t.Fatalf("outcome status=%v operation matches=%v", out["status"], out["operation_id"] == prepared["operation_id"])
		}
	}
	cancelBeforeGrant := prepare()
	assertState(post("/withdraw", "", recoveryBody(cancelBeforeGrant), 200), cancelBeforeGrant, "withdrawn")
	post("", "fixture-a", enableBody(first), 409)
	first = prepare()
	post("", "fixture-b", enableBody(first), 403)
	post("", "fixture-a", enableBody(first), 200) // Discard the response.
	active := post("/outcome", "", recoveryBody(first), 200)
	assertState(active, first, "enabled")
	withdrawn := post("/withdraw", "", recoveryBody(first), 200)
	assertState(withdrawn, first, "withdrawn")
	if withdrawn["revision"] != active["revision"] {
		t.Fatal("withdrawal did not acknowledge the grant generation it superseded")
	}
	second := prepare()
	post("", "fixture-a", enableBody(second), 200)
	post("", "fixture-a", map[string]any{"enabled": false, "close_revision": active["revision"]}, 200)
	assertState(post("/withdraw", "", recoveryBody(first), 200), first, "withdrawn")
	assertState(post("/outcome", "", recoveryBody(second), 200), second, "enabled")
	cancelled := prepare()
	assertState(post("/withdraw", "", recoveryBody(cancelled), 200), cancelled, "withdrawn")
	post("", "fixture-a", enableBody(cancelled), 409)
	assertState(post("/outcome", "", recoveryBody(second), 200), second, "enabled")
}

func TestWechatIdentityConsentHTTPChecksCurrentAccountAndClaimToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	store := &governanceTestStore{records: map[string]tracking.Record{}}
	svc := tracking.New(store, tracking.Config{
		Tenant: "identity-http-fixture", Enabled: true, WechatIdentityEnabled: true, WechatIdentityVersion: "identity-v1",
		ConsentVersion: "test-analytics", DefaultOwner: "owner-a", Routes: map[string]tracking.Route{"pages/index/index": {Public: true}},
	})
	svc.WechatIdentityKey = []byte("tracking-identity-route-test-key-0123456789abcdef")
	const token, otherToken, openID = "login-token-fixture", "unrelated-token-fixture", "openid-identity-http-fixture"
	eligible := true
	checks, denyAt, rebindAt := 0, 0, 0
	var abortAtFinal context.CancelFunc
	registerWechatIdentityConsentRoutes(router.Group("/tracking"), svc, func(c *gin.Context) {
		if value := c.GetHeader("token"); value != token && value != otherToken {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Set("user_id", int64(42))
	}, func(ctx context.Context, account int64) (string, error) {
		checks++
		if abortAtFinal != nil && checks == 2 {
			abortAtFinal()
		}
		if !eligible || account != 42 || checks == denyAt {
			return "", &tracking.Error{Status: 403, Message: "denied"}
		}
		if checks == rebindAt {
			return "replacement-openid-fixture", nil
		}
		return openID, ctx.Err()
	})
	requestCtx := context.Background()
	request := func(path, raw, credential string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/tracking"+path, strings.NewReader(raw)).WithContext(requestCtx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("token", credential)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}
	body := `{"enabled":true,"revision":"","client_instance":"client-0000001","terms":{"version":"identity-v1","purpose":"visit_analytics","scope":"wechat_cross_device_and_login"}}`
	if got := request("/identity-consent", body, ""); got.Code != 401 {
		t.Fatalf("anonymous authorization = %d", got.Code)
	}
	if got := request("/identity-consent", strings.Replace(body, "visit_analytics", "marketing", 1), token); got.Code != 400 {
		t.Fatalf("wrong purpose = %d", got.Code)
	}
	if got := request("/identity-consent", body, token); got.Code != 200 {
		t.Fatalf("authorization = %d %s", got.Code, got.Body.String())
	}
	permit := identityRoutePermit(t, svc, openID, "client-0000001")
	svc.Code2Session = func(context.Context, string) (string, error) { return openID, nil }
	handle, err := svc.IssueWechatIdentity(context.Background(), tracking.WechatIdentityInput{Code: "fixture-code", Client: "client-0000001", Consent: "test-analytics", Permit: permit})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := svc.Enter(context.Background(), tracking.EntryInput{Route: "pages/index/index", Client: "client-0000001", Consent: "test-analytics", WechatIdentity: handle.Identity}, 0)
	if err != nil {
		t.Fatal(err)
	}
	view := tracking.Event{Schema: 1, ID: "identity-http-view", Type: "page_view", Session: entry.Session, View: "identity-http-page", Route: entry.Route, Occurred: svc.Now(), AppState: "foreground", PageState: "visible"}
	if results, err := svc.Accept(context.Background(), entry.Token, []tracking.Event{view}); err != nil || len(results) != 1 || results[0].Status != "accepted" {
		t.Fatalf("view fixture=%+v %v", results, err)
	}
	proof, err := svc.WechatIdentityClaimProof(context.Background(), openID, 42, token)
	if err != nil || proof == "" {
		t.Fatalf("proof generation: %v", err)
	}
	claim := fmt.Sprintf(`{"proof":%q}`, proof)
	if got := request("/identity-claim", claim, otherToken); got.Code != 403 {
		t.Fatalf("wrong login token=%d", got.Code)
	}
	eligible = false
	if got := request("/identity-claim", claim, token); got.Code != 403 {
		t.Fatalf("ineligible account claim=%d", got.Code)
	}
	eligible = true
	checks, denyAt = 0, 2
	if got := request("/identity-claim", claim, token); got.Code != 403 {
		t.Errorf("account denied at write still got HTTP %d", got.Code)
	}
	if _, exists := store.snapshot()["identity:"+entry.Session]; exists {
		t.Error("account denied at write left an identity link")
	}
	checks, denyAt, rebindAt = 0, 0, 2
	if got := request("/identity-claim", claim, token); got.Code != 403 {
		t.Errorf("changed WeChat binding at write still got HTTP %d", got.Code)
	}
	if _, exists := store.snapshot()["identity:"+entry.Session]; exists {
		t.Error("changed WeChat binding at write left an identity link")
	}
	checks, rebindAt = 0, 0
	requestCtx, abortAtFinal = context.WithCancel(context.Background())
	if got := request("/identity-claim", claim, token); got.Code == 200 {
		t.Error("aborted claim returned success")
	}
	if _, exists := store.snapshot()["identity:"+entry.Session]; exists {
		t.Error("aborted write left an identity link")
	}
	abortAtFinal()
	requestCtx, abortAtFinal = context.Background(), nil
	if got := request("/identity-claim", claim, token); got.Code != 200 {
		t.Fatalf("valid claim=%d %s", got.Code, got.Body.String())
	}
	if _, exists := store.snapshot()["identity:"+entry.Session]; !exists {
		t.Fatal("verified claim did not persist the link")
	}
}

func trackingIdentityRequest(router *gin.Engine, method, path, body string) (int, string) {
	return trackingIdentityRequestFrom(router, "", method, path, body)
}

func identityRoutePermit(t *testing.T, svc *tracking.Service, openID, client string) string {
	t.Helper()
	ctx := context.Background()
	state, err := svc.GetWechatIdentityConsent(ctx, openID, 42)
	if err != nil {
		t.Fatal(err)
	}
	enable := true
	state, err = svc.SetWechatIdentityConsent(ctx, openID, 42, tracking.WechatIdentityChoice{Terms: svc.WechatIdentityTerms(), Enabled: &enable, Revision: state.Revision, Client: client})
	if err != nil || state.Permit == "" {
		t.Fatalf("fixture authorization: %v", err)
	}
	return state.Permit
}

func withIdentityPermit(body, permit string) string {
	return strings.TrimSuffix(body, "}") + fmt.Sprintf(`,"permit":%q}`, permit)
}

// trackingIdentityRequestFrom sends from one network peer, so a test can tell
// the per-peer limit from the process-wide budget.
func trackingIdentityRequestFrom(router *gin.Engine, peer, method, path, body string) (int, string) {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if peer != "" {
		request.RemoteAddr = peer
	}
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

// The silent identity is a capability the client discovers: while it is off the
// endpoint is absent, so an old client and a new client both keep working.
func TestTrackingIdentityRouteFollowsTheSwitch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	svc := RegisterTrackingRoutes(router.Group("/api/v1"), &model.UserModel{}, nil, nil)
	flag := func() bool {
		code, body := trackingIdentityRequest(router, http.MethodGet, "/api/v1/miniprogram/tracking/config", "")
		var response struct {
			Data struct {
				WechatIdentity bool `json:"wechat_identity"`
			} `json:"data"`
		}
		if code != http.StatusOK || json.Unmarshal([]byte(body), &response) != nil {
			t.Fatalf("config = %d %s", code, body)
		}
		return response.Data.WechatIdentity
	}
	const valid = `{"code":"code-fresh","client_instance":"client-0000001","consent_version":"v1"}`
	if flag() {
		t.Fatal("identity is offered without TRACKING_WECHAT_IDENTITY_ENABLED")
	}
	if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", valid); code != http.StatusNotFound {
		t.Fatalf("disabled identity endpoint = %d", code)
	}

	svc.WechatIdentityKey = []byte("tracking-identity-route-test-key-0123456789abcdef")
	svc.Config.Enabled, svc.Config.ConsentVersion = true, "v1"
	svc.Config.WechatIdentityEnabled, svc.Config.WechatIdentityVersion = true, "identity-v1"
	svc.Config.Tenant = "wechat-consent-test"
	svc.Store = &governanceTestStore{records: map[string]tracking.Record{}}
	exchanges := 0
	svc.Code2Session = func(_ context.Context, code string) (string, error) {
		exchanges++
		switch code {
		case "code-used":
			return "", &tracking.WechatError{Code: 40029}
		case "code-outage":
			return "", tracking.ErrUnavailable
		}
		return "openid-route-secret-0001", nil
	}
	if !flag() {
		t.Fatal("enabled identity is not advertised")
	}
	permit := identityRoutePermit(t, svc, "openid-route-secret-0001", "client-0000001")
	code, body := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", withIdentityPermit(valid, permit))
	var response struct {
		Code int `json:"code"`
		Data struct {
			Identity  string `json:"identity"`
			ExpiresIn int64  `json:"expires_in"`
		} `json:"data"`
	}
	if code != http.StatusOK || json.Unmarshal([]byte(body), &response) != nil || response.Code != 0 {
		t.Fatalf("identity = %d %s", code, body)
	}
	handle := response.Data.Identity
	if !strings.HasPrefix(handle, "wi2.") || strings.Contains(handle, "openid") || strings.Contains(handle, "secret") || response.Data.ExpiresIn != 7*24*60*60 {
		t.Fatalf("handle must be a signed digest with a seven-day lifetime: %q expires_in=%d", handle, response.Data.ExpiresIn)
	}
	if exchanges != 1 {
		t.Fatalf("one code must be exchanged once: %d", exchanges)
	}
	for _, test := range []struct {
		name, body string
		want       int
	}{
		{"used code", `{"code":"code-used","client_instance":"client-0000001","consent_version":"v1"}`, http.StatusBadRequest},
		{"outage", `{"code":"code-outage","client_instance":"client-0000001","consent_version":"v1"}`, http.StatusServiceUnavailable},
		{"stale consent", `{"code":"code-fresh","client_instance":"client-0000001","consent_version":"v0"}`, http.StatusBadRequest},
		{"unknown field", `{"code":"code-fresh","client_instance":"client-0000001","consent_version":"v1","account":42}`, http.StatusBadRequest},
	} {
		if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", withIdentityPermit(test.body, permit)); code != test.want {
			t.Fatalf("%s = %d, want %d", test.name, code, test.want)
		}
	}
	// Only the valid, used and outage requests reach WeChat; stale consent and
	// unknown fields are refused before any exchange.
	if exchanges != 3 {
		t.Fatalf("exchanges = %d, want 3", exchanges)
	}
	// The process-wide budget stops a flood before it spends WeChat's allowance.
}

// Ordinary cold starts must not be throttled by the shared budget, while a
// flood above it is stopped.
func TestTrackingIdentityRouteProcessBudget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	savedClient, savedProcess := identityExchangePerClient, identityExchangePerProcess
	identityExchangePerClient, identityExchangePerProcess = 1000, 3
	t.Cleanup(func() { identityExchangePerClient, identityExchangePerProcess = savedClient, savedProcess })
	router := gin.New()
	svc := RegisterTrackingRoutes(router.Group("/api/v1"), &model.UserModel{}, nil, nil)
	svc.WechatIdentityKey = []byte("tracking-identity-route-test-key-0123456789abcdef")
	svc.Config.Enabled, svc.Config.ConsentVersion = true, "v1"
	svc.Config.WechatIdentityEnabled, svc.Config.WechatIdentityVersion = true, "identity-v1"
	svc.Config.Tenant = "wechat-consent-test"
	svc.Store = &governanceTestStore{records: map[string]tracking.Record{}}
	svc.Code2Session = func(context.Context, string) (string, error) { return "openid-budget-0001", nil }
	for i := 0; i < 3; i++ {
		client := fmt.Sprintf("client-%08d", i)
		body := withIdentityPermit(fmt.Sprintf(`{"code":"code-fresh","client_instance":%q,"consent_version":"v1"}`, client), identityRoutePermit(t, svc, "openid-budget-0001", client))
		if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", body); code != http.StatusOK {
			t.Fatalf("exchange %d inside the budget = %d", i, code)
		}
	}
	if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", withIdentityPermit(`{"code":"code-fresh","client_instance":"client-00000999","consent_version":"v1"}`, identityRoutePermit(t, svc, "openid-budget-0001", "client-00000999"))); code != http.StatusTooManyRequests {
		t.Fatalf("exchange beyond the budget = %d", code)
	}
}

// One installation looping wx.login is stopped long before the shared budget is
// spent, so it cannot starve ordinary visitors.
func TestTrackingIdentityRouteLimitsOneInstallation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	saved := identityExchangePerClient
	identityExchangePerClient = 2
	t.Cleanup(func() { identityExchangePerClient = saved })
	router := gin.New()
	svc := RegisterTrackingRoutes(router.Group("/api/v1"), &model.UserModel{}, nil, nil)
	svc.WechatIdentityKey = []byte("tracking-identity-route-test-key-0123456789abcdef")
	svc.Config.Enabled, svc.Config.ConsentVersion = true, "v1"
	svc.Config.WechatIdentityEnabled, svc.Config.WechatIdentityVersion = true, "identity-v1"
	svc.Config.Tenant = "wechat-consent-test"
	svc.Store = &governanceTestStore{records: map[string]tracking.Record{}}
	svc.Code2Session = func(context.Context, string) (string, error) { return "openid-loop-0001", nil }
	primary := identityRoutePermit(t, svc, "openid-loop-0001", "client-0000001")
	other := identityRoutePermit(t, svc, "openid-loop-0001", "client-0000002")
	for i := 0; i < 2; i++ {
		if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", withIdentityPermit(`{"code":"code-fresh","client_instance":"client-0000001","consent_version":"v1"}`, primary)); code != http.StatusOK {
			t.Fatalf("exchange %d = %d", i, code)
		}
	}
	if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", withIdentityPermit(`{"code":"code-fresh","client_instance":"client-0000001","consent_version":"v1"}`, primary)); code != http.StatusTooManyRequests {
		t.Fatalf("one installation beyond its limit = %d", code)
	}
	if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", withIdentityPermit(`{"code":"code-fresh","client_instance":"client-0000002","consent_version":"v1"}`, other)); code != http.StatusOK {
		t.Fatalf("another installation was throttled = %d", code)
	}
}
