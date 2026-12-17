package route

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/image/draw"
	"service/tracking"
)

type projectNoteImageBytes struct {
	data []byte
	mime string
}

var projectNoteImageSlots = make(chan struct{}, 2)
var projectNoteImageCache = struct {
	sync.Mutex
	items map[string]projectNoteImageBytes
	bytes int
}{items: make(map[string]projectNoteImageBytes)}

// The caller has already authorized the media ID against the exact draft, published content,
// project or shared version. Renditions must never become a separate authorization path.
func serveProjectNoteMedia(c *gin.Context, svc *tracking.Service, asset tracking.Asset) {
	variant := c.Query("variant")
	size := map[string]int{"thumb": 384, "preview": 1280}[variant]
	canResize := asset.MIME == "image/jpeg" || asset.MIME == "image/png" || asset.MIME == "image/webp"
	if variant == "thumb" && (asset.Kind != "image" || !canResize && asset.MIME != "image/gif") {
		c.Status(http.StatusNotFound)
		return
	}
	if size == 0 || asset.Kind != "image" || variant != "thumb" && !canResize || c.Request.Method != http.MethodGet ||
		variant != "thumb" && c.GetHeader("Range") != "" {
		serveContentMediaBytes(c, svc, asset)
		return
	}
	withinPreviewDimensions := variant == "preview" && asset.Width > 0 && asset.Height > 0 && asset.Width <= size && asset.Height <= size
	if withinPreviewDimensions {
		// Pixel count alone is not byte size. Prefer a recent prepared
		// derivative, but keep the historical fast path for unmarked assets.
		if _, known := hintedUploadedProjectImageSpec(svc, asset, variant); !known {
			serveContentMediaBytes(c, svc, asset)
			return
		}
	}
	trusted := trackingTrustedProxyPrefixes(os.Getenv("TRACKING_TRUSTED_PROXY_CIDRS"))
	if !contentMediaReadLimiter.allow(trackingRateKey(c.Request.RemoteAddr, c.GetHeader("X-Forwarded-For"), trusted)) {
		c.Header("Retry-After", "1")
		c.Status(http.StatusTooManyRequests)
		return
	}
	key := svc.Config.Tenant + "/" + asset.ID + "/" + c.Query("variant")
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'")
	projectNoteImageCache.Lock()
	cached, found := projectNoteImageCache.items[key]
	projectNoteImageCache.Unlock()
	if found {
		c.Data(http.StatusOK, cached.mime, cached.data)
		return
	}
	if prepared, ok := readUploadedProjectImage(c.Request.Context(), svc, asset, variant); ok {
		c.Data(http.StatusOK, prepared.mime, prepared.data)
		return
	}
	if withinPreviewDimensions {
		serveContentMediaBytes(c, svc, asset)
		return
	}
	timer := time.NewTimer(time.Second)
	select {
	case projectNoteImageSlots <- struct{}{}:
		timer.Stop()
		defer func() { <-projectNoteImageSlots }()
	case <-c.Request.Context().Done():
		timer.Stop()
		return
	case <-timer.C:
		c.Header("Retry-After", "1")
		trackingResponse(c, nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "图片预览排队中，请稍后重试"})
		return
	}
	// Recheck after taking a slot so queued requests can reuse the first rendition.
	projectNoteImageCache.Lock()
	cached, found = projectNoteImageCache.items[key]
	projectNoteImageCache.Unlock()
	if found {
		c.Data(http.StatusOK, cached.mime, cached.data)
		return
	}
	original, found, err := readContentMedia(c.Request.Context(), svc, asset.ID, projectNoteImageMaxBytes)
	if err != nil {
		log.Printf("[project-note-media] variant read failure asset=%s error_type=%T", asset.ID, err)
		c.Status(http.StatusServiceUnavailable)
		return
	}
	if !found {
		c.Status(http.StatusNotFound)
		return
	}
	data, mime := renderProjectNoteImage(original, size)
	if variant == "thumb" && len(data) == 0 {
		// Small originals can serve as their own thumbnail only after checking
		// their actual dimensions and byte size, never relying on metadata.
		cfg, _, err := image.DecodeConfig(bytes.NewReader(original))
		if err != nil || cfg.Width < 1 || cfg.Height < 1 || max(cfg.Width, cfg.Height) > size || len(original) > 96<<10 {
			c.Status(http.StatusUnprocessableEntity)
			return
		}
	}
	if len(data) == 0 || variant != "thumb" && len(data) >= len(original) {
		c.Data(http.StatusOK, asset.MIME, original)
		return
	}
	const cacheLimit = 16 << 20
	projectNoteImageCache.Lock()
	if _, exists := projectNoteImageCache.items[key]; !exists && len(data) <= cacheLimit {
		if projectNoteImageCache.bytes+len(data) > cacheLimit {
			clear(projectNoteImageCache.items)
			projectNoteImageCache.bytes = 0
		}
		projectNoteImageCache.items[key] = projectNoteImageBytes{data, mime}
		projectNoteImageCache.bytes += len(data)
	}
	projectNoteImageCache.Unlock()
	c.Data(http.StatusOK, mime, data)
}

