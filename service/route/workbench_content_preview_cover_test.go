package route

import (
	"bytes"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"service/tracking"
)

func TestWorkbenchDraftPreviewCoverFollowsRevisionAndCurrentScope(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	sources := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = sources, cache
	add := func(letter string, shade byte) string {
		t.Helper()
		id := strings.Repeat(letter, 32)
		asset := tracking.Asset{ID: id, Kind: "image", MIME: "image/jpeg", URL: "/api/v1/miniprogram/tracking/media/" + id}
		if err := svc.AddMedia(t.Context(), scope, asset, "owner-a"); err != nil {
			t.Fatal(err)
		}
		img := image.NewGray(image.Rect(0, 0, 640, 500))
		for i := range img.Pix {
			img.Pix[i] = shade
		}
		var original bytes.Buffer
		if err := jpeg.Encode(&original, img, nil); err != nil {
			t.Fatal(err)
		}
		if err := sources.Put(t.Context(), scope.Tenant, id, original.Bytes(), asset.MIME); err != nil {
			t.Fatal(err)
		}
		return id
	}
	cover, firstImage := add("c", 32), add("f", 224)
	input := tracking.Draft{Title: "未发布作品", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a", CoverID: cover, MediaIDs: []string{firstImage}}
	draft, err := svc.SaveContent(t.Context(), scope, "", input)
	if err != nil {
		t.Fatal(err)
	}
	path := "/workbench/contents/" + draft.ID + "/preview-cover"
	read := func(etag string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("If-None-Match", etag)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatalf("draft cover status = %d, want %d", out.Code, status)
		}
		return out
	}
	checkPicture := func(out *httptest.ResponseRecorder, shade uint8) {
		t.Helper()
		img, err := jpeg.Decode(out.Body)
		if err != nil || img.Bounds().Size() != image.Pt(480, 480) || out.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("expected bounded draft JPEG, got %v", err)
		}
		r, _, _, _ := img.At(200, 200).RGBA()
		if delta := int(r>>8) - int(shade); delta > 3 || delta < -3 {
			t.Fatal("preview did not use the requested picture")
		}
	}
	first := read("", http.StatusOK)
	checkPicture(first, 32)
	etag := first.Header().Get("ETag")
	if etag == "" || !strings.Contains(first.Header().Get("Cache-Control"), "private") {
		t.Fatal("draft rendition must be private and revalidatable")
	}
	read(etag, http.StatusNotModified)
	input.CoverID, input.Revision = "", draft.Revision
	next, err := svc.SaveContent(t.Context(), scope, draft.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	second := read(etag, http.StatusOK)
	checkPicture(second, 224)
	if second.Header().Get("ETag") == etag {
		t.Fatal("draft revision reused the old rendition")
	}
	reads := cache.gets + sources.gets
	scope.Owners = []string{"owner-b"}
	read(second.Header().Get("ETag"), http.StatusNotFound)
	scope.Owners = []string{"owner-a"}
	if _, err = svc.DeleteContentDraft(t.Context(), scope, draft.ID, next.Revision); err != nil {
		t.Fatal(err)
	}
	read(second.Header().Get("ETag"), http.StatusNotFound)
	if cache.gets+sources.gets != reads {
		t.Fatal("lost access touched private storage")
	}
}
