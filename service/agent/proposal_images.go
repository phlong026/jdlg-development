package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"service/model"
)

// agentProposalImages reads an owned result image's preview for document
// layout. It exposes only bytes, never an object key or provider URL.
type ArtifactImageReader struct {
	UserID, ConversationID int64
	Artifacts              interface {
		GetOwned(context.Context, int64, int64, string) (*model.AgentArtifactRecord, error)
	}
	Storage ArtifactStorage
}

func (a *ArtifactImageReader) Read(ctx context.Context, _ int64, _ int64, artifactID string) ([]byte, error) {
	return a.read(ctx, artifactID, false)
}

// ReadRaw is reserved for server-side quality gates. Unlike Read, it never
// supplies document layout or a public response: callers use it only to
// compare a generated plan with the frozen source before publication.
func (a *ArtifactImageReader) ReadRaw(ctx context.Context, _ int64, _ int64, artifactID string) ([]byte, error) {
	return a.read(ctx, artifactID, true)
}

func (a *ArtifactImageReader) read(ctx context.Context, artifactID string, raw bool) ([]byte, error) {
	if a == nil || a.Artifacts == nil || a.Storage == nil || a.UserID <= 0 || a.ConversationID <= 0 || !runArtifactID.MatchString(artifactID) {
		return nil, ErrImageToolInvalid
	}
	userID, conversationID := a.UserID, a.ConversationID
	record, err := a.Artifacts.GetOwned(ctx, userID, conversationID, artifactID)
	if err != nil || record == nil || record.Artifact.ArtifactNo != artifactID || record.Artifact.ArtifactType != "image" || record.Artifact.UserID != userID || record.Artifact.ConversationID != conversationID {
		return nil, ErrUnavailable
	}
	object := record.Metadata.Preview
	kind := "preview"
	if raw {
		object = record.Metadata.Raw
		kind = "raw"
	}
	if model.ValidateAgentStoredObject(object, userID, record.Artifact.ChildAITaskNo, kind) != nil {
		return nil, ErrUnavailable
	}
	data, err := a.Storage.Get(ctx, object.ObjectKey, object.Size)
	if err != nil || int64(len(data)) != object.Size {
		return nil, errors.New(kind + " unreadable")
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != object.SHA256 {
		return nil, errors.New(kind + " checksum mismatch")
	}
	return data, nil
}
