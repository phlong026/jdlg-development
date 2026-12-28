package agent

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
)

// COSAttachmentStorage uses the existing SDK/client but always writes private
// objects. It deliberately does not use the application's public CDN domain.
type COSAttachmentStorage struct {
	client     *cos.Client
	configured bool
	prefix     string
}

var attachmentPrefixPattern = regexp.MustCompile(`^([A-Za-z0-9_-]+/)*[A-Za-z0-9_-]*$`)

func NewCOSAttachmentStorage(client *cos.Client, cfg *config.Config) *COSAttachmentStorage {
	s := &COSAttachmentStorage{client: client}
	if cfg != nil && client != nil && client.BaseURL != nil && client.BaseURL.BucketURL != nil {
		s.prefix = strings.Trim(cfg.COS.Prefix, "/")
		u := client.BaseURL.BucketURL
		s.configured = u.Scheme == "https" && u.Hostname() == cfg.COS.Bucket+".cos."+cfg.COS.Region+".myqcloud.com" &&
			cfg.COS.Bucket != "" && cfg.COS.Region != "" && cfg.COS.SecretID != "" && cfg.COS.SecretKey != "" && attachmentPrefixPattern.MatchString(s.prefix) && len(s.prefix) <= 400
	}
	return s
}

func (s *COSAttachmentStorage) Ready() bool { return s != nil && s.client != nil && s.configured }

// Resolve the configured prefix once, before reservation. All later operations
// use the persisted full key verbatim, including after a prefix configuration change.
func (s *COSAttachmentStorage) ObjectKey(relative string) (string, error) {
	if !s.Ready() || !strings.HasPrefix(relative, "agent/attachments/") || !attachmentKeyPattern.MatchString(relative) {
		return "", ErrUnavailable
	}
	key := relative
	if s.prefix != "" {
		key = s.prefix + "/" + relative
	}
	if len(key) > 512 {
		return "", ErrUnavailable
	}
	return key, nil
}

func (s *COSAttachmentStorage) Put(ctx context.Context, key, contentType string, data []byte) error {
	if !s.Ready() || !attachmentKeyPattern.MatchString(key) || len(data) == 0 || len(data) > attachmentPDFLimit {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	disposition := "inline"
	if !strings.HasPrefix(contentType, "image/") {
		disposition = "attachment"
	}
	_, err := s.client.Object.Put(ctx, key, bytes.NewReader(data), &cos.ObjectPutOptions{
		ACLHeaderOptions: &cos.ACLHeaderOptions{XCosACL: "private"},
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{
			ContentType:        contentType,
			ContentLength:      int64(len(data)),
			ContentDisposition: mime.FormatMediaType(disposition, map[string]string{"filename": path.Base(key)}),
			CacheControl:       "private, no-store",
		},
	})
	if err != nil {
		return ErrUnavailable
	}
	return nil
}

func (s *COSAttachmentStorage) Get(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	if !s.Ready() || !attachmentKeyPattern.MatchString(key) || maxBytes <= 0 || maxBytes > attachmentPDFLimit {
		return nil, ErrUnavailable
	}
	return s.readPrivateObject(ctx, key, maxBytes)
}

// Callers validate the object namespace and size ceiling before reading.
func (s *COSAttachmentStorage) readPrivateObject(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	response, err := s.client.Object.Get(ctx, key, nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, ErrUnavailable
	}
	return data, nil
}

func (s *COSAttachmentStorage) Delete(ctx context.Context, key string) error {
	if !s.Ready() || !attachmentKeyPattern.MatchString(key) {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := s.client.Object.Delete(ctx, key)
	if err != nil && !cos.IsNotFoundError(err) {
		return ErrUnavailable
	}
	return nil
}

func (s *COSAttachmentStorage) PreviewURL(ctx context.Context, key string) (string, error) {
	if !s.Ready() || !attachmentKeyPattern.MatchString(key) {
		return "", ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// GetPresignedURL2 also preserves the SDK client's temporary credential
	// session token, unlike manually signing with a second set of credentials.
	u, err := s.client.Object.GetPresignedURL2(ctx, http.MethodGet, key, 5*time.Minute, nil, true)
	if err != nil {
		return "", ErrUnavailable
	}
	return u.String(), nil
}
