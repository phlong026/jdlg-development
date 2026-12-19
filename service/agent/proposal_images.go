package agent

import (
	"context"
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
	userID, conversationID := a.UserID, a.ConversationID
	if a == nil || a.Artifacts == nil || a.Storage == nil || userID <= 0 || conversationID <= 0 || !runArtifactID.MatchString(artifactID) {
		return nil, ErrImageToolInvalid
	}
	record, err := a.Artifacts.GetOwned(ctx, userID, conversationID, artifactID)
	if err != nil || record == nil || record.Artifact.ArtifactType != "image" || record.Artifact.UserID != userID || record.Artifact.ConversationID != conversationID {
		return nil, ErrUnavailable
	}
	preview := record.Metadata.Preview
	if preview.ObjectKey == "" || preview.Size <= 0 || preview.Size > model.AgentArtifactMaxImageBytes {
		return nil, ErrUnavailable
	}
	data, err := a.Storage.Get(ctx, preview.ObjectKey, preview.Size)
	if err != nil || len(data) == 0 {
		return nil, errors.New("preview unreadable")
	}
	return data, nil
}
