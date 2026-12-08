package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
	"service/model"
)

// InternalAssetStore stores files tools produce for their own conversation and
// reads them back only for that conversation.
type InternalAssetStore interface {
	Put(ctx context.Context, userID, conversationID int64, mime string, data []byte) (model.AgentInternalObject, error)
	GetOwned(ctx context.Context, userID, conversationID int64, object model.AgentInternalObject) ([]byte, error)
}

// COSInternalAssetStorage keeps internal files next to attachments, in their
// own namespace and always private. They are never shown to users.
type COSInternalAssetStorage struct{ base *COSAttachmentStorage }

func NewCOSInternalAssetStorage(client *cos.Client, cfg *config.Config) *COSInternalAssetStorage {
	return &COSInternalAssetStorage{base: NewCOSAttachmentStorage(client, cfg)}
}

// Put stores the file under its content hash, so storing the same bytes again
// is a no-op. The configured prefix is resolved once, here; the reference
// keeps the full key so later reads do not depend on the configuration.
func (s *COSInternalAssetStorage) Put(ctx context.Context, userID, conversationID int64, mime string, data []byte) (model.AgentInternalObject, error) {
	if !s.base.Ready() || userID <= 0 || conversationID <= 0 || (mime != "image/png" && mime != "image/jpeg") || len(data) == 0 || len(data) > model.AgentInternalMaxBytes {
		return model.AgentInternalObject{}, ErrUnavailable
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	key := model.AgentInternalObjectKey(userID, conversationID, digest, mime)
	if s.base.prefix != "" {
		key = s.base.prefix + "/" + key
	}
	object := model.AgentInternalObject{ObjectKey: key, Size: int64(len(data)), MIMEType: mime, SHA256: digest}
	if model.ValidateAgentInternalObject(object, userID, conversationID) != nil {
		return model.AgentInternalObject{}, ErrUnavailable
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
		return model.AgentInternalObject{}, ErrUnavailable
	}
	return object, nil
}

// GetOwned serves an object only to the conversation that stored it, and only
// when the stored bytes still match the reference.
func (s *COSInternalAssetStorage) GetOwned(ctx context.Context, userID, conversationID int64, object model.AgentInternalObject) ([]byte, error) {
	if !s.base.Ready() {
		return nil, ErrUnavailable
	}
	if model.ValidateAgentInternalObject(object, userID, conversationID) != nil {
		return nil, model.ErrAgentInternalObjectInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	response, err := s.base.client.Object.Get(ctx, object.ObjectKey, nil)
	if err != nil {
		if cos.IsNotFoundError(err) {
			return nil, model.ErrAgentInternalObjectNotFound
		}
		return nil, ErrUnavailable
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, object.Size+1))
	if err != nil {
		return nil, ErrUnavailable
	}
	digest := sha256.Sum256(data)
	if int64(len(data)) != object.Size || hex.EncodeToString(digest[:]) != object.SHA256 {
		return nil, model.ErrAgentInternalObjectInvalid
	}
	return data, nil
}
