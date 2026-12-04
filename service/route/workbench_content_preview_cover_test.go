package route

import (
	"bytes"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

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

func TestWorkbenchPreviewCoverDeferredPublishedVersion(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	sources := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = sources, cache

	mediaID := strings.Repeat("p", 32)
	asset := tracking.Asset{ID: mediaID, Kind: "image", MIME: "image/jpeg", URL: "/api/v1/miniprogram/tracking/media/" + mediaID}
	if err := svc.AddMedia(t.Context(), scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	var original bytes.Buffer
	if err := jpeg.Encode(&original, image.NewGray(image.Rect(0, 0, 900, 640)), nil); err != nil {
		t.Fatal(err)
	}
	if err := sources.Put(t.Context(), scope.Tenant, mediaID, original.Bytes(), asset.MIME); err != nil {
		t.Fatal(err)
	}
	draft, err := svc.SaveContent(t.Context(), scope, "", tracking.Draft{
		Title: "已发布作品", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a", CoverID: mediaID,
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(t.Context(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(t.Context(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "deferred-preview-cover")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	path := "/workbench/contents/" + draft.ID + "/preview-cover?version=" + strconv.Itoa(content.Version) + "&defer=1"

	first := workbenchRequest(t, router, http.MethodGet, path, nil)
	if first.Code != http.StatusAccepted || first.Body.Len() != 0 || first.Header().Get("Retry-After") != "1" || first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cold deferred cover = %d headers=%v body=%q", first.Code, first.Header(), first.Body.String())
	}

	deadline := time.Now().Add(3 * time.Second)
	var ready *httptest.ResponseRecorder
	for time.Now().Before(deadline) {
		ready = workbenchRequest(t, router, http.MethodGet, path, nil)
		if ready.Code == http.StatusOK {
			break
		}
		if ready.Code != http.StatusAccepted {
			t.Fatalf("deferred cover while warming = %d", ready.Code)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ready == nil || ready.Code != http.StatusOK || ready.Header().Get("Content-Type") != "image/jpeg" || ready.Header().Get("ETag") == "" {
		t.Fatalf("deferred cover never became ready: %#v", ready)
	}
	if ready.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("ready cache-control = %q", ready.Header().Get("Cache-Control"))
	}
	revalidate := httptest.NewRequest(http.MethodGet, path, nil)
	revalidate.Header.Set("If-None-Match", ready.Header().Get("ETag"))
	revalidated := httptest.NewRecorder()
	router.ServeHTTP(revalidated, revalidate)
	if revalidated.Code != http.StatusNotModified {
		t.Fatalf("revalidated cover = %d", revalidated.Code)
	}

	missing := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID+"/preview-cover?version=99&defer=1", nil)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing version cover = %d", missing.Code)
	}
}
