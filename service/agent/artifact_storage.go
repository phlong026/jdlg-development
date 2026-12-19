package agent

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
	"service/model"
)

type ArtifactStorage interface {
	Get(context.Context, string, int64) ([]byte, error)
	PreviewURL(context.Context, string) (string, error)
}

// Agent output objects have their own namespace. Reuse configuration validation
// and SDK credentials without broadening A02's strict attachment key boundary.
type COSArtifactStorage struct{ base *COSAttachmentStorage }

func NewCOSArtifactStorage(client *cos.Client, cfg *config.Config) *COSArtifactStorage {
	return &COSArtifactStorage{base: NewCOSAttachmentStorage(client, cfg)}
}

func (s *COSArtifactStorage) Get(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	if s == nil || !s.base.Ready() || !model.IsAgentArtifactObjectKey(key) || maxBytes <= 0 || maxBytes > model.AgentArtifactMaxImageBytes {
		return nil, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	response, err := s.base.client.Object.Get(ctx, key, nil)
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

// Document thumbnails share the short-lived signer with image previews.
// PDF bytes remain accessible only through the authorized download endpoint.
func isDocumentCoverKey(key string) bool {
	return strings.HasSuffix(key, ".png") && model.IsAgentDocumentObjectKey(key)
}

func (s *COSArtifactStorage) PreviewURL(ctx context.Context, key string) (string, error) {
	if s == nil || !s.base.Ready() || (!model.IsAgentArtifactObjectKey(key) && !isDocumentCoverKey(key)) {
		return "", ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	u, err := s.base.client.Object.GetPresignedURL2(ctx, http.MethodGet, key, 5*time.Minute, nil, true)
	if err != nil {
		return "", ErrUnavailable
	}
	return u.String(), nil
}
