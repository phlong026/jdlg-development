package route

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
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

// Upload returns before either PUT completes. An early reader hit alone can
// leave the thumbnail using a shared render slot in the next test.
func waitUploadedProjectRenditions(t *testing.T, svc *tracking.Service, cache *testPrivateObjects, id string) {
	t.Helper()
	reader := readerPreviewKey(svc, readerImageSpec, id)
	thumb := readerPreviewKey(svc, uploadedProjectThumbSpec, id)
	testReaderPreviewUntil(t, func() bool {
		deferredContentCoverJobs.Lock()
		_, producing := deferredContentCoverJobs.running[reader]
		deferredContentCoverJobs.Unlock()
		readerPreviewJobs.Lock()
		rendering := readerPreviewJobs.items[reader] != nil || readerPreviewJobs.items[thumb] != nil
		readerPreviewJobs.Unlock()
		if producing || rendering {
			return false
		}
		for _, key := range []string{reader, thumb} {
			meta, err := cache.Head(t.Context(), svc.Config.Tenant, key)
			if err != nil || meta.Size == 0 || !mayProbeUploadedImageHint(key, time.Now()) {
				return false
			}
		}
		return true
	})
}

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
	waitUploadedProjectRenditions(t, svc, cache, media.ID)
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

func TestPreparedProjectPreviewLimitsLargeBytesEvenWhenOriginalDimensionsFit(t *testing.T) {
	router, svc, scope, _ := newProjectNoteHandlerFixture(t)
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	source := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = source, cache
	const projects = "/api/v1/miniprogram/project-notes/projects"
	project := projectNoteData[tracking.ProjectNoteProject](t, projectNoteRequest(t, router, http.MethodPost, projects,
		map[string]any{"name": "合成中尺寸高体积图", "owner_id": "owner-a"}))
	drawing := image.NewRGBA(image.Rect(0, 0, 1200, 900))
	for y := 0; y < 900; y++ {
		for x := 0; x < 1200; x++ {
			drawing.SetRGBA(x, y, color.RGBA{R: uint8(40 + x/10), G: uint8(45 + y/10), B: 130, A: 255})
		}
	}
	var original bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	if err := encoder.Encode(&original, drawing); err != nil || original.Len() <= readerImagePreviewBytes {
		t.Fatalf("fixture must contain more than an authorized preview: bytes=%d err=%v", original.Len(), err)
	}
	upload := projectNoteUploadBytes(t, router, project.ID, "plan.png", original.Bytes(), "", "", "")
	media := projectNoteData[tracking.ProjectNoteMedia](t, upload).Asset
	if upload.Code != http.StatusOK || media.ID == "" || media.Width != 1200 || media.Height != 900 {
		t.Fatalf("fixture upload=%d asset=%+v", upload.Code, media)
	}
	waitUploadedProjectRenditions(t, svc, cache, media.ID)
	path := projects + "/" + project.ID + "/media/" + media.ID
	before, _ := previewStoreCount(source)
	preview := newMediaDeadlineRecorder()
	router.ServeHTTP(preview, httptest.NewRequest(http.MethodGet, path+"?variant=preview", nil))
	cfg, _, err := image.DecodeConfig(bytes.NewReader(preview.Body.Bytes()))
	if preview.Code != http.StatusOK || err != nil || cfg.Width != 1200 || cfg.Height != 900 ||
		preview.Body.Len() > readerImagePreviewBytes || bytes.Equal(preview.Body.Bytes(), original.Bytes()) {
		t.Fatalf("in-bounds dimensions must not bypass a prepared lightweight preview: status=%d size=%d dimensions=%+v err=%v", preview.Code, preview.Body.Len(), cfg, err)
	}
	if count, _ := previewStoreCount(source); before != 1 || count != before {
		t.Fatalf("prepared first view reopened original: %d -> %d", before, count)
	}
	full := newMediaDeadlineRecorder()
	router.ServeHTTP(full, httptest.NewRequest(http.MethodGet, path+"?variant=original", nil))
	if full.Code != http.StatusOK || !bytes.Equal(full.Body.Bytes(), original.Bytes()) {
		t.Fatalf("explicit original did not remain byte-identical; status=%d bytes=%d", full.Code, full.Body.Len())
	}
	rangeRequest := httptest.NewRequest(http.MethodGet, path+"?variant=preview", nil)
	rangeRequest.Header.Set("Range", "bytes=0-31")
	ranged := newMediaDeadlineRecorder()
	router.ServeHTTP(ranged, rangeRequest)
	if ranged.Code != http.StatusPartialContent || !bytes.Equal(ranged.Body.Bytes(), original.Bytes()[:32]) {
		t.Fatalf("explicit range must still address original bytes: status=%d len=%d", ranged.Code, ranged.Body.Len())
	}
	scope.Actor = 8
	denied := projectNoteRequest(t, router, http.MethodGet, path+"?variant=preview", nil)
	if denied.Code != http.StatusNotFound {
		t.Fatalf("recent producer hint must not bypass project authorization: %d", denied.Code)
	}
}

