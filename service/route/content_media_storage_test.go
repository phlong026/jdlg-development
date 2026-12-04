package route

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/config"
	"service/contentimport"
	"service/contentstorage"
	"service/tracking"
)

type testPrivateObjects struct {
	mu         sync.Mutex
	data       map[string][]byte
	mime       map[string]string
	puts, gets int
	putErr     error
}

func (s *testPrivateObjects) Put(_ context.Context, tenant, id string, data []byte, mime string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.puts++
	if s.putErr != nil {
		return s.putErr
	}
	s.data[tenant+":"+id] = append([]byte{}, data...)
	s.mime[tenant+":"+id] = mime
	return nil
}
func (s *testPrivateObjects) Get(_ context.Context, tenant, id string, max int64) ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gets++
	data, ok := s.data[tenant+":"+id]
	if !ok {
		return nil, "", contentstorage.ErrNotFound
	}
	if int64(len(data)) > max {
		return nil, "", contentstorage.ErrIntegrity
	}
	return append([]byte{}, data...), s.mime[tenant+":"+id], nil
}
func (s *testPrivateObjects) Head(_ context.Context, tenant, id string) (contentstorage.Metadata, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.data[tenant+":"+id]
	if !ok {
		return contentstorage.Metadata{}, contentstorage.ErrNotFound
	}
	return contentstorage.Metadata{Size: int64(len(data)), MIME: s.mime[tenant+":"+id]}, nil
}
func (s *testPrivateObjects) Open(_ context.Context, tenant, id, rangeHeader string) (*contentstorage.Stream, error) {
	s.mu.Lock()
	data, ok := s.data[tenant+":"+id]
	mime := s.mime[tenant+":"+id]
	s.mu.Unlock()
	if !ok {
		return nil, contentstorage.ErrNotFound
	}
	w := newMediaDeadlineRecorder()
	req := httptest.NewRequest("GET", "/object", nil)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	http.ServeContent(w, req, id, time.Time{}, bytes.NewReader(data))
	if w.Code == 416 {
		return nil, &contentstorage.RangeError{Size: int64(len(data))}
	}
	length, _ := strconv.ParseInt(w.Header().Get("Content-Length"), 10, 64)
	return &contentstorage.Stream{Body: io.NopCloser(bytes.NewReader(w.Body.Bytes())), Status: w.Code, Size: int64(len(data)), Length: length, MIME: mime, ContentRange: w.Header().Get("Content-Range")}, nil
}
func TestCOSImportAndPrivateProxyWithoutFilesystem(t *testing.T) {
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	t.Setenv("TRACKING_MEDIA_DIR", "")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	objects := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects = objects
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	fetches := 0
	fetch := func(context.Context, contentimport.Platform, string, int64) ([]byte, string, error) {
		fetches++
		return picture.Bytes(), "image/png", nil
	}
	job := contentimport.Job{ID: "job-cos-one", Tenant: "workbench", Actor: 11, Owner: "owner-a", Platform: contentimport.WechatArticle}
	source := contentimport.RemoteMedia{ID: "source-picture-one", Kind: "image", URL: "https://mmbiz.qpic.cn/picture.jpg"}
	asset, err := saveImportedMedia(context.Background(), svc, scope, job, 0, source, fetch)
	if err != nil || objects.puts != 1 {
		t.Fatal(asset, err, objects.puts)
	}
	if _, err := saveImportedMedia(context.Background(), svc, scope, job, 0, source, fetch); err != nil || fetches != 1 {
		t.Fatal("resume", err, fetches)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/media/:id", func(c *gin.Context) { serveTrackingMedia(c, svc, &scope) })
	r.GET("/public/:id", func(c *gin.Context) { serveTrackingMedia(c, svc, nil) })
	w := newMediaDeadlineRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/media/"+asset.ID, nil))
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), picture.Bytes()) || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(w.Code, w.Body.String())
	}
	before := objects.gets
	w = newMediaDeadlineRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/public/"+asset.ID, nil))
	if w.Code < 400 || objects.gets != before {
		t.Fatal("private object read before grant", w.Code)
	}
	scope.Owners = []string{"different-owner"}
	w = newMediaDeadlineRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/media/"+asset.ID, nil))
	if w.Code < 400 || objects.gets != before {
		t.Fatal("revoked grant read object", w.Code)
	}
}

