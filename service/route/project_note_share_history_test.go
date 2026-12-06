package route

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestProjectNoteVersionShareHistoryHTTPIsPrivateAndPaginatesPublicMetadata(t *testing.T) {
	router, svc, scope, _ := newProjectNoteHandlerFixture(t)
	project, _, version, first := createProjectNoteShare(t, svc, router)
	second, err := svc.ProjectNoteCreateShare(context.Background(), *scope, version.ID, svc.Now().Add(2*time.Hour), "share-history-extra")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/miniprogram/project-notes/projects/" + project.ID + "/versions/" + version.ID + "/shares"
	response := projectNoteRequest(t, router, http.MethodGet, path+"?limit=1", nil)
	if response.Code != http.StatusOK {
		t.Fatal(response.Code, response.Body.String())
	}
	type sharePage struct {
		Items []struct {
			ID        string `json:"share_id"`
			ProjectID string `json:"project_id"`
			VersionID string `json:"version_id"`
			Status    string `json:"status"`
		} `json:"items"`
		NextCursor string `json:"next_cursor"`
	}
	page := projectNoteData[sharePage](t, response)
	if len(page.Items) != 1 || page.NextCursor == "" || page.Items[0].ProjectID != project.ID || page.Items[0].VersionID != version.ID || page.Items[0].Status != "active" {
		t.Fatalf("first page = %#v", page)
	}
	for _, secret := range []string{first.Token, second.Token, "share_token", "token_hash", "replayed"} {
		if strings.Contains(response.Body.String(), secret) {
			t.Fatal("history exposed a private credential or replay field")
		}
	}
	nextResponse := projectNoteRequest(t, router, http.MethodGet, path+"?limit=1&cursor="+url.QueryEscape(page.NextCursor), nil)
	next := projectNoteData[sharePage](t, nextResponse)
	if nextResponse.Code != http.StatusOK || len(next.Items) != 1 || next.NextCursor != "" || next.Items[0].ID == page.Items[0].ID {
		t.Fatalf("second page = %d %#v", nextResponse.Code, next)
	}
	for _, suffix := range []string{"?limit=bad", "?limit=0", "?cursor=bad"} {
		response = projectNoteRequest(t, router, http.MethodGet, path+suffix, nil)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid page was accepted: %d %s", response.Code, response.Body.String())
		}
	}
	scope.Actor = 101
	response = projectNoteRequest(t, router, http.MethodGet, path, nil)
	if response.Code != http.StatusNotFound {
		t.Fatalf("non-manager could list links: %d %s", response.Code, response.Body.String())
	}
}
