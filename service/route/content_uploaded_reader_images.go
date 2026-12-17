package route

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"service/contentstorage"
	"service/tracking"
)

// Keep this list thumbnail separate from the full-ratio reader image and the
// square cover selected in the design workbench.
var uploadedProjectThumbSpec = readerPreviewSpec{"project-upload-thumb-v1", 384, 320, 96 << 10}

const (
	uploadedImageLookupBudget = 120 * time.Millisecond
	uploadedImageMissBackoff  = 2 * time.Second
	uploadedImageHintLifetime = 2 * time.Hour
	uploadedImageHintLimit    = 2048
)

type uploadedImageHint struct {
	expires, retryAt time.Time
}

var uploadedImageHints = struct {
	sync.Mutex
	items map[string]uploadedImageHint
}{items: make(map[string]uploadedImageHint)}

func rememberUploadedImageHint(key string, now time.Time) {
	uploadedImageHints.Lock()
	defer uploadedImageHints.Unlock()
	if _, exists := uploadedImageHints.items[key]; !exists && len(uploadedImageHints.items) >= uploadedImageHintLimit {
		for previous := range uploadedImageHints.items {
			delete(uploadedImageHints.items, previous)
			break
		}
	}
	uploadedImageHints.items[key] = uploadedImageHint{expires: now.Add(uploadedImageHintLifetime)}
}

func mayProbeUploadedImageHint(key string, now time.Time) bool {
	uploadedImageHints.Lock()
	defer uploadedImageHints.Unlock()
	hint := uploadedImageHints.items[key]
	if !hint.expires.After(now) {
		delete(uploadedImageHints.items, key)
		return false
	}
	return !now.Before(hint.retryAt)
}

func delayUploadedImageHint(key string, now time.Time) {
	uploadedImageHints.Lock()
	defer uploadedImageHints.Unlock()
	if hint, exists := uploadedImageHints.items[key]; exists {
		hint.retryAt = now.Add(uploadedImageMissBackoff)
		uploadedImageHints.items[key] = hint
	}
}

func eligibleUploadedImage(asset tracking.Asset) bool {
	return validStoredMediaID(asset.ID) && asset.Kind == "image" &&
		(asset.MIME == "image/jpeg" || asset.MIME == "image/png" || asset.MIME == "image/webp") &&
		asset.Width > 0 && asset.Height > 0 && int64(asset.Width)*int64(asset.Height) <= 24_000_000
}

// Use after the original bytes and their authorized metadata have finalized.
// Waiting jobs retain only immutable metadata, not the uploaded image bytes.
// The result indicates eligibility, not queue admission or rendition readiness.
func enqueueUploadedReaderImage(svc *tracking.Service, asset tracking.Asset, projectThumb, workbenchCover bool) bool {
	if svc == nil || svc.CoverObjects == nil || svc.MediaObjects == nil || !eligibleUploadedImage(asset) {
		return false
	}
	key := readerPreviewKey(svc, readerImageSpec, asset.ID)
	startDeferredContentCover(key, func(ctx context.Context) {
		var once sync.Once
		var original []byte
		var readErr error
		read := func(ctx context.Context, s *tracking.Service, a tracking.Asset) ([]byte, error) {
			once.Do(func() { original, readErr = readContentCoverSource(ctx, s, a) })
			return original, readErr
		}
		source := func(ctx context.Context) ([]byte, error) { return read(ctx, svc, asset) }
		reuseSource := func(data []byte) { once.Do(func() { original = data }) }
		prepare := func(spec readerPreviewSpec) {
			if _, err := getReaderPreview(ctx, svc, asset, spec, source, reuseSource); err == nil {
				// A process hint is not ready-state: the private PUT may still
				// be in flight. Other processes use the legacy authorized path.
				if projectThumb {
					rememberUploadedImageHint(readerPreviewKey(svc, spec, asset.ID), time.Now())
				}
			} else if !errors.Is(err, context.Canceled) && !errors.Is(err, contentstorage.ErrNotFound) {
				log.Printf("[content-media] warn operation=uploaded_reader_image variant=%s error_type=%T", spec.id, err)
			}
		}
		prepare(readerImageSpec)
		if projectThumb {
			prepare(uploadedProjectThumbSpec)
		}
		if workbenchCover {
			if _, err := loadWorkbenchCoverFrom(ctx, svc, asset, read); err != nil &&
				!errors.Is(err, context.Canceled) && !errors.Is(err, contentstorage.ErrNotFound) {
				log.Printf("[content-media] warn operation=uploaded_workbench_cover error_type=%T", err)
			}
		}
	})
	return true
}

func hintedUploadedProjectImageSpec(svc *tracking.Service, asset tracking.Asset, variant string) (readerPreviewSpec, bool) {
	if svc == nil || svc.CoverObjects == nil || !eligibleUploadedImage(asset) {
		return readerPreviewSpec{}, false
	}
	spec := readerImageSpec
	if variant == "thumb" {
		spec = uploadedProjectThumbSpec
	}
	return spec, mayProbeUploadedImageHint(readerPreviewKey(svc, spec, asset.ID), time.Now())
}

// Only the already-authorized project/content media handler may call this.
// Legacy images and stores without a derivative retain their old rendering path.
func readUploadedProjectImage(caller context.Context, svc *tracking.Service, asset tracking.Asset, variant string) (projectNoteImageBytes, bool) {
	spec, ok := hintedUploadedProjectImageSpec(svc, asset, variant)
	if !ok {
		return projectNoteImageBytes{}, false
	}
	key := readerPreviewKey(svc, spec, asset.ID)
	ctx, cancel := context.WithTimeout(caller, uploadedImageLookupBudget)
	defer cancel()
	result, err := readReaderPreviewCache(ctx, svc, key, spec)
	if err != nil {
		delayUploadedImageHint(key, time.Now())
	}
	return result, err == nil
}
