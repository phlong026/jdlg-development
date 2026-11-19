package route

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"service/contentstorage"
	"service/function"
	"service/tracking"
)

const maxWorkbenchCoverBytes = 1 << 20

// A cold miss decodes a full source bitmap. Bound concurrent decodes across all
// owners independently of network concurrency for already rendered covers.
var workbenchCoverRenderSlots = [...]chan struct{}{make(chan struct{}, 1), make(chan struct{}, 1)}

func serveWorkbenchCover(c *gin.Context, svc *tracking.Service, scope tracking.Scope) {
	id := c.Param("id")
	if !validStoredMediaID(id) {
		c.Status(http.StatusNotFound)
		return
	}
	asset, err := svc.Media(c.Request.Context(), &scope, id)
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	if asset.ID != id || asset.Kind != "image" {
		c.Status(http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	data, err := loadWorkbenchCover(ctx, svc, asset)
	if err != nil {
		if errors.Is(err, contentstorage.ErrNotFound) {
			c.Status(http.StatusNotFound)
			return
		}
		log.Printf("[content-media] error operation=workbench_cover asset=%s error_type=%T", id, err)
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "image/jpeg", data)
}

func loadWorkbenchCover(ctx context.Context, svc *tracking.Service, asset tracking.Asset) ([]byte, error) {
	// Source media IDs are immutable. Version the rendition key so a future
	// crop/encoder change never serves a previous rendition from COS.
	if svc.CoverObjects == nil && (os.Getenv("CONTENT_MEDIA_STORAGE") == "cos" || os.Getenv("CONTENT_DOCUMENT_PREVIEW_STAGE_LOCAL") == "true") {
		return nil, contentstorage.ErrUnavailable
	}
	sum := sha256.Sum256([]byte("workbench-square-480-jpeg74-v1\x00" + svc.Config.Tenant + "\x00" + asset.ID))
	key := hex.EncodeToString(sum[:16])
	data, err := readWorkbenchCover(ctx, svc, key)
	if !errors.Is(err, contentstorage.ErrNotFound) {
		return data, err
	}
	// Requests for the same image share a slot and recheck the cache after
	// waiting. Parallel publishers on other hosts are covered by COS conditional writes.
	slot := workbenchCoverRenderSlots[int(sum[0])%len(workbenchCoverRenderSlots)]
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	data, err = readWorkbenchCover(ctx, svc, key)
	if !errors.Is(err, contentstorage.ErrNotFound) {
		return data, err
	}
	src, found, err := readContentMedia(ctx, svc, asset.ID, contentMediaLimit(asset))
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, contentstorage.ErrNotFound
	}
	data, err = function.BuildWorkbenchCover(src)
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

func readWorkbenchCover(ctx context.Context, svc *tracking.Service, key string) ([]byte, error) {
	if svc.CoverObjects != nil {
		data, mime, err := svc.CoverObjects.Get(ctx, svc.Config.Tenant, key, maxWorkbenchCoverBytes)
		if err == nil && mime != "image/jpeg" {
			return nil, contentstorage.ErrIntegrity
		}
		return data, err
	}
	data, found, err := readContentMedia(ctx, svc, key, maxWorkbenchCoverBytes)
	if err == nil && !found {
		return nil, contentstorage.ErrNotFound
	}
	return data, err
}
