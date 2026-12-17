package route

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/contentstorage"
	"service/tracking"
)

// The pilot is deliberately local and small. Nothing reads historical media
// from COS or spends money on a new remote rendition. A full directory makes
// subsequent uploads use the original; the worker never deletes an old file.
const fastStartPilotFiles = 16

var fastStartVideoJobs = make(chan struct{}, 1)

type fastStartVideoRepresentation struct {
	path string
	info os.FileInfo
}

func fastStartVideoDirectory() (dir, tool string) {
	if os.Getenv("CONTENT_VIDEO_FASTSTART_ENABLED") != "true" {
		return "", ""
	}
	dir, tool = os.Getenv("CONTENT_VIDEO_FASTSTART_DIR"), os.Getenv("CONTENT_VIDEO_FASTSTART_TOOL")
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || !contentstorage.FastStartToolAvailable(tool) {
		return "", ""
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", ""
	}
	canonicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil || canonicalDir != dir {
		return "", ""
	}
	if mediaRoot := os.Getenv("TRACKING_MEDIA_DIR"); mediaRoot != "" {
		media, err := filepath.Abs(mediaRoot)
		if err != nil {
			return "", ""
		}
		if resolved, err := filepath.EvalSymlinks(media); err == nil {
			media = resolved
		}
		contains := func(parent, child string) bool {
			rel, err := filepath.Rel(parent, child)
			return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
		}
		if contains(media, canonicalDir) || contains(canonicalDir, media) {
			return "", ""
		}
	}
	return dir, tool
}

func fastStartVideoPath(dir, tenant, asset string) string {
	key := sha256.Sum256([]byte("jdlg/mp4-faststart/v1\x00" + tenant + "\x00" + asset))
	return filepath.Join(dir, hex.EncodeToString(key[:])+".mp4")
}

func selectFastStartVideo(tenant, assetID string) *fastStartVideoRepresentation {
	dir, _ := fastStartVideoDirectory()
	if dir == "" || tenant == "" || !validStoredMediaID(assetID) {
		return nil
	}
	path := fastStartVideoPath(dir, tenant, assetID)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 ||
		info.Size() <= 0 || info.Size() > contentstorage.VideoFastStartMaxBytes {
		return nil
	}
	return &fastStartVideoRepresentation{path: path, info: info}
}

func prepareFastStartVideo(tenant string, asset tracking.Asset, original string, size int64, digest string) {
	dir, tool := fastStartVideoDirectory()
	if dir == "" || tenant == "" || !validStoredMediaID(asset.ID) || requireSharedVideo(asset) != nil ||
		size <= 0 || size > contentstorage.VideoFastStartMaxBytes || len(digest) != 64 {
		return
	}
	select {
	case fastStartVideoJobs <- struct{}{}:
	default:
		return // An optional rendition must not queue or delay uploads.
	}
	src, err := os.Open(original)
	if err != nil {
		<-fastStartVideoJobs
		return
	}
	// The descriptor remains usable if the upload handler unlinks its
	// temporary file while the background job starts. It is never writable.
	go func() {
		defer func() { <-fastStartVideoJobs }()
		defer src.Close()
		destination := fastStartVideoPath(dir, tenant, asset.ID)
		if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
			return
		}
		root, err := os.Open(dir)
		if err != nil {
			return
		}
		names, listErr := root.Readdirnames(fastStartPilotFiles)
		_ = root.Close()
		if (listErr != nil && !errors.Is(listErr, io.EOF)) || len(names) >= fastStartPilotFiles {
			return
		}
		stage, err := os.MkdirTemp(dir, ".faststart-")
		if err != nil {
			return
		}
		defer os.Remove(stage)
		candidate := filepath.Join(stage, "optimized.mp4")
		defer os.Remove(candidate)
		if err := contentstorage.GenerateVideoFastStart(context.Background(), tool, src, size, digest, candidate); err != nil {
			if !errors.Is(err, contentstorage.ErrVideoFastStartIneligible) {
				log.Printf("[content-media] fast-start fallback error_type=%T", err)
			}
			return
		}
		if err := os.Chmod(candidate, 0600); err != nil {
			return
		}
		if err := os.Link(candidate, destination); err != nil && !errors.Is(err, os.ErrExist) {
			log.Printf("[content-media] fast-start install fallback error_type=%T", err)
		}
	}()
}

// The caller must first authorize the original asset on each request. The
// representation is pinned at ticket issuance; if lost, never mix two files
// in one playback stream. A freshly issued ticket can return to the original.
func serveFastStartVideo(c *gin.Context, svc *tracking.Service, pinned *fastStartVideoRepresentation, assetID string) {
	fail := func() {
		c.Header("Cache-Control", "private, no-store")
		trackingResponse(c, nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "播放副本暂不可用，请重新打开"})
	}
	if os.Getenv("CONTENT_MEDIA_STORAGE") == "cos" {
		if _, ok := svc.MediaObjects.(contentMediaStreamer); !ok {
			fail()
			return
		}
	}
	trusted := trackingTrustedProxyPrefixes(os.Getenv("TRACKING_TRUSTED_PROXY_CIDRS"))
	if !contentMediaReadLimiter.allow(trackingRateKey(c.Request.RemoteAddr, c.GetHeader("X-Forwarded-For"), trusted)) {
		c.Header("Retry-After", "1")
		c.Status(http.StatusTooManyRequests)
		return
	}
	select {
	case contentMediaReadSlots <- struct{}{}:
		defer func() { <-contentMediaReadSlots }()
	default:
		c.Header("Retry-After", "1")
		c.Status(http.StatusTooManyRequests)
		return
	}
	matches := func(info os.FileInfo) bool {
		return info != nil && info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 &&
			os.SameFile(info, pinned.info) && info.Size() == pinned.info.Size() && info.ModTime().Equal(pinned.info.ModTime())
	}
	current, err := os.Lstat(pinned.path)
	if err != nil || !matches(current) {
		fail()
		return
	}
	fd, err := os.Open(pinned.path)
	if err != nil {
		fail()
		return
	}
	defer fd.Close()
	fresh, err := fd.Stat()
	if err != nil || !matches(fresh) {
		fail()
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Accept-Ranges", "bytes")
	// Retain the original COS single-range envelope on a derivative, never
	// issuing a multipart amplification from a valid short playback ticket.
	if c.Request.Method == http.MethodGet && strings.Contains(c.GetHeader("Range"), ",") {
		c.Header("Content-Range", "bytes */"+strconv.FormatInt(fresh.Size(), 10))
		c.Status(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	controller := http.NewResponseController(c.Writer)
	deadline := 30 * time.Second
	if err := controller.SetWriteDeadline(time.Now().Add(deadline)); err != nil {
		fail()
		return
	}
	c.Header("Content-Type", "video/mp4")
	writer := &fastStartIdleResponseWriter{
		ResponseWriter: c.Writer,
		idle:           &contentMediaIdleWriter{writer: c.Writer, controller: controller, idle: deadline},
	}
	http.ServeContent(writer, c.Request, assetID, pinned.info.ModTime(), fd)
	if !writer.failed && controller.Flush() == nil {
		_ = controller.SetWriteDeadline(time.Time{})
	}
}

// Hide any ReaderFrom fast path so each downstream write keeps the same idle
// deadline semantics as the original privately streamed media.
type fastStartIdleResponseWriter struct {
	http.ResponseWriter
	idle   *contentMediaIdleWriter
	failed bool
}

func (w *fastStartIdleResponseWriter) Write(data []byte) (int, error) {
	written, err := w.idle.Write(data)
	w.failed = w.failed || err != nil || written != len(data)
	return written, err
}
