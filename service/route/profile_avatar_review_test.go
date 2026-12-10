package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"service/config"
	"service/internal/testmysql"
	"service/model"
	"service/officialaccount"
	"service/tracking"
)

func TestProfileAvatarReviewOnlyAcceptsOwnCanonicalObject(t *testing.T) {
	cfg := &config.Config{COS: config.COSConfig{Domain: "https://static.example", Prefix: "assets/"}}
	const own = "https://static.example/assets/reference/42/defc287e-41b2-4349-9f77-f7385904fed4.png"
	for _, tc := range []struct {
		url   string
		valid bool
	}{
		{own, true},
		{"https://static.example/assets/reference/8/defc287e-41b2-4349-9f77-f7385904fed4.png", false},
		{"https://static.example.evil.test/assets/reference/42/defc287e-41b2-4349-9f77-f7385904fed4.png", false},
		{own + "?other=1", false},
		{own + "#fragment", false},
		{"https://static.example/assets/reference/42/../defc287e-41b2-4349-9f77-f7385904fed4.png", false},
		{"https://static.example/assets/reference/42/defc287e-41b2-4349-9f77-f7385904fed4.gif", false},
	} {
		if got := validProfileAvatarURL(cfg, 42, tc.url); got != tc.valid {
			t.Errorf("%q validity = %t, want %t", tc.url, got, tc.valid)
		}
	}
}

