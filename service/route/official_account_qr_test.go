package route

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/officialaccount"
)

type qrBindingStore struct {
	userID int64
	ttl    time.Duration
}

func (s *qrBindingStore) CreateIntent(_ context.Context, userID int64, _ time.Time, ttl time.Duration) (officialaccount.BindingIntent, error) {
	s.userID, s.ttl = userID, ttl
	return officialaccount.BindingIntent{State: "state-123", UserID: userID, ExpiresAt: time.Now().Add(ttl)}, nil
}
func (s *qrBindingStore) ConsumeAndBind(context.Context, string, string, string, string, bool, time.Time) (officialaccount.Binding, error) {
	return officialaccount.Binding{}, officialaccount.ErrNotBound
}
func (s *qrBindingStore) ResolveBinding(context.Context, int64, string) (officialaccount.Binding, error) {
	return officialaccount.Binding{}, officialaccount.ErrNotBound
}
func (s *qrBindingStore) ResolveVersion(context.Context, int64, string, int64) (officialaccount.Binding, error) {
	return officialaccount.Binding{}, officialaccount.ErrNotBound
}
func (s *qrBindingStore) Unbind(context.Context, int64, string, time.Time) error {
	return officialaccount.ErrNotBound
}
func (s *qrBindingStore) ApplyEvent(context.Context, officialaccount.CallbackEvent, time.Time) (bool, error) {
	return false, nil
}

func qrRouteConfig() officialaccount.Config {
	return officialaccount.Config{Enabled: true, AppID: "wx-official", AppSecret: "official-secret",
		CallbackToken: "callback-token", EncodingAESKey: strings43(), PublicOrigin: "https://api.example.com"}
}

func strings43() string { return strings.Repeat("k", 43) }

func TestBindingQREndpointMintsAnIntentForTheSignedInUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	store := &qrBindingStore{}
	now := time.Date(2026, 12, 5, 20, 0, 0, 0, time.UTC)
	scenes := []string{}
	deps := OfficialAccountDeps{Config: qrRouteConfig(), Store: store, Now: func() time.Time { return now },
		QRCode: func(_ context.Context, scene string, expire time.Duration, at time.Time) (officialaccount.QRCode, error) {
			scenes = append(scenes, scene)
			return officialaccount.QRCode{Ticket: "ticket-1", ImageURL: "https://mp.weixin.qq.com/cgi-bin/showqrcode?ticket=ticket-1", ExpiresAt: at.Add(expire)}, nil
		}}
	authed := router.Group("/official-account")
	authed.Use(func(c *gin.Context) { c.Set("user_id", int64(7)) })
	registerOfficialAccountHandlers(router.Group("/public"), authed, deps)

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/official-account/binding/qr", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		Code int `json:"code"`
		Data struct {
			QRURL     string    `json:"qr_url"`
			ExpiresAt time.Time `json:"expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Code != 0 {
		t.Fatalf("body = %s", response.Body.String())
	}
	if body.Data.QRURL != "https://mp.weixin.qq.com/cgi-bin/showqrcode?ticket=ticket-1" || !body.Data.ExpiresAt.Equal(now.Add(officialaccount.DefaultIntentTTL)) {
		t.Fatalf("data = %+v", body.Data)
	}
	if store.userID != 7 || store.ttl != officialaccount.DefaultIntentTTL || len(scenes) != 1 || scenes[0] != "state-123" {
		t.Fatalf("intent user=%d ttl=%v scenes=%v", store.userID, store.ttl, scenes)
	}
}

func TestBindingQREndpointRefusesWhenUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	authed := router.Group("/official-account")
	authed.Use(func(c *gin.Context) { c.Set("user_id", int64(7)) })
	registerOfficialAccountHandlers(router.Group("/public"), authed, OfficialAccountDeps{Config: qrRouteConfig(), Store: &qrBindingStore{}})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/official-account/binding/qr", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
}
