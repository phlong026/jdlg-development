package route

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"image/color"
	"image/jpeg"
	"log"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"service/contentstorage"
	"service/tracking"
)

const videoCoverMinCandidates = 3

type workbenchVideoCoverFrame struct {
	TimeMS      int64  `json:"time_ms"`
	JPEG        []byte `json:"jpeg_base64"`
	Recommended bool   `json:"recommended"`
}

func workbenchVideoFrameStore(svc *tracking.Service) *contentstorage.COSStore {
	if os.Getenv("CONTENT_MEDIA_STORAGE") != "cos" || os.Getenv("CONTENT_VIDEO_COVER_FRAMES_ENABLED") != "true" {
		return nil
	}
	store, _ := svc.MediaObjects.(*contentstorage.COSStore)
	return store
}

func registerWorkbenchVideoCoverFrames(writes *gin.RouterGroup, svc *tracking.Service, scope func(*gin.Context) tracking.Scope) {
	perAccount := newTrackingPeerLimiter(10000, 20, time.Now)
	// One batch requests up to five COS snapshots. Bound concurrent batches on this server.
	active := make(chan struct{}, 2)
	writes.POST("/media/:id/video-cover-frames", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		current := scope(c)
		id := c.Param("id")
		if !current.Manage || !validStoredMediaID(id) {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "视频不可访问"})
			return
		}
		store := workbenchVideoFrameStore(svc)
		if store == nil {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "视频选帧暂不可用"})
			return
		}
		var input struct {
			OwnerID string `json:"owner_id"`
			TimeMS  *int64 `json:"time_ms"`
		}
		if !trackingBindLimit(c, &input, 1024) {
			return
		}
		if strings.TrimSpace(input.OwnerID) == "" || input.TimeMS != nil && *input.TimeMS < 0 {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "内容归属或截帧时间无效"})
			return
		}
		current, err := workbenchQueryOwner(current, input.OwnerID)
		if err == nil {
			var asset tracking.Asset
			asset, err = svc.Media(c.Request.Context(), &current, id)
			if err == nil {
				err = requireSharedVideo(asset)
			}
		}
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		select {
		case active <- struct{}{}:
			defer func() { <-active }()
		default:
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusTooManyRequests, Message: "视频选帧繁忙，请稍后再试"})
			return
		}
		if !perAccount.allow(strconv.FormatInt(current.Actor, 10)) {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusTooManyRequests, Message: "选帧过于频繁，请稍后再试"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		source, err := store.VideoFrameSource(ctx, current.Tenant, id)
		if err != nil {
			log.Printf("[content-workbench] error operation=video_cover_metadata asset=%s error=%v", id, err)
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "无法读取视频信息，请重试或选择图片封面"})
			return
		}
		if input.TimeMS != nil && *input.TimeMS >= source.DurationMS {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "截帧时间超出视频范围"})
			return
		}
		frames := captureWorkbenchVideoCoverFrames(ctx, store, current.Tenant, id, source, input.TimeMS)
		if len(frames) == 0 && input.TimeMS != nil {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "视频选帧暂不可用，请重试或选择图片封面"})
			return
		}
		trackingResponse(c, gin.H{"duration_ms": source.DurationMS, "frames": frames}, nil)
	})
}

func captureWorkbenchVideoCoverFrames(ctx context.Context, store *contentstorage.COSStore, tenant, id string, source contentstorage.VideoFrameSource, selected *int64) []workbenchVideoCoverFrame {
	times := make([]int64, 0, 5)
	minimum := videoCoverMinCandidates
	if selected != nil {
		times = append(times, *selected)
		minimum = 1
	} else {
		// Keep samples away from the first and last frames, where fades are common.
		for _, percent := range [...]int64{10, 30, 50, 70, 90} {
			times = append(times, source.DurationMS*percent/100)
		}
		times = slices.Compact(times)
	}

	type result struct {
		frame workbenchVideoCoverFrame
		score float64
		err   error
	}
	results := make([]result, len(times))
	var group sync.WaitGroup
	for index, timestamp := range times {
		group.Go(func() {
			data, err := store.VideoFrameJPEG(ctx, tenant, id, timestamp, source.Portrait)
			var score float64
			if err == nil {
				score, err = videoCoverFrameScore(data)
			}
			results[index] = result{frame: workbenchVideoCoverFrame{TimeMS: timestamp, JPEG: data}, score: score, err: err}
		})
	}
	group.Wait()

	frames := make([]workbenchVideoCoverFrame, 0, len(times))
	duplicates := make([]workbenchVideoCoverFrame, 0, len(times))
	seen := make(map[[32]byte]bool, len(times))
	bestScore := math.Inf(-1)
	bestIndex := 0
	var lastError error
	for _, captured := range results {
		if captured.err != nil {
			lastError = captured.err
			continue
		}
		digest := sha256.Sum256(captured.frame.JPEG)
		if seen[digest] {
			duplicates = append(duplicates, captured.frame)
			continue
		}
		seen[digest] = true
		if captured.score > bestScore {
			bestScore, bestIndex = captured.score, len(frames)
		}
		frames = append(frames, captured.frame)
	}
	if lastError != nil {
		log.Printf("[content-workbench] warn operation=video_cover_capture asset=%s succeeded=%d attempted=%d error=%v",
			id, len(frames)+len(duplicates), len(times), lastError)
	}
	if len(frames)+len(duplicates) < minimum {
		// Keep the duration available so auto-candidate failure can fall back to a manual timestamp.
		return []workbenchVideoCoverFrame{}
	}
	frames[bestIndex].Recommended = true
	// A static scene still offers three different timestamps.
	if len(frames) < minimum {
		frames = append(frames, duplicates[:minimum-len(frames)]...)
		slices.SortFunc(frames, func(a, b workbenchVideoCoverFrame) int {
			return cmp.Compare(a.TimeMS, b.TimeMS)
		})
	}
	return frames
}

func videoCoverFrameScore(data []byte) (float64, error) {
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 ||
		max(config.Width, config.Height) > 1920 || config.Width*config.Height > 2_000_000 {
		return 0, contentstorage.ErrIntegrity
	}
	picture, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, contentstorage.ErrIntegrity
	}
	// Sample local brightness changes so a smooth exposure gradient does not
	// score as highly as visible detail at the same exposure.
	grayAt := func(x, y int) float64 {
		return float64(color.GrayModel.Convert(picture.At(x, y)).(color.Gray).Y)
	}
	var total, squares, detail, count float64
	for y := 0; y < config.Height; y += max(1, config.Height/32) {
		for x := 0; x < config.Width; x += max(1, config.Width/32) {
			gray := grayAt(x, y)
			right := grayAt(min(x+1, config.Width-1), y)
			below := grayAt(x, min(y+1, config.Height-1))
			brightness := (2*gray + right + below) / 4
			total += brightness
			squares += brightness * brightness
			detail += (math.Abs(gray-right) + math.Abs(gray-below)) / 2
			count++
		}
	}
	mean := total / count
	contrast := math.Sqrt(max(0, squares/count-mean*mean))
	return 1.5*detail/count + 0.35*contrast - math.Abs(mean-127.5), nil
}
