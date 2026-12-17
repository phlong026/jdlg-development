package route

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/contentstorage"
	"service/tracking"
)

func TestProjectImageUploadPreparesPrivateListAndReaderImages(t *testing.T) {
	router, svc, scope, _ := newProjectNoteHandlerFixture(t)
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	source := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = source, cache
	const projects = "/api/v1/miniprogram/project-notes/projects"
	project := projectNoteData[tracking.ProjectNoteProject](t, projectNoteRequest(t, router, http.MethodPost, projects,
		map[string]any{"name": "合成工程图", "owner_id": "owner-a"}))
	path := projects + "/" + project.ID + "/media"
	uploaded := projectNoteMediaUploadSize(t, router, path, 1600, 800)
	media := projectNoteData[tracking.ProjectNoteMedia](t, uploaded).Asset
	if uploaded.Code != http.StatusOK || media.ID == "" || media.Width != 1600 {
		t.Fatalf("image upload=%d media=%+v", uploaded.Code, media)
	}
	for _, spec := range []readerPreviewSpec{readerImageSpec, uploadedProjectThumbSpec} {
		key := readerPreviewKey(svc, spec, media.ID)
		testReaderPreviewUntil(t, func() bool {
			_, err := cache.Head(context.Background(), svc.Config.Tenant, key)
			return err == nil && mayProbeUploadedImageHint(key, time.Now())
		})
	}
	before, _ := previewStoreCount(source)
	thumbnail := projectNoteRequest(t, router, http.MethodGet, path+"/"+media.ID+"?variant=thumb", nil)
	preview := projectNoteRequest(t, router, http.MethodGet, path+"/"+media.ID+"?variant=preview", nil)
	for _, result := range []struct {
		status      int
		bytes       []byte
		cacheHeader string
		edge, limit int
	}{
		{thumbnail.Code, thumbnail.Body.Bytes(), thumbnail.Header().Get("Cache-Control"), 384, 96 << 10},
		{preview.Code, preview.Body.Bytes(), preview.Header().Get("Cache-Control"), 1280, readerImagePreviewBytes},
	} {
		shape, _, err := image.DecodeConfig(bytes.NewReader(result.bytes))
		if result.status != http.StatusOK || result.cacheHeader != "private, no-store" || err != nil ||
			shape.Width != result.edge || shape.Height != result.edge/2 || len(result.bytes) > result.limit {
			t.Fatalf("prepared media status=%d shape=%+v bytes=%d err=%v", result.status, shape, len(result.bytes), err)
		}
	}
	if after, _ := previewStoreCount(source); before != 1 || after != before {
		t.Fatalf("preparing two image sizes and looking at first screen must not read the original again: %d -> %d", before, after)
	}
	original := newMediaDeadlineRecorder()
	router.ServeHTTP(original, httptest.NewRequest(http.MethodGet, path+"/"+media.ID, nil))
	shape, _, err := image.DecodeConfig(bytes.NewReader(original.Body.Bytes()))
	if original.Code != http.StatusOK || err != nil || shape.Width != 1600 || shape.Height != 800 {
		t.Fatalf("original changed during thumbnail creation: status=%d shape=%+v err=%v", original.Code, shape, err)
	}
	scope.Actor = 8
	denied := projectNoteRequest(t, router, http.MethodGet, path+"/"+media.ID+"?variant=thumb", nil)
	if denied.Code != http.StatusNotFound {
		t.Fatalf("cached thumbnail crossed project authorization: %d", denied.Code)
	}
}

