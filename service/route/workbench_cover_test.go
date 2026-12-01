package route

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"math/rand"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestWorkbenchImageUploadConvertsHEIFBytesToJPEG(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_HEIF_ENABLED", "true")
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	svc.MediaObjects = &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}

	dir := t.TempDir()
	t.Setenv("PATH", dir)
	var converted bytes.Buffer
	if err := jpeg.Encode(&converted, image.NewGray(image.Rect(0, 80, 64, 96)), nil); err != nil {
		t.Fatal(err)
	}
	jpegPath := filepath.Join(dir, "converted.jpg")
	if err := os.WriteFile(jpegPath, converted.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "convert"), []byte("#!/bin/sh\nfor output; do :; done\n/bin/cp '"+jpegPath+"' \"${output#JPEG:}\"\n"), 0700); err != nil {
		t.Fatal(err)
	}

	// The photo's bytes, including the compatible brand, determine its format.
	heif := []byte("\x00\x00\x00\x18ftypmif1\x00\x00\x00\x00mif1heic")
	fields := map[string]string{"owner_id": "owner-a", "rights": "own", "kind": "image"}
	response, request := workbenchImageUpload(t, "/workbench/media", "file", "photo.tmp", heif, fields)
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("upload status=%d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		Data struct {
			tracking.Asset
			ConvertedFromHEIF bool `json:"converted_from_heif"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || payload.Data.MIME != "image/jpeg" ||
		payload.Data.Title != "photo.jpg" || payload.Data.Width != 64 || payload.Data.Height != 16 || !payload.Data.ConvertedFromHEIF {
		t.Fatalf("asset=%+v error=%v", payload.Data, err)
	}
	view := newMediaDeadlineRecorder()
	router.ServeHTTP(view, httptest.NewRequest(http.MethodGet, "/workbench/media/"+payload.Data.ID, nil))
	if view.Code != http.StatusOK || !bytes.Equal(view.Body.Bytes(), converted.Bytes()) {
		t.Fatalf("converted JPEG status=%d bytes=%d", view.Code, view.Body.Len())
	}

	response, request = workbenchImageUpload(t, "/workbench/media", "file", "photo.heic", bytes.Repeat([]byte("x"), 32), fields)
	router.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "图片格式不支持") {
		t.Fatalf("renamed unknown bytes status=%d body=%s", response.Code, response.Body.String())
	}

	oversized := append(append([]byte{}, heif...), make([]byte, 10<<20)...)
	response, request = workbenchImageUpload(t, "/workbench/media", "file", "large.heic", oversized, fields)
	router.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized HEIF status=%d body=%s", response.Code, response.Body.String())
	}

	t.Setenv("CONTENT_WORKBENCH_HEIF_ENABLED", "false")
	response, request = workbenchImageUpload(t, "/workbench/media", "file", "photo.heic", heif, fields)
	router.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "转换尚未开启") {
		t.Fatalf("disabled HEIF status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestWorkbenchHEIFFailuresReportActionableReasons(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_HEIF_ENABLED", "true")
	dir := t.TempDir()
	t.Setenv("PATH", dir)

	check := func(wantStatus int, wantMessage string) {
		t.Helper()
		_, err := convertWorkbenchHEIF(context.Background(), strings.NewReader("fixture"))
		var failure *tracking.Error
		if !errors.As(err, &failure) || failure.Status != wantStatus || !strings.Contains(failure.Message, wantMessage) {
			t.Fatalf("convert error=%v, want %d %q", err, wantStatus, wantMessage)
		}
	}
	check(http.StatusServiceUnavailable, "转换暂不可用")
	t.Run("busy", func(t *testing.T) {
		for i := 0; i < cap(workbenchHEIFWorkers); i++ {
			workbenchHEIFWorkers <- struct{}{}
			defer func() { <-workbenchHEIFWorkers }()
		}
		check(http.StatusServiceUnavailable, "转换繁忙")
	})

	for _, tc := range []struct {
		name, script, message string
		status                int
	}{
		{"missing codec", "echo 'No decoding plugin installed for this compression format' >&2; exit 1", "转换暂不可用", http.StatusServiceUnavailable},
		{"cache exhausted", "echo 'cache resources exhausted' >&2; exit 1", "解码超限", http.StatusBadRequest},
		{"converted size", "for output; do :; done; /bin/dd if=/dev/zero of=\"${output#JPEG:}\" bs=1048576 count=11 2>/dev/null", "转换后的 JPG 超过 10 MB", http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "convert"), []byte("#!/bin/sh\n"+tc.script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			check(tc.status, tc.message)
		})
	}
}

func TestWorkbenchImageUploadDistinguishesBrokenAndOversizeDimensions(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	svc.MediaObjects = &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}

	var widePNG bytes.Buffer
	if err := png.Encode(&widePNG, image.NewGray(image.Rect(0, 0, 20001, 1))); err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{"owner_id": "owner-a", "rights": "own", "kind": "image"}
	for _, tc := range []struct {
		filename string
		data     []byte
		reason   string
	}{
		{"broken.jpg", []byte{0xff, 0xd8, 0xff}, "图片文件已损坏或不完整"},
		{"wide.png", widePNG.Bytes(), "图片宽高各不能超过 20,000 像素"},
	} {
		t.Run(tc.filename, func(t *testing.T) {
			response, request := workbenchImageUpload(t, "/workbench/media", "file", tc.filename, tc.data, fields)
			router.ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), tc.reason) {
				t.Fatalf("invalid image status=%d body=%s", response.Code, response.Body.String())
			}
		})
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
	pic := image.NewGray(image.Rect(0, 0, 2000, 3000))
	rand.New(rand.NewSource(41)).Read(pic.Pix)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, pic, &jpeg.Options{Quality: 93}); err != nil {
		t.Fatal(err)
	}
	asset := tracking.Asset{ID: id, Kind: "image", MIME: "image/jpeg", Width: 2000, Height: 3000, URL: "/api/v1/miniprogram/tracking/media/" + id}
	if err := svc.AddMedia(context.Background(), scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	if err := src.Put(context.Background(), scope.Tenant, id, buf.Bytes(), asset.MIME); err != nil {
		t.Fatal(err)
	}
	get := func() *bytes.Buffer {
		res := workbenchRequest(t, router, "GET", "/workbench/media/"+id+"/cover", nil)
		if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "private, no-cache" || res.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("cover %d", res.Code)
		}
		return res.Body
	}
	first := get()
	config, err := jpeg.DecodeConfig(bytes.NewReader(first.Bytes()))
	if err != nil || config.Width != 480 || config.Height != 480 || first.Len() >= buf.Len() {
		t.Fatal(config, err, first.Len(), buf.Len())
	}
	second := get()
	if !bytes.Equal(first.Bytes(), second.Bytes()) || cache.puts != 1 || src.gets != 1 {
		t.Fatal("cache miss", cache.puts, src.gets)
	}
	t.Logf("source %d bytes, cover %d bytes", buf.Len(), first.Len())
	reads := cache.gets
	scope.Owners = []string{"owner-b"}
	denied := workbenchRequest(t, router, "GET", "/workbench/media/"+id+"/cover", nil)
	if denied.Code != 404 || cache.gets != reads {
		t.Fatal("foreign owner read thumbnail", denied.Code, cache.gets)
	}
}

// Concurrent cache readers model separate requests while the first request is rendering.
type lockedCoverObjects struct {
	*testPrivateObjects
	mu sync.Mutex
}

func (s *lockedCoverObjects) Get(ctx context.Context, tenant, id string, max int64) ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.testPrivateObjects.Get(ctx, tenant, id, max)
}
func (s *lockedCoverObjects) Put(ctx context.Context, tenant, id string, data []byte, mime string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.testPrivateObjects.Put(ctx, tenant, id, data, mime)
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
	errs := make(chan error, 12)
	for i := 0; i < cap(errs); i++ {
		go func() { <-start; _, err := loadWorkbenchCover(context.Background(), svc, asset); errs <- err }()
	}
	close(start)
	for i := 0; i < cap(errs); i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if src.gets != 1 || cache.puts != 1 {
		t.Fatalf("concurrent miss: got %d source reads, %d stores", src.gets, cache.puts)
	}
}
