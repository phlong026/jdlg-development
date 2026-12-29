package documentpreview

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"service/contentstorage"
	"service/tracking"
)

type slowDocumentStore struct {
	*testStore
	slow    string
	started chan struct{}
	resume  chan struct{}
	heads   int
}

func (s *slowDocumentStore) Head(ctx context.Context, tenant, id string) (contentstorage.Metadata, error) {
	s.heads++
	return s.testStore.Head(ctx, tenant, id)
}
func (s *slowDocumentStore) RenderDocumentPage(ctx context.Context, tenant, id, format string, page int) ([]byte, int, error) {
	if id == s.slow {
		close(s.started)
		select {
		case <-s.resume:
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		}
	}
	return s.testStore.RenderDocumentPage(ctx, tenant, id, format, page)
}

// These immutable assets used to contend on the same hash slot, even when
// another conversion worker was available or the requested JPEG was in memory.
func TestUnrelatedDocumentCannotBlockCachedOrColdFirstPage(t *testing.T) {
	for _, warm := range []bool{false, true} {
		t.Run(fmt.Sprint(warm), func(t *testing.T) {
			slow := asset
			for i := 1; ; i++ {
				slow.ID = fmt.Sprintf("other-%026d", i)
				if sha256.Sum256([]byte(slow.ID))[0]%8 == sha256.Sum256([]byte(asset.ID))[0]%8 {
					break
				}
			}
			s := &slowDocumentStore{testStore: &testStore{objects: map[string]memoryObject{}}, slow: slow.ID, started: make(chan struct{}), resume: make(chan struct{})}
			l := NewLoader(s, "tenant", nil)
			ctx := context.Background()
			if warm {
				if _, _, err := l.Page(ctx, asset, 1); err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan error, 1)
			go func() { _, _, err := l.Page(ctx, slow, 1); done <- err }()
			<-s.started
			readCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			_, _, readErr := l.Page(readCtx, asset, 1)
			cancel()
			close(s.resume)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if readErr != nil {
				t.Fatalf("unrelated document blocked first page: %v", readErr)
			}
		})
	}
}

func TestFirstPageCountReusesKnownMetadata(t *testing.T) {
	s := &slowDocumentStore{testStore: &testStore{objects: map[string]memoryObject{}}}
	l := NewLoader(s, "tenant", nil)
	ctx := context.Background()
	if _, _, err := l.Page(ctx, asset, 1); err != nil {
		t.Fatal(err)
	}
	if n, err := l.Count(ctx, asset); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if s.heads != 0 {
		t.Fatalf("cached header still made %d storage HEADs", s.heads)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := l.Count(canceled, asset); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled metadata: %v", err)
	}
}

func TestUploadedDocumentBytesAreBoundedAndOnlyConsumedDuringAuthorizedPreview(t *testing.T) {
	s := &slowDocumentStore{testStore: &testStore{objects: map[string]memoryObject{}}}
	reads := 0
	l := NewLoader(s, "tenant", func(context.Context, tracking.Asset) ([]byte, error) {
		reads++
		return []byte("from private store"), nil
	})
	handoff, ok := l.(interface{ RememberUpload(tracking.Asset, []byte) })
	if !ok {
		t.Fatal("no upload handoff")
	}
	raw := []byte("verified original")
	handoff.RememberUpload(asset, raw)
	raw[0] = 'X'
	if s.puts != 0 || len(s.renders) != 0 || s.reads != 0 || s.heads != 0 {
		t.Fatal("unsaved document triggered work")
	}
	if _, _, err := l.Page(context.Background(), asset, 1); err != nil {
		t.Fatal(err)
	}
	if reads != 0 || s.heads != 0 || string(s.objects["tenant/"+asset.ID].data) != "verified original" {
		t.Fatalf("reads=%d heads=%d objects=%d", reads, s.heads, len(s.objects))
	}
	other := asset
	other.ID = "large"
	handoff.RememberUpload(other, make([]byte, (2<<20)+1))
	if _, _, err := l.Page(context.Background(), other, 1); err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Fatalf("oversized upload retained. Reads=%d", reads)
	}
}

func TestFirstPageWorkerLimitAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &testStore{objects: map[string]memoryObject{}}
		l := NewLoader(s, "tenant", nil).(*loader)
		ctx := context.Background()
		if _, _, err := l.Page(ctx, asset, 1); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < pageSlots; i++ {
			if err := l.acquire(ctx, fmt.Sprint(i)); err != nil {
				t.Fatal(err)
			}
		}
		// Even when all workers are busy, a hit does not compete for them.
		short, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if _, _, err := l.Page(short, asset, 1); err != nil {
			t.Fatal(err)
		}
		if err := l.acquire(short, "ninth"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- l.acquire(ctx, "ninth") }()
		synctest.Wait()
		l.release("0")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		l.release("ninth")
		for i := 1; i < pageSlots; i++ {
			l.release(fmt.Sprint(i))
		}
	})
}

func TestUploadedDocumentBytesExpireAndCannotCrossFormatsOrTenants(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &testStore{objects: map[string]memoryObject{}}
		read := func(context.Context, tracking.Asset) ([]byte, error) { return nil, errors.New("unused") }
		l := NewLoader(s, "one", read).(*loader)
		other := NewLoader(s, "two", read).(*loader)
		wrong := asset
		wrong.MIME = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		l.RememberUpload(asset, []byte("raw"))
		if other.takeUpload(asset) != nil || l.takeUpload(wrong) != nil {
			t.Fatal("reused for a different tenant or format")
		}
		if string(l.takeUpload(asset)) != "raw" || l.takeUpload(asset) != nil {
			t.Fatal("original was not single-use")
		}
		for i := 0; i < 5; i++ {
			candidate := asset
			candidate.ID = fmt.Sprint(i)
			l.RememberUpload(candidate, []byte("raw"))
		}
		candidate := asset
		candidate.ID = "0"
		if l.takeUpload(candidate) != nil {
			t.Fatal("oldest upload not evicted")
		}
		time.Sleep(31 * time.Second)
		synctest.Wait()
		for _, item := range l.uploads {
			if item != nil {
				t.Fatal("abandoned upload retained after expiry")
			}
		}
	})
}