func TestProfileAvatarReviewRequiresExplicitWeChatPass(t *testing.T) {
	for _, tc := range []struct {
		name, payload, want string
	}{
		{"pass", `{"Event":"wxa_media_check","appid":"wx-app","trace_id":"t1","version":2,"errcode":0,"result":{"suggest":"pass"}}`, "approved"},
		{"risky", `{"Event":"wxa_media_check","appid":"wx-app","trace_id":"t1","version":2,"errcode":0,"result":{"suggest":"risky"}}`, "rejected"},
		{"review", `{"Event":"wxa_media_check","appid":"wx-app","trace_id":"t1","version":2,"errcode":0,"result":{"suggest":"review"}}`, "rejected"},
		{"missing code", `{"Event":"wxa_media_check","appid":"wx-app","trace_id":"t1","version":2,"result":{"suggest":"pass"}}`, "failed"},
		{"failed check", `{"Event":"wxa_media_check","appid":"wx-app","trace_id":"t1","version":2,"errcode":-1,"result":{"suggest":"pass"}}`, "failed"},
		{"unknown decision", `{"Event":"wxa_media_check","appid":"wx-app","trace_id":"t1","version":2,"errcode":0}`, "failed"},
		{"old version", `{"Event":"wxa_media_check","appid":"wx-app","trace_id":"t1","version":1,"errcode":0,"result":{"suggest":"pass"}}`, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result wechatProfileAvatarResult
			if err := json.Unmarshal([]byte(tc.payload), &result); err != nil {
				t.Fatal(err)
			}
			if got := result.status(); got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProfileAvatarReviewSignedCallbackWithPaymentsDisabled(t *testing.T) {
	keys := enabledOfficialConfig(t)
	cfg := &config.Config{
		Wechat:     config.WechatConfig{AppID: keys.AppID},
		VirtualPay: config.VirtualPayConfig{MessageToken: keys.CallbackToken, MessageEncodingAESKey: keys.EncodingAESKey},
	}
	router := gin.New()
	var received []byte
	RegisterWXMsgRoutes(router.Group("/api/v1"), cfg, VirtualPayDeps{ReceiveAvatarReview: func(_ context.Context, payload []byte) error {
		received = payload
		return nil
	}})
	body := []byte(`{"Event":"wxa_media_check","trace_id":"avatar-fixture"}`)
	encrypted := encryptOfficialRouteEvent(t, keys, body)
	envelope, err := json.Marshal(map[string]string{"Encrypt": encrypted})
	if err != nil {
		t.Fatal(err)
	}
	signature := officialaccount.SignCallback(keys.CallbackToken, "1700000000", "avatar", encrypted)
	request := func(signature string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		url := "/api/v1/wxmsg/push?timestamp=1700000000&nonce=avatar&msg_signature=" + signature
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, url, bytes.NewReader(envelope)))
		return w
	}
	if w := request("invalid"); w.Code < 400 || received != nil {
		t.Fatalf("unauthenticated callback reached media handler: %d", w.Code)
	}
	if w := request(signature); w.Code != http.StatusOK || w.Body.String() != "success" || !bytes.Equal(received, body) {
		t.Fatalf("signed media callback was not acknowledged: %d %q", w.Code, w.Body.String())
	}
}

func TestProfileAvatarReviewProviderRoundTripWithEarlyCallback(t *testing.T) {
	t.Run("bound account", func(t *testing.T) { testProfileAvatarReviewRoundTrip(t, "openid-fixture", false) })
	t.Run("phone account without WeChat binding", func(t *testing.T) { testProfileAvatarReviewRoundTrip(t, nil, true) })
	t.Run("bound WeChat account with expired visit", func(t *testing.T) { testProfileAvatarReviewRoundTrip(t, "openid-stale", true) })
}

func testProfileAvatarReviewRoundTrip(t *testing.T, storedOpenID any, needsFreshCode bool) {
	t.Helper()
	ctx := context.Background()
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	if _, err := db.Exec(`CREATE TABLE users (id BIGINT PRIMARY KEY, openid VARCHAR(64))`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (id, openid) VALUES (42, ?)`, storedOpenID); err != nil {
		t.Fatal(err)
	}
	if err := model.NewUserProfileModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_profiles (user_id, avatar) VALUES (42, 'prior-avatar')`); err != nil {
		t.Fatal(err)
	}
	cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	defer cache.Close()
	cfg := &config.Config{
		COS:        config.COSConfig{Domain: "https://static.example", Prefix: "assets/"},
		Wechat:     config.WechatConfig{AppID: "wx-fixture", AppSecret: "fixture"},
		VirtualPay: config.VirtualPayConfig{MessageToken: "test", MessageEncodingAESKey: "test"},
	}
	reviewer := newProfileAvatarReviewer(cfg, db, cache)
	if err := reviewer.store.InitTable(); err != nil {
		t.Fatal(err)
	}
	const approved = "https://static.example/assets/reference/42/defc287e-41b2-4349-9f77-f7385904fed4.png"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/sns/jscode2session" {
			if !needsFreshCode || req.Method != http.MethodGet || req.URL.Query().Get("appid") != cfg.Wechat.AppID ||
				req.URL.Query().Get("js_code") != "fixture-code" {
				t.Error("unexpected temporary WeChat code exchange")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, `{"openid":"openid-fixture"}`)
			return
		}
		if req.Method != http.MethodPost || req.URL.Path != "/wxa/media_check_async" || req.URL.Query().Get("access_token") != "fixture-token" {
			t.Errorf("unexpected WeChat request: %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var request struct {
			URL     string `json:"media_url"`
			OpenID  string `json:"openid"`
			Scene   int    `json:"scene"`
			Version int    `json:"version"`
			Media   int    `json:"media_type"`
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			t.Errorf("decode image review request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.OpenID == "openid-stale" {
			_, _ = io.WriteString(w, `{"errcode":61010}`)
			return
		}
		if request.URL != approved || request.OpenID != "openid-fixture" || request.Scene != 1 ||
			request.Version != 2 || request.Media != 2 {
			t.Errorf("wrong image review request: %+v", request)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := reviewer.receive(req.Context(), []byte(`{"Event":"wxa_media_check","appid":"wx-fixture","trace_id":"fixture-early","version":2,"errcode":0,"result":{"suggest":"pass"}}`)); err != nil {
			t.Errorf("early callback failed: %v", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var current string
		if err := db.QueryRow(`SELECT avatar FROM user_profiles WHERE user_id=42`).Scan(&current); err != nil || current != "prior-avatar" {
			t.Errorf("image was applied without binding: %q, error=%v", current, err)
		}
		_, _ = io.WriteString(w, `{"errcode":0,"trace_id":"fixture-early"}`)
	}))
	defer server.Close()
	reviewer.api = tracking.NewWechatAPI()
	reviewer.api.Base = server.URL
	reviewer.api.SharedTokens = map[string]tracking.TokenFunc{
		cfg.Wechat.AppID: func(context.Context, string, string) (string, error) { return "fixture-token", nil },
	}
	code := ""
	if needsFreshCode {
		if _, err := reviewer.updateState(ctx, 42, approved, false, ""); !errors.Is(err, errProfileAvatarWechatRequired) {
			t.Fatalf("expected fresh mini program identity, got %v", err)
		}
		code = "fixture-code"
	}
	review, err := reviewer.updateState(ctx, 42, approved, false, code)
	if err != nil || review.Status != "approved" {
		t.Fatalf("review after binding cached early verdict: %+v, error=%v", review, err)
	}
	var current string
	if err := db.QueryRow(`SELECT avatar FROM user_profiles WHERE user_id=42`).Scan(&current); err != nil || current != approved {
		t.Fatalf("approved image was not saved: %q, error=%v", current, err)
	}
}
