package route

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

func TestProjectCollectionRoutesExplainStaleSourcesWithoutLeakingMetadata(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	ctx := context.Background()
	first := publishCollectionRouteContent(t, svc, scope, "私有历史标题甲", "route-stale-first")
	second := publishCollectionRouteContent(t, svc, scope, "私有历史标题乙", "route-stale-second")
	input := tracking.ProjectCollectionDraft{
		Title: "可清理合集", Owner: "owner-a", IdempotencyKey: "route-stale-create",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: first.ID, ContentVersion: first.Version}, {ContentID: second.ID, ContentVersion: second.Version}},
	}
	collection, err := svc.SaveProjectCollection(ctx, scope, "", input)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.PreviewProjectCollection(ctx, scope, collection.ID, collection.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Revoke(ctx, scope, first.ID, first.Revision, "撤回", "route-stale-revoke"); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.DeleteCreatedContent(ctx, scope, second.ID, second.Revision); err != nil {
		t.Fatal(err)
	}
	input.ExpectedRevision = collection.Revision
	input.IdempotencyKey = "route-stale-new-create"
	path := "/workbench/project-collections/" + collection.ID
	cases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"create", http.MethodPost, "/workbench/project-collections", input},
		{"save", http.MethodPatch, path, input},
		{"preview", http.MethodPost, path + "/preview", map[string]any{"expected_revision": collection.Revision}},
		{"publish", http.MethodPost, path + "/publish", map[string]any{"expected_revision": collection.Revision, "preview_token": preview.PreviewToken, "idempotency_key": "route-stale-publish"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			rec := workbenchRequest(t, router, test.method, test.path, test.body)
			var response struct {
				Code int    `json:"code"`
				Msg  string `json:"msg"`
				Data struct {
					Reason           string                                `json:"reason"`
					UnavailableItems []tracking.ProjectCollectionItemInput `json:"unavailable_items"`
				} `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusNotFound || response.Code != 404 || !strings.Contains(response.Msg, "移除失效作品") || response.Data.Reason != "project_collection_sources_unavailable" || len(response.Data.UnavailableItems) != 2 || response.Data.UnavailableItems[0] != input.Items[0] || response.Data.UnavailableItems[1] != input.Items[1] {
				t.Fatalf("unexpected source conflict response: %d %s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "私有历史标题") || strings.Contains(rec.Body.String(), "owner-a") {
				t.Fatalf("source conflict leaked metadata: %s", rec.Body.String())
			}
		})
	}
	read := workbenchRequest(t, router, http.MethodGet, path, nil)
	managed := projectCollectionRouteData[tracking.ProjectCollection](t, read.Body.Bytes())
	if read.Code != http.StatusOK || len(managed.Items) != 2 || managed.Items[0].Available || managed.Items[1].Available || managed.Items[0].ContentID != first.ID || managed.Items[0].Title != first.Title || managed.Revision != collection.Revision {
		t.Fatalf("private read cannot identify stale sources: %d %s", read.Code, read.Body.String())
	}
	scope.Actor++
	denied := workbenchRequest(t, router, http.MethodPatch, path, input)
	if denied.Code != http.StatusNotFound || strings.Contains(denied.Body.String(), "unavailable_items") || strings.Contains(denied.Body.String(), first.ID) || strings.Contains(denied.Body.String(), first.Title) {
		t.Fatalf("foreign actor received cleanup details: %d %s", denied.Code, denied.Body.String())
	}
}

func TestProjectCollectionResponseKeepsInfrastructureFailuresRetryable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	projectCollectionResponse(ctx, nil, errors.New("source query unavailable"))
	if recorder.Code != http.StatusServiceUnavailable || strings.Contains(recorder.Body.String(), "unavailable_items") || strings.Contains(recorder.Body.String(), "project_collection_sources_unavailable") {
		t.Fatalf("infrastructure failure became a stale source: %d %s", recorder.Code, recorder.Body.String())
	}
}
