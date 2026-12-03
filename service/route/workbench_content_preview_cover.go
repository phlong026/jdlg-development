package route

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/contentstorage"
	"service/function"
	"service/tracking"
)

func serveWorkbenchDraftCover(c *gin.Context, svc *tracking.Service, scope tracking.Scope) {
	c.Header("Cache-Control", "private, no-store")
	if !workbenchEnabled() {
		c.Status(http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	id := c.Param("id")
	// Read the current owner's catalog before serving cached images or a 304.
	out, err := svc.WorkbenchContents(ctx, scope, tracking.Filter{Content: id})
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	items := out.Items.([]tracking.Content)
	if len(items) != 1 || items[0].ID != id || items[0].Status != "draft" || items[0].ReadOnly {
		c.Status(http.StatusNotFound)
		return
	}
	draft := items[0]
	key := strings.Join([]string{"draft-preview", workbenchCoverCacheVersion, scope.Tenant, draft.Owner, id, strconv.Itoa(draft.Revision)}, "\x00")
	etag := `"` + contentCoverCacheKey(key) + `"`
	if strings.TrimPrefix(c.GetHeader("If-None-Match"), "W/") == etag {
		c.Header("Cache-Control", "private, no-cache")
		c.Header("ETag", etag)
		c.Status(http.StatusNotModified)
		return
	}
	data, err := loadWorkbenchDraftCover(ctx, svc, draft, key)
	switch {
	case err == nil:
		c.Header("Cache-Control", "private, no-cache")
		c.Header("ETag", etag)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "image/jpeg", data)
	case errors.Is(err, contentstorage.ErrNotFound):
		c.Status(http.StatusNotFound)
	case errors.Is(err, errContentShareCoverDecode):
		c.Status(http.StatusUnprocessableEntity)
	case errors.Is(err, errVideoShareFrameBusy):
		c.Header("Retry-After", "1")
		c.Status(http.StatusTooManyRequests)
	default:
		log.Printf("[content-workbench] error operation=draft_preview_cover revision=%d error_type=%T", draft.Revision, err)
		c.Status(http.StatusServiceUnavailable)
	}
}

func loadWorkbenchDraftCover(ctx context.Context, svc *tracking.Service, draft tracking.Content, key string) ([]byte, error) {
	last := contentstorage.ErrNotFound
	if images := shareCoverSources(draft); len(images) > 0 {
		data, err := loadContentImageCover(ctx, svc, images, key, function.BuildWorkbenchCover)
		if !errors.Is(err, contentstorage.ErrNotFound) && !errors.Is(err, errContentShareCoverDecode) {
			return data, err
		}
		last = err
	}
	for _, asset := range draft.Media {
		if !storedShareCoverAsset(asset) || requireSharedVideo(asset) != nil {
			continue
		}
		store := workbenchVideoFrameStore(svc)
		if store == nil || svc.CoverObjects == nil {
			return nil, contentstorage.ErrUnavailable
		}
		// Only one list rendition is needed. Cache that JPEG without registering new media.
		return loadCachedVideoShareFrame(ctx, svc, contentCoverCacheKey(key), func() ([]byte, error) {
			frame, err := loadLegacyVideoShareFrame(ctx, store, svc.Config.Tenant, asset.ID)
			if err != nil {
				return nil, err
			}
			return function.BuildWorkbenchCover(frame)
		})
	}
	return nil, last
}
