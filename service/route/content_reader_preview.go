package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"log"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/image/draw"
	"service/contentstorage"
	"service/tracking"
)

const (
	readerImagePreviewSuffix = "/reader-preview"
	readerVideoPosterSuffix  = "/reader-poster"
	readerImagePreviewBytes  = 384 << 10
	readerVideoPosterBytes   = 144 << 10
	readerPreviewBudget      = 8 * time.Second
)

var (
	errReaderPreviewBusy        = errors.New("reader preview render busy")
	errReaderPreviewUnsupported = errors.New("reader preview could not meet byte and detail limits")
	readerPreviewJobs           = struct {
		sync.Mutex
		// At most two distinct jobs. The foreground request and post-publish
		// warmer for the same immutable asset share one original read/encode.
		items map[string]*readerPreviewJob
	}{items: make(map[string]*readerPreviewJob)}
)

type readerPreviewJob struct {
	result   projectNoteImageBytes
	original []byte
	err      error
	ready    chan struct{}
}

type readerPreviewSpec struct {
	id                        string
	edge, minEdge, bytesLimit int
}

var readerImageSpec = readerPreviewSpec{"reader-still-v1", 1280, 960, readerImagePreviewBytes}
var readerPosterSpec = readerPreviewSpec{"reader-poster-v1", 720, 540, readerVideoPosterBytes}

func readerImageEligible(asset tracking.Asset) bool {
	return asset.Kind == "image" && storedShareCoverAsset(asset) &&
		(asset.MIME == "image/jpeg" || asset.MIME == "image/png" || asset.MIME == "image/webp")
}

func readerPreviewSelection(content tracking.Content) (imageID, videoID string) {
	if content.Status != "published" || content.ReadOnly || !(content.RequiresLogin || tracking.ContentRequiresLogin(content)) ||
		content.Type == "document" || content.BodyFormat == "document_v1" {
		return "", ""
	}
	kind := content.Presentation
	if kind == "" {
		kind = tracking.ContentPresentation(content)
	}
	if kind == "video" {
		if content.Cover != nil && readerImageEligible(*content.Cover) {
			return content.Cover.ID, ""
		}
		// Old videos without a selected cover may reuse only an already
		// extracted private frame. This doesn't change to a share-card crop.
		if content.Cover == nil {
			if video, ok := legacyShareCoverVideo(content); ok {
				return "", video.ID
			}
		}
		return "", ""
	}
	if kind == "article" && content.BodyFormat == "article_v2" {
		var document tracking.ArticleDocument
		if json.Unmarshal([]byte(content.Body), &document) == nil {
			// Custom layouts decide visibility themselves. Never apply a
			// preview or hydration policy to a hidden/background asset here.
			if document.LayoutHTML != "" {
				return "", ""
			}
			for _, block := range document.Blocks {
				if block.Kind != "image" {
					continue
				}
				for _, asset := range content.Media {
					if asset.ID == block.MediaID && readerImageEligible(asset) {
						return asset.ID, ""
					}
				}
				break
			}
		}
	}
	for _, asset := range content.Media {
		if asset.Kind == "image" {
			if readerImageEligible(asset) {
				return asset.ID, ""
			}
			break // determine the actual first image; never skip to a different photo
		}
	}
	return "", ""
}

func readerPreviewKey(svc *tracking.Service, spec readerPreviewSpec, id string) string {
	return contentCoverCacheKey(spec.id + "\x00" + svc.Config.Tenant + "\x00" + id)
}

func readReaderPreviewCache(ctx context.Context, svc *tracking.Service, key string, spec readerPreviewSpec) (projectNoteImageBytes, error) {
	var data []byte
	var mime string
	var err error
	if svc.CoverObjects != nil {
		data, mime, err = svc.CoverObjects.Get(ctx, svc.Config.Tenant, key, int64(spec.bytesLimit))
	} else if svc.MediaObjects == nil && os.Getenv("CONTENT_MEDIA_STORAGE") != "cos" {
		var found bool
		data, found, err = readContentMedia(ctx, svc, key, int64(spec.bytesLimit))
		if err == nil && !found {
			err = contentstorage.ErrNotFound
		}
	} else {
		// Do not write a rendition into the original-media COS namespace
		// when the configured private cover store is down.
		return projectNoteImageBytes{}, contentstorage.ErrUnavailable
	}
	if err != nil {
		return projectNoteImageBytes{}, err
	}
	format, err := validatedReaderPreviewFormat(data, spec)
	if err != nil || mime != "" && mime != format {
		return projectNoteImageBytes{}, contentstorage.ErrIntegrity
	}
	return projectNoteImageBytes{data, format}, nil
}

