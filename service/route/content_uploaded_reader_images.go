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
			if _, err := getReaderPreview(ctx, svc, asset, spec, source, reuseSource); err != nil &&
				!errors.Is(err, context.Canceled) && !errors.Is(err, contentstorage.ErrNotFound) {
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

// Only the already-authorized project/content media handler may call this.
// Legacy images and stores without a derivative retain their old rendering path.
func readUploadedProjectImage(caller context.Context, svc *tracking.Service, asset tracking.Asset, variant string) (projectNoteImageBytes, bool) {
	if svc == nil || svc.CoverObjects == nil || !eligibleUploadedImage(asset) {
		return projectNoteImageBytes{}, false
	}
	spec := readerImageSpec
	if variant == "thumb" {
		spec = uploadedProjectThumbSpec
	}
	ctx, cancel := context.WithTimeout(caller, 350*time.Millisecond)
	defer cancel()
	result, err := readReaderPreviewCache(ctx, svc, readerPreviewKey(svc, spec, asset.ID), spec)
	return result, err == nil
}
