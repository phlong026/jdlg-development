package route

import (
	"context"
	"errors"
	"log"

	"service/contentstorage"
	"service/tracking"
)

var (
	// A cold miss can download an MP4 and run FFmpeg. Keep it out of the
	// still-image render slots and avoid holding a read slot while waiting.
	videoShareFrameSlot    = make(chan struct{}, 1)
	errVideoShareFrameBusy = errors.New("video share frame generation busy")
)

func legacyShareCoverVideo(content tracking.Content) (tracking.Asset, bool) {
	if content.Status != "published" || content.ReadOnly || len(content.Media) != 1 {
		return tracking.Asset{}, false
	}
	asset := content.Media[0]
	return asset, storedShareCoverAsset(asset) && requireSharedVideo(asset) == nil
}

func loadLegacyVideoShareCover(ctx context.Context, svc *tracking.Service, content tracking.Content, key string, render func([]byte) ([]byte, error)) ([]byte, error) {
	video, ok := legacyShareCoverVideo(content)
	store := workbenchVideoFrameStore(svc)
	if !ok || store == nil {
		return nil, contentstorage.ErrNotFound
	}
	if svc.CoverObjects == nil {
		return nil, contentstorage.ErrUnavailable
	}
	if data, err := readCachedContentCover(ctx, svc, contentCoverCacheKey(key)); !errors.Is(err, contentstorage.ErrNotFound) {
		return data, err
	}
	frame, err := loadPersistedVideoCoverFrame(ctx, svc, video)
	if err != nil {
		return nil, err
	}
	return loadCachedContentCover(ctx, svc, key, func() ([]byte, error) {
		return render(frame)
	})
}

func loadPersistedVideoCoverFrame(ctx context.Context, svc *tracking.Service, video tracking.Asset) ([]byte, error) {
	store := workbenchVideoFrameStore(svc)
	if store == nil || svc.CoverObjects == nil {
		return nil, contentstorage.ErrUnavailable
	}
	// Media objects are immutable. Keying the frame by media ID lets draft,
	// published list, and share renditions reuse one extraction.
	return loadCachedVideoShareFrame(ctx, svc, persistedVideoCoverFrameKey(svc, video), func() ([]byte, error) {
		return loadLegacyVideoShareFrame(ctx, store, svc.Config.Tenant, video.ID)
	})
}

func persistedVideoCoverFrameKey(svc *tracking.Service, video tracking.Asset) string {
	return contentCoverCacheKey("content-video-frame-v2\x00" + svc.Config.Tenant + "\x00" + video.ID)
}

func loadCachedVideoShareFrame(ctx context.Context, svc *tracking.Service, key string, capture func() ([]byte, error)) ([]byte, error) {
	if frame, err := readCachedContentCover(ctx, svc, key); !errors.Is(err, contentstorage.ErrNotFound) {
		return frame, err
	}
	select {
	case videoShareFrameSlot <- struct{}{}:
		defer func() { <-videoShareFrameSlot }()
	default:
		return nil, errVideoShareFrameBusy
	}
	// The previous holder may have written this version after the first read.
	if frame, err := readCachedContentCover(ctx, svc, key); !errors.Is(err, contentstorage.ErrNotFound) {
		return frame, err
	}
	frame, err := capture()
	if err != nil {
		return nil, err
	}
	return frame, svc.CoverObjects.Put(ctx, svc.Config.Tenant, key, frame, "image/jpeg")
}

// Warm only the already-authorized immutable media finalized by its uploader.
// Do not block its receipt, request player MP4 bytes, or write a new attachment.
func prewarmUploadedVideoReaderPoster(svc *tracking.Service, video tracking.Asset) {
	if svc == nil || svc.CoverObjects == nil || !storedShareCoverAsset(video) || requireSharedVideo(video) != nil {
		return
	}
	store := workbenchVideoFrameStore(svc)
	if store == nil {
		return
	}
	key := readerPreviewKey(svc, readerPosterSpec, video.ID)
	if !startDeferredContentCover(key, func(ctx context.Context) {
		err := prepareUploadedVideoReaderPoster(ctx, svc, video, func() ([]byte, error) {
			// This proactive path never downloads an original on a failed COS
			// snapshot; the existing, explicit manual editor path is unchanged.
			return captureCloudVideoShareFrame(ctx, store, svc.Config.Tenant, video.ID)
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("[content-media] warn asset=%s operation=upload_reader_poster error_type=%T", video.ID, err)
		}
	}) {
		log.Print("[content-media] warn operation=upload_reader_poster_queue_full")
	}
}

func prepareUploadedVideoReaderPoster(ctx context.Context, svc *tracking.Service, video tracking.Asset, capture func() ([]byte, error)) error {
	if svc == nil || svc.CoverObjects == nil || !storedShareCoverAsset(video) || requireSharedVideo(video) != nil || capture == nil {
		return contentstorage.ErrNotFound
	}
	frame, err := loadCachedVideoShareFrame(ctx, svc, persistedVideoCoverFrameKey(svc, video), capture)
	if err != nil {
		return err
	}
	_, err = getReaderPreview(ctx, svc, video, readerPosterSpec, func(context.Context) ([]byte, error) {
		return frame, nil
	}, nil)
	return err
}

func captureCloudVideoShareFrame(ctx context.Context, store *contentstorage.COSStore, tenant, id string) ([]byte, error) {
	ciCtx, cancel := context.WithTimeout(ctx, videoCoverCIBudget)
	defer cancel()
	source, err := store.VideoFrameSource(ciCtx, tenant, id)
	if err != nil {
		return nil, err
	}
	return captureLegacyVideoShareFrame(source.DurationMS, func(timeMS int64) ([]byte, error) {
		return store.VideoFrameJPEG(ciCtx, tenant, id, timeMS, source.Portrait)
	})
}

func loadLegacyVideoShareFrame(ctx context.Context, store *contentstorage.COSStore, tenant, id string) ([]byte, error) {
	if frame, err := captureCloudVideoShareFrame(ctx, store, tenant, id); err == nil {
		return frame, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	local, err := openLocalWorkbenchVideoCover(ctx, store, tenant, id)
	if err != nil {
		return nil, err
	}
	defer local.close()
	return captureLegacyVideoShareFrame(local.source.DurationMS, func(timeMS int64) ([]byte, error) {
		return local.frame(ctx, timeMS)
	})
}

func captureLegacyVideoShareFrame(durationMS int64, capture func(int64) ([]byte, error)) ([]byte, error) {
	start := min(1000, durationMS/2)
	frame, err := capture(start)
	if err != nil {
		return nil, err
	}
	score, err := videoCoverFrameScore(frame)
	if err != nil {
		return nil, errContentShareCoverDecode
	}
	// Near-uniform black or white often means the video is still fading in.
	later := min(3000, durationMS*3/4)
	if score < -120 && later > start {
		next, err := capture(later)
		if err == nil {
			if nextScore, err := videoCoverFrameScore(next); err == nil && nextScore > score {
				return next, nil
			}
		}
	}
	return frame, nil
}
