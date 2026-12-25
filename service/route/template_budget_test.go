package route

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"service/model"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

type budgetLookupStub struct {
	calls int
	ids   []int64
	err   error
}

func (s *budgetLookupStub) PublishedTemplateBudgets(_ context.Context, ids []int64) (map[int64]model.TemplateBudgetReference, error) {
	s.calls++
	s.ids = ids
	return map[int64]model.TemplateBudgetReference{3: {Version: 2}}, s.err
}

func TestTemplateBudgetSingleRead(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/templates", nil)
	items := []gin.H{
		{"id": int64(1), "status": "published", "publish_scope": "homepage_only"},
		{"id": int64(2), "status": "draft", "publish_scope": "square"},
		{"id": int64(3), "status": "published", "publish_scope": "square", "price": 68},
		{"id": int64(4), "status": "published", "publish_scope": "square"},
	}
	lookup := &budgetLookupStub{}
	appendTemplateBudgets(c, lookup, items[:2]...)
	if lookup.calls != 0 {
		t.Fatal("no public IDs should skip the query")
	}
	appendTemplateBudgets(c, lookup, items...)
	if lookup.calls != 1 || !reflect.DeepEqual(lookup.ids, []int64{3, 4}) {
		t.Fatalf("unbatched budget lookup: %+v", lookup)
	}
	for i, item := range items {
		if _, ok := item["budget_reference"]; ok != (i == 2) {
			t.Fatalf("wrong pricing for %v", item)
		}
	}
	if items[2]["price"] != 68 {
		t.Fatal("must not overwrite stone cost")
	}
	delete(items[2], "budget_reference")
	lookup.err = errors.New("unavailable")
	appendTemplateBudgets(c, lookup, items...)
	if _, ok := items[2]["budget_reference"]; ok {
		t.Fatal("partial prices returned after error")
	}
}

func TestTemplateBudgetAdminRequiresLogin(t *testing.T) {
	r := gin.New()
	r.Use(sessions.Sessions("test", cookie.NewStore([]byte("test-only-cookie-signing-key-32-bytes"))))
	RegisterTemplateManagementRoutes(r.Group("/management", AuthRequired), nil, nil, nil, nil, nil)
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		response := httptest.NewRecorder()
		r.ServeHTTP(response, httptest.NewRequest(method, "/management/templates/budget-config", nil))
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("%s: %d", method, response.Code)
		}
	}
}
