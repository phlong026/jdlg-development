package officialaccount

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"service/tracking"
)

func qrConfig() Config {
	return Config{Enabled: true, AppID: "wx-official", AppSecret: "official-secret",
		CallbackToken: "callback-token", EncodingAESKey: strings.Repeat("k", 43), PublicOrigin: "https://api.example.com"}
}

func TestCreateBindingQRCodeReturnsADisplayableImage(t *testing.T) {
	var created map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/token":
			_, _ = w.Write([]byte(`{"access_token":"official-token","expires_in":7200}`))
		case "/cgi-bin/qrcode/create":
			if r.URL.Query().Get("access_token") != "official-token" {
				t.Errorf("missing token: %s", r.URL.RawQuery)
			}
			_ = json.NewDecoder(r.Body).Decode(&created)
			_, _ = w.Write([]byte(`{"ticket":"gQH47joAAAAAAAAAASxodHRwOi8v","expire_seconds":600}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	api := tracking.NewWechatAPI()
	api.Base = server.URL
	now := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	qr, err := NewSender(qrConfig(), nil, api).CreateBindingQRCode(context.Background(), "state-123", 10*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	if qr.Ticket != "gQH47joAAAAAAAAAASxodHRwOi8v" || !qr.ExpiresAt.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("qr = %+v", qr)
	}
	if want := "https://mp.weixin.qq.com/cgi-bin/showqrcode?ticket=" + url.QueryEscape(qr.Ticket); qr.ImageURL != want {
		t.Fatalf("image url = %q, want %q", qr.ImageURL, want)
	}
	if created["action_name"] != "QR_STR_SCENE" || created["expire_seconds"] != float64(600) {
		t.Fatalf("create payload = %v", created)
	}
	scene := created["action_info"].(map[string]any)["scene"].(map[string]any)["scene_str"]
	if scene != "state-123" {
		t.Fatalf("scene = %v", scene)
	}
}

func TestCreateBindingQRCodeRefusesWhatThePlatformRefuses(t *testing.T) {
	api := tracking.NewWechatAPI()
	api.Base = "http://127.0.0.1:1"
	now := time.Now()
	sender := NewSender(qrConfig(), nil, api)
	for name, scene := range map[string]string{
		"empty":   "",
		"toolong": strings.Repeat("s", 65),
	} {
		if _, err := sender.CreateBindingQRCode(context.Background(), scene, 10*time.Minute, now); err == nil {
			t.Fatalf("%s scene was accepted", name)
		}
	}
	if _, err := sender.CreateBindingQRCode(context.Background(), "state", 8*24*time.Hour, now); err == nil {
		t.Fatal("a QR longer than seven days was accepted")
	}
	off := qrConfig()
	off.CallbackToken = ""
	if _, err := NewSender(off, nil, api).CreateBindingQRCode(context.Background(), "state", 10*time.Minute, now); err == nil {
		t.Fatal("an unconfigured account created a QR")
	}
}
