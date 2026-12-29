package route

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/agent"
)

type packageFixture struct {
	calls int
	fail  bool
}

func (f *packageFixture) Write(ctx context.Context, out io.Writer, user int64, task, page string) error {
	f.calls++
	if user != 7 || task != "run_example" || page != "D1P2" {
		return agent.ErrUnavailable
	}
	out.Write([]byte("PK-package"))
	if f.fail {
		return agent.ErrPackageLimit
	}
	return nil
}

func TestDesignRoutesEnforceOwnerAndAtomicExport(t *testing.T) {
	router := gin.New()
	group := router.Group(queryTestBase, func(c *gin.Context) {
		if c.GetHeader("Test-User") == "7" {
			c.Set("user_id", int64(7))
		}
	})
	allowed := 0
	f := &packageFixture{}
	registerAgentPlanRoutes(group, agent.PlanReviewService{}, f, func(ctx context.Context, u int64) bool { allowed--; return allowed >= 0 && u == 7 })
	call := func(method, suffix, body, user string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, queryTestBase+"/runs/run_example/"+suffix, strings.NewReader(body))
		req.Header.Set("Test-User", user)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" || (want == 200) != (w.Body.String() == "PK-package") {
			t.Fatalf("%s %d %s", suffix, w.Code, w.Body.String())
		}
	}
	for _, suffix := range []string{"design-plan", "design-plan/D1P1", "deliverables"} {
		call("GET", suffix, "", "", 401)
	}
	call("PUT", "design-plan", `{"token":"private","unit_stones":-1}`, "7", 400)
	call("GET", "deliverables?page=D1P2", "", "7", 403)
	if f.calls != 0 {
		t.Fatal("unverified reached archive reader")
	}
	allowed = 1
	call("GET", "deliverables?page=D1P2", "", "7", 403)
	f.fail = true
	allowed = 2
	call("GET", "deliverables?page=D1P2", "", "7", 413)
	f.fail = false
	allowed = 2
	call("GET", "deliverables?page=D1P2", "", "7", 200)
}