func TestTrackingMediaPreviewRenditionPreservesOriginalAndAuthorization(t *testing.T) {
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	objects := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects = objects

	picture := image.NewGray(image.Rect(0, 0, 2048, 1536))
	rand.New(rand.NewSource(64)).Read(picture.Pix)
	var original bytes.Buffer
	if err := jpeg.Encode(&original, picture, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	mediaID := strings.Repeat("p", 32)
	// Legacy publications can have valid image bytes without stored dimensions.
	asset := tracking.Asset{ID: mediaID, Kind: "image", MIME: "image/jpeg", URL: "/api/v1/miniprogram/tracking/media/" + mediaID}
	if err := svc.AddMedia(context.Background(), scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	if err := objects.Put(context.Background(), scope.Tenant, mediaID, original.Bytes(), asset.MIME); err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/workbench/media/:id", func(c *gin.Context) { serveTrackingMedia(c, svc, &scope) })
	router.GET("/tracking/media/:id", func(c *gin.Context) { serveTrackingMedia(c, svc, nil) })

	publicBeforePublish := newMediaDeadlineRecorder()
	router.ServeHTTP(publicBeforePublish, httptest.NewRequest(http.MethodGet, "/tracking/media/"+mediaID+"?variant=preview", nil))
	if publicBeforePublish.Code != http.StatusNotFound {
		t.Fatalf("unpublished preview status=%d", publicBeforePublish.Code)
	}

	preview := newMediaDeadlineRecorder()
	router.ServeHTTP(preview, httptest.NewRequest(http.MethodGet, "/workbench/media/"+mediaID+"?variant=preview", nil))
	config, decodeErr := jpeg.DecodeConfig(bytes.NewReader(preview.Body.Bytes()))
	if preview.Code != http.StatusOK || decodeErr != nil || config.Width != 1280 || config.Height != 960 || preview.Body.Len() >= original.Len() {
		t.Fatalf("preview status=%d config=%+v error=%v bytes=%d/%d", preview.Code, config, decodeErr, preview.Body.Len(), original.Len())
	}
	t.Logf("tracking preview reduced %d-byte 2048x1536 JPEG to %d-byte 1280x960 JPEG", original.Len(), preview.Body.Len())

	originalResponse := newMediaDeadlineRecorder()
	router.ServeHTTP(originalResponse, httptest.NewRequest(http.MethodGet, "/workbench/media/"+mediaID, nil))
	if originalResponse.Code != http.StatusOK || !bytes.Equal(originalResponse.Body.Bytes(), original.Bytes()) {
		t.Fatalf("original status=%d bytes=%d/%d", originalResponse.Code, originalResponse.Body.Len(), original.Len())
	}
	thumbResponse := newMediaDeadlineRecorder()
	router.ServeHTTP(thumbResponse, httptest.NewRequest(http.MethodGet, "/workbench/media/"+mediaID+"?variant=thumb", nil))
	if thumbResponse.Code != http.StatusOK || !bytes.Equal(thumbResponse.Body.Bytes(), original.Bytes()) {
		t.Fatalf("unsupported generic thumb changed original status=%d bytes=%d/%d", thumbResponse.Code, thumbResponse.Body.Len(), original.Len())
	}
	var smallPNG, smallGIF bytes.Buffer
	if err := png.Encode(&smallPNG, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&smallGIF, image.NewPaletted(image.Rect(0, 0, 2, 3), []color.Color{color.Black, color.White}), nil); err != nil {
		t.Fatal(err)
	}
	smallWebP, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvAAAAAAfQ//73v/+BiOh/AAA=")
	if err != nil {
		t.Fatal(err)
	}
	for index, sample := range []struct {
		mime string
		data []byte
	}{
		{"image/png", smallPNG.Bytes()},
		{"image/gif", smallGIF.Bytes()},
		{"image/webp", smallWebP},
	} {
		id := strings.Repeat(string(rune('q'+index)), 32)
		sampleAsset := tracking.Asset{ID: id, Kind: "image", MIME: sample.mime, Width: 2, Height: 3, URL: "/api/v1/miniprogram/tracking/media/" + id}
		if err := svc.AddMedia(context.Background(), scope, sampleAsset, "owner-a"); err != nil {
			t.Fatal(err)
		}
		if err := objects.Put(context.Background(), scope.Tenant, id, sample.data, sample.mime); err != nil {
			t.Fatal(err)
		}
		response := newMediaDeadlineRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/workbench/media/"+id+"?variant=preview", nil))
		if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), sample.data) {
			t.Fatalf("small %s preview status=%d bytes=%d/%d", sample.mime, response.Code, response.Body.Len(), len(sample.data))
		}
	}

	draft, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{Title: "公开大图", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a", MediaIDs: []string{mediaID}})
	if err != nil {
		t.Fatal(err)
	}
	publishPreview, err := svc.Preview(context.Background(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	publishedResult, err := svc.Publish(context.Background(), scope, draft.ID, draft.Revision, publishPreview["preview_token"].(string), "tracking-media-preview-publish")
	if err != nil {
		t.Fatal(err)
	}
	published := publishedResult["content"].(tracking.Content)
	publicPreview := newMediaDeadlineRecorder()
	router.ServeHTTP(publicPreview, httptest.NewRequest(http.MethodGet, "/tracking/media/"+mediaID+"?variant=preview", nil))
	if publicPreview.Code != http.StatusOK || !bytes.Equal(publicPreview.Body.Bytes(), preview.Body.Bytes()) {
		t.Fatalf("published preview status=%d bytes=%d/%d", publicPreview.Code, publicPreview.Body.Len(), preview.Body.Len())
	}

	if _, err = svc.Revoke(context.Background(), scope, draft.ID, published.Revision, "撤回作品", "tracking-media-preview-revoke"); err != nil {
		t.Fatal(err)
	}
	reads := objects.gets
	publicAfterRevoke := newMediaDeadlineRecorder()
	router.ServeHTTP(publicAfterRevoke, httptest.NewRequest(http.MethodGet, "/tracking/media/"+mediaID+"?variant=preview", nil))
	if publicAfterRevoke.Code != http.StatusNotFound || objects.gets != reads {
		t.Fatalf("revoked preview status=%d storage reads=%d/%d", publicAfterRevoke.Code, objects.gets, reads)
	}
}
func TestPublicCOSCannotBecomeReadyMedia(t *testing.T) {
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	objects := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}, putErr: contentstorage.ErrPublicObject}
	svc.MediaObjects = objects
	var picture bytes.Buffer
	_ = png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 3)))
	_, err := saveImportedMedia(context.Background(), svc, scope, contentimport.Job{ID: "job-cos", Tenant: scope.Tenant, Actor: scope.Actor, Owner: "owner-a", Platform: contentimport.WechatArticle}, 0, contentimport.RemoteMedia{ID: "source-one", Kind: "image", URL: "https://mmbiz.qpic.cn/picture"}, func(context.Context, contentimport.Platform, string, int64) ([]byte, string, error) {
		return picture.Bytes(), "image/png", nil
	})
	var resolved *contentimport.ResolveError
	if !errors.As(err, &resolved) || resolved.Code != "private_storage_required" {
		t.Fatal(err)
	}
	media, e := svc.ListMedia(context.Background(), scope)
	if e != nil {
		t.Fatal(e)
	}
	if items, ok := media.Items.([]tracking.Asset); !ok || len(items) != 0 {
		t.Fatal("public storage became an authorized asset", media)
	}
}

