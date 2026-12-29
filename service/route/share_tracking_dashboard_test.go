package route

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

func TestTrackingDashboardAuthenticatedFirstPage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := sql.Open("tracking-my-scope", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := tracking.New(&myRouteStore{rows: map[string]tracking.Record{}}, tracking.Config{Tenant: "tenant"})
	now := time.Date(2026, 12, 13, 2, 30, 0, 0, time.UTC)
	svc.Now = func() time.Time { return now }
	router := gin.New()
	actor := int64(11)
	router.GET("/my-visits", func(c *gin.Context) { c.Set("user_id", actor) }, miniTrackingMyScopeMiddleware(db, "tenant"), myVisitListHandler(svc))
	for _, tc := range []struct {
		actor    int64
		extra    string
		status   int
		combined bool
	}{
		{11, "", 200, false},
		{11, "&with_authorization=1", 200, true},
		{22, "&with_authorization=1&user_id=11&can_view=true", 403, false},
		{0, "&with_authorization=1", 401, false},
	} {
		actor = tc.actor
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/my-visits?preview=1&read_page=1&limit=20"+tc.extra, nil))
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("actor %d got %d %.200s", actor, w.Code, w.Body.String())
		}
		var reply struct {
			Data struct {
				tracking.List
				Auth    *model.WorkbenchAuthorization `json:"workbench_authorization"`
				Summary *tracking.List                `json:"initial_summary"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		d := reply.Data
		if !tc.combined {
			if d.Auth != nil || d.Summary != nil || tc.status != 200 && d.Items != nil {
				t.Fatalf("unexpected combined fields or denied data for %d", actor)
			}
			continue
		}
		if d.Auth == nil || !d.Auth.Allowed || d.Auth.OrganizationID <= 0 {
			t.Fatal("missing current grant")
		}
		if d.Summary == nil || !d.Summary.ReadSummary || !d.ReadPage || !d.AsOf.Equal(d.Summary.AsOf) || !d.AsOf.Equal(now) {
			t.Fatal("expected first-page summary for the same cutoff")
		}
	}
}

func TestDashboardCompactLabelsAndIdentity(t *testing.T) {
	visitor := tracking.Visitor{Key: "u:43", Nickname: "甲", AvatarURL: "/avatar", State: "identified", Visible: 1200, Views: 4, Intent: tracking.Intent{Level: "high"}}
	for _, items := range []any{
		[]tracking.MyVisitFeedItem{{MyVisitEntry: tracking.MyVisitEntry{View: "view-one", Visible: 456}, Kind: "note_view", Visitor: visitor, ContentPageViews: 4}},
		[]tracking.MyVisitor{{Visitor: visitor, ProjectViews: 2}},
	} {
		list := tracking.List{Items: items}
		compactDashboardList(&list)
		data, err := json.Marshal(list.Items)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("thresholds")) || !bytes.Contains(data, []byte(`"level":"high"`)) || !bytes.Contains(data, []byte(`"visitor_key":"u:43"`)) || !bytes.Contains(data, []byte(`"avatar_url":"/avatar"`)) {
			t.Fatalf("incorrect compact identity: %s", data)
		}
		if _, ok := items.([]tracking.MyVisitor); ok && (!bytes.Contains(data, []byte(`"visible_ms":1200`)) || !bytes.Contains(data, []byte(`"project_views":2`))) {
			t.Fatalf("lost aggregate: %s", data)
		}
		if _, ok := items.([]tracking.MyVisitFeedItem); ok && (!bytes.Contains(data, []byte(`"kind":"note_view"`)) || !bytes.Contains(data, []byte(`"visible_ms":456`))) {
			t.Fatalf("lost detail: %s", data)
		}
	}
}
