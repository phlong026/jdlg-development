package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"service/contentstorage"
)

const (
	localVideoCoverMaxDimension  = 4096
	localVideoCoverMaxPixels     = localVideoCoverMaxDimension * localVideoCoverMaxDimension
	localVideoCoverMaxAllocBytes = 128 << 20
	localVideoCoverJPEGMaxBytes  = 768 << 10
)

type localWorkbenchVideoCover struct {
	source     contentstorage.VideoFrameSource
	path       string
	ffmpeg     string
	lastSeekMS int64
}

func openLocalWorkbenchVideoCover(ctx context.Context, store *contentstorage.COSStore, tenant, id string) (*localWorkbenchVideoCover, error) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return nil, errors.New("local video probe unavailable")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, errors.New("local video decoder unavailable")
	}
	stream, err := store.Open(ctx, tenant, id, "")
	if err != nil {
		return nil, err
	}
	defer stream.Body.Close()
	if stream.Status != http.StatusOK || stream.MIME != "video/mp4" || stream.Size <= 0 || stream.Size > projectNoteVideoMaxBytes {
		return nil, errors.New("local video source type or size unsupported")
	}
	file, err := os.CreateTemp("", "workbench-video-cover-*.mp4")
	if err != nil {
		return nil, errors.New("local video staging unavailable")
	}
	local := &localWorkbenchVideoCover{path: file.Name(), ffmpeg: ffmpeg}
	ready := false
	defer func() {
		if !ready {
			local.close()
		}
	}()
	n, copyErr := io.Copy(file, io.LimitReader(stream.Body, projectNoteVideoMaxBytes+1))
	if closeErr := file.Close(); copyErr != nil || closeErr != nil || n != stream.Size {
		return nil, errors.New("local video source read failed")
	}
	if err := local.probe(ctx, ffprobe); err != nil {
		return nil, err
	}
	ready = true
	return local, nil
}

func (local *localWorkbenchVideoCover) close() {
	if err := os.Remove(local.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Print("[content-workbench] warn operation=video_cover_local_cleanup")
	}
}

// Force the MOV/MP4 parser and forbid external tracks. Only our private,
// seekable input file and the subprocess output pipe are available to FFmpeg.
func localVideoCoverInputFlags() []string {
	return []string{"-v", "error", "-max_alloc", strconv.Itoa(localVideoCoverMaxAllocBytes),
		"-threads", "1", "-max_pixels", strconv.Itoa(localVideoCoverMaxPixels),
		"-protocol_whitelist", "file,pipe", "-f", "mov", "-enable_drefs", "0", "-use_absolute_path", "0"}
}

func (local *localWorkbenchVideoCover) probe(ctx context.Context, ffprobe string) error {
	args := append(localVideoCoverInputFlags(), "-select_streams", "V:0",
		"-show_entries", "format=duration:stream=duration,width,height,avg_frame_rate", "-of", "json", "-i", local.path)
	output, err := runLocalVideoCoverCommand(ctx, ffprobe, 16<<10, args...)
	if err != nil {
		return errors.New("local video metadata unavailable")
	}
	var result struct {
		Format  struct{ Duration string } `json:"format"`
		Streams []struct {
			Duration      string
			Width, Height int
			FrameRate     string `json:"avg_frame_rate"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(output, &result); err != nil || len(result.Streams) != 1 {
		return contentstorage.ErrIntegrity
	}
	video := result.Streams[0]
	if video.Width < 1 || video.Height < 1 || max(video.Width, video.Height) > localVideoCoverMaxDimension {
		return errors.New("local video resolution unsupported")
	}
	for _, duration := range []string{video.Duration, result.Format.Duration} {
		seconds, err := strconv.ParseFloat(duration, 64)
		if err == nil && seconds > 0 && seconds < float64(math.MaxInt64/int64(time.Second)) {
			local.source.DurationMS = int64(math.Ceil(seconds * 1000))
			local.lastSeekMS = local.source.DurationMS - 1
			// MP4 duration includes the last frame's display time. Seeking to
			// its final milliseconds can otherwise advance beyond all frame PTS.
			frames, period, _ := strings.Cut(video.FrameRate, "/")
			numerator, numErr := strconv.ParseInt(frames, 10, 64)
			denominator, denErr := strconv.ParseInt(period, 10, 64)
			if numErr == nil && denErr == nil && numerator > 0 && denominator > 0 {
				lastFrameSpan := min(float64(local.source.DurationMS), 1000*float64(denominator)/float64(numerator))
				local.lastSeekMS = local.source.DurationMS - int64(math.Ceil(lastFrameSpan))
			}
			return nil
		}
	}
	return contentstorage.ErrIntegrity
}

func (local *localWorkbenchVideoCover) frame(ctx context.Context, timeMS int64) ([]byte, error) {
	seekMS := min(timeMS, local.lastSeekMS)
	args := append(localVideoCoverInputFlags(), "-nostdin", "-ss", strconv.FormatFloat(float64(seekMS)/1000, 'f', 3, 64),
		"-i", local.path, "-map", "0:V:0", "-an", "-sn", "-dn", "-filter_threads", "1",
		"-vf", "scale='min(960,iw)':'min(960,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2",
		"-frames:v", "1", "-c:v", "mjpeg", "-pix_fmt", "yuvj420p", "-threads", "1", "-q:v", "4", "-f", "image2pipe", "pipe:1")
	frame, err := runLocalVideoCoverCommand(ctx, local.ffmpeg, localVideoCoverJPEGMaxBytes, args...)
	if err != nil || len(frame) == 0 {
		return nil, errors.New("local video frame unavailable")
	}
	return frame, nil
}

type localVideoCoverOutput struct {
	buf bytes.Buffer
	max int
}

func (out *localVideoCoverOutput) Write(data []byte) (int, error) {
	if len(data) > out.max-out.buf.Len() {
		return 0, contentstorage.ErrIntegrity
	}
	return out.buf.Write(data)
}

func runLocalVideoCoverCommand(ctx context.Context, binary string, maxBytes int, args ...string) ([]byte, error) {
	out := &localVideoCoverOutput{max: maxBytes}
	command := exec.CommandContext(ctx, binary, args...)
	// COS and application credentials are unnecessary for local subprocesses.
	command.Env = []string{"LC_ALL=C"}
	command.Stdout = out
	command.WaitDelay = time.Second
	if err := command.Run(); err != nil {
		return nil, err
	}
	return out.buf.Bytes(), nil
}