func validatedReaderPreviewFormat(data []byte, spec readerPreviewSpec) (string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || max(cfg.Width, cfg.Height) > spec.edge || len(data) > spec.bytesLimit {
		return "", errReaderPreviewUnsupported
	}
	switch format {
	case "jpeg", "png":
		return "image/" + format, nil
	default:
		return "", errReaderPreviewUnsupported
	}
}

func persistReaderPreview(ctx context.Context, svc *tracking.Service, key string, result projectNoteImageBytes) error {
	if svc.CoverObjects != nil {
		return svc.CoverObjects.Put(ctx, svc.Config.Tenant, key, result.data, result.mime)
	}
	if svc.MediaObjects == nil && os.Getenv("CONTENT_MEDIA_STORAGE") != "cos" {
		return storeContentMedia(ctx, svc, key, result.data, result.mime)
	}
	return contentstorage.ErrUnavailable
}

func startReaderPreview(svc *tracking.Service, key string, spec readerPreviewSpec, source func(context.Context) ([]byte, error)) (*readerPreviewJob, error) {
	readerPreviewJobs.Lock()
	defer readerPreviewJobs.Unlock()
	if running := readerPreviewJobs.items[key]; running != nil {
		return running, nil
	}
	if len(readerPreviewJobs.items) >= 2 {
		return nil, errReaderPreviewBusy
	}
	job := &readerPreviewJob{ready: make(chan struct{})}
	readerPreviewJobs.items[key] = job
	go func() {
		defer func() {
			readerPreviewJobs.Lock()
			delete(readerPreviewJobs.items, key)
			readerPreviewJobs.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), readerPreviewBudget)
		defer cancel()
		job.result, job.err = readReaderPreviewCache(ctx, svc, key, spec)
		if !errors.Is(job.err, contentstorage.ErrNotFound) {
			close(job.ready)
			return
		}
		// Do not create a new pool of large image bitmaps. The project
		// image service and this quick preview share the existing decode cap.
		select {
		case projectNoteImageSlots <- struct{}{}:
		case <-ctx.Done():
			job.err = ctx.Err()
			close(job.ready)
			return
		}
		raw, readErr := source(ctx)
		job.err = readErr
		if job.err == nil {
			job.original = raw
			job.result, job.err = buildReaderPreview(raw, spec)
		}
		<-projectNoteImageSlots
		close(job.ready)
		// Returning the image never waits for a COS conditional PUT.
		if job.err == nil {
			if err := persistReaderPreview(ctx, svc, key, job.result); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("[content-media] warn operation=reader_preview_persist error_type=%T", err)
			}
		}
	}()
	return job, nil
}

func getReaderPreview(ctx context.Context, svc *tracking.Service, asset tracking.Asset, spec readerPreviewSpec, source func(context.Context) ([]byte, error), reuseSource func([]byte)) (projectNoteImageBytes, error) {
	key := readerPreviewKey(svc, spec, asset.ID)
	readerPreviewJobs.Lock()
	job := readerPreviewJobs.items[key]
	readerPreviewJobs.Unlock()
	if job == nil {
		// Cache hits do not use a render slot, even while two cold originals
		// are being prepared. The admitted worker rechecks an actual miss.
		out, err := readReaderPreviewCache(ctx, svc, key, spec)
		if !errors.Is(err, contentstorage.ErrNotFound) {
			return out, err
		}
		job, err = startReaderPreview(svc, key, spec, source)
		if err != nil {
			return projectNoteImageBytes{}, err
		}
	}
	select {
	case <-job.ready:
		// Only the trusted publisher's render function can borrow these
		// immutable original bytes; the media response always gets the derivative.
		if reuseSource != nil && len(job.original) > 0 {
			reuseSource(job.original)
		}
		return job.result, job.err
	case <-ctx.Done():
		return projectNoteImageBytes{}, ctx.Err()
	}
}

