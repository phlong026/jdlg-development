package route

import (
	"context"
	"net/http"
	"testing"

	"service/tracking"
)

func TestMoveProjectCollectionItemRouteRequiresBothRevisionsAndExactVersion(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	ctx := context.Background()
	scope := tracking.Scope{Tenant: "workbench", Actor: 12, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	note := publishCollectionRouteContent(t, svc, scope, "归档作品", "move-item-note")
	source, err := svc.SaveProjectCollection(ctx, scope, "", tracking.ProjectCollectionDraft{
		Owner: note.Owner, Title: "总目录", IdempotencyKey: "move-item-root",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: note.ID, ContentVersion: note.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	target, err := svc.SaveProjectCollection(ctx, scope, "", tracking.ProjectCollectionDraft{
		Owner: note.Owner, Title: "目标分类", ParentID: &source.ID, IdempotencyKey: "move-item-child",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/workbench/project-collections/" + source.ID + "/move-item"
	body := map[string]any{"expected_revision": source.Revision, "target_id": target.ID, "target_revision": target.Revision, "content_id": note.ID}
	request := func(want int) []byte {
		t.Helper()
		response := workbenchRequest(t, router, http.MethodPost, path, body)
		if response.Code != want {
			t.Fatalf("move status=%d want=%d body=%s", response.Code, want, response.Body.String())
		}
		return response.Body.Bytes()
	}
	request(http.StatusBadRequest)
	body["content_version"] = note.Version
	body["target_revision"] = target.Revision + 1
	request(http.StatusConflict)
	body["target_revision"] = target.Revision
	scope.Actor++
	request(http.StatusNotFound)
	scope.Actor--
	result := projectCollectionRouteData[tracking.ProjectCollectionOrganizeResult](t, request(http.StatusOK))
	if result.AffectedCount != 1 || len(result.Collections) != 2 || result.Collections[0].ID != source.ID || len(result.Collections[0].Items) != 0 ||
		result.Collections[1].ID != target.ID || len(result.Collections[1].Items) != 1 || result.Collections[1].Items[0].ContentID != note.ID {
		t.Fatalf("move response=%+v", result)
	}
	request(http.StatusConflict)
}