func TestPreparedProjectImageAndOriginalFallbackShareOneRateAdmission(t *testing.T) {
	router, svc, _, _ := newProjectNoteHandlerFixture(t)
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	source := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	covers := &testDelayedReaderImageStore{testPrivateObjects: cache}
	svc.MediaObjects, svc.CoverObjects = source, covers
	const projects = "/api/v1/miniprogram/project-notes/projects"
	project := projectNoteData[tracking.ProjectNoteProject](t, projectNoteRequest(t, router, http.MethodPost, projects,
		map[string]any{"name": "合成限流", "owner_id": "owner-a"}))
	path := projects + "/" + project.ID + "/media"
	upload := projectNoteMediaUploadSize(t, router, path, 128, 96)
	media := projectNoteData[tracking.ProjectNoteMedia](t, upload).Asset
	if upload.Code != http.StatusOK || media.ID == "" {
		t.Fatalf("fixture upload status=%d asset=%+v", upload.Code, media)
	}
	key := readerPreviewKey(svc, readerImageSpec, media.ID)
	waitUploadedProjectRenditions(t, svc, cache, media.ID)
	data, mime, err := cache.Get(t.Context(), svc.Config.Tenant, key, readerImagePreviewBytes)
	if err != nil {
		t.Fatal(err)
	}
	for n, item := range []struct {
		name               string
		hint, hit, timeout bool
	}{
		{"prepared hit", true, true, false},
		{"missing derivative", true, false, false},
		{"slow derivative", true, false, true},
		{"old photo without hint", false, false, false},
	} {
		t.Run(item.name, func(t *testing.T) {
			covers.wait.Store(item.timeout)
			if item.hit {
				if err := cache.Put(t.Context(), svc.Config.Tenant, key, data, mime); err != nil {
					t.Fatal(err)
				}
			} else {
				cache.mu.Lock()
				delete(cache.data, svc.Config.Tenant+":"+key)
				delete(cache.mime, svc.Config.Tenant+":"+key)
				cache.mu.Unlock()
			}
			if item.hint {
				rememberUploadedImageHint(key, time.Now())
			} else {
				uploadedImageHints.Lock()
				delete(uploadedImageHints.items, key)
				uploadedImageHints.Unlock()
			}
			peer := fmt.Sprintf("192.0.2.%d", 206+n)
			// A repeat in this process must start with a fresh window for
			// this fixture peer. Keep other peers and the live limits intact.
			limiter := contentMediaReadLimiter
			t.Cleanup(func() {
				limiter.mu.Lock()
				defer limiter.mu.Unlock()
				if slot := limiter.slots[peer]; slot != nil {
					limiter.order.Remove(slot)
					delete(limiter.slots, peer)
				}
			})
			for i := 1; i < contentMediaReadLimiter.perMinute; i++ {
				if !contentMediaReadLimiter.allow(peer) {
					t.Fatal("fixture failed to reserve exactly one remaining token")
				}
			}
			open := func() *mediaDeadlineRecorder {
				req := httptest.NewRequest(http.MethodGet, path+"/"+media.ID+"?variant=preview", nil)
				req.RemoteAddr = peer + ":5001"
				recorder := newMediaDeadlineRecorder()
				router.ServeHTTP(recorder, req)
				return recorder
			}
			before := covers.calls.Load()
			if first := open(); first.Code != http.StatusOK || first.Body.Len() == 0 {
				t.Fatalf("one logical request must fit the single remaining token: %d", first.Code)
			}
			want := int64(0)
			if item.hint {
				want = 1
			}
			if queried := covers.calls.Load() - before; queried != want {
				t.Fatalf("private store queries=%d, want %d", queried, want)
			}
			if second := open(); second.Code != http.StatusTooManyRequests || second.Header().Get("Retry-After") != "1" {
				t.Fatalf("independent request must have its own limit decision: %d", second.Code)
			}
			if queried := covers.calls.Load() - before; queried != want {
				t.Fatalf("limited request probed the private store: %d, want %d", queried, want)
			}
		})
	}
}
