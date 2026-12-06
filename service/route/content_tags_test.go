package route

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

func contentTagContainsAll(value string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(value, part) {
			return false
		}
	}
	return true
}

func newContentTagRouteFixture(t *testing.T, scope *tracking.Scope) (*gin.Engine, *tracking.Service) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{Tenant: "workbench", ContentEnabled: true})
	router := gin.New()
	group := router.Group("/workbench", func(c *gin.Context) {
		c.Set("workbench.scope", *scope)
		c.Next()
	})
	registerContentTagHandlers(group, svc)
	return router, svc
}

func TestContentTagRoutesCreateAssignRemoveAndDelete(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newContentTagRouteFixture(t, &scope)
	content, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{Title: "草稿笔记", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	created := workbenchRequest(t, router, http.MethodPost, "/workbench/content-tags", map[string]any{"name": "新中式", "idempotency_key": "route-tag-create"})
	if created.Code != http.StatusOK {
		t.Fatalf("create=%d %s", created.Code, created.Body.String())
	}
	tag := projectCollectionRouteData[tracking.ContentTag](t, created.Body.Bytes())
	listed := workbenchRequest(t, router, http.MethodGet, "/workbench/content-tags", nil)
	if listed.Code != http.StatusOK || !contentTagContainsAll(listed.Body.String(), tag.ID, `"max_tags":100`) {
		t.Fatalf("list=%d %s", listed.Code, listed.Body.String())
	}
	renamed := workbenchRequest(t, router, http.MethodPatch, "/workbench/content-tags/"+tag.ID, map[string]any{"name": "中式庭院", "expected_revision": tag.Revision})
	if renamed.Code != http.StatusOK || !contentTagContainsAll(renamed.Body.String(), `"name":"中式庭院"`, `"revision":2`) {
		t.Fatalf("rename=%d %s", renamed.Code, renamed.Body.String())
	}
	tag = projectCollectionRouteData[tracking.ContentTag](t, renamed.Body.Bytes())
	added := workbenchRequest(t, router, http.MethodPost, "/workbench/content-tags/batch", map[string]any{"content_ids": []string{content.ID}, "tag_ids": []string{tag.ID}, "operation": "add"})
	if added.Code != http.StatusOK || !contentTagContainsAll(added.Body.String(), content.ID, tag.ID) {
		t.Fatalf("add=%d %s", added.Code, added.Body.String())
	}
	read := workbenchRequest(t, router, http.MethodPost, "/workbench/content-tags/assignments", map[string]any{"content_ids": []string{content.ID}})
	if read.Code != http.StatusOK || !contentTagContainsAll(read.Body.String(), content.ID, tag.ID) {
		t.Fatalf("read=%d %s", read.Code, read.Body.String())
	}
	removed := workbenchRequest(t, router, http.MethodPost, "/workbench/content-tags/batch", map[string]any{"content_ids": []string{content.ID}, "tag_ids": []string{tag.ID}, "operation": "remove"})
	if removed.Code != http.StatusOK || !contentTagContainsAll(removed.Body.String(), `"tag_ids":[]`) {
		t.Fatalf("remove=%d %s", removed.Code, removed.Body.String())
	}
	deleted := workbenchRequest(t, router, http.MethodDelete, "/workbench/content-tags/"+tag.ID, map[string]any{"expected_revision": tag.Revision})
	if deleted.Code != http.StatusOK || !contentTagContainsAll(deleted.Body.String(), `"status":"deleted"`) {
		t.Fatalf("delete=%d %s", deleted.Code, deleted.Body.String())
	}
}

func TestContentTagRoutesKeepStrictJSONAndActorIsolation(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, _ := newContentTagRouteFixture(t, &scope)
	bad := workbenchRequest(t, router, http.MethodPost, "/workbench/content-tags", map[string]any{"name": "标签", "idempotency_key": "route-tag-strict", "unknown": true})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("strict=%d %s", bad.Code, bad.Body.String())
	}
	created := workbenchRequest(t, router, http.MethodPost, "/workbench/content-tags", map[string]any{"name": "标签", "idempotency_key": "route-tag-private"})
	if created.Code != http.StatusOK {
		t.Fatal(created.Body.String())
	}
	scope.Actor++
	list := workbenchRequest(t, router, http.MethodGet, "/workbench/content-tags", nil)
	if list.Code != http.StatusOK || !contentTagContainsAll(list.Body.String(), `"items":[]`, `"max_tags":100`) {
		t.Fatalf("other actor list=%d %s", list.Code, list.Body.String())
	}
}

func TestContentTagRoutesRejectEveryOperationWhenWorkbenchIsDisabled(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "false")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, _ := newContentTagRouteFixture(t, &scope)
	tagID := "disabled-tag-id"
	contentID := "disabled-content-id"
	requests := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/workbench/content-tags", nil},
		{http.MethodPost, "/workbench/content-tags", map[string]any{"name": "标签", "idempotency_key": "disabled-create-key"}},
		{http.MethodPatch, "/workbench/content-tags/" + tagID, map[string]any{"name": "改名", "expected_revision": 1}},
		{http.MethodDelete, "/workbench/content-tags/" + tagID, map[string]any{"expected_revision": 1}},
		{http.MethodPost, "/workbench/content-tags/assignments", map[string]any{"content_ids": []string{contentID}}},
		{http.MethodPost, "/workbench/content-tags/batch", map[string]any{"content_ids": []string{contentID}, "tag_ids": []string{tagID}, "operation": "add"}},
	}
	for _, request := range requests {
		recorder := workbenchRequest(t, router, request.method, request.path, request.body)
		if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "手机内容制作暂未开通") {
			t.Fatalf("%s %s = %d %s", request.method, request.path, recorder.Code, recorder.Body.String())
		}
	}
}
