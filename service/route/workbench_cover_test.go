package route

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"testing"

	"service/tracking"
)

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
		if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "private, no-store" || res.Header().Get("Content-Type") != "image/jpeg" {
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
