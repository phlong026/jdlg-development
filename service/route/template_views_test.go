package route

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestTemplateRecentViewsProtectsUnpublishedAndDistinguishesZeroFromFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	published, fail, loads := true, false, 0
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	router.GET("/:id/views", newTemplateRecentViewsHandler(
		func(ctx context.Context, id int64) (bool, error) { return id == 41 && published, nil },
		func(ctx context.Context, id int64, at time.Time) (int64, error) {
			loads++
			if id != 41 || !at.Equal(now) {
				t.Fatal("wrong template or cutoff")
			}
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("metrics inquiry needs a deadline")
			}
			if fail {
				return 0, errors.New("database failed")
			}
			return 0, nil
		}, func() time.Time { return now },
	))
	get := func(id string) *httptest.ResponseRecorder {
		out := httptest.NewRecorder()
		router.ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/"+id+"/views", nil))
		return out
	}
	for i := 0; i < 2; i++ {
		out := get("41")
		if out.Code != 200 || !strings.Contains(out.Body.String(), `"view_count_30d":0`) {
			t.Fatal(out.Code, out.Body.String())
		}
	}
	if loads != 1 {
		t.Fatal("fresh zero did not use cache", loads)
	}
	published = false
	if out := get("41"); out.Code != 404 {
		t.Fatal("cached count leaked after unpublishing", out.Code)
	}
	published, fail = true, true
	now = now.Add(2 * time.Minute)
	out := get("41")
	if out.Code != 503 || strings.Contains(out.Body.String(), "view_count_30d") {
		t.Fatal("unavailable appears as zero", out.Body.String())
	}
}
