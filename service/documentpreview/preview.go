// Package documentpreview caches rendered pages of immutable, private document assets.
// The caller must verify the current user's grant before every lookup, including cache hits.
package documentpreview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"strconv"

	"service/contentstorage"
	"service/tracking"
)

var (
	ErrUnavailable    = errors.New("document preview unavailable")
	ErrPageOutOfRange = errors.New("document preview page out of range")
	ErrRender         = errors.New("document cannot be rendered")
)

const (
	MaxPages      = 5000
	maxImageBytes = 20 << 20
)

type privateStore interface {
	contentstorage.Store
	RenderDocumentPage(context.Context, string, string, string, int) ([]byte, int, error)
}

type loader struct {
	store        privateStore
	tenant       string
	readOriginal func(context.Context, tracking.Asset) ([]byte, error)
	// Serialize conversion of the same asset and bound simultaneous cloud conversions.
	slots [8]chan struct{}
}

func NewLoader(store privateStore, tenant string, readOriginal func(context.Context, tracking.Asset) ([]byte, error)) tracking.DocumentPreviewReader {
	l := &loader{store: store, tenant: tenant, readOriginal: readOriginal}
	for i := range l.slots {
		l.slots[i] = make(chan struct{}, 1)
	}
	return l
}

func (l *loader) Count(ctx context.Context, asset tracking.Asset) (int, error) {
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
	hash := sha256.Sum256([]byte(asset.ID))
	slot := l.slots[int(hash[0])%len(l.slots)]
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	return l.page(ctx, asset, format, page)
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

// Filesystem deployments may opt into staging the immutable source in a private
// conversion prefix. COS-backed deployments already have the source object.
func (l *loader) stage(ctx context.Context, asset tracking.Asset) error {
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
