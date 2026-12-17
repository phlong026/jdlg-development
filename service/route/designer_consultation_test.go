package route

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/model"
)

func TestDesignerConsultationIsPlatformOnlyAndUsesCurrentActor(t *testing.T) {
	for _, test := range []struct {
		title  string
		actor  int64
		body   string
		status int
		calls  int
	}{
		{"anonymous", 0, `{"designer_id":71}`, 401, 0},
		{"missing", 41, `{}`, 400, 0},
		{"self", 41, `{"designer_id":41}`, 400, 0},
		{"hidden", 41, `{"designer_id":73}`, 404, 0},
		{"lookup unavailable", 41, `{"designer_id":74}`, 503, 0},
		{"server attribution", 41, `{"designer_id":71,"user_id":72,"phone":"ignored","assigned_to":"other","name":"spoofed"}`, 200, 1},
		{"unconfirmed", 41, `{"designer_id":75}`, 503, 1},
	} {
		t.Run(test.title, func(t *testing.T) {
			r := gin.New()
			if test.actor > 0 {
				r.Use(func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: test.actor}); c.Next() })
			}
			calls := 0
			registerDesignerConsultation(r.Group("/api"), func(_ context.Context, id int64) (string, error) {
				switch id {
				case 73:
					return "", sql.ErrNoRows
				case 74:
					return "", errors.New("unavailable")
				}
				return "甲", nil
			}, func(_ context.Context, actor, designer int64, name string) (int64, bool, error) {
				calls++
				if actor != 41 || name != "甲" {
					t.Fatal("wrong authenticated party")
				}
				if designer == 75 {
					return 0, false, errors.New("failed")
				}
				if designer != 71 {
					t.Fatal("wrong designer")
				}
				return 19, true, nil
			})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/customer-service/consultation-requests/designer", strings.NewReader(test.body)))
			if w.Code != test.status || calls != test.calls {
				t.Fatalf("status=%d calls=%d body=%s", w.Code, calls, w.Body.String())
			}
			if w.Code == 200 && (!strings.Contains(w.Body.String(), `"designer_id":71`) || !strings.Contains(w.Body.String(), `"existed":true`)) {
				t.Fatal(w.Body.String())
			}
		})
	}
}

func TestDesignerConsultationCannotUseGenericForm(t *testing.T) {
	for _, body := range []string{`{"demand_summary":"x","source":"designer_request"}`, `{"demand_summary":"x","session_no":"designer:71"}`} {
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 41}); c.Next() })
		store := &consultationStoreFixture{}
		registerCustomerLeadRoutes(r.Group("/api"), store, nil, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/customer-service/consultation-requests/with-contact-method", strings.NewReader(strings.Replace(body, `"demand_summary"`, `"contact_method":"online","demand_summary"`, 1))))
		if w.Code != 400 || store.leadCalls != 0 || store.eventCalls != 0 {
			t.Fatalf("reserved identifier accepted: %d", w.Code)
		}
	}
}
