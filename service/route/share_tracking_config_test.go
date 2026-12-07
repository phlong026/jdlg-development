package route

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"service/model"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

// 采集整体关闭后，公开配置不得再宣称微信身份可用，否则小程序会继续静默换取身份句柄。
func TestTrackingConfigReportsWechatIdentityOnlyWhileEnabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(sessions.Sessions("test", cookie.NewStore([]byte("test-only-cookie-signing-key-32-bytes"))))
	svc := RegisterTrackingRoutes(router.Group("/api/v1"), &model.UserModel{}, nil, nil)
	svc.WechatIdentityKey = []byte("tracking-config-test-signing-key-0123456789abcdef")
	getConfig := func() map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/tracking/config", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("config status %d: %s", w.Code, w.Body.String())
		}
		var envelope struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data
	}
	svc.Config.Enabled = true
	if got := getConfig()["wechat_identity"]; got != true {
		t.Fatalf("enabled config wechat_identity = %v", got)
	}
	svc.Config.Enabled = false
	if got := getConfig()["wechat_identity"]; got != false {
		t.Fatalf("disabled config still advertises wechat_identity: %v", got)
	}
	if got := getConfig()["enabled"]; got != false {
		t.Fatalf("disabled config enabled = %v", got)
	}
}
