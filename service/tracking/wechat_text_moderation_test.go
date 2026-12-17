package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWechatCheckTextRequiresExplicitPass(t *testing.T) {
	tests := []struct {
		name string
		body string
		want error
		code int
	}{
		{name: "pass", body: `{"errcode":0,"result":{"suggest":"pass","label":100}}`},
		{name: "review", body: `{"errcode":0,"result":{"suggest":"review"}}`, want: ErrWechatTextRejected},
		{name: "risky", body: `{"errcode":0,"result":{"suggest":"risky"}}`, want: ErrWechatTextRejected},
		{name: "legacy rejection", body: `{"errcode":87014,"errmsg":"provider detail"}`, want: ErrWechatTextRejected},
		{name: "business error", body: `{"errcode":40001,"errmsg":"provider detail"}`, code: 40001},
		{name: "missing status", body: `{"result":{"suggest":"pass"}}`, want: ErrUnavailable},
		{name: "missing result", body: `{"errcode":0}`, want: ErrUnavailable},
		{name: "unknown suggestion", body: `{"errcode":0,"result":{"suggest":"future"}}`, want: ErrUnavailable},
		{name: "invalid response", body: `<html>proxy failure</html>`, want: ErrUnavailable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			api := newWechatTextTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/wxa/msg_sec_check" || r.Method != http.MethodPost || r.URL.Query().Get("access_token") != "shared-token" || r.Header.Get("Content-Type") != "application/json" {
					t.Error("incorrect message safety request")
				}
				var body struct {
					OpenID  string `json:"openid"`
					Scene   int    `json:"scene"`
					Version int    `json:"version"`
					Content string `json:"content"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
				}
				if body.OpenID != "visitor-openid" || body.Scene != 2 || body.Version != 2 || body.Content != "一条评论" {
					t.Errorf("incorrect request body: %+v", body)
				}
				fmt.Fprint(w, tc.body)
			})
			err := api.CheckText(context.Background(), "mini-app", "mini-secret", "visitor-openid", WechatTextSceneComment, "一条评论")
			if tc.code != 0 {
				var result *WechatError
				if !errors.As(err, &result) || result.Code != tc.code {
					t.Fatalf("wanted WeChat code %d; got %v", tc.code, err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("CheckText = %v; want %v", err, tc.want)
			}
			if err != nil && strings.Contains(err.Error(), "provider detail") {
				t.Fatal("returned provider message to caller")
			}
			if calls.Load() != 1 {
				t.Fatalf("moderation calls = %d; want 1", calls.Load())
			}
		})
	}
}

func TestWechatCheckTextValidatesInputsBeforeRequest(t *testing.T) {
	var calls atomic.Int32
	api := newWechatTextTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "provider unavailable", http.StatusServiceUnavailable)
	})
	for _, tc := range []struct {
		openID  string
		scene   int
		content string
	}{
		{" ", 2, "测试"},
		{"openid", 0, "测试"},
		{"openid", 5, "测试"},
		{"openid", 2, "\n\t"},
		{"openid", 2, "\xff"},
		{"openid", 2, strings.Repeat("界", MaxWechatTextRunes+1)},
	} {
		if err := api.CheckText(context.Background(), "mini-app", "mini-secret", tc.openID, tc.scene, tc.content); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("CheckText invalid input = %v", err)
		}
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("invalid input made %d network calls", got)
	}
	text := strings.Repeat("界", MaxWechatTextRunes)
	if err := api.CheckText(context.Background(), "mini-app", "mini-secret", "openid", WechatTextSceneForum, text); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("CheckText on non-200 response = %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("valid boundary input made %d network calls; want 1", got)
	}
}

func newWechatTextTestAPI(t *testing.T, action http.HandlerFunc) *WechatAPI {
	t.Helper()
	server := httptest.NewServer(action)
	t.Cleanup(server.Close)
	api := NewWechatAPI()
	api.Base = server.URL
	api.SharedTokens = map[string]TokenFunc{
		"mini-app": func(_ context.Context, appID, secret string) (string, error) {
			if appID != "mini-app" || secret != "mini-secret" {
				t.Error("incorrect mini-program token credentials")
			}
			return "shared-token", nil
		},
	}
	return api
}
