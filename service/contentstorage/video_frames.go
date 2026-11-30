package contentstorage

import (
	"context"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
)

const (
	videoCoverLongEdge = 960
	videoFrameMaxBytes = 768 << 10
)

type VideoFrameSource struct {
	DurationMS int64
	Portrait   bool
}

func (s *COSStore) VideoFrameSource(ctx context.Context, tenant, assetID string) (VideoFrameSource, error) {
	var source VideoFrameSource
	key, err := s.ObjectKey(tenant, assetID)
	if err != nil {
		return source, err
	}
	result, response, err := s.client.CI.GetMediaInfo(ctx, key, nil)
	if err != nil {
		if responseStatus(response) == http.StatusNotFound {
			return source, ErrNotFound
		}
		return source, sanitizedCallError(ctx, "read video metadata")
	}
	if result == nil || result.MediaInfo == nil || len(result.MediaInfo.Stream.Video) == 0 {
		return source, ErrIntegrity
	}
	video := result.MediaInfo.Stream.Video[0]
	// The video stream can end before the audio/overall container duration.
	source.DurationMS = parseVideoDurationMS(video.Duration)
	if source.DurationMS == 0 {
		source.DurationMS = parseVideoDurationMS(result.MediaInfo.Format.Duration)
	}
	width, _ := strconv.Atoi(video.Width)
	height, _ := strconv.Atoi(video.Height)
	if source.DurationMS == 0 || width <= 0 || height <= 0 {
		return source, ErrIntegrity
	}
	rotation, _ := strconv.Atoi(strings.TrimSpace(video.Rotation))
	if rotation%180 != 0 {
		width, height = height, width
	}
	source.Portrait = height > width
	return source, nil
}

func parseVideoDurationMS(value string) int64 {
	seconds, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	// Keep milliseconds representable before multiplying them to sample points.
	if err != nil || !(seconds > 0 && seconds < float64(math.MaxInt64/int64(time.Second))) {
		return 0
	}
	return int64(math.Ceil(seconds * 1000))
}

func (s *COSStore) VideoFrameJPEG(ctx context.Context, tenant, assetID string, timeMS int64, portrait bool) ([]byte, error) {
	key, err := s.ObjectKey(tenant, assetID)
	if err != nil {
		return nil, err
	}
	// Specify only the long edge so CI keeps the source aspect ratio.
	options := cos.GetSnapshotOptions{Time: float32(float64(timeMS) / 1000), Format: "jpg", Rotate: "auto", Mode: "exactframe"}
	if portrait {
		options.Height = videoCoverLongEdge
	} else {
		options.Width = videoCoverLongEdge
	}
	response, err := s.client.CI.GetSnapshot(ctx, key, &options)
	if err != nil {
		if responseStatus(response) == http.StatusNotFound {
			return nil, ErrNotFound
		}
		return nil, sanitizedCallError(ctx, "capture video frame")
	}
	defer closeResponse(response)
	if responseStatus(response) != http.StatusOK || response.Body == nil {
		return nil, ErrIntegrity
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, videoFrameMaxBytes+1))
	if err != nil {
		return nil, sanitizedCallError(ctx, "read video frame")
	}
	if len(data) == 0 || len(data) > videoFrameMaxBytes {
		return nil, ErrIntegrity
	}
	return data, nil
}