func renderProjectNoteImage(original []byte, size int) ([]byte, string) {
	config, format, err := image.DecodeConfig(bytes.NewReader(original))
	// Check before decoding so a highly compressed oversized image cannot allocate unbounded memory.
	if err != nil || config.Width < 1 || config.Height < 1 || int64(config.Width)*int64(config.Height) > 24000000 ||
		(format != "jpeg" && format != "png" && format != "webp" && format != "gif") {
		return nil, ""
	}
	src, _, err := image.Decode(bytes.NewReader(original))
	if err != nil {
		return nil, ""
	}
	if format == "jpeg" {
		if orientation := projectNoteJPEGOrientation(original); orientation >= 2 && orientation <= 8 {
			src = orientedProjectNoteImage{src, orientation}
		}
	}
	width, height := src.Bounds().Dx(), src.Bounds().Dy()
	if max(width, height) <= size {
		if size != 384 || (len(original) <= 96<<10 && format != "gif") {
			return nil, ""
		}
		size = max(width, height)
	}
	largest := max(width, height)
	dst := image.NewRGBA(image.Rect(0, 0, max(1, width*size/largest), max(1, height*size/largest)))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	var out bytes.Buffer
	if (format == "png" || format == "webp") && (size != 384 || !dst.Opaque()) {
		if err := png.Encode(&out, dst); err != nil {
			return nil, ""
		}
		return out.Bytes(), "image/png"
	}
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 84}); err != nil {
		return nil, ""
	}
	return out.Bytes(), "image/jpeg"
}

// The JPEG decoder leaves EXIF orientation to viewers. Bake it into the rendition.
func projectNoteJPEGOrientation(data []byte) uint16 {
	for index := 2; index+4 <= len(data) && data[index] == 0xff; {
		marker := data[index+1]
		if marker == 0xff {
			index++
			continue
		}
		if marker == 0xda || marker == 0xd9 {
			break
		}
		length := int(binary.BigEndian.Uint16(data[index+2:]))
		if length < 2 || length > len(data)-index-2 {
			break
		}
		segment := data[index+4 : index+2+length]
		if marker == 0xe1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			return projectNoteExifOrientation(segment[6:])
		}
		index += 2 + length
	}
	return 1
}

func projectNoteExifOrientation(data []byte) uint16 {
	if len(data) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(data[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	offset := int64(order.Uint32(data[4:8]))
	if order.Uint16(data[2:4]) != 42 || offset < 8 || offset > int64(len(data)-2) {
		return 1
	}
	entries := data[int(offset):]
	count := min(int(order.Uint16(entries)), (len(entries)-2)/12)
	for n := 0; n < count; n++ {
		entry := entries[2+n*12:]
		if order.Uint16(entry) == 0x0112 && order.Uint16(entry[2:]) == 3 && order.Uint32(entry[4:]) == 1 {
			return order.Uint16(entry[8:])
		}
	}
	return 1
}

type orientedProjectNoteImage struct {
	source image.Image
	value  uint16
}

func (im orientedProjectNoteImage) ColorModel() color.Model { return im.source.ColorModel() }

func (im orientedProjectNoteImage) Bounds() image.Rectangle {
	width, height := im.source.Bounds().Dx(), im.source.Bounds().Dy()
	if im.value >= 5 {
		width, height = height, width
	}
	return image.Rect(0, 0, width, height)
}

func (im orientedProjectNoteImage) At(x, y int) color.Color {
	bounds := im.source.Bounds()
	width, height := bounds.Dx()-1, bounds.Dy()-1
	switch im.value {
	case 2:
		x = width - x
	case 3:
		x, y = width-x, height-y
	case 4:
		y = height - y
	case 5:
		x, y = y, x
	case 6:
		x, y = y, height-x
	case 7:
		x, y = width-y, height-x
	case 8:
		x, y = width-y, x
	}
	return im.source.At(x+bounds.Min.X, y+bounds.Min.Y)
}
