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
