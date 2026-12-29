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
	version, err := strconv.Atoi(c.DefaultQuery("version", "0"))
	if err != nil || version < 0 {
		c.Status(http.StatusBadRequest)
		return
	}
	content, err := readWorkbenchPreviewContent(ctx, svc, scope, id, version)
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	key := workbenchPreviewCoverSeed(scope, content, version)
	etag := `"` + contentCoverCacheKey(key) + `"`
	if c.Query("defer") == "1" {
		data, cacheErr := readCachedContentCover(ctx, svc, contentCoverCacheKey(key))
		switch {
		case cacheErr == nil:
			serveWorkbenchPreviewData(c, etag, data)
		case errors.Is(cacheErr, contentstorage.ErrNotFound) && workbenchPreviewCoverAvailable(svc, content):
			startDeferredContentCover(contentCoverCacheKey(key), func(jobCtx context.Context) {
				if _, buildErr := loadWorkbenchContentPreviewCover(jobCtx, svc, content, key); buildErr != nil && !errors.Is(buildErr, contentstorage.ErrNotFound) {
					log.Printf("[content-workbench] error operation=deferred_preview_cover content=%s version=%d error_type=%T", content.ID, content.Version, buildErr)
				}
			})
			c.Header("Cache-Control", "no-store")
			c.Header("Retry-After", "1")
			c.Status(http.StatusAccepted)
		case errors.Is(cacheErr, contentstorage.ErrNotFound):
			c.Status(http.StatusNotFound)
		default:
			c.Status(http.StatusServiceUnavailable)
		}
		return
	}
	if strings.TrimPrefix(c.GetHeader("If-None-Match"), "W/") == etag {
		c.Header("Cache-Control", "private, no-cache")
		c.Header("ETag", etag)
		c.Status(http.StatusNotModified)
		return
	}
	data, err := loadWorkbenchContentPreviewCover(ctx, svc, content, key)
	if err == nil {
		serveWorkbenchPreviewData(c, etag, data)
		return
	}
	serveWorkbenchPreviewCoverError(c, content.Revision, err)
}

func serveWorkbenchPreviewCoverError(c *gin.Context, revision int, err error) {
	switch {
	case errors.Is(err, contentstorage.ErrNotFound):
		c.Status(http.StatusNotFound)
	case errors.Is(err, errContentShareCoverDecode):
		c.Status(http.StatusUnprocessableEntity)
	case errors.Is(err, errVideoShareFrameBusy):
		c.Header("Retry-After", "1")
		c.Status(http.StatusTooManyRequests)
	default:
		log.Printf("[content-workbench] error operation=preview_cover revision=%d error_type=%T", revision, err)
		c.Status(http.StatusServiceUnavailable)
	}
}

func readWorkbenchPreviewContent(ctx context.Context, svc *tracking.Service, scope tracking.Scope, id string, version int) (tracking.Content, error) {
	if version > 0 {
		return svc.ReadManagedContent(ctx, scope, id, version)
	}
	out, err := svc.WorkbenchContents(ctx, scope, tracking.Filter{Content: id})
	if err != nil {
		return tracking.Content{}, err
	}
	items := out.Items.([]tracking.Content)
	if len(items) != 1 || items[0].ID != id || items[0].Status != "draft" || items[0].ReadOnly {
		return tracking.Content{}, &tracking.Error{Status: http.StatusNotFound, Message: "草稿封面不可访问"}
	}
	return items[0], nil
}

func workbenchPreviewCoverSeed(scope tracking.Scope, content tracking.Content, requestedVersion int) string {
	if requestedVersion > 0 {
		return strings.Join([]string{"published-preview", workbenchCoverCacheVersion, scope.Tenant, content.Owner, content.ID, strconv.Itoa(content.Version)}, "\x00")
	}
	return strings.Join([]string{"draft-preview", workbenchCoverCacheVersion, scope.Tenant, content.Owner, content.ID, strconv.Itoa(content.Revision)}, "\x00")
}

func serveWorkbenchPreviewData(c *gin.Context, etag string, data []byte) {
	c.Header("Cache-Control", "private, no-cache")
	c.Header("ETag", etag)
	c.Header("X-Content-Type-Options", "nosniff")
	if strings.TrimPrefix(c.GetHeader("If-None-Match"), "W/") == etag {
		c.Status(http.StatusNotModified)
		return
	}
	c.Data(http.StatusOK, "image/jpeg", data)
}

func workbenchPreviewCoverAvailable(svc *tracking.Service, content tracking.Content) bool {
	if len(shareCoverSources(content)) > 0 {
		return true
	}
	_, ok := workbenchPreviewVideo(content)
	return ok && workbenchVideoFrameStore(svc) != nil && svc.CoverObjects != nil
}

func workbenchPreviewVideo(content tracking.Content) (tracking.Asset, bool) {
	for _, asset := range content.Media {
		if storedShareCoverAsset(asset) && requireSharedVideo(asset) == nil {
			return asset, true
		}
	}
	return tracking.Asset{}, false
}

func loadWorkbenchContentPreviewCover(ctx context.Context, svc *tracking.Service, content tracking.Content, key string) ([]byte, error) {
	last := contentstorage.ErrNotFound
	if images := shareCoverSources(content); len(images) > 0 {
		data, err := loadContentImageCover(ctx, svc, images, key, function.BuildWorkbenchCover)
		if !errors.Is(err, contentstorage.ErrNotFound) && !errors.Is(err, errContentShareCoverDecode) {
			return data, err
		}
		last = err
	}
	asset, ok := workbenchPreviewVideo(content)
	if !ok {
		return nil, last
	}
	frame, err := loadPersistedVideoCoverFrame(ctx, svc, asset)
	if err != nil {
		return nil, err
	}
	return loadCachedContentCover(ctx, svc, key, func() ([]byte, error) {
		return function.BuildWorkbenchCover(frame)
	})
}

func prewarmWorkbenchPreviewCover(svc *tracking.Service, scope tracking.Scope, content tracking.Content) {
	// Only prepare documents that have passed the save checks. An abandoned
	// upload must not start a conversion. An overloaded queue falls back to Page.
	if id := content.DocumentOriginalID(); id != "" && svc.DocumentPreview != nil {
		reader, asset := svc.DocumentPreview, content.Media[0]
		key := contentCoverCacheKey("document-preview-first-v1\x00" + scope.Tenant + "\x00" + id)
		startDeferredContentCover(key, func(ctx context.Context) {
			if _, _, err := reader.Page(ctx, asset, 1); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("[document-preview] warn operation=warm_first_page error_type=%T", err)
			}
		})
		return
	}
	if images := shareCoverSources(content); len(images) > 0 {
		// Workbench cards request the canonical media cover. Warming that key on
		// every cover selection also handles already-existing and imported media.
		prewarmUploadedWorkbenchCover(svc, images[0])
		return
	}
	if !workbenchPreviewCoverAvailable(svc, content) {
		return
	}
	key := workbenchPreviewCoverSeed(scope, content, 0)
	startDeferredContentCover(contentCoverCacheKey(key), func(ctx context.Context) {
		if _, err := loadWorkbenchContentPreviewCover(ctx, svc, content, key); err != nil && !errors.Is(err, contentstorage.ErrNotFound) {
			log.Printf("[content-workbench] error operation=warm_draft_preview content=%s revision=%d error_type=%T", content.ID, content.Revision, err)
		}
	})
}
