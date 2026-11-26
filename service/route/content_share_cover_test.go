package route

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"service/tracking"
)

func TestPublicContentShareCoverUsesVersionAndRechecksRevocation(t *testing.T) {
	ctx := context.Background()
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	registerPublicContentReadHandler(router.Group("/tracking"), svc, nil)
	src := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = src, cache

	addImage := func(id string, saveBytes bool) string {
		t.Helper()
		asset := tracking.Asset{ID: id, Kind: "image", MIME: "image/jpeg", URL: "/api/v1/miniprogram/tracking/media/" + id}
		if err := svc.AddMedia(ctx, scope, asset, "owner-a"); err != nil {
			t.Fatal(err)
		}
		if saveBytes {
			var data bytes.Buffer
			if err := jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 900, 640)), nil); err != nil {
				t.Fatal(err)
			}
			if err := src.Put(ctx, scope.Tenant, id, data.Bytes(), asset.MIME); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	missingCover := addImage(strings.Repeat("c", 32), false)
	firstImage := addImage(strings.Repeat("d", 32), true)
	draft, err := svc.SaveContent(ctx, scope, "", tracking.Draft{
		Title: "真实封面", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a", CoverID: missingCover, MediaIDs: []string{firstImage},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := func(version int, format string) string {
		return "/tracking/contents/" + draft.ID + "/versions/" + strconv.Itoa(version) + "/share-cover?format=" + format
	}
	get := func(version int, format string, status int) []byte {
		t.Helper()
		res := workbenchRequest(t, router, http.MethodGet, path(version, format), nil)
		if res.Code != status {
			t.Fatalf("version %d, format %s: got %d, want %d", version, format, res.Code, status)
		}
		if got := res.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("cache-control %q", got)
		}
		if status == http.StatusOK && res.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("content-type %q", res.Header().Get("Content-Type"))
		}
		return res.Body.Bytes()
	}

	get(1, "chat-cover", http.StatusNotFound)
	if cache.gets != 0 || src.gets != 0 {
		t.Fatal("draft request accessed media storage")
	}
	preview, err := svc.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.Publish(ctx, scope, draft.ID, draft.Revision, preview["preview_token"].(string), "cover-publish-test")
	if err != nil {
		t.Fatal(err)
	}
	content := result["content"].(tracking.Content)
	get(content.Version+1, "chat", http.StatusNotFound)
	get(content.Version, "bad-format", http.StatusBadRequest)
	// Simulate a white-padded cover cached by the previous deployment.
	oldCacheSeed := "content-share-600-jpeg82-contain-v2\x00" + svc.Config.Tenant + "\x00" + content.ID + "\x00" + strconv.Itoa(content.Version) + "\x00chat"
	if _, err := loadCachedContentCover(ctx, svc, oldCacheSeed, func() ([]byte, error) {
		return []byte("legacy cached bytes"), nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		format        string
		width, height int
	}{{"chat-soft", 600, 480}, {"timeline-soft", 600, 600}} {
		b := get(content.Version, tc.format, http.StatusOK)
		dimensions, err := jpeg.DecodeConfig(bytes.NewReader(b))
		if err != nil || dimensions.Width != tc.width || dimensions.Height != tc.height {
			t.Fatalf("unexpected %s dimensions: %+v, %v", tc.format, dimensions, err)
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		// The dark 900x640 source is wider than both target canvases.
		// The top must show the softened image background and the center the original.
		top, _, _, _ := img.At(tc.width/2, 2).RGBA()
		center, _, _, _ := img.At(tc.width/2, tc.height/2).RGBA()
		if top < 0x2800 || top > 0x7000 || center > 0x1000 {
			t.Fatalf("%s did not keep a dark image centered against its softened background", tc.format)
		}
		if legacy := get(content.Version, strings.TrimSuffix(tc.format, "-soft"), http.StatusOK); !bytes.Equal(legacy, b) {
			t.Fatal("legacy client did not receive the same full-image cover")
		}

		if again := get(content.Version, strings.TrimSuffix(tc.format, "-soft")+"-full", http.StatusOK); !bytes.Equal(again, b) {
			t.Fatal("previous full format did not receive the same softened cover")
		}
	}
	filled := get(content.Version, "chat-cover", http.StatusOK)
	cover, err := jpeg.Decode(bytes.NewReader(filled))
	if err != nil || cover.Bounds().Size() != image.Pt(600, 480) {
		t.Fatalf("expected a 5:4 JPEG: %v", err)
	}
	for _, point := range []image.Point{{2, 2}, {597, 2}, {2, 477}, {597, 477}} {
		if r, _, _, _ := cover.At(point.X, point.Y).RGBA(); r > 0x1000 {
			t.Fatalf("cover edge %v contains padding", point)
		}
	}
	if again := get(content.Version, "chat-cover", http.StatusOK); !bytes.Equal(again, filled) {
		t.Fatal("cached crop differs")
	}
	if cache.puts != 4 || src.gets != 6 {
		t.Fatalf("expected one old cache entry and one render per format, got %d cache writes and %d source reads", cache.puts, src.gets)
	}
	if _, err = svc.Revoke(ctx, scope, content.ID, content.Revision, "test revocation", "cover-revoke-test"); err != nil {
		t.Fatal(err)
	}
	reads := cache.gets
	get(content.Version, "chat-cover", http.StatusNotFound)
	if cache.gets != reads {
		t.Fatal("revoked version accessed cached media")
	}
}

func TestPublicContentShareCoverDoesNotDownloadVideoWithoutPoster(t *testing.T) {
	ctx := context.Background()
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	registerPublicContentReadHandler(router.Group("/tracking"), svc, nil)
	src := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = src, cache
	id := strings.Repeat("v", 32)
	asset := tracking.Asset{ID: id, Kind: "video", MIME: "video/mp4", URL: "/api/v1/miniprogram/tracking/media/" + id}
	if err := svc.AddMedia(ctx, scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	draft, err := svc.SaveContent(ctx, scope, "", tracking.Draft{
		Title: "旧视频", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a", MediaIDs: []string{id},
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(ctx, scope, draft.ID, draft.Revision, preview["preview_token"].(string), "legacy-video-cover-test")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	path := "/tracking/contents/" + draft.ID + "/versions/" + strconv.Itoa(content.Version) + "/share-cover?format=chat"
	result := workbenchRequest(t, router, http.MethodGet, path, nil)
	if result.Code != http.StatusNotFound || src.gets != 0 || cache.gets != 0 {
		t.Fatalf("missing poster should avoid media lookups, got %d (source=%d cache=%d)", result.Code, src.gets, cache.gets)
	}
}
