package route

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"service/tracking"
)

func TestProjectCollectionRestoreRouteKeepsOldDirectoryContentAndMediaClosed(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	ctx := context.Background()
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	objects := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects = objects
	svc.CoverObjects = &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 32, 32)), nil); err != nil {
		t.Fatal(err)
	}
	f := publishCollectionCoverFixture(t, svc, objects, scope, "a", "image", "image/jpeg", picture.Bytes())
	revoked, err := svc.RevokeProjectCollection(ctx, scope, f.collection.ID, f.collection.Revision, "暂时撤回", "route-restore-revoke")
	if err != nil {
		t.Fatal(err)
	}
	path := "/workbench/project-collections/" + revoked.ID + "/restore"
	request := map[string]any{"expected_revision": revoked.Revision, "idempotency_key": "route-restore"}
	post := func(want int) []byte {
		t.Helper()
		response := workbenchRequest(t, router, http.MethodPost, path, request)
		if response.Code != want {
			t.Fatalf("restore status=%d want=%d body=%s", response.Code, want, response.Body.String())
		}
		return response.Body.Bytes()
	}
	scope.Actor++
	post(http.StatusNotFound)
	scope.Actor--
	scope.Owners = []string{"other"}
	post(http.StatusNotFound)
	scope.Owners = []string{"owner-a"}
	scope.Manage = false
	post(http.StatusForbidden)
	scope.Manage = true
	restored := projectCollectionRouteData[tracking.ProjectCollection](t, post(http.StatusOK))
	if restored.ID != revoked.ID || restored.Status != "draft" || restored.Version != revoked.Version || restored.Revision != revoked.Revision+1 {
		t.Fatalf("restored=%+v", restored)
	}

	checkPublic := func(version, want int) {
		t.Helper()
		base := "/public/project-collections/" + revoked.ID + "/versions/" + strconv.Itoa(version)
		media := "/items/0/media/" + strings.Repeat("a", 32)
		for _, suffix := range []string{"", "/items/0", "/items/0/content", media, media + "/cover"} {
			response := newMediaDeadlineRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, base+suffix, nil))
			if response.Code != want {
				t.Errorf("version %d path %s returned %d want %d", version, suffix, response.Code, want)
			}
		}
	}
	checkPublic(revoked.Version, http.StatusNotFound)
	preview, err := svc.PreviewProjectCollection(ctx, scope, restored.ID, restored.Revision)
	if err != nil {
		t.Fatal(err)
	}
	newVersion, err := svc.PublishProjectCollection(ctx, scope, restored.ID, restored.Revision, preview.PreviewToken, "route-restore-republish")
	if err != nil || newVersion.Version != revoked.Version+1 {
		t.Fatalf("new version=%d err=%v", newVersion.Version, err)
	}
	checkPublic(newVersion.Version, http.StatusOK)
	checkPublic(revoked.Version, http.StatusNotFound)
}
