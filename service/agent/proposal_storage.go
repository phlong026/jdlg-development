package agent

import (
	"bytes"
	"context"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
	"service/model"
)

// COSProposalStorage writes versioned proposal PDFs and covers to private
// object storage. Keys are validated against the document namespace so a
// caller cannot write outside it.
type COSProposalStorage struct {
	base *COSAttachmentStorage
}

func NewCOSProposalStorage(client *cos.Client, cfg *config.Config) *COSProposalStorage {
	return &COSProposalStorage{base: NewCOSAttachmentStorage(client, cfg)}
}

func (s *COSProposalStorage) Put(ctx context.Context, key, mime string, data []byte) error {
	if s == nil || !s.base.Ready() || len(data) == 0 || len(data) > 64<<20 ||
		(mime != "application/pdf" && mime != "image/png") {
		return ErrUnavailable
	}
	prefix := s.base.prefix
	if prefix != "" {
		prefix += "/"
	}
	// The unprefixed part must be a server-derived document object key.
	relative := key
	if len(prefix) > 0 && len(key) > len(prefix) && key[:len(prefix)] == prefix {
		relative = key[len(prefix):]
	}
	if !model.IsAgentDocumentObjectKey(relative) {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	_, err := s.base.client.Object.Put(ctx, key, bytes.NewReader(data), &cos.ObjectPutOptions{
		ACLHeaderOptions: &cos.ACLHeaderOptions{XCosACL: "private"},
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{
			ContentType:   mime,
			ContentLength: int64(len(data)),
			CacheControl:  "private, no-store",
		},
	})
	if err != nil {
		return ErrUnavailable
	}
	return nil
}
