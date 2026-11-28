package route

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"service/tracking"
)

func TestProjectCollectionOrganizeRouteAddsAndRemovesWithoutDeletingContent(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	content := publishCollectionRouteContent(t, svc, scope, "待整理案例", "route-organize-content")
	createdRec := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections", tracking.ProjectCollectionDraft{
		Title: "案例合集", Owner: "owner-a", IdempotencyKey: "route-organize-collection",
	})
	if createdRec.Code != http.StatusOK {
		t.Fatal(createdRec.Code, createdRec.Body.String())
	}
	collection := projectCollectionRouteData[tracking.ProjectCollection](t, createdRec.Body.Bytes())

	add := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections/organize", tracking.ProjectCollectionOrganizeRequest{
		Items:   []tracking.ProjectCollectionItemInput{{ContentID: content.ID, ContentVersion: content.Version}},
		Changes: []tracking.ProjectCollectionChange{{CollectionID: collection.ID, ExpectedRevision: collection.Revision, Operation: "add"}},
	})
	if add.Code != http.StatusOK || !strings.Contains(add.Body.String(), `"affected_count":1`) {
		t.Fatalf("add=%d %s", add.Code, add.Body.String())
	}
	added := projectCollectionRouteData[tracking.ProjectCollectionOrganizeResult](t, add.Body.Bytes())
	remove := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections/organize", tracking.ProjectCollectionOrganizeRequest{
		Items:   []tracking.ProjectCollectionItemInput{{ContentID: content.ID, ContentVersion: content.Version}},
		Changes: []tracking.ProjectCollectionChange{{CollectionID: collection.ID, ExpectedRevision: added.Collections[0].Revision, Operation: "remove"}},
	})
	if remove.Code != http.StatusOK || !strings.Contains(remove.Body.String(), `"affected_count":1`) {
		t.Fatalf("remove=%d %s", remove.Code, remove.Body.String())
	}
	if _, err := svc.ReadContent(context.Background(), content.ID, content.Version); err != nil {
		t.Fatalf("source deleted: %v", err)
	}
}

func TestProjectCollectionOrganizeRouteRejectsUnknownFields(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, _ := newProjectCollectionRouteFixture(t, &scope)
	rec := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections/organize", map[string]any{"items": []any{}, "changes": []any{}, "unexpected": true})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
