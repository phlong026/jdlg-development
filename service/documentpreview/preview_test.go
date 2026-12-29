package documentpreview

import (
	"context"
	"errors"
	"sync"
	"testing"

	"service/contentstorage"
	"service/tracking"
)

type memoryObject struct {
	data []byte
	mime string
}
type testStore struct {
	objects map[string]memoryObject
	reads   int
	renders []int
	puts    int
}

func (s *testStore) Get(_ context.Context, tenant, id string, limit int64) ([]byte, string, error) {
	s.reads++
	o, ok := s.objects[tenant+"/"+id]
	if !ok {
		return nil, "", contentstorage.ErrNotFound
	}
	return o.data, o.mime, nil
}
func (s *testStore) Head(ctx context.Context, tenant, id string) (contentstorage.Metadata, error) {
	o, ok := s.objects[tenant+"/"+id]
	if !ok {
		return contentstorage.Metadata{}, contentstorage.ErrNotFound
	}
	return contentstorage.Metadata{Size: int64(len(o.data)), MIME: o.mime}, nil
}
func (s *testStore) Put(_ context.Context, tenant, id string, data []byte, mime string) error {
	s.objects[tenant+"/"+id] = memoryObject{data, mime}
	s.puts++
	return nil
}
func (s *testStore) RenderDocumentPage(_ context.Context, tenant, id, format string, page int) ([]byte, int, error) {
	s.renders = append(s.renders, page)
	return []byte{0xff, 0xd8, byte(page), 0xff, 0xd9}, 2, nil
}

var asset = tracking.Asset{ID: "document-asset-00000000000000001", Kind: "document", MIME: "application/pdf"}

func TestCacheAndConcurrentReuse(t *testing.T) {
	s := &testStore{objects: map[string]memoryObject{}}
	load := NewLoader(s, "tenant", nil)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, n, e := load.Page(context.Background(), asset, 1)
			if e != nil || len(b) == 0 || n != 2 {
				t.Errorf("load %v/%d", e, n)
			}
		}()
	}
	wg.Wait()
	load = NewLoader(s, "tenant", nil)
	if _, _, err := load.Page(context.Background(), asset, 3); !errors.Is(err, ErrPageOutOfRange) {
		t.Fatal(err)
	}
	if _, _, err := load.Page(context.Background(), asset, 2); err != nil {
		t.Fatal(err)
	}
	if len(s.renders) != 2 || s.renders[0] != 1 || s.renders[1] != 2 {
		t.Fatal(s.renders)
	}
}
func TestFilesystemStagesOnlyOnCacheMiss(t *testing.T) {
	s := &testStore{objects: map[string]memoryObject{}}
	calls := 0
	read := func(context.Context, tracking.Asset) ([]byte, error) { calls++; return []byte("test PDF data"), nil }
	load := NewLoader(s, "tenant", read)
	for _, page := range []int{2, 1, 2} {
		if _, _, err := load.Page(context.Background(), asset, page); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 || len(s.renders) != 2 || s.puts != 3 {
		t.Fatal(calls, s.renders, s.puts)
	}
}
func TestFailedStagingAndInvalidInputDoNotRender(t *testing.T) {
	s := &testStore{objects: map[string]memoryObject{}}
	calls := 0
	load := NewLoader(s, "tenant", func(context.Context, tracking.Asset) ([]byte, error) {
		calls++
		return nil, errors.New("cannot read source")
	})
	other := asset
	other.MIME = "text/plain"
	if _, _, err := load.Page(context.Background(), other, 1); err == nil {
		t.Fatal("accepted unsupported format")
	}
	if _, _, err := load.Page(context.Background(), asset, 0); !errors.Is(err, ErrPageOutOfRange) {
		t.Fatal(err)
	}
	if _, _, err := load.Page(context.Background(), asset, 1); err == nil {
		t.Fatal("failed source accepted")
	}
	if calls != 1 || len(s.renders) != 0 || s.puts != 0 {
		t.Fatal(calls, s.renders, s.puts)
	}
}

func TestReopeningMetadataDoesNotDownloadWholeFirstImage(t *testing.T) {
	s := &testStore{objects: map[string]memoryObject{}}
	l := NewLoader(s, "tenant", nil)
	for i := 0; i < 2; i++ {
		before := s.reads
		n, err := l.Count(context.Background(), asset)
		if err != nil || n != 2 {
			t.Fatal(n, err)
		}
		if i == 1 && s.reads != before {
			t.Fatal("downloaded first image to read cached metadata")
		}
	}
	if len(s.renders) != 1 {
		t.Fatal(s.renders)
	}
}

func TestFirstPageReusesBytesWithoutSharingBuffersOrBypassingCancellation(t *testing.T) {
	s := &testStore{objects: map[string]memoryObject{}}
	l := NewLoader(s, "tenant", nil)
	get := func() []byte {
		data, n, err := l.Page(context.Background(), asset, 1)
		if err != nil || n != 2 || data[0] != 0xff {
			t.Fatalf("read: %x/%d/%v", data, n, err)
		}
		return data
	}
	first := get()
	reads := s.reads
	first[0] = 0
	second := get()
	second[0] = 0
	get()
	if s.reads != reads {
		t.Fatalf("extra reads: %d", s.reads-reads)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := l.Page(ctx, asset, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestFirstPageSkipsOversizeAndIsolatesAssetAndTenant(t *testing.T) {
	s := &testStore{objects: map[string]memoryObject{}}
	l := NewLoader(s, "tenant", nil)
	key := "tenant/" + pageID(asset.ID, 1)
	s.objects[key] = memoryObject{make([]byte, (512<<10)+1), "image/jpeg; pages=2"}
	if _, _, err := l.Page(context.Background(), asset, 1); err != nil {
		t.Fatal(err)
	}
	s.objects[key] = memoryObject{[]byte("current"), "image/jpeg; pages=3"}
	other := asset
	other.ID += "-other"
	for _, item := range []struct {
		reader tracking.DocumentPreviewReader
		source tracking.Asset
		pages  int
	}{
		{l, asset, 3}, {l, other, 2}, {NewLoader(s, "other", nil), asset, 2},
	} {
		if _, n, err := item.reader.Page(context.Background(), item.source, 1); err != nil || n != item.pages {
			t.Fatal(n, err)
		}
	}
}
