// Package documentpreview caches rendered pages of immutable, private document assets.
// The caller must verify the current user's grant before every lookup, including cache hits.
package documentpreview

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"strconv"
	"sync"
	"time"

	"service/contentstorage"
	"service/tracking"
)

var (
	ErrUnavailable    = errors.New("document preview unavailable")
	ErrPageOutOfRange = errors.New("document preview page out of range")
	ErrRender         = errors.New("document cannot be rendered")
)

const (
	MaxPages          = 5000
	maxImageBytes     = 20 << 20
	maxFirstPageBytes = 512 << 10
	pageSlots         = 8
)

type privateStore interface {
	contentstorage.Store
	RenderDocumentPage(context.Context, string, string, string, int) ([]byte, int, error)
}

type loader struct {
	store        privateStore
	tenant       string
	readOriginal func(context.Context, tracking.Asset) ([]byte, error)
	// Only bookkeeping uses the mutex. No network or conversions while locked.
	mu         sync.Mutex
	running    map[string]chan struct{}
	available  chan struct{}
	front      [pageSlots]firstPage
	next       int
	uploads    [4]*recentUpload
	nextUpload int
}

type firstPage struct {
	id, format string
	image      []byte
	pages      int
	expires    time.Time
}

func NewLoader(store privateStore, tenant string, readOriginal func(context.Context, tracking.Asset) ([]byte, error)) tracking.DocumentPreviewReader {
	return &loader{store: store, tenant: tenant, readOriginal: readOriginal,
		running: make(map[string]chan struct{}), available: make(chan struct{})}
}

type recentUpload struct {
	id, mime string
	data     []byte
	timer    *time.Timer
}

// RememberUpload retains a short-lived copy only after a successful private
// upload. No storage calls or conversion are made until an authorized preview.
func (l *loader) RememberUpload(asset tracking.Asset, data []byte) {
	if l.readOriginal == nil || asset.ID == "" || tracking.DocumentFileType(asset) == "" || len(data) == 0 || len(data) > 2<<20 {
		return
	}
	source := &recentUpload{id: asset.ID, mime: asset.MIME, data: bytes.Clone(data)}
	l.mu.Lock()
	defer l.mu.Unlock()
	i := l.nextUpload
	l.nextUpload = (i + 1) % len(l.uploads)
	if old := l.uploads[i]; old != nil {
		old.timer.Stop()
	}
	l.uploads[i] = source
	source.timer = time.AfterFunc(30*time.Second, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.uploads[i] == source {
			l.uploads[i] = nil
		}
	})
}

func (l *loader) takeUpload(asset tracking.Asset) []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, source := range l.uploads {
		if source != nil && source.id == asset.ID && source.mime == asset.MIME {
			l.uploads[i] = nil
			source.timer.Stop()
			return source.data
		}
	}
	return nil
}

func (l *loader) first(asset tracking.Asset) firstPage {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, entry := range l.front {
		if entry.id == asset.ID && entry.format == tracking.DocumentFileType(asset) && time.Now().Before(entry.expires) {
			return entry
		}
	}
	return firstPage{}
}

// A long conversion only blocks requests for the same immutable source or
// callers beyond the eight-worker limit. Unrelated IDs never share a lock.
func (l *loader) acquire(ctx context.Context, id string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		ready := l.running[id]
		if ready == nil && len(l.running) < pageSlots {
			l.running[id] = make(chan struct{})
			l.mu.Unlock()
			return nil
		}
		if ready == nil {
			ready = l.available
		}
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ready:
		}
	}
}

func (l *loader) release(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.running) == pageSlots {
		close(l.available)
		l.available = make(chan struct{})
	}
	close(l.running[id])
	delete(l.running, id)
}

func (l *loader) Count(ctx context.Context, asset tracking.Asset) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if entry := l.first(asset); entry.pages > 0 {
		return entry.pages, nil
	}
	meta, err := l.store.Head(ctx, l.tenant, pageID(asset.ID, 1))
	if err == nil {
		return pageCount(meta.MIME)
	}
	if !errors.Is(err, contentstorage.ErrNotFound) {
		return 0, err
	}
	_, n, err := l.Page(ctx, asset, 1)
	return n, err
}

