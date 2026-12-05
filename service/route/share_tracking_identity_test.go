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
	"service/processor"
	"service/tracking"
)

func trackingIdentityRequest(router *gin.Engine, method, path, body string) (int, string) {
	return trackingIdentityRequestFrom(router, "", method, path, body)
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
	code, body := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", valid)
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
	if !strings.HasPrefix(handle, "wi1.") || strings.Contains(handle, "openid") || strings.Contains(handle, "secret") || response.Data.ExpiresIn != 7*24*60*60 {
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
		if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", test.body); code != test.want {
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
	svc.Code2Session = func(context.Context, string) (string, error) { return "openid-budget-0001", nil }
	for i := 0; i < 3; i++ {
		body := fmt.Sprintf(`{"code":"code-fresh","client_instance":"client-%08d","consent_version":"v1"}`, i)
		if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", body); code != http.StatusOK {
			t.Fatalf("exchange %d inside the budget = %d", i, code)
		}
	}
	if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", `{"code":"code-fresh","client_instance":"client-00000999","consent_version":"v1"}`); code != http.StatusTooManyRequests {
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
	svc.Code2Session = func(context.Context, string) (string, error) { return "openid-loop-0001", nil }
	for i := 0; i < 2; i++ {
		if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", `{"code":"code-fresh","client_instance":"client-0000001","consent_version":"v1"}`); code != http.StatusOK {
			t.Fatalf("exchange %d = %d", i, code)
		}
	}
	if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", `{"code":"code-fresh","client_instance":"client-0000001","consent_version":"v1"}`); code != http.StatusTooManyRequests {
		t.Fatalf("one installation beyond its limit = %d", code)
	}
	if code, _ := trackingIdentityRequest(router, http.MethodPost, "/api/v1/miniprogram/tracking/identity", `{"code":"code-fresh","client_instance":"client-0000002","consent_version":"v1"}`); code != http.StatusOK {
		t.Fatalf("another installation was throttled = %d", code)
	}
}

func TestWechatIdentityClaimIsWiredOnlyToTheWechatStrategy(t *testing.T) {
	claim := func(context.Context, string, int64) error { return nil }
	auth := processor.NewAuthProcessor()
	wechat := processor.NewWechatAuthStrategyWithProfile(nil, nil, nil, "app", "secret")
	auth.RegisterStrategy(wechat)
	if !wireWechatIdentityClaim(auth, claim) {
		t.Fatal("the WeChat strategy did not receive the claim")
	}
	if strategy, _ := auth.GetStrategy("wechat"); strategy.(*processor.WechatAuthStrategy).TrackingIdentityClaim == nil {
		t.Fatal("claim missing on the wired strategy")
	}
	// Nothing to wire must not panic or claim success.
	if wireWechatIdentityClaim(auth, nil) || wireWechatIdentityClaim(nil, claim) {
		t.Fatal("an unwireable combination reported success")
	}
	other := processor.NewAuthProcessor()
	other.RegisterStrategy(processor.NewPasswordAuthStrategy(nil, "miniprogram", nil))
	if wireWechatIdentityClaim(other, claim) {
		t.Fatal("a non-WeChat strategy was treated as the WeChat login")
	}
}
