package route

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/agent"
)

type materialCheckFake struct{ calls int }

func (f *materialCheckFake) Check(ctx context.Context, uid int64, conv string, body []byte) (agent.MaterialCheckResult, error) {
	if _, ok := ctx.Deadline(); !ok || uid != 7 || conv != queryTestConversation || string(body) != "{}" {
		panic("unscoped call")
	}
	f.calls++
	return agent.MaterialCheckResult{}, nil
}
func TestAgentMaterialRoute(t *testing.T) {
	svc := &materialCheckFake{}
	router := gin.New()
	limit := newAgentStreamLimiter(2, 1)
	registerAgentMaterialRoute(router.Group(queryTestBase, func(c *gin.Context) {
		if c.GetHeader("Test-User") == "7" {
			c.Set("user_id", int64(7))
		}
	}), svc, limit)
	path := queryTestBase + "/conversations/" + queryTestConversation + "/check-materials"
	if isMiniprogramProfilePublicTransport("POST", path) || isMiniprogramProfileAuthOnly("POST", path) {
		t.Fatal("weaker access policy")
	}
	request := func(token, body string, status int) {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Test-User", token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	request("", "{}", 401)
	request("7", strings.Repeat("0", 16385), 413)
	if !limit.acquire(7) || limit.acquire(7) || !limit.acquire(8) || limit.acquire(9) {
		t.Fatal("parallel read limit")
	}
	request("7", "{}", 429)
	limit.release(7)
	request("7", "{}", 200)
	request("7", "{}", 200)
	if svc.calls != 2 {
		t.Fatal(svc.calls)
	}
}
