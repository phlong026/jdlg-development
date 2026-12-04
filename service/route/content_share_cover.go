package route

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"service/contentstorage"
	"service/function"
	"service/tracking"
)

const (
	chatCoverFormat     = "chat-cover"
	timelineCoverFormat = "timeline-cover"
)

var (
	contentShareCoverReadLimiter = newTrackingPeerLimiter(10000, 120, time.Now)
	contentShareCoverReadSlots   = make(chan struct{}, 8)
	contentShareCoverPrewarmSlot = make(chan struct{}, 1)
	errContentShareCoverDecode   = errors.New("invalid share cover image")
)

func servePublicContentShareCover(c *gin.Context, svc *tracking.Service) {
	c.Header("Cache-Control", "no-store")
	id := c.Param("id")
	version, err := strconv.Atoi(c.Param("version"))
	if err != nil || version < 1 {
		c.Status(http.StatusBadRequest)
		return
	}
	format := c.Query("format")
	// Explicit styles make older backends reject the request
	// so the client can render the requested style locally.
	switch format {
	case "chat-full", "chat-soft":
		format = "chat"
	case "timeline-full", "timeline-soft":
		format = "timeline"
	case "chat", "timeline", chatCoverFormat, timelineCoverFormat:
	default:
		c.Status(http.StatusBadRequest)
		return
	}
	trusted := trackingTrustedProxyPrefixes(os.Getenv("TRACKING_TRUSTED_PROXY_CIDRS"))
	if !contentShareCoverReadLimiter.allow(trackingRateKey(c.Request.RemoteAddr, c.GetHeader("X-Forwarded-For"), trusted)) {
		c.Header("Retry-After", "1")
		c.Status(http.StatusTooManyRequests)
		return
	}
	select {
	case contentShareCoverReadSlots <- struct{}{}:
		defer func() { <-contentShareCoverReadSlots }()
	default:
		c.Header("Retry-After", "1")
		c.Status(http.StatusTooManyRequests)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	// Recheck public visibility before every cache access, including warm hits.
	content, err := svc.ReadContent(ctx, id, version)
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	if content.ID != id || content.Version != version || content.ReadOnly {
		c.Status(http.StatusNotFound)
		return
	}
	if c.Query("defer") == "1" {
		key := contentShareCoverSeed(svc, content, format)
		data, cacheErr := readCachedContentCover(ctx, svc, contentCoverCacheKey(key))
		switch {
		case cacheErr == nil:
			c.Header("X-Content-Type-Options", "nosniff")
			c.Data(http.StatusOK, "image/jpeg", data)
		case errors.Is(cacheErr, contentstorage.ErrNotFound) && contentShareCoverAvailable(svc, content):
			startDeferredContentCover(contentCoverCacheKey(key), func(jobCtx context.Context) {
				if _, buildErr := loadContentShareCover(jobCtx, svc, content, format); buildErr != nil && !errors.Is(buildErr, contentstorage.ErrNotFound) {
					log.Printf("[content-media] error operation=deferred_share_cover content=%s version=%d format=%s error_type=%T", id, version, format, buildErr)
				}
			})
			c.Header("Retry-After", "1")
			c.Status(http.StatusAccepted)
		case errors.Is(cacheErr, contentstorage.ErrNotFound):
			c.Status(http.StatusNotFound)
		default:
			c.Status(http.StatusServiceUnavailable)
		}
		return
	}
	data, err := loadContentShareCover(ctx, svc, content, format)
	switch {
	case err == nil:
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
		log.Printf("[content-media] error operation=share_cover content=%s version=%d error_type=%T", id, version, err)
		c.Status(http.StatusServiceUnavailable)
	}
}

// A version only references immutable uploads validated at draft save.
func storedShareCoverAsset(asset tracking.Asset) bool {
	return validStoredMediaID(asset.ID) && asset.URL == "/api/v1/miniprogram/tracking/media/"+asset.ID
}

func shareCoverSources(content tracking.Content) []tracking.Asset {
	sources := make([]tracking.Asset, 0, 2)
	valid := func(asset tracking.Asset) bool {
		return asset.Kind == "image" && storedShareCoverAsset(asset)
	}
	if content.Cover != nil && valid(*content.Cover) {
		sources = append(sources, *content.Cover)
	}
	for _, asset := range content.Media {
		if valid(asset) && (len(sources) == 0 || sources[0].ID != asset.ID) {
			sources = append(sources, asset)
			break
		}
	}
	return sources
}

func loadContentShareCover(ctx context.Context, svc *tracking.Service, content tracking.Content, format string) ([]byte, error) {
	sources := shareCoverSources(content)
	key := contentShareCoverSeed(svc, content, format)
	render := func(source []byte) ([]byte, error) {
		return function.BuildContentShareCover(source, format == "timeline")
	}
	switch format {
	case chatCoverFormat:
		render = function.BuildChatShareCover
	case timelineCoverFormat:
		render = function.BuildTimelineShareCover
	}
	if len(sources) == 0 {
		return loadLegacyVideoShareCover(ctx, svc, content, key, render)
	}
	return loadContentImageCover(ctx, svc, sources, key, render)
}

func contentShareCoverSeed(svc *tracking.Service, content tracking.Content, format string) string {
	cacheVersion := "content-share-600-jpeg82-soft-v3"
	if format == chatCoverFormat || format == timelineCoverFormat {
		cacheVersion = "content-share-600-jpeg82-cover-v1"
	}
	return cacheVersion + "\x00" + svc.Config.Tenant + "\x00" + content.ID + "\x00" + strconv.Itoa(content.Version) + "\x00" + format
}

func contentShareCoverAvailable(svc *tracking.Service, content tracking.Content) bool {
	if len(shareCoverSources(content)) > 0 {
		return true
	}
	_, ok := legacyShareCoverVideo(content)
	return ok && workbenchVideoFrameStore(svc) != nil && svc.CoverObjects != nil
}

func loadContentImageCover(ctx context.Context, svc *tracking.Service, sources []tracking.Asset, key string, render func([]byte) ([]byte, error)) ([]byte, error) {
	return loadCachedContentCover(ctx, svc, key, func() ([]byte, error) {
		var lastErr error
		for _, asset := range sources {
			source, err := readContentCoverSource(ctx, svc, asset)
			if errors.Is(err, contentstorage.ErrNotFound) {
				lastErr = err
				continue
			}
			if err != nil {
				return nil, err
			}
			data, err := render(source)
			if err == nil {
				return data, nil
			}
			lastErr = errContentShareCoverDecode
		}
		return nil, lastErr
	})
}

// Publish is already committed; warming the cache is opportunistic and cannot
// delay the response or grow an unbounded background queue.
func prewarmContentShareCovers(svc *tracking.Service, publication map[string]any) {
	content, ok := publication["content"].(tracking.Content)
	if !ok {
		return
	}
	if len(shareCoverSources(content)) == 0 {
		if _, hasVideo := legacyShareCoverVideo(content); !hasVideo || workbenchVideoFrameStore(svc) == nil {
			return
		}
	}
	select {
	case contentShareCoverPrewarmSlot <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-contentShareCoverPrewarmSlot }()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if sources := shareCoverSources(content); len(sources) > 0 {
			for _, asset := range sources {
				if _, err := loadWorkbenchCover(ctx, svc, asset); err == nil {
					break
				} else if !errors.Is(err, contentstorage.ErrNotFound) {
					log.Printf("[content-media] error operation=warm_list_cover content=%s version=%d asset=%s error_type=%T", content.ID, content.Version, asset.ID, err)
					break
				}
			}
		} else {
			key := workbenchPreviewCoverSeed(tracking.Scope{Tenant: svc.Config.Tenant}, content, content.Version)
			if _, err := loadWorkbenchContentPreviewCover(ctx, svc, content, key); err != nil && !errors.Is(err, contentstorage.ErrNotFound) {
				log.Printf("[content-media] error operation=warm_video_list_cover content=%s version=%d error_type=%T", content.ID, content.Version, err)
			}
		}
		for _, format := range []string{chatCoverFormat, timelineCoverFormat} {
			if _, err := loadContentShareCover(ctx, svc, content, format); err != nil && !errors.Is(err, contentstorage.ErrNotFound) {
				log.Printf("[content-media] error operation=warm_share_cover content=%s version=%d format=%s error_type=%T", content.ID, content.Version, format, err)
			}
		}
	}()
}
