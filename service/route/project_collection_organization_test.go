package route

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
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

func TestProjectCollectionRouteKeepsOldShareAcrossRemovalSourceDeletionAndClearing(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, View: true, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	registerPublicProjectCollectionHandlers(router.Group("/public"), svc, nil, completeTestContentIdentityPolicy())

	const directoryRoute = "pages/collectionreader/collectionreader"
	svc.Config.Routes[directoryRoute] = tracking.Route{Public: true}
	ctx := context.Background()
	removed := publishCollectionRouteContent(t, svc, scope, "仅移出的笔记", "route-collection-removed")
	deleted := publishCollectionRouteContent(t, svc, scope, "后来删除的原笔记", "route-collection-deleted")
	removedRef := tracking.ProjectCollectionItemInput{ContentID: removed.ID, ContentVersion: removed.Version}
	deletedRef := tracking.ProjectCollectionItemInput{ContentID: deleted.ID, ContentVersion: deleted.Version}

	request := func(method, path string, body any, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		response := workbenchRequest(t, router, method, path, body)
		if response.Code != wantStatus {
			t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, response.Code, wantStatus, response.Body.String())
		}
		return response
	}
	const endpoint = "/workbench/project-collections"
	draftInput := tracking.ProjectCollectionDraft{
		Title: "验收合集", Owner: scope.Owners[0], IdempotencyKey: "route-collection-workflow-create",
		Items: []tracking.ProjectCollectionItemInput{removedRef, deletedRef},
	}
	created := request(http.MethodPost, endpoint, draftInput, http.StatusOK)
	collection := projectCollectionRouteData[tracking.ProjectCollection](t, created.Body.Bytes())
	editPath := endpoint + "/" + collection.ID
	previewResponse := request(http.MethodPost, editPath+"/preview", map[string]any{"expected_revision": collection.Revision}, http.StatusOK)
	preview := projectCollectionRouteData[tracking.ProjectCollectionPreview](t, previewResponse.Body.Bytes())
	publishResponse := request(http.MethodPost, editPath+"/publish", map[string]any{
		"expected_revision": collection.Revision, "preview_token": preview.PreviewToken, "idempotency_key": "route-collection-workflow-publish",
	}, http.StatusOK)
	published := projectCollectionRouteData[tracking.PublishedProjectCollection](t, publishResponse.Body.Bytes())
	publicPath := "/public/project-collections/" + collection.ID + "/versions/" + strconv.Itoa(published.Version)

	entry, err := svc.Enter(ctx, tracking.EntryInput{
		Route: directoryRoute, Content: collection.ID, Version: published.Version, Client: "collection-workflow-client", Consent: "v1",
	}, scope.Actor)
	if err != nil {
		t.Fatal(err)
	}
	share, err := svc.CreateShare(ctx, tracking.ShareInput{
		Route: entry.Route, Content: entry.Content, Version: entry.Version, Channel: "app_message", Key: "route-collection-workflow-share",
	}, entry.Token, scope.Actor)
	if err != nil {
		t.Fatal(err)
	}
	shareToken, ok := share["share_token"].(string)
	if !ok || shareToken == "" {
		t.Fatal("fixed published share token is missing")
	}

	remove := func(ref tracking.ProjectCollectionItemInput, revision int) tracking.ProjectCollection {
		t.Helper()
		response := request(http.MethodPost, endpoint+"/organize", tracking.ProjectCollectionOrganizeRequest{
			Items:   []tracking.ProjectCollectionItemInput{ref},
			Changes: []tracking.ProjectCollectionChange{{CollectionID: collection.ID, ExpectedRevision: revision, Operation: "remove"}},
		}, http.StatusOK)
		result := projectCollectionRouteData[tracking.ProjectCollectionOrganizeResult](t, response.Body.Bytes())
		if result.AffectedCount != 1 || len(result.Collections) != 1 || result.Collections[0].ID != collection.ID ||
			result.Collections[0].Revision != revision+1 || result.Collections[0].Version != published.Version {
			t.Fatalf("removal changed the fixed version or returned the wrong revision: %#v", result)
		}
		return result.Collections[0]
	}

	managed := remove(removedRef, published.Revision)
	if len(managed.Items) != 1 || managed.Items[0].ContentID != deleted.ID {
		t.Fatalf("unlink removed the wrong source: %#v", managed.Items)
	}
	request(http.MethodGet, publicPath+"/items/0/content", nil, http.StatusOK)

	deleteResponse := request(http.MethodPost, "/workbench/contents/"+deleted.ID+"/delete", map[string]any{
		"expected_revision": deleted.Revision,
	}, http.StatusOK)
	deletion := projectCollectionRouteData[tracking.ContentDeletion](t, deleteResponse.Body.Bytes())
	if deletion.ContentID != deleted.ID || deletion.Status != "deleted" {
		t.Fatalf("source deletion response=%#v", deletion)
	}
	managedResponse := request(http.MethodGet, editPath, nil, http.StatusOK)
	managed = projectCollectionRouteData[tracking.ProjectCollection](t, managedResponse.Body.Bytes())
	if len(managed.Items) != 1 || managed.Items[0].Available || managed.Items[0].ContentID != deleted.ID {
		t.Fatalf("management read lost the source needed for cleanup: %#v", managed.Items)
	}
	stale := request(http.MethodPost, editPath+"/preview", map[string]any{"expected_revision": managed.Revision}, http.StatusNotFound)
	if !strings.Contains(stale.Body.String(), `"reason":"project_collection_sources_unavailable"`) ||
		!strings.Contains(stale.Body.String(), deleted.ID) {
		t.Fatalf("source error is missing the cleanup identifier: %s", stale.Body.String())
	}

	empty := remove(deletedRef, managed.Revision)
	if len(empty.Items) != 0 || empty.DirectCount != 0 || empty.Status != "published" {
		t.Fatalf("clearing the current membership invalidated the published collection: %#v", empty)
	}
	request(http.MethodGet, editPath, nil, http.StatusOK)
	blockedPreview := request(http.MethodPost, editPath+"/preview", map[string]any{"expected_revision": empty.Revision}, http.StatusBadRequest)
	if !strings.Contains(blockedPreview.Body.String(), "至少一个作品") {
		t.Fatalf("empty level error was not distinct: %s", blockedPreview.Body.String())
	}

	destination, err := svc.ResolveShare(ctx, shareToken)
	if err != nil || destination["content_id"] != collection.ID || destination["content_version"] != published.Version {
		t.Fatalf("fixed share no longer resolves to the published collection: %#v, %v", destination, err)
	}
	publicResponse := request(http.MethodGet, publicPath, nil, http.StatusOK)
	old := projectCollectionRouteData[tracking.PublishedProjectCollection](t, publicResponse.Body.Bytes())
	if len(old.Items) != 2 || old.Items[0].ContentID != removed.ID || !old.Items[0].Available ||
		old.Items[1].Available || old.Items[1].ContentID != "" || old.Items[1].Title != "" {
		t.Fatalf("fixed snapshot lost positions or exposed deleted content: %#v", old.Items)
	}
	request(http.MethodGet, publicPath+"/items/0", nil, http.StatusOK)
	request(http.MethodGet, publicPath+"/items/0/content", nil, http.StatusOK)
	unavailable := request(http.MethodGet, publicPath+"/items/1", nil, http.StatusNotFound)
	var itemError struct {
		Code    int               `json:"code"`
		Message string            `json:"msg"`
		Data    map[string]string `json:"data"`
	}
	if err := json.Unmarshal(unavailable.Body.Bytes(), &itemError); err != nil {
		t.Fatal(err)
	}
	const itemUnavailable = "project_collection_item_unavailable"
	if itemError.Code != http.StatusNotFound || itemError.Message != "合集作品不可访问" ||
		len(itemError.Data) != 1 || itemError.Data["reason"] != itemUnavailable {
		t.Fatalf("unavailable item error must distinguish that item without metadata: %s", unavailable.Body.String())
	}
	for _, path := range []string{
		publicPath + "/items/1/content",
		publicPath + "/items/invalid-position",
		"/public/project-collections/missing-collection/versions/1/items/1",
	} {
		response := request(http.MethodGet, path, nil, http.StatusNotFound)
		if strings.Contains(response.Body.String(), itemUnavailable) {
			t.Fatalf("item reason leaked into a different error on %s: %s", path, response.Body.String())
		}
	}

	request(http.MethodPost, editPath+"/revoke", map[string]any{
		"expected_revision": empty.Revision, "reason": "撤回验收", "idempotency_key": "route-collection-workflow-revoke",
	}, http.StatusOK)
	retracted := request(http.MethodGet, publicPath+"/items/1", nil, http.StatusNotFound)
	if strings.Contains(retracted.Body.String(), itemUnavailable) || !strings.Contains(retracted.Body.String(), "合集不可访问") {
		t.Fatalf("withdrawn directory was incorrectly reported as one missing item: %s", retracted.Body.String())
	}
	request(http.MethodGet, publicPath, nil, http.StatusNotFound)
}
