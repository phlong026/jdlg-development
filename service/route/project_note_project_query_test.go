package route

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"service/tracking"
)

func TestProjectNoteProjectQueryHTTPPagesSearchBeforeLimitAndReturnsTotal(t *testing.T) {
	router, svc, scope, _ := newProjectNoteHandlerFixture(t)
	base := svc.Now()
	for i := 0; i < 61; i++ {
		svc.Now = func() time.Time { return base.Add(time.Duration(i) * time.Second) }
		location := "无关地点"
		if i < 3 {
			location = "院子_100%"
		}
		_, err := svc.ProjectNoteCreateProject(context.Background(), *scope, tracking.ProjectNoteProjectInput{Name: fmt.Sprintf("项目 %d", i), Owner: "owner-a", Location: location})
		if err != nil {
			t.Fatal(err)
		}
	}
	const path = "/api/v1/miniprogram/project-notes/projects"
	response := projectNoteRequest(t, router, http.MethodGet, path+"?limit=2&q="+url.QueryEscape(" 院子_100% ")+"&status=initial", nil)
	if response.Code != http.StatusOK {
		t.Fatal(response.Code, response.Body.String())
	}
	first := projectNoteData[tracking.ProjectNoteProjectPage](t, response)
	if len(first.Items) != 2 || first.TotalCount != 3 || first.NextCursor == "" {
		t.Fatalf("first page = %#v", first)
	}
	response = projectNoteRequest(t, router, http.MethodGet, path+"?limit=2&q="+url.QueryEscape("院子_100%")+"&status=initial&cursor="+url.QueryEscape(first.NextCursor), nil)
	second := projectNoteData[tracking.ProjectNoteProjectPage](t, response)
	if response.Code != http.StatusOK || len(second.Items) != 1 || second.TotalCount != 3 || second.NextCursor != "" {
		t.Fatalf("next page = %d %#v", response.Code, second)
	}
	for _, suffix := range []string{"?q=changed&status=initial&cursor=" + url.QueryEscape(first.NextCursor), "?status=bogus", "?q=" + url.QueryEscape(strings.Repeat("中", 101))} {
		response = projectNoteRequest(t, router, http.MethodGet, path+suffix, nil)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid query accepted: %d %s", response.Code, response.Body.String())
		}
	}
	response = projectNoteRequest(t, router, http.MethodGet, path, nil)
	all := projectNoteData[tracking.ProjectNoteProjectPage](t, response)
	if response.Code != http.StatusOK || len(all.Items) != 30 || all.TotalCount != 61 {
		t.Fatalf("default page/total = %d %#v", response.Code, all)
	}
}
