package route

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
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
	source.Cover = &tracking.Asset{ID: "discovery-route-cover-000000001", Kind: "image", MIME: "image/jpeg"}
	payload, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	at := svc.Now()
	if err := svc.Store.Transaction(ctx, author.Tenant, func(repo tracking.Repository) error {
		for _, row := range []tracking.Record{
			{Kind: "content", ID: source.ID, Owner: source.Owner, At: at, Payload: payload},
			{Kind: "version", ID: source.ID + ":" + strconv.Itoa(source.Version), Owner: source.Owner, At: at, Payload: payload},
		} {
			if err := repo.Put(row); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	coverIndex := 0
	draft, err := svc.SaveProjectCollection(ctx, author, "", tracking.ProjectCollectionDraft{
		Title: "他人公开合集", Owner: author.Owners[0], IdempotencyKey: "discovery-route-create-collection",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: source.Version}}, CoverItemIndex: &coverIndex,
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.PreviewProjectCollection(ctx, author, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.PublishProjectCollection(ctx, author, draft.ID, draft.Revision, preview.PreviewToken, "discovery-route-publish-collection")
	if err != nil {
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
	if page.Items[0].Cover == nil ||
		page.Items[0].Cover.URL != "/api/v1/miniprogram/tracking/project-collections/"+draft.ID+"/versions/"+strconv.Itoa(published.Version)+"/items/0/media/"+source.Cover.ID+"/cover" {
		t.Fatalf("missing bounded discovery cover: %#v", page.Items[0].Cover)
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
