package route

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"math/rand"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"service/function"
	"service/tracking"
)

func workbenchImageUpload(t *testing.T, path, field, filename string, data []byte, fields map[string]string) (*httptest.ResponseRecorder, *http.Request) {
	t.Helper()
	var upload bytes.Buffer
	writer := multipart.NewWriter(&upload)
	for key, value := range fields {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := writer.CreateFormFile(field, filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, path, &upload)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	return httptest.NewRecorder(), request
}

func TestWorkbenchImageUploadPreservesOriginalAndServesCompressedCover(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	svc.MediaObjects = &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.CoverObjects = &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}

	picture := image.NewGray(image.Rect(0, 0, 1600, 1200))
	for y := 0; y < picture.Rect.Dy(); y++ {
		for x := 0; x < picture.Rect.Dx(); x++ {
			picture.Pix[y*picture.Stride+x] = byte((x + y) % 256)
		}
	}
	var original bytes.Buffer
	if err := jpeg.Encode(&original, picture, &jpeg.Options{Quality: 94}); err != nil {
		t.Fatal(err)
	}
	compressed, err := function.BuildWorkbenchCover(original.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(compressed) >= original.Len() {
		t.Fatalf("client compression did not reduce transfer: %d/%d", len(compressed), original.Len())
	}
	response, request := workbenchImageUpload(t, "/workbench/media", "file", "original.jpg", original.Bytes(), map[string]string{
		"owner_id":     "owner-a",
		"rights":       "own",
		"cover_base64": base64.StdEncoding.EncodeToString(compressed),
	})
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("upload status=%d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		Data tracking.Asset `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || payload.Data.Kind != "image" {
		t.Fatalf("asset=%+v error=%v", payload.Data, err)
	}

	originalResponse := newMediaDeadlineRecorder()
	router.ServeHTTP(originalResponse, httptest.NewRequest(http.MethodGet, "/workbench/media/"+payload.Data.ID, nil))
	if originalResponse.Code != http.StatusOK || !bytes.Equal(originalResponse.Body.Bytes(), original.Bytes()) {
		t.Fatalf("original status=%d bytes=%d/%d", originalResponse.Code, originalResponse.Body.Len(), original.Len())
	}
	coverResponse := workbenchRequest(t, router, http.MethodGet, "/workbench/media/"+payload.Data.ID+"/cover", nil)
	coverConfig, decodeErr := jpeg.DecodeConfig(bytes.NewReader(coverResponse.Body.Bytes()))
	if coverResponse.Code != http.StatusOK || decodeErr != nil || coverConfig.Width != 480 || coverConfig.Height != 480 || coverResponse.Body.Len() >= original.Len() {
		t.Fatalf("cover status=%d config=%+v error=%v bytes=%d/%d", coverResponse.Code, coverConfig, decodeErr, coverResponse.Body.Len(), original.Len())
	}
	expectedCover, err := function.BuildWorkbenchCover(compressed)
	if err != nil || !bytes.Equal(coverResponse.Body.Bytes(), expectedCover) {
		t.Fatalf("server did not normalize and retain the transferred compressed cover: error=%v", err)
	}
	originalResponse = newMediaDeadlineRecorder()
	router.ServeHTTP(originalResponse, httptest.NewRequest(http.MethodGet, "/workbench/media/"+payload.Data.ID, nil))
	if originalResponse.Code != http.StatusOK || !bytes.Equal(originalResponse.Body.Bytes(), original.Bytes()) {
		t.Fatalf("cover upload replaced original status=%d bytes=%d/%d", originalResponse.Code, originalResponse.Body.Len(), original.Len())
	}
}

func TestWorkbenchImageUploadIgnoresInvalidOptionalCover(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	svc.MediaObjects = &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.CoverObjects = &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}

	var original bytes.Buffer
	if err := jpeg.Encode(&original, image.NewGray(image.Rect(0, 0, 640, 480)), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	var tooManyPixels bytes.Buffer
	if err := png.Encode(&tooManyPixels, image.NewGray(image.Rect(0, 0, 1100, 1000))); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		cover string
	}{
		{name: "invalid base64", cover: "%%%"},
		{name: "decoded size", cover: base64.StdEncoding.EncodeToString(make([]byte, workbenchCoverMaxBytes+1))},
		{name: "pixel bound", cover: base64.StdEncoding.EncodeToString(tooManyPixels.Bytes())},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response, request := workbenchImageUpload(t, "/workbench/media", "file", "original.jpg", original.Bytes(), map[string]string{
				"owner_id": "owner-a", "rights": "own", "cover_base64": test.cover,
			})
			router.ServeHTTP(response, request)
			if response.Code != http.StatusOK {
				t.Fatalf("upload status=%d body=%s", response.Code, response.Body.String())
			}
			var payload struct {
				Data tracking.Asset `json:"data"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			originalResponse := newMediaDeadlineRecorder()
			router.ServeHTTP(originalResponse, httptest.NewRequest(http.MethodGet, "/workbench/media/"+payload.Data.ID, nil))
			if originalResponse.Code != http.StatusOK || !bytes.Equal(originalResponse.Body.Bytes(), original.Bytes()) {
				t.Fatalf("invalid optional cover blocked or replaced original: status=%d", originalResponse.Code)
			}
			coverResponse := workbenchRequest(t, router, http.MethodGet, "/workbench/media/"+payload.Data.ID+"/cover", nil)
			expected, err := function.BuildWorkbenchCover(original.Bytes())
			if err != nil || coverResponse.Code != http.StatusOK || !bytes.Equal(coverResponse.Body.Bytes(), expected) {
				t.Fatalf("fallback cover status=%d error=%v", coverResponse.Code, err)
			}
		})
	}
}

func TestWorkbenchCoverReturnsPrivateSquareAndReusesRenderedImage(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	src := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = src, cache
	id := strings.Repeat("z", 32)
	picture := image.NewGray(image.Rect(0, 0, 2000, 3000))
	rand.New(rand.NewSource(41)).Read(picture.Pix)
	var source bytes.Buffer
	if err := jpeg.Encode(&source, picture, &jpeg.Options{Quality: 93}); err != nil {
		t.Fatal(err)
	}
	asset := tracking.Asset{ID: id, Kind: "image", MIME: "image/jpeg", Width: 2000, Height: 3000, URL: "/api/v1/miniprogram/tracking/media/" + id}
	if err := svc.AddMedia(context.Background(), scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	if err := src.Put(context.Background(), scope.Tenant, id, source.Bytes(), asset.MIME); err != nil {
		t.Fatal(err)
	}
	get := func() *bytes.Buffer {
		response := workbenchRequest(t, router, http.MethodGet, "/workbench/media/"+id+"/cover", nil)
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "private, no-store" || response.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("cover status=%d headers=%v", response.Code, response.Header())
		}
		return response.Body
	}
	first := get()
	config, err := jpeg.DecodeConfig(bytes.NewReader(first.Bytes()))
	if err != nil || config.Width != 480 || config.Height != 480 || first.Len() >= source.Len() {
		t.Fatalf("cover config=%+v error=%v sizes=%d/%d", config, err, first.Len(), source.Len())
	}
	second := get()
	if !bytes.Equal(first.Bytes(), second.Bytes()) || cache.puts != 1 || src.gets != 1 {
		t.Fatalf("cache miss stores=%d source_reads=%d", cache.puts, src.gets)
	}
	cacheReads := cache.gets
	scope.Owners = []string{"owner-b"}
	denied := workbenchRequest(t, router, http.MethodGet, "/workbench/media/"+id+"/cover", nil)
	if denied.Code != http.StatusNotFound || cache.gets != cacheReads {
		t.Fatalf("foreign owner read thumbnail status=%d cache_reads=%d/%d", denied.Code, cache.gets, cacheReads)
	}
}

type lockedCoverObjects struct {
	*testPrivateObjects
	mu sync.Mutex
}

func (objects *lockedCoverObjects) Get(ctx context.Context, tenant, id string, max int64) ([]byte, string, error) {
	objects.mu.Lock()
	defer objects.mu.Unlock()
	return objects.testPrivateObjects.Get(ctx, tenant, id, max)
}

func (objects *lockedCoverObjects) Put(ctx context.Context, tenant, id string, data []byte, mime string) error {
	objects.mu.Lock()
	defer objects.mu.Unlock()
	return objects.testPrivateObjects.Put(ctx, tenant, id, data, mime)
}

func TestConcurrentWorkbenchCoversReuseOneOriginal(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 1, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	objects := func() *lockedCoverObjects {
		return &lockedCoverObjects{testPrivateObjects: &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}}
	}
	src, cache := objects(), objects()
	svc.MediaObjects, svc.CoverObjects = src, cache
	var source bytes.Buffer
	if err := jpeg.Encode(&source, image.NewGray(image.Rect(0, 0, 800, 1000)), nil); err != nil {
		t.Fatal(err)
	}
	asset := tracking.Asset{ID: strings.Repeat("e", 32), Kind: "image", MIME: "image/jpeg"}
	if err := src.Put(context.Background(), scope.Tenant, asset.ID, source.Bytes(), asset.MIME); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	errors := make(chan error, 12)
	for i := 0; i < cap(errors); i++ {
		go func() {
			<-start
			_, err := loadWorkbenchCover(context.Background(), svc, asset)
			errors <- err
		}()
	}
	close(start)
	for i := 0; i < cap(errors); i++ {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}
	if src.gets != 1 || cache.puts != 1 {
		t.Fatalf("concurrent miss: source_reads=%d stores=%d", src.gets, cache.puts)
	}
}
