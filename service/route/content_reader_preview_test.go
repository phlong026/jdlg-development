package route

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
	"service/contentstorage"
	"service/tracking"
)

type readerPreviewTestWorld struct {
	svc           *tracking.Service
	scope         tracking.Scope
	source, cache *testPrivateObjects
	router        *gin.Engine
	active        atomic.Bool
}

func newReaderPreviewTestWorld(t *testing.T) *readerPreviewTestWorld {
	t.Helper()
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: t.Name(), Actor: 7, Owners: []string{"owner-a"}, Manage: true}
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
		Tenant: scope.Tenant, Enabled: true, ContentEnabled: true, VideoEnabled: true, DefaultOwner: "owner-a",
		Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}},
	})
	src := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = src, cache
	w := &readerPreviewTestWorld{svc: svc, scope: scope, source: src, cache: cache, router: gin.New()}
	w.active.Store(true)
	v1 := w.router.Group("/api/v1")
	verify := func(_ context.Context, actor int64) error {
		if !w.active.Load() || actor != 41 {
			return &tracking.Error{Status: 403, Message: "inactive test person"}
		}
		return nil
	}
	registerSharedVideoPlaybackRoutes(v1, svc, func(ctx context.Context, actor int64, _ sharedVideoKind) error { return verify(ctx, actor) }, nil)
	registerPublicContentReadHandler(v1.Group("/miniprogram/tracking"), svc, nil, publicContentIdentityPolicy{
		auth: func(c *gin.Context) {
			if c.GetHeader("test-authorized-account") == "41" {
				c.Set("user_id", int64(41))
			}
			c.Next()
		},
		load: func(context.Context, int64) (miniprogramProfile, error) {
			return miniprogramProfile{Nickname: "读者", Avatar: "https://synthetic.invalid/avatar.png"}, nil
		},
		verify: verify,
	})
	return w
}

func (w *readerPreviewTestWorld) get(path string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp := newMediaDeadlineRecorder()
	w.router.ServeHTTP(resp, req)
	return resp.ResponseRecorder
}

