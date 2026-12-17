package route

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/contentstorage"
	"service/function"
	"service/tracking"
)

const maxContentCoverBytes = 1 << 20

const workbenchCoverCacheVersion = "workbench-square-480-jpeg74-v1"

// A cold miss decodes a full source bitmap. Bound concurrent decodes across all
// owners independently of network concurrency for already rendered covers.
var contentCoverRenderSlots = [...]chan struct{}{make(chan struct{}, 1), make(chan struct{}, 1)}

func serveWorkbenchCover(c *gin.Context, svc *tracking.Service, scope *tracking.Scope) {
	id := c.Param("id")
	if !validStoredMediaID(id) {
		c.Status(http.StatusNotFound)
		return
	}
	asset, err := svc.Media(c.Request.Context(), scope, id)
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	if asset.ID != id {
		c.Status(http.StatusNotFound)
		return
	}
	serveAuthorizedListCover(c, svc, asset)
}

// Every caller checks the current owner or publication grant before allowing a 304.
func serveAuthorizedListCover(c *gin.Context, svc *tracking.Service, asset tracking.Asset) {
	if asset.Kind != "image" || !strings.HasPrefix(strings.ToLower(asset.MIME), "image/") {
		c.Status(http.StatusNotFound)
		return
	}
	etag := `"` + contentCoverCacheKey(workbenchCoverCacheSeed(svc, asset.ID)) + `"`
	c.Header("Cache-Control", "private, no-cache")
	c.Header("ETag", etag)
	c.Header("X-Content-Type-Options", "nosniff")
	if strings.TrimPrefix(c.GetHeader("If-None-Match"), "W/") == etag {
		c.Status(http.StatusNotModified)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	data, err := loadWorkbenchCover(ctx, svc, asset)
	if err != nil {
		c.Writer.Header().Del("ETag")
		c.Header("Cache-Control", "no-store")
		if errors.Is(err, contentstorage.ErrNotFound) {
			c.Status(http.StatusNotFound)
			return
		}
		log.Printf("[content-media] error operation=workbench_cover asset=%s error_type=%T", asset.ID, err)
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.Data(http.StatusOK, "image/jpeg", data)
}

func loadWorkbenchCover(ctx context.Context, svc *tracking.Service, asset tracking.Asset) ([]byte, error) {
	return loadWorkbenchCoverFrom(ctx, svc, asset, readContentCoverSource)
}

func loadWorkbenchCoverFrom(ctx context.Context, svc *tracking.Service, asset tracking.Asset, read coverSourceRead) ([]byte, error) {
	// Keep the list rendition key stable across deployments and callers.
	return loadCachedContentCover(ctx, svc, workbenchCoverCacheSeed(svc, asset.ID), func() ([]byte, error) {
		source, err := read(ctx, svc, asset)
		if err != nil {
			return nil, err
		}
		return function.BuildWorkbenchCover(source)
	})
}

func workbenchCoverCacheSeed(svc *tracking.Service, assetID string) string {
	return workbenchCoverCacheVersion + "\x00" + svc.Config.Tenant + "\x00" + assetID
}

func contentCoverCacheKey(cacheSeed string) string {
	sum := sha256.Sum256([]byte(cacheSeed))
	return hex.EncodeToString(sum[:16])
}

func storeUploadedWorkbenchCover(ctx context.Context, svc *tracking.Service, assetID string, data []byte) error {
	key := contentCoverCacheKey(workbenchCoverCacheSeed(svc, assetID))
	if svc.CoverObjects != nil {
		return svc.CoverObjects.Put(ctx, svc.Config.Tenant, key, data, "image/jpeg")
	}
	if os.Getenv("CONTENT_MEDIA_STORAGE") == "cos" || os.Getenv("CONTENT_DOCUMENT_PREVIEW_STAGE_LOCAL") == "true" {
		return contentstorage.ErrUnavailable
	}
	return storeContentMedia(ctx, svc, key, data, "image/jpeg")
}

func prewarmUploadedWorkbenchCover(svc *tracking.Service, asset tracking.Asset) {
	if asset.Kind != "image" || !strings.HasPrefix(strings.ToLower(asset.MIME), "image/") {
		return
	}
	key := contentCoverCacheKey(workbenchCoverCacheSeed(svc, asset.ID))
	startDeferredContentCover(key, func(ctx context.Context) {
		if _, err := loadWorkbenchCover(ctx, svc, asset); err != nil && !errors.Is(err, contentstorage.ErrNotFound) {
			log.Printf("[content-media] warn asset=%s operation=uploaded_cover_prewarm error_type=%T", asset.ID, err)
		}
	})
}

func readContentCoverSource(ctx context.Context, svc *tracking.Service, asset tracking.Asset) ([]byte, error) {
	source, found, err := readContentMedia(ctx, svc, asset.ID, contentMediaLimit(asset))
	if err == nil && !found {
		return nil, contentstorage.ErrNotFound
	}
	return source, err
}

func loadCachedContentCover(ctx context.Context, svc *tracking.Service, cacheSeed string, render func() ([]byte, error)) ([]byte, error) {
	if svc.CoverObjects == nil && (os.Getenv("CONTENT_MEDIA_STORAGE") == "cos" || os.Getenv("CONTENT_DOCUMENT_PREVIEW_STAGE_LOCAL") == "true") {
		return nil, contentstorage.ErrUnavailable
	}
	sum := sha256.Sum256([]byte(cacheSeed))
	key := contentCoverCacheKey(cacheSeed)
	data, err := readCachedContentCover(ctx, svc, key)
	if !errors.Is(err, contentstorage.ErrNotFound) {
		return data, err
	}
	// Requests for the same image share a slot and recheck the cache after
	// waiting. Parallel publishers on other hosts are covered by COS conditional writes.
	slot := contentCoverRenderSlots[int(sum[0])%len(contentCoverRenderSlots)]
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	data, err = readCachedContentCover(ctx, svc, key)
	if !errors.Is(err, contentstorage.ErrNotFound) {
		return data, err
	}
	data, err = render()
	if err != nil {
		return nil, err
	}
	if svc.CoverObjects != nil {
		err = svc.CoverObjects.Put(ctx, svc.Config.Tenant, key, data, "image/jpeg")
	} else {
		err = storeContentMedia(ctx, svc, key, data, "image/jpeg")
	}
	return data, err
}

func readCachedContentCover(ctx context.Context, svc *tracking.Service, key string) ([]byte, error) {
	if svc.CoverObjects != nil {
		data, mime, err := svc.CoverObjects.Get(ctx, svc.Config.Tenant, key, maxContentCoverBytes)
		if err == nil && mime != "image/jpeg" {
			return nil, contentstorage.ErrIntegrity
		}
		return data, err
	}
	data, found, err := readContentMedia(ctx, svc, key, maxContentCoverBytes)
	if err == nil && !found {
		return nil, contentstorage.ErrNotFound
	}
	return data, err
}
