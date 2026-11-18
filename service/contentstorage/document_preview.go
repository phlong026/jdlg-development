package contentstorage

import (
	"bytes"
	"context"
	"image/jpeg"
	"io"
	"mime"
	"net/http"
	"strconv"

	cos "github.com/tencentyun/cos-go-sdk-v5"
)

const (
	maxDocumentPreviewPageBytes = 20 << 20
	maxDocumentPreviewPages     = 5000
)

// RenderDocumentPage asks COS Data Processing to render one private document
// page. The returned bytes stay server-side so callers can apply their normal
// document authorization before serving a preview.
func (s *COSStore) RenderDocumentPage(ctx context.Context, tenant, assetID, sourceType string, page int) ([]byte, int, error) {
	key, err := s.ObjectKey(tenant, assetID)
	if err != nil {
		return nil, 0, err
	}
	if !supportedDocumentPreviewType(sourceType) || page < 1 || page > maxDocumentPreviewPages {
		return nil, 0, ErrInvalidInput
	}

	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	resp, callErr := s.client.CI.DocPreview(callCtx, key, &cos.DocPreviewOptions{
		SrcType: sourceType,
		Page:    page,
		DstType: "jpg",
	})
	if callErr != nil {
		status := responseStatus(resp)
		closeResponse(resp)
		if status == http.StatusNotFound {
			return nil, 0, ErrNotFound
		}
		return nil, 0, sanitizedCallError(ctx, "render document preview")
	}
	if resp == nil || resp.Response == nil || resp.StatusCode != http.StatusOK || resp.Body == nil {
		closeResponse(resp)
		return nil, 0, ErrUnavailable
	}
	defer closeResponse(resp)

	totalPages, err := documentPreviewPageCount(resp.Header.Get("X-Total-Page"), page)
	if err != nil || !documentPreviewMIME(resp.Header.Get("Content-Type")) {
		return nil, 0, ErrIntegrity
	}
	if resp.ContentLength > maxDocumentPreviewPageBytes {
		return nil, 0, ErrIntegrity
	}

	body := newIdleReadCloser(resp.Body, cancel, s.idleTimeout)
	resp.Body = body
	data, readErr := io.ReadAll(io.LimitReader(body, maxDocumentPreviewPageBytes+1))
	if readErr != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, ErrUnavailable
	}
	if len(data) == 0 || len(data) > maxDocumentPreviewPageBytes {
		return nil, 0, ErrIntegrity
	}
	config, decodeErr := jpeg.DecodeConfig(bytes.NewReader(data))
	if decodeErr != nil || config.Width < 1 || config.Height < 1 || config.Width > 65500 || config.Height > 65500 {
		return nil, 0, ErrIntegrity
	}
	return data, totalPages, nil
}

func supportedDocumentPreviewType(sourceType string) bool {
	return sourceType == "pdf" || sourceType == "docx" || sourceType == "pptx"
}

func documentPreviewPageCount(value string, requested int) (int, error) {
	pages, err := strconv.Atoi(value)
	if err != nil || pages < requested || pages > maxDocumentPreviewPages {
		return 0, ErrIntegrity
	}
	return pages, nil
}

func documentPreviewMIME(value string) bool {
	mediaType, _, err := mime.ParseMediaType(value)
	return err == nil && mediaType == "image/jpeg"
}