func TestWorkbenchMediaRoutePagesAndFiltersBeforeReturning(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	for _, asset := range []tracking.Asset{
		{ID: strings.Repeat("m", 32), Kind: "image", MIME: "image/png", Width: 2, Height: 2, Title: "庭院图", URL: "/api/v1/miniprogram/tracking/media/" + strings.Repeat("m", 32)},
		{ID: strings.Repeat("n", 32), Kind: "video", MIME: "video/mp4", Width: 2, Height: 2, Title: "庭院视频", URL: "/api/v1/miniprogram/tracking/media/" + strings.Repeat("n", 32)},
	} {
		if err := svc.AddMedia(context.Background(), scope, asset, "owner-a"); err != nil {
			t.Fatal(err)
		}
	}
	first := workbenchRequest(t, router, http.MethodGet, "/workbench/media?limit=1&q=%E5%BA%AD%E9%99%A2&kind=image,video", nil)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "next_cursor") {
		t.Fatalf("first=%d %s", first.Code, first.Body.String())
	}
	var envelope struct {
		Data tracking.MediaPage `json:"data"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &envelope); err != nil || len(envelope.Data.Items) != 1 || envelope.Data.NextCursor == "" {
		t.Fatalf("decode first=%+v err=%v", envelope, err)
	}
	second := workbenchRequest(t, router, http.MethodGet, "/workbench/media?limit=1&q=%E5%BA%AD%E9%99%A2&kind=image,video&cursor="+url.QueryEscape(envelope.Data.NextCursor), nil)
	if second.Code != http.StatusOK || strings.Contains(second.Body.String(), envelope.Data.Items[0].ID) {
		t.Fatalf("second=%d %s", second.Code, second.Body.String())
	}
}
func TestCOSProxyNeverUsesSameIDLocalFileAndStreamsRanges(t *testing.T) {
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	root := t.TempDir()
	t.Setenv("TRACKING_MEDIA_DIR", root)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	objects := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects = objects
	id := strings.Repeat("a", 32)
	payload := []byte("0123456789")
	objects.data[scope.Tenant+":"+id] = payload
	objects.mime[scope.Tenant+":"+id] = "video/mp4"
	if err := os.WriteFile(filepath.Join(root, id), []byte("LOCAL-MUST-NOT-WIN"), 0600); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.GET("/media", func(c *gin.Context) {
		serveContentMediaBytes(c, svc, tracking.Asset{ID: id, Kind: "video", MIME: "video/mp4"})
	})
	request := httptest.NewRequest("GET", "/media", nil)
	request.Header.Set("Range", "bytes=2-5")
	w := newMediaDeadlineRecorder()
	r.ServeHTTP(w, request)
	if w.Code != 206 || w.Body.String() != "2345" || w.Header().Get("Content-Range") != "bytes 2-5/10" || objects.gets != 0 {
		t.Fatal(w.Code, w.Body.String(), w.Header(), objects.gets)
	}
	request = httptest.NewRequest("GET", "/media", nil)
	request.Header.Set("Range", "bytes=10-")
	w = newMediaDeadlineRecorder()
	r.ServeHTTP(w, request)
	if w.Code != 416 || w.Header().Get("Content-Range") != "bytes */10" {
		t.Fatal(w.Code, w.Header())
	}
}

func TestFilesystemProxyStreamsVideoLargerThanLegacyUploadLimit(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	t.Setenv("TRACKING_MEDIA_DIR", root)
	id := strings.Repeat("v", 32)
	path := filepath.Join(root, id)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Seek((50<<20)+8, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte("tail")); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.GET("/media", func(c *gin.Context) {
		serveContentMediaBytes(c, nil, tracking.Asset{ID: id, Kind: "video", MIME: "video/mp4"})
	})
	request := httptest.NewRequest(http.MethodGet, "/media", nil)
	request.Header.Set("Range", "bytes=52428808-")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, request)
	if w.Code != http.StatusPartialContent || w.Body.String() != "tail" {
		t.Fatalf("large range=%d %q %v", w.Code, w.Body.String(), w.Header())
	}
}

func TestCOSConfigurationFailureNeverFallsBackToFilesystem(t *testing.T) {
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	root := t.TempDir()
	t.Setenv("TRACKING_MEDIA_DIR", root)
	id := strings.Repeat("f", 32)
	localPath := filepath.Join(root, id)
	if err := os.WriteFile(localPath, []byte("legacy-local-object"), 0600); err != nil {
		t.Fatal(err)
	}
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)

	if data, found, err := readContentMedia(context.Background(), svc, id, 10<<20); data != nil || found || !errors.Is(err, contentstorage.ErrUnavailable) {
		t.Fatal("COS read used filesystem fallback", data, found, err)
	}
	if err := storeContentMedia(context.Background(), svc, strings.Repeat("w", 32), []byte("new-object"), "image/png"); !errors.Is(err, contentstorage.ErrUnavailable) {
		t.Fatal("COS write used filesystem fallback", err)
	}
	if _, err := os.Stat(filepath.Join(root, strings.Repeat("w", 32))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("COS write created a local object", err)
	}

	r := gin.New()
	r.GET("/media", func(c *gin.Context) {
		serveContentMediaBytes(c, svc, tracking.Asset{ID: id, Kind: "image", MIME: "image/png"})
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/media", nil))
	if w.Code != http.StatusServiceUnavailable || w.Body.String() == "legacy-local-object" {
		t.Fatal("COS proxy used filesystem fallback", w.Code, w.Body.String())
	}

	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	var upload bytes.Buffer
	writer := multipart.NewWriter(&upload)
	if err := writer.WriteField("owner_id", "owner-a"); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("rights", "own"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "picture.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(imageBytes.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	uploadRouter := gin.New()
	uploadRouter.POST("/media", func(c *gin.Context) { uploadTrackingMedia(c, svc, scope) })
	request := httptest.NewRequest(http.MethodPost, "/media", &upload)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	w = httptest.NewRecorder()
	uploadRouter.ServeHTTP(w, request)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatal("COS upload used filesystem fallback", w.Code, w.Body.String())
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != id {
		t.Fatal("COS upload changed local storage", entries, err)
	}
}
func TestXHSPictureCacheChangesWhenCDNObjectPathChanges(t *testing.T) {
	root := t.TempDir()
	_ = os.Chmod(root, 0700)
	t.Setenv("TRACKING_MEDIA_DIR", root)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	var picture bytes.Buffer
	_ = png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 3)))
	fetches := 0
	fetch := func(context.Context, contentimport.Platform, string, int64) ([]byte, string, error) {
		fetches++
		return picture.Bytes(), "image/png", nil
	}
	job := contentimport.Job{ID: "xhs-cache-job", Tenant: scope.Tenant, Actor: scope.Actor, Owner: "owner-a", Platform: contentimport.Xiaohongshu}
	source := contentimport.RemoteMedia{ID: "note-first-image", Kind: "image", URL: "https://a.xhscdn.com/old-object.jpg?sign=first"}
	first, err := saveImportedMedia(context.Background(), svc, scope, job, 0, source, fetch)
	if err != nil {
		t.Fatal(err)
	}
	source.URL = "https://a.xhscdn.com/new-object.jpg?sign=second"
	second, err := saveImportedMedia(context.Background(), svc, scope, job, 0, source, fetch)
	if err != nil || first.ID == second.ID || fetches != 2 {
		t.Fatal(first, second, err, fetches)
	}
	source.URL = "https://a.xhscdn.com/new-object.jpg?sign=third"
	again, err := saveImportedMedia(context.Background(), svc, scope, job, 0, source, fetch)
	if err != nil || again.ID != second.ID || fetches != 2 {
		t.Fatal(again, err, fetches)
	}
}
func TestGalleryImportsDecodedWebPWithoutFormatConversion(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", root)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	data, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvAAAAAAfQ//73v/+BiOh/AAA=")
	if err != nil {
		t.Fatal(err)
	}
	asset, err := saveImportedMedia(context.Background(), svc, scope, contentimport.Job{ID: "webp-import", Tenant: scope.Tenant, Actor: scope.Actor, Owner: "owner-a", Platform: contentimport.Xiaohongshu}, 0, contentimport.RemoteMedia{ID: "webp-picture", Kind: "image", URL: "https://a.xhscdn.com/image.webp"}, func(context.Context, contentimport.Platform, string, int64) ([]byte, string, error) {
		return data, "image/webp", nil
	})
	if err != nil || asset.MIME != "image/webp" || asset.Width != 1 || asset.Height != 1 {
		t.Fatal(asset, err)
	}
}

type mediaDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines            []time.Time
	failWrite            bool
	wroteWithoutDeadline bool
}

func (r *mediaDeadlineRecorder) SetWriteDeadline(value time.Time) error {
	r.deadlines = append(r.deadlines, value)
	return nil
}
func (r *mediaDeadlineRecorder) Write(data []byte) (int, error) {
	if r.failWrite {
		if len(r.deadlines) == 0 || r.deadlines[len(r.deadlines)-1].IsZero() {
			r.wroteWithoutDeadline = true
		}
		return 0, os.ErrDeadlineExceeded
	}
	return r.ResponseRecorder.Write(data)
}
func newMediaDeadlineRecorder() *mediaDeadlineRecorder {
	return &mediaDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
}
func TestSlowCOSClientHasFiniteDeadlineAndReleasesStreamSlot(t *testing.T) {
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	id := strings.Repeat("z", 32)
	objects := &testPrivateObjects{data: map[string][]byte{scope.Tenant + ":" + id: []byte("stream-data")}, mime: map[string]string{scope.Tenant + ":" + id: "video/mp4"}}
	svc.MediaObjects = objects
	r := gin.New()
	r.GET("/media", func(c *gin.Context) {
		serveContentMediaBytes(c, svc, tracking.Asset{ID: id, Kind: "video", MIME: "video/mp4"})
	})
	before := len(contentMediaReadSlots)
	w := newMediaDeadlineRecorder()
	w.failWrite = true
	r.ServeHTTP(w, httptest.NewRequest("GET", "/media", nil))
	if len(w.deadlines) == 0 || w.deadlines[0].IsZero() || time.Until(w.deadlines[0]) > 31*time.Second || w.wroteWithoutDeadline || len(contentMediaReadSlots) != before {
		t.Fatal("unbounded downstream", w.deadlines, w.wroteWithoutDeadline, len(contentMediaReadSlots))
	}
	if w.deadlines[len(w.deadlines)-1].IsZero() {
		t.Fatal("cleared failed-write deadline before server abort")
	}
}

func TestCOSStreamRefreshesIdleWriteDeadlineAfterData(t *testing.T) {
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	id := strings.Repeat("y", 32)
	svc.MediaObjects = &testPrivateObjects{data: map[string][]byte{scope.Tenant + ":" + id: []byte("stream-data")}, mime: map[string]string{scope.Tenant + ":" + id: "video/mp4"}}
	router := gin.New()
	router.GET("/media", func(c *gin.Context) {
		serveContentMediaBytes(c, svc, tracking.Asset{ID: id, Kind: "video", MIME: "video/mp4"})
	})
	w := newMediaDeadlineRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/media", nil))
	if w.Code != http.StatusOK || len(w.deadlines) < 3 || !w.deadlines[len(w.deadlines)-1].IsZero() {
		t.Fatalf("deadlines were not refreshed and cleared: %#v", w.deadlines)
	}
}
func TestWorkbenchMediaHEADUsesSameGrantAsGET(t *testing.T) {
	root := t.TempDir()
	_ = os.Chmod(root, 0700)
	t.Setenv("TRACKING_MEDIA_DIR", root)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	r, svc := newWorkbenchHandlerFixture(t, &scope)
	id := strings.Repeat("h", 32)
	if err := svc.AddMedia(context.Background(), scope, tracking.Asset{ID: id, Kind: "image", MIME: "image/png", Width: 2, Height: 3, URL: "/api/v1/miniprogram/tracking/media/" + id}, "owner-a"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, id), []byte("fixture-image"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newMediaDeadlineRecorder()
	r.ServeHTTP(w, httptest.NewRequest("HEAD", "/workbench/media/"+id, nil))
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	scope.Owners = []string{"revoked-owner"}
	w = newMediaDeadlineRecorder()
	r.ServeHTTP(w, httptest.NewRequest("HEAD", "/workbench/media/"+id, nil))
	if w.Code != 404 {
		t.Fatal("HEAD bypassed grant", w.Code)
	}
}

func TestWorkbenchMediaOwnerSelectionNeverWidensGrantedScope(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a", "owner-b"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	for _, owner := range scope.Owners {
		id := "media-" + owner
		if err := svc.AddMedia(context.Background(), scope, tracking.Asset{ID: id, Kind: "image", MIME: "image/png", Width: 2, Height: 2, URL: "/api/v1/miniprogram/tracking/media/" + id}, owner); err != nil {
			t.Fatal(err)
		}
	}
	response := workbenchRequest(t, router, http.MethodGet, "/workbench/media?owner=owner-a", nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "media-owner-a") || strings.Contains(response.Body.String(), "media-owner-b") {
		t.Fatalf("owner filter: %d %s", response.Code, response.Body.String())
	}
	denied := workbenchRequest(t, router, http.MethodGet, "/workbench/media?owner=foreign-owner", nil)
	if denied.Code != 403 {
		t.Fatalf("foreign owner: %d %s", denied.Code, denied.Body.String())
	}
}

func TestDocumentPreviewStorageMatchesExistingMediaMode(t *testing.T) {
	cfg := &config.Config{COS: config.COSConfig{Bucket: "example-12345678", Region: "ap-chongqing", SecretID: "fixture", SecretKey: "fixture"}}
	for _, tc := range []struct {
		mode, stage          string
		preview, originalCOS bool
	}{
		{"cos", "false", true, true},
		{"filesystem", "false", false, false},
		{"filesystem", "true", true, false},
		{"unrecognized", "true", false, false},
	} {
		t.Run(tc.mode+tc.stage, func(t *testing.T) {
			t.Setenv("CONTENT_MEDIA_STORAGE", tc.mode)
			t.Setenv("CONTENT_DOCUMENT_PREVIEW_STAGE_LOCAL", tc.stage)
			t.Setenv("CONTENT_MEDIA_COS_BUCKET", "")
			t.Setenv("CONTENT_MEDIA_COS_REGION", "")
			t.Setenv("CONTENT_MEDIA_COS_PREFIX", "")
			svc := tracking.New(nil, tracking.Config{Tenant: "test"})
			configureContentMedia(svc, cfg)
			if (svc.MediaObjects != nil) != tc.originalCOS || (svc.DocumentPreview != nil) != tc.preview {
				t.Fatal("unexpected original or preview store")
			}
		})
	}
}

func TestDocumentPreviewCOSUsesIsolatedPrivatePrefix(t *testing.T) {
	for _, tc := range []struct {
		configured, media, preview string
	}{
		{"", contentstorage.DefaultPrivatePrefix, contentstorage.DefaultPrivatePrefix + "/document-preview"},
		{"private-content", "private-content", "private-content/document-preview"},
	} {
		t.Run(tc.configured, func(t *testing.T) {
			t.Setenv("CONTENT_MEDIA_COS_PREFIX", tc.configured)
			mediaPrefix, previewPrefix := contentMediaCOSPrefixes()
			if mediaPrefix != tc.media || previewPrefix != tc.preview {
				t.Fatalf("prefixes = %q, %q; want %q, %q", mediaPrefix, previewPrefix, tc.media, tc.preview)
			}
			mediaStore, err := contentstorage.NewCOSStore(&contentstorage.Config{Enabled: true, Bucket: "example-12345678", Region: "ap-chongqing", PrivatePrefix: mediaPrefix, SecretID: "fixture", SecretKey: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			previewStore, err := contentstorage.NewCOSStore(&contentstorage.Config{Enabled: true, Bucket: "example-12345678", Region: "ap-chongqing", PrivatePrefix: previewPrefix, SecretID: "fixture", SecretKey: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			mediaKey, err := mediaStore.ObjectKey("test", strings.Repeat("m", 32))
			if err != nil {
				t.Fatal(err)
			}
			previewKey, err := previewStore.ObjectKey("test", strings.Repeat("m", 32))
			if err != nil || previewKey != strings.Replace(mediaKey, mediaPrefix+"/", previewPrefix+"/", 1) {
				t.Fatalf("media key = %q, preview key = %q, err = %v", mediaKey, previewKey, err)
			}
		})
	}
}

func TestDocumentPreviewInvalidSubtreeKeepsExistingCOSMedia(t *testing.T) {
	prefix := strings.Repeat("a", 120)
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	t.Setenv("CONTENT_MEDIA_COS_PREFIX", prefix)
	cfg := &config.Config{COS: config.COSConfig{Bucket: "example-12345678", Region: "ap-chongqing", SecretID: "fixture", SecretKey: "fixture"}}
	svc := tracking.New(nil, tracking.Config{Tenant: "test"})

	configureContentMedia(svc, cfg)

	store, ok := svc.MediaObjects.(*contentstorage.COSStore)
	if !ok || svc.DocumentPreview != nil {
		t.Fatal("invalid preview subtree changed the existing media store")
	}
	key, err := store.ObjectKey("test", strings.Repeat("m", 32))
	if err != nil || !strings.HasPrefix(key, prefix+"/") {
		t.Fatalf("media key = %q, err = %v", key, err)
	}
}