func (w *readerPreviewTestWorld) asset(t *testing.T, id, kind, mime string, data []byte) tracking.Asset {
	t.Helper()
	asset := tracking.Asset{ID: strings.Repeat(id, 32), Kind: kind, MIME: mime, URL: "/api/v1/miniprogram/tracking/media/" + strings.Repeat(id, 32), Width: 2400, Height: 1600}
	if err := w.source.Put(context.Background(), w.scope.Tenant, asset.ID, data, mime); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.AddMedia(context.Background(), w.scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	return asset
}

func (w *readerPreviewTestWorld) publication(t *testing.T, media []tracking.Asset, cover *tracking.Asset, layout string) map[string]any {
	t.Helper()
	ids := make([]string, 0, len(media))
	blocks := []tracking.ArticleBlock{{Kind: "paragraph", Text: "合成笔记的正文，首屏不能等待图片。"}}
	for _, asset := range media {
		ids = append(ids, asset.ID)
		blocks = append(blocks, tracking.ArticleBlock{Kind: asset.Kind, MediaID: asset.ID})
	}
	document, err := json.Marshal(tracking.ArticleDocument{Schema: 1, Presentation: layout, Blocks: blocks})
	if err != nil {
		t.Fatal(err)
	}
	draft := tracking.Draft{Title: "合成分享", Body: string(document), BodyFormat: "article_v2", Rights: "own", Owner: "owner-a", ContentOrigin: tracking.ContentOriginWorkbench, MediaIDs: ids}
	if cover != nil {
		draft.CoverID = cover.ID
	}
	saved, err := w.svc.SaveContent(context.Background(), w.scope, "", draft)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := w.svc.Preview(context.Background(), w.scope, saved.ID, saved.Revision)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := w.svc.Publish(context.Background(), w.scope, saved.ID, saved.Revision, preview["preview_token"].(string), "reader-preview-publish-"+saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

func readerPreviewTestSource(t *testing.T) []byte { return readerPreviewComparisonSource(t, true) }

func readerPreviewComparisonSource(t *testing.T, dense bool) []byte {
	t.Helper()
	const width, height = 2400, 1600
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	n := uint32(17)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			n = n*1664525 + 1013904223
			b := uint8(n >> 24)
			if !dense {
				b = uint8((x/9+y/19+int(b)%5)%120 + 70)
			}
			// Coarse layout lines over photographic detail; edge colors detect cropping.
			if x < 60 || x >= width-60 {
				img.SetRGBA(x, y, color.RGBA{49, 75, 162, 255})
				continue
			}
			if (x > 300 && x < 1800 && y%200 < 12) || (y > 300 && y < 1300 && x%360 < 12) {
				img.SetRGBA(x, y, color.RGBA{10, 13, 19, 255})
				continue
			}
			img.SetRGBA(x, y, color.RGBA{b, (b + 85) % 249, (b + 157) % 253, 255})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 94}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func (w *readerPreviewTestWorld) mediaURL(t *testing.T, a tracking.Asset) string {
	t.Helper()
	grant := sharedVideoPlaybackGrant{Kind: sharedVideoPublished, Actor: 41, AssetID: a.ID}
	var path string
	var err error
	if a.Kind == "video" {
		path, _, err = issueSharedVideoPlayback(grant)
	} else {
		path, _, err = issueSharedImagePlayback(grant)
	}
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func mediaTestSubPath(path, suffix string) string {
	base, q, ok := strings.Cut(path, "?")
	if ok {
		return base + suffix + "?" + q
	}
	return base + suffix
}

func previewStoreCount(s *testPrivateObjects) (get, put int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets, s.puts
}

func testReaderPreviewUntil(t *testing.T, cond func() bool) {
	t.Helper()
	testReaderMediaUntil(t, readerPreviewBudget+2*time.Second, "reader rendition never became durable", cond)
}

func testReaderMediaUntil(t *testing.T, budget time.Duration, reason string, cond func() bool, detail ...func() string) {
	t.Helper()
	until := time.Now().Add(budget)
	for !cond() {
		if time.Now().After(until) {
			if len(detail) > 0 {
				t.Fatalf("%s: %s", reason, detail[0]())
			}
			t.Fatal(reason)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func testReaderShareCropsReady(t *testing.T, w *readerPreviewTestWorld, content tracking.Content) {
	t.Helper()
	// The existing and separate sender crop worker has its own 30s budget.
	// Do not turn it into a recipient first-photo deadline.
	check := func(format string) error {
		key := contentCoverCacheKey(contentShareCoverSeed(w.svc, content, format))
		_, err := w.cache.Head(context.Background(), w.scope.Tenant, key)
		return err
	}
	testReaderMediaUntil(t, 32*time.Second, "existing chat/timeline crop work did not complete", func() bool {
		return check(chatCoverFormat) == nil && check(timelineCoverFormat) == nil
	}, func() string {
		return fmt.Sprintf("chat.Head=%v timeline.Head=%v active_publisher=%d", check(chatCoverFormat), check(timelineCoverFormat), len(contentShareCoverPrewarmSlot))
	})
}

func testReaderPriorPublishIdle(t *testing.T) {
	t.Helper()
	testReaderMediaUntil(t, 32*time.Second, "a previous fixture still has a publication worker", func() bool {
		return len(contentShareCoverPrewarmSlot) == 0
	})
}

func TestReaderPreviewOldPhotoRemainsPrivateBoundedAndOriginalUntouched(t *testing.T) {
	w := newReaderPreviewTestWorld(t)
	original := readerPreviewTestSource(t)
	asset := w.asset(t, "i", "image", "image/jpeg", original)
	publication := w.publication(t, []tracking.Asset{asset}, nil, "gallery")
	content := publication["content"].(tracking.Content)
	share, err := w.svc.CreateConsoleShare(context.Background(), tracking.ShareInput{Route: "pages/contentreader/contentreader", Content: content.ID, Version: content.Version, Key: "legacy-media-reader-share"}, w.scope.Actor)
	if err != nil {
		t.Fatal(err)
	}
	token := share["share_token"].(string)
	resolved, err := w.svc.ResolveShare(context.Background(), token)
	if err != nil || resolved["content_id"] != content.ID || resolved["content_version"] != content.Version {
		t.Fatalf("the existing link doesn't resolve to the same version: %v", err)
	}
	path := w.mediaURL(t, asset)
	legacy := w.get(mediaTestSubPath(path, "/reader-preview"))
	cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(legacy.Body.Bytes()))
	if legacy.Code != http.StatusOK || err != nil || fmtName != "jpeg" || cfg.Width < 960 || cfg.Width > 1280 || absPreviewInt(2*cfg.Width-3*cfg.Height) > 2 || legacy.Body.Len() > 384<<10 ||
		legacy.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("old authorized preview: status=%d size=%d original_size=%d format=%s dims=%dx%d err=%v", legacy.Code, legacy.Body.Len(), len(original), fmtName, cfg.Width, cfg.Height, err)
	}
	t.Logf("a synthetic first photo reduces %d original bytes to %d wire bytes at %dx%d; conversion cache rechecked without reading the original", len(original), legacy.Body.Len(), cfg.Width, cfg.Height)
	testReaderPreviewUntil(t, func() bool { _, puts := previewStoreCount(w.cache); return puts == 1 })
	warm := w.get(mediaTestSubPath(path, "/reader-preview"))
	if !bytes.Equal(warm.Body.Bytes(), legacy.Body.Bytes()) {
		t.Fatal("cold/warm preview changed")
	}
	if sourceReads, _ := previewStoreCount(w.source); sourceReads != 1 {
		t.Fatalf("resizing reread source: %d", sourceReads)
	}
	full := w.get(path)
	if full.Code != http.StatusOK || !bytes.Equal(full.Body.Bytes(), original) {
		t.Fatal("unexpected change to explicitly requested original")
	}
	w.active.Store(false)
	if forbidden := w.get(mediaTestSubPath(path, "/reader-preview")); forbidden.Code != http.StatusForbidden {
		t.Fatalf("inactive received status %d", forbidden.Code)
	}
	w.active.Store(true)
	if _, err := w.svc.Revoke(context.Background(), w.scope, content.ID, content.Revision, "合成撤回", "reader-preview-revoke"); err != nil {
		t.Fatal(err)
	}
	if revoked := w.get(mediaTestSubPath(path, "/reader-preview")); revoked.Code != http.StatusNotFound {
		t.Fatalf("revoked preview returned status %d", revoked.Code)
	}
	if _, err := w.svc.ResolveShare(context.Background(), token); err == nil {
		t.Fatal("revoked share stayed resolvable")
	}
}

func TestReaderPosterDoesNotReturnTheVideoOrReplaceByteRanges(t *testing.T) {
	w := newReaderPreviewTestWorld(t)
	movie := []byte("0123456789 synthetic video body only")
	vid := w.asset(t, "v", "video", "video/mp4", movie)
	w.publication(t, []tracking.Asset{vid}, nil, "video")
	path := w.mediaURL(t, vid)
	if miss := w.get(mediaTestSubPath(path, "/reader-poster")); miss.Code != http.StatusNotFound || bytes.Equal(miss.Body.Bytes(), movie) {
		t.Fatalf("uncached optional poster status=%d type=%s", miss.Code, miss.Header().Get("Content-Type"))
	}
	frame := image.NewRGBA(image.Rect(0, 0, 960, 540))
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, frame, nil); err != nil {
		t.Fatal(err)
	}
	existingKey := contentCoverCacheKey("content-video-frame-v2\x00" + w.scope.Tenant + "\x00" + vid.ID)
	if err := w.cache.Put(context.Background(), w.scope.Tenant, existingKey, raw.Bytes(), "image/jpeg"); err != nil {
		t.Fatal(err)
	}
	wire := w.get(mediaTestSubPath(path, "/reader-poster"))
	cfg, _, err := image.DecodeConfig(bytes.NewReader(wire.Body.Bytes()))
	if wire.Code != http.StatusOK || err != nil || cfg.Width != 720 || cfg.Height != 405 || wire.Body.Len() > 144<<10 {
		t.Fatalf("cached video poster says %d height/width=%+v bytes=%d err=%v", wire.Code, cfg, wire.Body.Len(), err)
	}
	if sourceReads, _ := previewStoreCount(w.source); sourceReads != 0 {
		t.Fatalf("first poster opened the private video source %d times", sourceReads)
	}
	t.Logf("synthetic cached source frame %d bytes -> reader poster %d bytes at %dx%d", raw.Len(), wire.Body.Len(), cfg.Width, cfg.Height)
	first := w.get(path, "Range", "bytes=2-3")
	if first.Code != http.StatusPartialContent || first.Body.String() != "23" {
		t.Fatalf("MP4 range changed %d %q", first.Code, first.Body.String())
	}
	w.active.Store(false)
	if forbidden := w.get(mediaTestSubPath(path, "/reader-poster")); forbidden.Code != http.StatusForbidden {
		t.Fatalf("inactive poster got %d", forbidden.Code)
	}
}

func TestReaderPreviewNeverFallsBackToOversizeSource(t *testing.T) {
	w := newReaderPreviewTestWorld(t)
	// An over-pixel-limit yet well-formed PNG must never be returned as a preview.
	img := image.NewRGBA(image.Rect(0, 0, 5000, 5000))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	a := w.asset(t, "o", "image", "image/png", buf.Bytes())
	w.publication(t, []tracking.Asset{a}, nil, "gallery")
	path := w.mediaURL(t, a)
	light := w.get(mediaTestSubPath(path, "/reader-preview"))
	if light.Code != http.StatusUnprocessableEntity || bytes.Equal(light.Body.Bytes(), buf.Bytes()) {
		t.Fatalf("oversize fallback %d size=%d", light.Code, light.Body.Len())
	}
	actual := w.get(path)
	if actual.Code != http.StatusOK || !bytes.Equal(actual.Body.Bytes(), buf.Bytes()) {
		t.Fatalf("large original couldn't be opened explicitly: %d", actual.Code)
	}
}

func absPreviewInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func TestReaderPreviewPublicationPreparesOnlyTheFirstFullRatioPhoto(t *testing.T) {
	testReaderPriorPublishIdle(t)
	w := newReaderPreviewTestWorld(t)
	original := readerPreviewTestSource(t)
	first := w.asset(t, "f", "image", "image/jpeg", original)
	next := w.asset(t, "n", "image", "image/jpeg", original)
	pub := w.publication(t, []tracking.Asset{first, next}, nil, "gallery")
	src := &readerPreviewBlockingSource{testPrivateObjects: w.source, fired: make(chan struct{}), release: make(chan struct{})}
	w.svc.MediaObjects = src
	content := pub["content"].(tracking.Content)
	path := "/api/v1/miniprogram/tracking/contents/" + content.ID + "/versions/1"
	if rejected := w.get(path); rejected.Code != http.StatusUnauthorized {
		t.Fatalf("unnamed viewer fetched protected content: %d", rejected.Code)
	}
	body := w.get(path, "test-authorized-account", "41")
	var response struct {
		Data struct {
			ReaderPreviewMediaID string `json:"reader_preview_media_id"`
			ReaderPosterVideoID  string `json:"reader_poster_video_id"`
			Confirmed            bool   `json:"protected_reader_access_confirmed"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body.Body.Bytes(), &response); body.Code != http.StatusOK || err != nil || !response.Data.Confirmed ||
		response.Data.ReaderPreviewMediaID != first.ID || response.Data.ReaderPosterVideoID != "" {
		t.Fatalf("authorized published selection status=%d proof=%+v err=%v", body.Code, response.Data, err)
	}
	prewarmContentShareCovers(w.svc, pub)
	select {
	case <-src.fired:
	case <-time.After(4 * time.Second):
		t.Fatal("new published reader preview was not scheduled")
	}
	ticket := w.mediaURL(t, first)
	incoming := make(chan *httptest.ResponseRecorder, 1)
	go func() { incoming <- w.get(mediaTestSubPath(ticket, "/reader-preview")) }()
	time.Sleep(25 * time.Millisecond)
	close(src.release)
	select {
	case duringWarm := <-incoming:
		if duringWarm.Code != http.StatusOK {
			t.Fatalf("authorized reader while warming %d", duringWarm.Code)
		}
	case <-time.After(readerPreviewBudget + 2*time.Second):
		t.Fatal("first reader response never completed while the publisher was warming")
	}
	firstKey := readerPreviewKey(w.svc, readerImageSpec, first.ID)
	firstHead := func() error { _, err := w.cache.Head(context.Background(), w.scope.Tenant, firstKey); return err }
	testReaderMediaUntil(t, readerPreviewBudget+2*time.Second, "recipient first image not durable despite successful HTTP", func() bool { return firstHead() == nil }, func() string {
		return fmt.Sprintf("first_preview.Head=%v active_publisher=%d", firstHead(), len(contentShareCoverPrewarmSlot))
	})
	testReaderShareCropsReady(t, w, content)
	testReaderPriorPublishIdle(t)
	if _, err := w.cache.Head(context.Background(), w.scope.Tenant, readerPreviewKey(w.svc, readerImageSpec, next.ID)); err != contentstorage.ErrNotFound {
		t.Fatalf("off-screen photo was mass warmed: %v", err)
	}
	warmReads, _ := previewStoreCount(w.source)
	wire := w.get(mediaTestSubPath(w.mediaURL(t, first), "/reader-preview"))
	if wire.Code != http.StatusOK {
		t.Fatalf("new share's first cached photo not readable %d", wire.Code)
	}
	if reads, _ := previewStoreCount(w.source); reads != 1 || warmReads != 1 || src.reads.Load() != 1 {
		t.Fatalf("duplicate original reads: warm=%d after reader=%d", warmReads, reads)
	}
	// The separate outgoing card aspect crop did not become the received image.
	crop := w.get(path + "/share-cover?format=chat-cover")
	reader, _, err := image.DecodeConfig(bytes.NewReader(wire.Body.Bytes()))
	cropped, _, cropErr := image.DecodeConfig(bytes.NewReader(crop.Body.Bytes()))
	if err != nil || cropErr != nil || absPreviewInt(2*reader.Width-3*reader.Height) > 2 || cropped.Width == reader.Width && cropped.Height == reader.Height {
		t.Fatalf("first image stopped being distinct from card crop: reader=%+v crop=%+v err=%v/%v", reader, cropped, err, cropErr)
	}
}

type readerPreviewBlockingSource struct {
	*testPrivateObjects
	reads   atomic.Int64
	fired   chan struct{}
	release chan struct{}
}

func (s *readerPreviewBlockingSource) Get(ctx context.Context, tenant, id string, max int64) ([]byte, string, error) {
	if s.reads.Add(1) == 1 {
		close(s.fired)
	}
	select {
	case <-ctx.Done():
		return nil, "", ctx.Err()
	case <-s.release:
		return s.testPrivateObjects.Get(ctx, tenant, id, max)
	}
}

func TestReaderPreviewConcurrentOldReceiversShareOriginalAndRetryOnCacheWriteFailure(t *testing.T) {
	w := newReaderPreviewTestWorld(t)
	original := readerPreviewTestSource(t)
	a := w.asset(t, "j", "image", "image/jpeg", original)
	w.publication(t, []tracking.Asset{a}, nil, "gallery")
	src := &readerPreviewBlockingSource{testPrivateObjects: w.source, fired: make(chan struct{}), release: make(chan struct{})}
	w.svc.MediaObjects = src
	w.cache.putErr = contentstorage.ErrUnavailable
	url := mediaTestSubPath(w.mediaURL(t, a), "/reader-preview")
	const users = 8
	responses := make(chan *httptest.ResponseRecorder, users)
	for n := 0; n < users; n++ {
		go func() { responses <- w.get(url) }()
	}
	select {
	case <-src.fired:
	case <-time.After(4 * time.Second):
		t.Fatal("never attempted the bounded original read")
	}
	// All tickets recheck authority, including one which joins after the
	// in-process render began. It must not wait for or receive that result.
	otherTicket, _, err := issueSharedImagePlayback(sharedVideoPlaybackGrant{Kind: sharedVideoPublished, Actor: 42, AssetID: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	denied := w.get(mediaTestSubPath(otherTicket, "/reader-preview"))
	if denied.Code != http.StatusForbidden {
		t.Fatalf("inactive joining correlated preview got %d", denied.Code)
	}
	// Ingress has not prepared or returned an original before the preview body is ready.
	select {
	case early := <-responses:
		t.Fatalf("early response %d", early.Code)
	case <-time.After(50 * time.Millisecond):
	}
	close(src.release)
	first := <-responses
	if first.Code != http.StatusOK || first.Body.Len() > readerImagePreviewBytes {
		t.Fatalf("source read: HTTP %d %d bytes", first.Code, first.Body.Len())
	}
	for n := 1; n < users; n++ {
		r := <-responses
		if r.Code != http.StatusOK || !bytes.Equal(r.Body.Bytes(), first.Body.Bytes()) {
			t.Fatalf("coalesced results differed: %d", r.Code)
		}
	}
	if src.reads.Load() != 1 {
		t.Fatalf("concurrent readers duplicated the original read: %d", src.reads.Load())
	}
	testReaderPreviewUntil(t, func() bool {
		readerPreviewJobs.Lock()
		defer readerPreviewJobs.Unlock()
		return readerPreviewJobs.items[readerPreviewKey(w.svc, readerImageSpec, a.ID)] == nil
	})
	w.cache.mu.Lock()
	w.cache.putErr = nil
	w.cache.mu.Unlock()
	retry := w.get(url)
	if retry.Code != http.StatusOK || !bytes.Equal(retry.Body.Bytes(), first.Body.Bytes()) {
		t.Fatalf("retry failure %d", retry.Code)
	}
	testReaderPreviewUntil(t, func() bool {
		_, err := w.cache.Head(context.Background(), w.scope.Tenant, readerPreviewKey(w.svc, readerImageSpec, a.ID))
		return err == nil
	})
	if src.reads.Load() != 2 {
		t.Fatalf("one retry expected after failed persistence, got %d", src.reads.Load())
	}
}

func TestReaderPreviewTransparentPlanKeepsEdgesAndLineClarity(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 2400, 1200))
	for y := 60; y < 850; y++ {
		for x := 20; x < 2380; x++ {
			if x < 70 || x > 2330 || y%100 >= 95 {
				im.SetRGBA(x, y, color.RGBA{5, 30, 120, 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	out, err := buildReaderPreview(buf.Bytes(), readerImageSpec)
	if err != nil || out.mime != "image/png" || len(out.data) > 384<<10 {
		t.Fatalf("transparent diagram output %s %d %v", out.mime, len(out.data), err)
	}
	preview, _, err := image.Decode(bytes.NewReader(out.data))
	if err != nil || preview.Bounds().Dx() != 1280 || preview.Bounds().Dy() != 640 {
		t.Fatalf("transparent diagram dims: %v", err)
	}
	sampleOpaque := func(x, y int) bool { _, _, b, a := preview.At(x, y).RGBA(); return a > 0xefff && b > 0x7000 }
	_, _, _, alpha := preview.At(700, 350).RGBA()
	// Recover scaled 5 px source strokes and markers at both edges;
	// blank regions have true alpha, not a white or black baked background.
	if alpha != 0 || !sampleOpaque(15, 120) || !sampleOpaque(1260, 120) || !sampleOpaque(700, 212) {
		t.Fatalf("transparency/uncropped blue edges or scaled plan stroke changed: alpha=%d", alpha)
	}
}

func TestReaderPreviewFairSamePhotoComparison(t *testing.T) {
	for _, dense := range []bool{false, true} {
		name := "ordinary"
		if dense {
			name = "dense"
		}
		t.Run(name, func(t *testing.T) {
			w := newReaderPreviewTestWorld(t)
			src := readerPreviewComparisonSource(t, dense)
			legacy, modern := w.asset(t, "c", "image", "image/jpeg", src), w.asset(t, "d", "image", "image/jpeg", src)
			w.publication(t, []tracking.Asset{legacy}, nil, "gallery")
			w.publication(t, []tracking.Asset{modern}, nil, "gallery")
			oldURL, newURL := w.mediaURL(t, legacy)+"&variant=preview", mediaTestSubPath(w.mediaURL(t, modern), "/reader-preview")
			measure := func(url string) (*httptest.ResponseRecorder, time.Duration) {
				start := time.Now()
				res := w.get(url)
				return res, time.Since(start)
			}
			oldCold, oldColdTime := measure(oldURL)
			newCold, newColdTime := measure(newURL)
			oldCfg, _, e1 := image.DecodeConfig(bytes.NewReader(oldCold.Body.Bytes()))
			newCfg, _, e2 := image.DecodeConfig(bytes.NewReader(newCold.Body.Bytes()))
			if oldCold.Code != http.StatusOK || newCold.Code != http.StatusOK || e1 != nil || e2 != nil || newCold.Body.Len() > oldCold.Body.Len() {
				t.Fatalf("actual legacy preview %d/%d %v vs optimized %d/%d %v", oldCold.Code, oldCold.Body.Len(), e1, newCold.Code, newCold.Body.Len(), e2)
			}
			if !dense && !bytes.Equal(oldCold.Body.Bytes(), newCold.Body.Bytes()) {
				t.Fatal("normal photo already within budget should not lose quality or grow")
			}
			if dense && !(newCold.Body.Len() < oldCold.Body.Len() && newCfg.Width >= 960) {
				t.Fatal("dense image should fit byte budget without going below long-edge threshold")
			}
			diskKey := readerPreviewKey(w.svc, readerImageSpec, modern.ID)
			testReaderPreviewUntil(t, func() bool {
				_, err := w.cache.Head(context.Background(), w.scope.Tenant, diskKey)
				if err != nil {
					return false
				}
				readerPreviewJobs.Lock()
				defer readerPreviewJobs.Unlock()
				return readerPreviewJobs.items[diskKey] == nil
			})
			oldKey := w.scope.Tenant + "/" + legacy.ID + "/preview"
			projectNoteImageCache.Lock()
			if old, ok := projectNoteImageCache.items[oldKey]; ok {
				delete(projectNoteImageCache.items, oldKey)
				projectNoteImageCache.bytes -= len(old.data)
			}
			projectNoteImageCache.Unlock()
			// Restart-like eviction applies only to the legacy memory entry;
			// no direct photo source is warm on either wire route.
			prior, _ := previewStoreCount(w.source)
			oldAfterEvict, evictedTime := measure(oldURL)
			afterLegacy, _ := previewStoreCount(w.source)
			newAfterEvict, hitTime := measure(newURL)
			afterStored, _ := previewStoreCount(w.source)
			if prior != 2 || afterLegacy-prior != 1 || afterStored-afterLegacy != 0 || !bytes.Equal(oldAfterEvict.Body.Bytes(), oldCold.Body.Bytes()) || !bytes.Equal(newAfterEvict.Body.Bytes(), newCold.Body.Bytes()) {
				t.Fatalf("same-host memory eviction legacy/new original reads= %d/%d/%d", prior, afterLegacy, afterStored)
			}
			t.Logf("same source %d B: legacy preview %d B %dx%d, reader-preview %d B %dx%d; cold %v/%v; after clearing legacy RAM, %v/%v with 1/0 original reads (local memory store)",
				len(src), oldCold.Body.Len(), oldCfg.Width, oldCfg.Height, newCold.Body.Len(), newCfg.Width, newCfg.Height, oldColdTime, newColdTime, evictedTime, hitTime)
		})
	}
}

func TestReaderPreviewThinPlotCharactersHaveForegroundAndWhiteSpace(t *testing.T) {
	// A fictional, high-contrast plan label rendered at a 3x source glyph scale.
	mask := image.NewRGBA(image.Rect(0, 0, 49, 16))
	d := font.Drawer{Dst: mask, Src: image.NewUniform(color.White), Face: basicfont.Face7x13, Dot: fixed.P(0, 13)}
	d.DrawString("A3 5200")
	const startX, startY = 600, 360
	im := image.NewRGBA(image.Rect(0, 0, 2400, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 2400; x++ {
			c := uint8(247)
			if x >= startX && x < startX+49*3 && y >= startY && y < startY+16*3 {
				_, _, _, a := mask.At((x-startX)/3, (y-startY)/3).RGBA()
				if a != 0 {
					c = 17
				}
			}
			im.SetRGBA(x, y, color.RGBA{c, c, c, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	preview, err := buildReaderPreview(buf.Bytes(), readerImageSpec)
	if err != nil {
		t.Fatal(err)
	}
	result, _, err := image.Decode(bytes.NewReader(preview.data))
	if err != nil {
		t.Fatal(err)
	}
	// Test each character independently: black strokes must not disappear
	// into a uniformly blurred background; the space remains near-white.
	s := float64(result.Bounds().Dx()) / 2400
	for n, char := range "A3 5200" {
		x0, x1 := int(float64(startX+n*21)*s)+1, int(float64(startX+n*21+20)*s)
		y0, y1 := int(float64(startY+6)*s), int(float64(startY+43)*s)
		dark, white := 0, 0
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				r, _, _, _ := result.At(x, y).RGBA()
				if r < 0x6000 {
					dark++
				}
				if r > 0xe000 {
					white++
				}
			}
		}
		if (char != ' ' && (dark < 9 || white < 20)) || (char == ' ' && (dark != 0 || white < 75)) {
			t.Fatalf("plan character %q lost high-contrast strokes/space (dark=%d light=%d)", char, dark, white)
		}
	}
	t.Log("synthetic A3 5200 label: six glyphs retain >=9 dark and >=20 white pixels each; separating space passes; actual WeChat screen not measured")
}

type readerPreviewStalledWrite struct {
	*testPrivateObjects
	key          string
	write        chan struct{}
	writeStarted chan struct{}
	writeResult  chan error
	senderLookup chan struct{}
}

func (s *readerPreviewStalledWrite) Get(ctx context.Context, tenant, id string, max int64) ([]byte, string, error) {
	// In this fixture all other cache keys are the publisher's existing
	// separate covers. Its first lookup comes after it borrowed the original
	// from the reader job and before it renders any of the crops.
	if id != s.key {
		select {
		case s.senderLookup <- struct{}{}:
		default:
		}
	}
	return s.testPrivateObjects.Get(ctx, tenant, id, max)
}

func (s *readerPreviewStalledWrite) Put(ctx context.Context, tenant, id string, data []byte, mime string) error {
	if id != s.key {
		return s.testPrivateObjects.Put(ctx, tenant, id, data, mime)
	}
	select {
	case s.writeStarted <- struct{}{}:
	default:
	}
	select {
	case <-s.write:
	case <-ctx.Done():
	}
	err := ctx.Err()
	if err == nil {
		err = s.testPrivateObjects.Put(ctx, tenant, id, data, mime)
	}
	select {
	case s.writeResult <- err:
	default:
	}
	return err
}

func TestReaderPreviewForegroundJustBeforePublisherReusesOriginalForSeparateCrops(t *testing.T) {
	testReaderPriorPublishIdle(t)
	w := newReaderPreviewTestWorld(t)
	a := w.asset(t, "h", "image", "image/jpeg", readerPreviewTestSource(t))
	pub := w.publication(t, []tracking.Asset{a}, nil, "gallery")
	src := &readerPreviewBlockingSource{testPrivateObjects: w.source, fired: make(chan struct{}), release: make(chan struct{})}
	key := readerPreviewKey(w.svc, readerImageSpec, a.ID)
	stalled := &readerPreviewStalledWrite{
		testPrivateObjects: w.cache, key: key, write: make(chan struct{}),
		writeStarted: make(chan struct{}, 1), writeResult: make(chan error, 1),
		senderLookup: make(chan struct{}, 1),
	}
	t.Cleanup(func() {
		select {
		case <-stalled.write:
		default:
			close(stalled.write)
		}
	})
	w.svc.MediaObjects, w.svc.CoverObjects = src, stalled
	ticket := w.mediaURL(t, a)
	foreground := make(chan *httptest.ResponseRecorder, 1)
	go func() { foreground <- w.get(mediaTestSubPath(ticket, "/reader-preview")) }()
	select {
	case <-src.fired:
	case <-time.After(4 * time.Second):
		t.Fatal("foreground light variant never began")
	}
	prewarmContentShareCovers(w.svc, pub)
	close(src.release)
	select {
	case <-stalled.writeStarted:
	case <-time.After(readerPreviewBudget + 2*time.Second):
		t.Fatal("reader rendition never attempted private persistence")
	}
	select {
	case wire := <-foreground:
		if wire.Code != http.StatusOK {
			t.Fatalf("foreground failed before slow PUT released: http %d", wire.Code)
		}
	case <-time.After(readerPreviewBudget + 2*time.Second):
		t.Fatal("foreground did not complete with the PUT still withheld")
	}
	if _, err := w.cache.Head(context.Background(), w.scope.Tenant, key); err != contentstorage.ErrNotFound {
		t.Fatalf("reader rendition must not be durable before releasing its PUT: %v", err)
	}
	// Keep the reader job alive until the publisher has acquired the
	// original, but not during its separately budgeted image encodes.
	// Holding the mock PUT through all sender crops can exhaust the
	// reader's real deadline under -race, independent of this ordering.
	select {
	case <-stalled.senderLookup:
	case err := <-stalled.writeResult:
		t.Fatalf("reader PUT exited before publisher acquired the original: %v", err)
	case <-time.After(readerPreviewBudget + 2*time.Second):
		t.Fatal("publisher did not proceed to its separate cover lookup")
	}
	close(stalled.write)
	select {
	case err := <-stalled.writeResult:
		if err != nil {
			t.Fatalf("reader PUT failed after release: %v", err)
		}
	case <-time.After(readerPreviewBudget + 2*time.Second):
		t.Fatal("reader PUT did not finish after release")
	}
	if _, err := w.cache.Head(context.Background(), w.scope.Tenant, key); err != nil {
		t.Fatalf("reader rendition not durable after PUT: %v", err)
	}
	testReaderShareCropsReady(t, w, pub["content"].(tracking.Content))
	testReaderPriorPublishIdle(t)
	if src.reads.Load() != 1 {
		t.Fatalf("received preview plus existing card crops repeated the same in-flight original: %d reads", src.reads.Load())
	}
	if rec, _ := previewStoreCount(w.cache); rec < 4 {
		t.Fatal("expected independent crop lookups")
	}
}

func TestUploadedVideoPosterReusesPrivateFrameWithoutOpeningOriginal(t *testing.T) {
	w := newReaderPreviewTestWorld(t)
	video := w.asset(t, "e", "video", "video/mp4", []byte("0123456789 placeholder mp4: no raw read during cover preparation"))
	frame := image.NewRGBA(image.Rect(0, 0, 960, 540))
	for y := 0; y < frame.Bounds().Dy(); y++ {
		for x := 0; x < frame.Bounds().Dx(); x++ {
			frame.SetRGBA(x, y, color.RGBA{R: uint8(x / 4), G: uint8(y / 3), B: 110, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, frame, nil); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	content := w.publication(t, []tracking.Asset{video}, nil, "video")["content"].(tracking.Content)
	view := w.get(fmt.Sprintf("/api/v1/miniprogram/tracking/contents/%s/versions/%d", content.ID, content.Version), "test-authorized-account", "41")
	// Do not decode into the server's embedding type: Content.UnmarshalJSON
	// would hide the sibling wire fields from this fixture.
	var result struct {
		Data struct {
			Prebuilt bool   `json:"reader_poster_prebuilt"`
			VideoID  string `json:"reader_poster_video_id"`
			Account  int64  `json:"protected_reader_account_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(view.Body.Bytes(), &result); err != nil || view.Code != http.StatusOK ||
		!result.Data.Prebuilt || result.Data.VideoID != video.ID || result.Data.Account != 41 {
		t.Fatalf("first response did not advertise the authorized cache contract: status=%d err=%v", view.Code, err)
	}
	path := mediaTestSubPath(w.mediaURL(t, video), readerVideoPosterSuffix)
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	path += separator + "prebuilt=1"
	frameKey := persistedVideoCoverFrameKey(w.svc, video)
	if err := w.cache.Put(ctx, w.scope.Tenant, frameKey, raw.Bytes(), "image/jpeg"); err != nil {
		t.Fatal(err)
	}
	if miss := w.get(path); miss.Code != http.StatusNoContent || miss.Body.Len() != 0 {
		t.Fatalf("cached source frame must not trigger a cold private render: status=%d", miss.Code)
	}
	if _, err := w.cache.Head(ctx, w.scope.Tenant, readerPreviewKey(w.svc, readerPosterSpec, video.ID)); err != contentstorage.ErrNotFound {
		t.Fatalf("preview before producer warming: %v", err)
	}
	captures := 0
	capture := func() ([]byte, error) {
		captures++
		return raw.Bytes(), nil
	}
	if err := prepareUploadedVideoReaderPoster(ctx, w.svc, video, capture); err != nil {
		t.Fatal(err)
	}
	key := readerPreviewKey(w.svc, readerPosterSpec, video.ID)
	testReaderPreviewUntil(t, func() bool {
		_, err := w.cache.Head(ctx, w.scope.Tenant, key)
		return err == nil
	})
	if err := prepareUploadedVideoReaderPoster(ctx, w.svc, video, capture); err != nil || captures != 0 {
		t.Fatalf("retry should only reuse already private frame and derivative: captures=%d err=%v", captures, err)
	}
	resp := w.get(path)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(resp.Body.Bytes()))
	if err != nil || resp.Code != http.StatusOK || cfg.Width != 720 || resp.Body.Len() > readerVideoPosterBytes {
		t.Fatalf("private reader poster status=%d cfg=%+v err=%v", resp.Code, cfg, err)
	}
	if reads, _ := previewStoreCount(w.source); reads != 0 {
		t.Fatalf("upload and first-visible poster opened the original MP4: %d", reads)
	}
	w.active.Store(false)
	if denied := w.get(path); denied.Code != http.StatusForbidden {
		t.Fatalf("warm poster bypassed reader authorization: %d", denied.Code)
	}
	w.active.Store(true)
	if _, err := w.svc.Revoke(ctx, w.scope, content.ID, content.Revision, "合成撤回", "uploaded-poster-revoke"); err != nil {
		t.Fatal(err)
	}
	if revoked := w.get(path); revoked.Code != http.StatusNotFound {
		t.Fatalf("withdrawn asset was mistaken for an authorized missing poster: %d", revoked.Code)
	}
}

func TestUploadedVideoPosterFailureNeverPublishesPreviewBytes(t *testing.T) {
	w := newReaderPreviewTestWorld(t)
	video := w.asset(t, "f", "video", "video/mp4", []byte("placeholder mp4 still accessible by authorized range"))
	err := prepareUploadedVideoReaderPoster(context.Background(), w.svc, video, func() ([]byte, error) {
		return nil, contentstorage.ErrUnavailable
	})
	if err != contentstorage.ErrUnavailable {
		t.Fatalf("capture failure err=%v", err)
	}
	if _, err := w.cache.Head(context.Background(), w.scope.Tenant, readerPreviewKey(w.svc, readerPosterSpec, video.ID)); err != contentstorage.ErrNotFound {
		t.Fatalf("failed poster claimed a prepared variant: %v", err)
	}
	if reads, _ := previewStoreCount(w.source); reads != 0 {
		t.Fatalf("failed auto-poster fell back to original MP4: %d", reads)
	}
}