func (l *loader) Page(ctx context.Context, asset tracking.Asset, page int) ([]byte, int, error) {
	if page < 1 || page > MaxPages {
		return nil, 0, ErrPageOutOfRange
	}
	format := tracking.DocumentFileType(asset)
	if format == "" || asset.ID == "" {
		return nil, 0, ErrRender
	}
	if page > 1 {
		count, err := l.Count(ctx, asset)
		if err != nil {
			return nil, 0, err
		}
		if page > count {
			return nil, 0, ErrPageOutOfRange
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if page == 1 {
		if entry := l.first(asset); entry.pages > 0 {
			return bytes.Clone(entry.image), entry.pages, nil
		}
	}
	if err := l.acquire(ctx, asset.ID); err != nil {
		return nil, 0, err
	}
	defer l.release(asset.ID)
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if page != 1 {
		return l.page(ctx, asset, format, page)
	}
	// Recheck after waiting for a concurrent save/reader of this asset.
	if entry := l.first(asset); entry.pages > 0 {
		return bytes.Clone(entry.image), entry.pages, nil
	}
	data, n, err := l.page(ctx, asset, format, page)
	if err == nil && len(data) > 0 && len(data) <= maxFirstPageBytes {
		entry := firstPage{id: asset.ID, format: format, image: bytes.Clone(data), pages: n, expires: time.Now().Add(90 * time.Second)}
		l.mu.Lock()
		l.front[l.next] = entry
		l.next = (l.next + 1) % len(l.front)
		l.mu.Unlock()
	}
	return data, n, err
}

// Keep the rendering version in the key so future visual changes can invalidate old pages.
func pageID(assetID string, page int) string {
	sum := sha256.Sum256([]byte("document-preview-jpeg-v1/" + assetID + "/" + strconv.Itoa(page)))
	return hex.EncodeToString(sum[:16])
}

func pageCount(contentType string) (int, error) {
	kind, params, err := mime.ParseMediaType(contentType)
	n, parseErr := strconv.Atoi(params["pages"])
	if err != nil || kind != "image/jpeg" || parseErr != nil || n < 1 || n > MaxPages {
		return 0, contentstorage.ErrIntegrity
	}
	return n, nil
}

func (l *loader) cached(ctx context.Context, id string) ([]byte, int, error) {
	image, contentType, err := l.store.Get(ctx, l.tenant, id, maxImageBytes)
	if err != nil {
		return nil, 0, err
	}
	n, err := pageCount(contentType)
	return image, n, err
}

func (l *loader) page(ctx context.Context, asset tracking.Asset, format string, page int) ([]byte, int, error) {
	id := pageID(asset.ID, page)
	image, n, err := l.cached(ctx, id)
	if !errors.Is(err, contentstorage.ErrNotFound) {
		return image, n, err
	}
	if l.readOriginal != nil {
		if err := l.stage(ctx, asset); err != nil {
			return nil, 0, err
		}
	}
	image, n, err = l.store.RenderDocumentPage(ctx, l.tenant, asset.ID, format, page)
	if err != nil {
		if errors.Is(err, contentstorage.ErrIntegrity) || errors.Is(err, contentstorage.ErrNotFound) {
			return nil, 0, fmt.Errorf("%w: %w", ErrRender, err)
		}
		return nil, 0, err
	}
	if n < page || n > MaxPages || len(image) == 0 || len(image) > maxImageBytes {
		return nil, 0, ErrRender
	}
	err = l.store.Put(ctx, l.tenant, id, image, "image/jpeg; pages="+strconv.Itoa(n))
	if errors.Is(err, contentstorage.ErrConflict) {
		return l.cached(ctx, id)
	}
	if err != nil {
		return nil, 0, err
	}
	return image, n, nil
}

// Cloud conversion uses a dedicated private prefix, even for COS originals.
// A just-finalized upload avoids reading the same bytes from the media prefix.
// COSStore.Put performs its own existence, integrity and privacy checks.
func (l *loader) stage(ctx context.Context, asset tracking.Asset) error {
	if data := l.takeUpload(asset); data != nil {
		return l.store.Put(ctx, l.tenant, asset.ID, data, asset.MIME)
	}
	meta, err := l.store.Head(ctx, l.tenant, asset.ID)
	if err == nil {
		if meta.MIME != asset.MIME {
			return contentstorage.ErrIntegrity
		}
		return nil
	}
	if !errors.Is(err, contentstorage.ErrNotFound) {
		return err
	}
	data, err := l.readOriginal(ctx, asset)
	if err != nil {
		return err
	}
	return l.store.Put(ctx, l.tenant, asset.ID, data, asset.MIME)
}