func TestPublishedGalleryUsesTheReaderImagePreparedByTheUploadRoute(t *testing.T) {
	w := newReaderPreviewTestWorld(t)
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	group := w.router.Group("/workbench", func(c *gin.Context) { c.Set("workbench.scope", w.scope); c.Next() })
	registerContentWorkbenchHandlers(group, w.svc, nil, nil)
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 1600, 800))); err != nil {
		t.Fatal(err)
	}
	resp, request := workbenchImageUpload(t, "/workbench/media", "file", "layout.png", imageBytes.Bytes(),
		map[string]string{"rights": "own", "owner_id": "owner-a"})
	w.router.ServeHTTP(resp, request)
	var payload struct {
		Data tracking.Asset `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil || resp.Code != http.StatusOK || payload.Data.ID == "" {
		t.Fatalf("upload status=%d asset=%+v err=%v", resp.Code, payload.Data, err)
	}
	key := readerPreviewKey(w.svc, readerImageSpec, payload.Data.ID)
	testReaderPreviewUntil(t, func() bool {
		_, err := w.cache.Head(context.Background(), w.scope.Tenant, key)
		readerPreviewJobs.Lock()
		producer := readerPreviewJobs.items[key]
		readerPreviewJobs.Unlock()
		return err == nil && producer == nil
	})
	if mayProbeUploadedImageHint(key, time.Now()) {
		t.Fatal("published reader was incorrectly made dependent on this process's project hints")
	}
	// A second service using the same private store can load the prepared
	// derivative without an in-memory producer or a read of the original.
	replica := &tracking.Service{Config: w.svc.Config, MediaObjects: w.source, CoverObjects: w.cache}
	_, err := getReaderPreview(t.Context(), replica, payload.Data, readerImageSpec, func(context.Context) ([]byte, error) {
		return nil, contentstorage.ErrUnavailable
	}, nil)
	if err != nil {
		t.Fatalf("separate service did not reuse the durable reader image: %v", err)
	}
	w.publication(t, []tracking.Asset{payload.Data}, nil, "gallery")
	before, _ := previewStoreCount(w.source)
	path := mediaTestSubPath(w.mediaURL(t, payload.Data), readerImagePreviewSuffix)
	derivative := w.get(path)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(derivative.Body.Bytes()))
	if derivative.Code != http.StatusOK || err != nil || cfg.Width != 1280 || cfg.Height != 640 || derivative.Body.Len() > readerImagePreviewBytes {
		t.Fatalf("first received image status=%d dimensions=%+v err=%v", derivative.Code, cfg, err)
	}
	if after, _ := previewStoreCount(w.source); after != before {
		t.Fatalf("first received image reopened original: %d -> %d", before, after)
	}
	w.active.Store(false)
	if denied := w.get(path); denied.Code != http.StatusForbidden {
		t.Fatalf("prepared image ignored current reader authorization: %d", denied.Code)
	}
}

type testDelayedReaderImageStore struct {
	*testPrivateObjects
	calls atomic.Int64
	wait  atomic.Bool
}

func (s *testDelayedReaderImageStore) Get(ctx context.Context, tenant, id string, max int64) ([]byte, string, error) {
	s.calls.Add(1)
	if s.wait.Load() {
		<-ctx.Done()
		return nil, "", ctx.Err()
	}
	return s.testPrivateObjects.Get(ctx, tenant, id, max)
}

func TestLegacyImageSkipsPrivateProbeAndRecentImageTimesOutWithBackoff(t *testing.T) {
	w := newReaderPreviewTestWorld(t)
	cover := &testDelayedReaderImageStore{testPrivateObjects: w.cache}
	w.svc.CoverObjects = cover
	cover.wait.Store(true)
	old := tracking.Asset{ID: "llllllllllllllllllllllllllllllll", Kind: "image", MIME: "image/png", Width: 1600, Height: 800}
	if _, ok := readUploadedProjectImage(t.Context(), w.svc, old, "preview"); ok || cover.calls.Load() != 0 {
		t.Fatal("a legacy photo must not query object storage for a missing derivative")
	}
	newer := old
	newer.ID = "nnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnn"
	key := readerPreviewKey(w.svc, readerImageSpec, newer.ID)
	now := time.Now()
	rememberUploadedImageHint(key, now)
	start := time.Now()
	if _, ok := readUploadedProjectImage(t.Context(), w.svc, newer, "preview"); ok {
		t.Fatal("a timed-out read was incorrectly reported as a prepared image")
	}
	took := time.Since(start)
	if cover.calls.Load() != 1 || took < uploadedImageLookupBudget/2 || took > 750*time.Millisecond {
		t.Fatalf("unexpected probe deadline/calls %v / %d", took, cover.calls.Load())
	}
	t.Logf("new-image blocking object store returns in %v; legacy and same-key backoff add no calls", took)
	if _, ok := readUploadedProjectImage(t.Context(), w.svc, newer, "preview"); ok || cover.calls.Load() != 1 {
		t.Fatal("miss-backoff did not skip a second attempt")
	}
	if !mayProbeUploadedImageHint(key, time.Now().Add(uploadedImageMissBackoff)) {
		t.Fatal("transient misses must not suppress a just-prepared image indefinitely")
	}
	cover.wait.Store(false)
	var derivative bytes.Buffer
	if err := png.Encode(&derivative, image.NewRGBA(image.Rect(0, 0, 80, 40))); err != nil {
		t.Fatal(err)
	}
	if err := cover.Put(t.Context(), w.scope.Tenant, key, derivative.Bytes(), "image/png"); err != nil {
		t.Fatal(err)
	}
	rememberUploadedImageHint(key, time.Now())
	if cached, ok := readUploadedProjectImage(t.Context(), w.svc, newer, "preview"); !ok || !bytes.Equal(cached.data, derivative.Bytes()) || cover.calls.Load() != 2 {
		t.Fatal("successful producer did not make the derivative immediately usable")
	}
	absent := newer
	absent.ID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	before, _ := previewStoreCount(w.source)
	if !enqueueUploadedReaderImage(w.svc, absent, true, false) {
		t.Fatal("test did not attempt to prepare the absent source")
	}
	absentKey := readerPreviewKey(w.svc, readerImageSpec, absent.ID)
	testReaderPreviewUntil(t, func() bool {
		deferredContentCoverJobs.Lock()
		_, pending := deferredContentCoverJobs.running[absentKey]
		deferredContentCoverJobs.Unlock()
		after, _ := previewStoreCount(w.source)
		return !pending && after > before
	})
	if mayProbeUploadedImageHint(absentKey, time.Now()) {
		t.Fatal("failed image preparation must not install a producer hint")
	}
}
