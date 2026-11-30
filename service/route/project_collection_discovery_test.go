package route

import (
	"context"
	"net/http"
	"testing"

	"service/tracking"
)

func TestProjectCollectionDiscoveryRouteListsPublicCollectionsOutsideLocalOwner(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	viewer := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &viewer)
	author := tracking.Scope{Tenant: viewer.Tenant, Actor: 12, Owners: []string{"owner-b"}, Manage: true}
	source := publishCollectionRouteContent(t, svc, author, "公开作品", "discovery-route-publish-source")
	ctx := context.Background()
	draft, err := svc.SaveProjectCollection(ctx, author, "", tracking.ProjectCollectionDraft{
		Title: "他人公开合集", Owner: author.Owners[0], IdempotencyKey: "discovery-route-create-collection",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: source.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.PreviewProjectCollection(ctx, author, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.PublishProjectCollection(ctx, author, draft.ID, draft.Revision, preview.PreviewToken, "discovery-route-publish-collection"); err != nil {
		t.Fatal(err)
	}

	const endpoint = "/workbench/project-collections/discover"
	r := workbenchRequest(t, router, http.MethodGet, endpoint+"?limit=1&owner=unrelated-owner", nil)
	if r.Code != http.StatusOK {
		t.Fatalf("discovery status=%d body=%s", r.Code, r.Body.String())
	}
	page := projectCollectionRouteData[tracking.ProjectCollectionDiscoveryPage](t, r.Body.Bytes())
	if len(page.Items) != 1 || page.Items[0].ID != draft.ID || page.Items[0].ItemCount != 1 || page.NextCursor != "" {
		t.Fatalf("wrong visible collections: %#v", page)
	}
	r = workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+draft.ID, nil)
	if r.Code != http.StatusNotFound {
		t.Fatalf("discovery granted access to the other author's private management page: %d %s", r.Code, r.Body.String())
	}
	viewer.Manage = false
	r = workbenchRequest(t, router, http.MethodGet, endpoint, nil)
	if r.Code != http.StatusForbidden {
		t.Fatalf("discovery bypassed workspace permission: %d %s", r.Code, r.Body.String())
	}
}