func buildReaderPreview(original []byte, spec readerPreviewSpec) (projectNoteImageBytes, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(original))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 24_000_000 ||
		(format != "jpeg" && format != "png" && format != "webp") {
		return projectNoteImageBytes{}, errReaderPreviewUnsupported
	}
	src, _, err := image.Decode(bytes.NewReader(original))
	if err != nil {
		return projectNoteImageBytes{}, errReaderPreviewUnsupported
	}
	if format == "jpeg" {
		if orientation := projectNoteJPEGOrientation(original); orientation >= 2 && orientation <= 8 {
			src = orientedProjectNoteImage{src, orientation}
		}
	}
	width, height := src.Bounds().Dx(), src.Bounds().Dy()
	longest := max(width, height)
	if format != "webp" && longest <= spec.edge && len(original) <= spec.bytesLimit {
		// Validated and small already; preserve transparency and detail exactly.
		return projectNoteImageBytes{original, "image/" + format}, nil
	}
	start, end := min(longest, spec.edge), min(longest, spec.minEdge)
	for _, edge := range []int{start, end} {
		dst := image.NewRGBA(image.Rect(0, 0, max(1, width*edge/longest), max(1, height*edge/longest)))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		opaque := dst.Opaque()
		var out bytes.Buffer
		if !opaque || format == "png" {
			if err := png.Encode(&out, dst); err == nil && out.Len() <= spec.bytesLimit {
				return projectNoteImageBytes{out.Bytes(), "image/png"}, nil
			}
		}
		if opaque {
			for _, quality := range []int{84, 80} {
				out.Reset()
				if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: quality}); err == nil && out.Len() <= spec.bytesLimit {
					return projectNoteImageBytes{out.Bytes(), "image/jpeg"}, nil
				}
			}
		}
		if edge == end {
			break
		}
	}
	// Never silently download the large original when working on weak networks.
	return projectNoteImageBytes{}, errReaderPreviewUnsupported
}

func serveSharedReaderPreview(c *gin.Context, svc *tracking.Service, asset tracking.Asset, spec readerPreviewSpec, source func(context.Context) ([]byte, error)) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'")
	trusted := trackingTrustedProxyPrefixes(os.Getenv("TRACKING_TRUSTED_PROXY_CIDRS"))
	if !contentMediaReadLimiter.allow(trackingRateKey(c.Request.RemoteAddr, c.GetHeader("X-Forwarded-For"), trusted)) {
		c.Header("Retry-After", "1")
		c.Status(http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), readerPreviewBudget)
	defer cancel()
	var out projectNoteImageBytes
	var err error
	prebuilt := spec.id == readerPosterSpec.id && c.Query("prebuilt") == "1"
	if prebuilt {
		// This first-paint client reads a prepared private JPEG only. A miss
		// keeps its play placeholder, not a cold visitor render or MP4 read.
		out, err = readReaderPreviewCache(ctx, svc, readerPreviewKey(svc, spec, asset.ID), spec)
	} else {
		out, err = getReaderPreview(ctx, svc, asset, spec, source, nil)
	}
	switch {
	case err == nil:
		c.Header("Content-Length", strconv.Itoa(len(out.data)))
		if c.Request.Method == http.MethodHead {
			c.Header("Content-Type", out.mime)
			c.Status(http.StatusOK)
			return
		}
		c.Data(http.StatusOK, out.mime, out.data)
	case errors.Is(err, contentstorage.ErrNotFound):
		if prebuilt {
			// The media route has already revalidated the signed actor and
			// this published asset. Do not conflate a cache miss with its
			// earlier 404 denial from an unavailable/withdrawn asset.
			c.Status(http.StatusNoContent)
		} else {
			c.Status(http.StatusNotFound)
		}
	case errors.Is(err, errReaderPreviewUnsupported):
		c.Status(http.StatusUnprocessableEntity)
	default:
		c.Header("Retry-After", "1")
		c.Status(http.StatusServiceUnavailable)
	}
}

func readerPosterSource(ctx context.Context, svc *tracking.Service, asset tracking.Asset) ([]byte, error) {
	// Pure cache read: no new CI request, FFmpeg run, or source MP4 read.
	return readCachedContentCover(ctx, svc, persistedVideoCoverFrameKey(svc, asset))
}
