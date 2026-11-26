package component

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/png"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
	"service/model"
)

var agentDrawPrefix = regexp.MustCompile(`^(?:[A-Za-z0-9_-]+/)*[A-Za-z0-9_-]*$`)

type agentCOSImageStorage struct {
	client *cos.Client
	valid  bool
}

func newAgentCOSImageStorage(client *cos.Client, cfg *config.Config) *agentCOSImageStorage {
	s := &agentCOSImageStorage{client: client}
	if client != nil && cfg != nil && client.BaseURL != nil && client.BaseURL.BucketURL != nil {
		u := client.BaseURL.BucketURL
		s.valid = u.Scheme == "https" && cfg.COS.Bucket != "" && cfg.COS.Region != "" && u.Hostname() == cfg.COS.Bucket+".cos."+cfg.COS.Region+".myqcloud.com"
	}
	return s
}

func (s *agentCOSImageStorage) Put(ctx context.Context, key, contentType string, data []byte) error {
	if s == nil || !s.valid || len(data) == 0 || len(data) > AgentDrawMaxImageBytes || len(key) > 512 || strings.Contains(key, "..") {
		return &agentDrawError{code: "result_storage_failed", uncertain: true}
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	_, err := s.client.Object.Put(ctx, key, bytes.NewReader(data), &cos.ObjectPutOptions{
		ACLHeaderOptions:       &cos.ACLHeaderOptions{XCosACL: "private"},
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{ContentType: contentType, ContentLength: int64(len(data)), CacheControl: "private, no-store", ContentDisposition: mime.FormatMediaType("inline", map[string]string{"filename": path.Base(key)})},
	})
	if err != nil {
		return &agentDrawError{code: "result_storage_failed", uncertain: true}
	}
	return nil
}

// Inspect dimensions before full decoding so an untrusted compressed result
// cannot force an unbounded pixel allocation. Header MIME is not authoritative.
func validateAgentDrawImage(data []byte) (string, string, error) {
	if len(data) == 0 || len(data) > AgentDrawMaxImageBytes {
		return "", "", &agentDrawError{code: "result_image_invalid", uncertain: true}
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg" && format != "webp") || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > AgentDrawMaxPixels {
		return "", "", &agentDrawError{code: "result_image_invalid", uncertain: true}
	}
	contentType := "image/" + format
	if http.DetectContentType(data) != contentType {
		return "", "", &agentDrawError{code: "result_image_invalid", uncertain: true}
	}
	decoded, decodedFormat, err := image.Decode(bytes.NewReader(data))
	if err != nil || decodedFormat != format || decoded.Bounds().Dx() != cfg.Width || decoded.Bounds().Dy() != cfg.Height {
		return "", "", &agentDrawError{code: "result_image_invalid", uncertain: true}
	}
	ext := format
	if ext == "jpeg" {
		ext = "jpg"
	}
	return contentType, ext, nil
}

func agentStoredObject(key, contentType string, data []byte) AgentStoredObject {
	hash := sha256.Sum256(data)
	return AgentStoredObject{ObjectKey: key, Size: int64(len(data)), MIMEType: contentType, SHA256: hex.EncodeToString(hash[:])}
}

// Reject local storage configuration failures before paid dispatch. The actual
// object receives its random name only after an image has been produced.
func (p *RequestPool) agentOutputReady(task *AITaskContext) error {
	prefix := ""
	if p.cfg != nil {
		prefix = strings.Trim(p.cfg.COS.Prefix, "/")
	}
	if !agentDrawPrefix.MatchString(prefix) || task == nil || task.UserID <= 0 {
		return &agentDrawError{code: "result_storage_unavailable"}
	}
	key := path.Join(prefix, "agent/results", strconv.FormatInt(task.UserID, 10), task.TaskNo, strings.Repeat("0", 32), "raw.png")
	probe := AgentStoredObject{ObjectKey: key, Size: 1, MIMEType: "image/png", SHA256: strings.Repeat("0", 64)}
	if model.ValidateAgentStoredObject(probe, task.UserID, task.TaskNo, "raw") != nil || p.AgentStorage == nil && !newAgentCOSImageStorage(p.cosClient, p.cfg).valid {
		return &agentDrawError{code: "result_storage_unavailable"}
	}
	return nil
}

func (p *RequestPool) agentStoreImage(ctx context.Context, task *AITaskContext, index int, data []byte) (AgentStoredImage, error) {
	stored := AgentStoredImage{Index: index}
	mimeType, ext, err := validateAgentDrawImage(data)
	if err != nil {
		return stored, err
	}
	prefix := ""
	if p.cfg != nil {
		prefix = strings.Trim(p.cfg.COS.Prefix, "/")
	}
	if !agentDrawPrefix.MatchString(prefix) || len(prefix) > 380 || task == nil || task.UserID <= 0 || task.agentTask == nil || task.TaskNo != model.AgentDrawTaskNo(task.agentTask.ExecutionID) {
		return stored, &agentDrawError{code: "result_storage_failed", uncertain: true}
	}
	folder := path.Join(prefix, "agent/results", strconv.FormatInt(task.UserID, 10), task.TaskNo, strings.ReplaceAll(uuid.NewString(), "-", ""))
	storage := p.AgentStorage
	if storage == nil {
		storage = newAgentCOSImageStorage(p.cosClient, p.cfg)
	}
	stored.Raw = agentStoredObject(path.Join(folder, "raw."+ext), mimeType, data)
	if model.ValidateAgentStoredObject(stored.Raw, task.UserID, task.TaskNo, "raw") != nil {
		return AgentStoredImage{Index: index}, &agentDrawError{code: "result_storage_failed", uncertain: true}
	}
	if err := storage.Put(ctx, stored.Raw.ObjectKey, mimeType, data); err != nil {
		return stored, &agentDrawError{code: "result_storage_failed", uncertain: true}
	}
	watermark := p.AgentWatermark
	if watermark == nil {
		watermark = func(data []byte) ([]byte, error) { return AddWatermark(data, "") }
	}
	watermarkInput := data
	if mimeType == "image/webp" {
		decoded, _, decodeErr := image.Decode(bytes.NewReader(data))
		encoded := &agentDrawImageBuffer{}
		if decodeErr != nil || png.Encode(encoded, decoded) != nil {
			return stored, &agentDrawError{code: "result_watermark_failed", uncertain: true}
		}
		watermarkInput = encoded.Bytes()
	}
	previewData, err := watermark(watermarkInput)
	if err != nil {
		return stored, &agentDrawError{code: "result_watermark_failed", uncertain: true}
	}
	previewMIME, previewExt, err := validateAgentDrawImage(previewData)
	if err != nil {
		return stored, &agentDrawError{code: "result_watermark_failed", uncertain: true}
	}
	preview := agentStoredObject(path.Join(folder, "preview."+previewExt), previewMIME, previewData)
	if err := storage.Put(ctx, preview.ObjectKey, preview.MIMEType, previewData); err != nil {
		return stored, &agentDrawError{code: "result_storage_failed", uncertain: true}
	}
	stored.Preview = &preview
	// A thumbnail is optional; never substitute the private raw original when
	// post-processing fails. The verified watermarked preview remains usable.
	thumbnailData, err := buildListThumbnail(previewData, aiTaskListThumbWidth, 74)
	if err == nil && len(thumbnailData) <= AgentDrawMaxImageBytes {
		thumbnail := agentStoredObject(path.Join(folder, "thumbnail.jpg"), "image/jpeg", thumbnailData)
		if storage.Put(ctx, thumbnail.ObjectKey, thumbnail.MIMEType, thumbnailData) == nil {
			stored.Thumbnail = &thumbnail
		}
	}
	return stored, nil
}

type agentDrawImageBuffer struct{ bytes.Buffer }

func (b *agentDrawImageBuffer) Write(data []byte) (int, error) {
	if len(data) > AgentDrawMaxImageBytes-b.Len() {
		return 0, &agentDrawError{code: "result_image_invalid", uncertain: true}
	}
	return b.Buffer.Write(data)
}
