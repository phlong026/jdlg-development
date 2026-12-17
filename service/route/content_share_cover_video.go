package route

import (
	"context"
	"errors"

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

func loadLegacyVideoShareFrame(ctx context.Context, store *contentstorage.COSStore, tenant, id string) ([]byte, error) {
	ciCtx, cancelCI := context.WithTimeout(ctx, videoCoverCIBudget)
	source, err := store.VideoFrameSource(ciCtx, tenant, id)
	if err == nil {
		var frame []byte
		frame, err = captureLegacyVideoShareFrame(source.DurationMS, func(timeMS int64) ([]byte, error) {
			return store.VideoFrameJPEG(ciCtx, tenant, id, timeMS, source.Portrait)
		})
		if err == nil {
			cancelCI()
			return frame, nil
		}
	}
	cancelCI()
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
