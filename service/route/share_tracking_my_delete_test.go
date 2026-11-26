package route

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

func TestMyShareDeleteRouteOnlyRemovesAuthenticatedShare(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().UTC()
	store := &myRouteStore{rows: map[string]tracking.Record{
		"share:token-own-share":   myRouteShare("own-share", "u:11", now.Add(-time.Hour)),
		"share:token-other-share": myRouteShare("other-share", "u:22", now.Add(-time.Hour)),
	}}
	svc := tracking.New(store, tracking.Config{Tenant: "tenant", RawDays: 90, Routes: map[string]tracking.Route{"page": {Title: "页面", Public: true}}})
	router := gin.New()
	group := router.Group("/api/v1/miniprogram/tracking/my-shares", func(c *gin.Context) {
		c.Set("tracking.my.scope", tracking.Scope{Tenant: "tenant", Actor: 11, Owners: []string{"company"}, View: true})
	})
	registerTrackingMyHandlers(group, svc)
	const path = "/api/v1/miniprogram/tracking/my-shares"
	for _, tt := range []struct {
		suffix string
		status int
	}{
		{"/other-share", http.StatusNotFound}, {"/own-share", http.StatusOK}, {"/own-share", http.StatusOK},
	} {
		out := httptest.NewRecorder()
		router.ServeHTTP(out, httptest.NewRequest(http.MethodDelete, path+tt.suffix, nil))
		if out.Code != tt.status || tt.status == http.StatusOK && !strings.Contains(out.Body.String(), `"removed":true`) {
			t.Fatalf("DELETE %s = %d/%s, want %d", tt.suffix, out.Code, out.Body, tt.status)
		}
	}
}
