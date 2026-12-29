package route

import (
	"context"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"service/component"
	"service/model"
	"strings"
	"testing"
)

type previewFake struct {
	calls int
	err   error
}

func (f *previewFake) Preview(ctx context.Context, u int64, id string, b []byte) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok || u != 7 || id != queryTestConversation || string(b) != "{}" {
		panic("bad preview scope")
	}
	f.calls++
	return []byte("%PDF-secret"), f.err
}
func TestAgentMaterialPreviewRoute(t *testing.T) {
	f := &previewFake{}
	router := gin.New()
	n := 0
	shared := newAgentStreamLimiter(2, 1)
	registerAgentPreviewRoute(router.Group(queryTestBase, func(c *gin.Context) {
		if c.GetHeader("Test-User") == "7" {
			c.Set("user_id", int64(7))
		}
	}), f, shared, func(ctx context.Context, u int64) bool { n--; return n >= 0 && u == 7 })
	path := queryTestBase + "/conversations/" + queryTestConversation + "/preview-materials"
	if isMiniprogramProfilePublicTransport("POST", path) || isMiniprogramProfileAuthOnly("POST", path) {
		t.Fatal("weakened policy")
	}
	call := func(token string, allowed, want int) {
		t.Helper()
		n = allowed
		r := httptest.NewRequest("POST", path, strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Test-User", token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(w.Body.String(), "%PDF-secret") != (want == 200) {
			t.Fatal(w.Code, w.Body.String())
		}
		if want == 422 && w.Header().Get("X-Agent-Preview-Text") != "2:note" || want != 422 && w.Header().Get("X-Agent-Preview-Text") != "" {
			t.Fatal("wrong preview feedback header", w.Header())
		}
		if want == 200 && (w.Header().Get("Content-Type") != "application/pdf" || w.Header().Get("X-Content-Type-Options") != "nosniff") {
			t.Fatal(w.Header())
		}
	}
	call("", 2, 401)
	call("7", 0, 403)
	if !shared.acquire(7) {
		t.Fatal("shared limit busy")
	}
	call("7", 2, 429)
	shared.release(7)
	if f.calls != 0 {
		t.Fatal("unverified called renderer")
	}
	call("7", 1, 403) // permission revoked during rendering
	f.err = model.ErrAgentRunInvalid
	call("7", 2, 409)
	f.err = &component.MaterialPreviewTextError{Slot: 2, Field: "note"}
	call("7", 2, 422)
	call("7", 1, 403) // no field hint after permission loss
	f.err = &component.MaterialPreviewTextError{Slot: 13, Field: "other"}
	call("7", 2, 503)
	f.err = nil
	call("7", 2, 200)
	if f.calls != 6 {
		t.Fatal(f.calls)
	}
}
