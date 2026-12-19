package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"

	"service/component"
	"service/model"
)

type ImageReferencePlans interface {
	OwnedPlan(context.Context, int64, string) (*model.AgentDrawReferencePlan, error)
}

type ImageArtifactReader interface {
	GetOwned(context.Context, int64, int64, string) (*model.AgentArtifactRecord, error)
}

type DrawReferenceResolver struct {
	plans     ImageReferencePlans
	files     RunFileReader
	artifacts ImageArtifactReader
	storage   ArtifactStorage
	assets    InternalAssetStore
}

func NewDrawReferenceResolver(plans ImageReferencePlans, files RunFileReader, artifacts ImageArtifactReader, storage ArtifactStorage, assets InternalAssetStore) *DrawReferenceResolver {
	return &DrawReferenceResolver{plans: plans, files: files, artifacts: artifacts, storage: storage, assets: assets}
}

// Resolve runs only after the child leaves the memory queue. No temporary COS
// URL or binary file is written into the durable task payload.
func (r *DrawReferenceResolver) Resolve(ctx context.Context, taskNo string, userID int64) ([]component.PrivateReferenceImage, error) {
	if r == nil || r.plans == nil || userID <= 0 {
		return nil, ErrUnavailable
	}
	plan, err := r.plans.OwnedPlan(ctx, userID, taskNo)
	if err != nil || plan == nil || plan.UserID != userID || plan.ConversationID <= 0 || plan.RunID <= 0 {
		return nil, ErrUnavailable
	}
	count := len(plan.AttachmentIDs) + len(plan.InternalReferences)
	if plan.SourceArtifactID != "" {
		count++
	}
	if count > 5 {
		return nil, ErrImageToolInvalid
	}
	images := make([]component.PrivateReferenceImage, 0, count)
	var total int64
	appendImage := func(mime string, data []byte) error {
		if len(data) == 0 || len(data) > int(model.AgentArtifactMaxImageBytes) || (mime != "image/png" && mime != "image/jpeg" && mime != "image/webp") || http.DetectContentType(data) != mime {
			return ErrImageToolInvalid
		}
		total += int64(len(data))
		if total > ResponsesMaxRawInputBytes {
			return ErrImageToolInvalid
		}
		images = append(images, component.PrivateReferenceImage{MIMEType: mime, Data: data})
		return nil
	}
	// The chosen source comes first so editing protocols use it as the base.
	if plan.SourceArtifactID != "" {
		if r.artifacts == nil || r.storage == nil {
			return nil, ErrUnavailable
		}
		artifact, err := r.artifacts.GetOwned(ctx, userID, plan.ConversationID, plan.SourceArtifactID)
		if err != nil || artifact == nil || artifact.Artifact.UserID != userID || artifact.Artifact.ConversationID != plan.ConversationID || artifact.Artifact.Status != "ready" {
			return nil, ErrUnavailable
		}
		object := artifact.Metadata.Raw
		data, err := r.storage.Get(ctx, object.ObjectKey, object.Size)
		if err != nil || int64(len(data)) != object.Size {
			return nil, ErrUnavailable
		}
		hash := sha256.Sum256(data)
		if hex.EncodeToString(hash[:]) != object.SHA256 {
			return nil, ErrUnavailable
		}
		if err := appendImage(object.MIMEType, data); err != nil {
			return nil, err
		}
	}
	// Stored files come next. GetOwned serves a file only to the plan's
	// conversation and only when its bytes still match the reference.
	for _, ref := range plan.InternalReferences {
		if r.assets == nil {
			return nil, ErrUnavailable
		}
		data, err := r.assets.GetOwned(ctx, userID, plan.ConversationID, ref)
		if err != nil {
			return nil, ErrUnavailable
		}
		if err := appendImage(ref.MIMEType, data); err != nil {
			return nil, err
		}
	}
	for _, id := range plan.AttachmentIDs {
		if r.files == nil {
			return nil, ErrUnavailable
		}
		attachment, err := r.files.Read(ctx, userID, id)
		if err != nil || attachment.AttachmentID != id || attachment.FileKind != "image" || attachment.Status != "ready" || attachment.FileSize != int64(len(attachment.Data)) {
			return nil, ErrUnavailable
		}
		if err := appendImage(attachment.MIMEType, attachment.Data); err != nil {
			return nil, err
		}
	}
	return images, nil
}
