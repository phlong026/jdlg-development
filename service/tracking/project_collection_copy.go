package tracking

import (
	"context"
	"errors"
	"fmt"
)

type ProjectCollectionCopyInput struct {
	Owner          string `json:"owner_id"`
	IdempotencyKey string `json:"idempotency_key"`
}

func collectionReferenceOwner(owner string, referenceOwners map[string]string, key string) string {
	if sourceOwner := referenceOwners[key]; sourceOwner != "" {
		return sourceOwner
	}
	return owner
}

func collectionReferenceScope(owner string, referenceOwners map[string]string) Scope {
	owners := []string{owner}
	seen := map[string]bool{owner: true}
	for _, source := range referenceOwners {
		if source != "" && !seen[source] {
			owners = append(owners, source)
			seen[source] = true
		}
	}
	return Scope{Owners: owners}
}

func retainedReferenceOwners(items []ProjectCollectionItem, references map[string]string) map[string]string {
	if len(references) == 0 {
		return nil
	}
	retained := make(map[string]string)
	for _, item := range items {
		key := contentKey(item.ContentID, item.ContentVersion)
		if source := references[key]; source != "" {
			retained[key] = source
		}
	}
	return retained
}

// CopyPublishedProjectCollection saves a new draft owned by the caller. The
// provenance of each fixed reference comes from the verified public manifest.
// Notes, media, and the original collection's sharing records remain untouched.
func (s *Service) CopyPublishedProjectCollection(ctx context.Context, scope Scope, sourceID string, version int, input ProjectCollectionCopyInput) (ProjectCollection, error) {
	var out ProjectCollection
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if !scope.Allows(input.Owner) || !validID(input.IdempotencyKey) {
		return out, fail(400, "合集归属或幂等标识无效")
	}
	if !validID(sourceID) || version < 1 {
		return out, fail(404, "合集不可访问")
	}
	requestID := hash(fmt.Sprintf("project-collection:copy:%d:%s", scope.Actor, input.IdempotencyKey))
	fingerprint := hash(fmt.Sprintf("%s:%d:%s", sourceID, version, input.Owner))
	err := s.transaction(ctx, func(r Repository) error {
		request, err := decode[projectCollectionCreateRequest](r, "project_collection_copy", requestID)
		if err == nil {
			if request.Fingerprint != fingerprint {
				return fail(409, "合集幂等参数冲突")
			}
			out, err = projectCollectionOwned(r, scope, request.CollectionID)
			return err
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		source, err := s.projectCollectionVersion(r, sourceID, version)
		if err != nil {
			return err
		}
		targets := make([]NativeReferenceTarget, 0, len(source.Items))
		for _, item := range source.Items {
			if item.ContentID != "" {
				targets = append(targets, NativeReferenceTarget{ContentID: item.ContentID, ContentVersion: item.ContentVersion})
			}
		}
		available, owners, err := s.projectCollectionSources(r, collectionReferenceScope(source.Owner, source.ReferenceOwners), targets)
		if err != nil {
			return err
		}
		now := s.Now().UTC()
		out = ProjectCollection{
			ID: opaque(), Owner: input.Owner, CreatorActor: scope.Actor, Title: source.Title,
			Description: source.Description, Status: "draft", Revision: 1, CreatedAt: now, UpdatedAt: now,
			Items: make([]ProjectCollectionItem, 0, len(targets)), referenceOwners: make(map[string]string),
		}
		seen := make(map[string]int, len(source.Items))
		for position, target := range source.Items {
			key := contentKey(target.ContentID, target.ContentVersion)
			item, ok := available[key]
			sourceOwner := collectionReferenceOwner(source.Owner, source.ReferenceOwners, key)
			if !ok || owners[key] != sourceOwner {
				continue
			}
			if index, duplicate := seen[key]; duplicate {
				if source.CoverItemIndex != nil && *source.CoverItemIndex == position {
					out.CoverItemIndex = &index
				}
				continue
			}
			seen[key] = len(out.Items)
			copied := sourceOwner != input.Owner
			if copied {
				out.referenceOwners[key] = sourceOwner
			}
			if source.CoverItemIndex != nil && *source.CoverItemIndex == position {
				coverIndex := len(out.Items)
				out.CoverItemIndex = &coverIndex
			}
			out.Items = append(out.Items, ProjectCollectionItem{
				Type: item.Type, Presentation: item.Presentation, RouteKey: item.RouteKey,
				ContentID: item.ContentID, ContentVersion: item.ContentVersion, Title: item.Title,
				Cover: item.Cover, PublishedAt: item.PublishedAt, Available: true, Copied: copied,
			})
		}
		if len(out.Items) == 0 {
			return fail(409, "这个合集没有可复制的公开作品")
		}
		out.Cover = projectCollectionCover(out.Items, out.CoverItemIndex)
		if err = r.Insert(projectCollectionRecord(projectCollectionKind, out, now)); err != nil {
			return err
		}
		requestRow := record("project_collection_copy", requestID, out.Owner, now, projectCollectionCreateRequest{CollectionID: out.ID, Fingerprint: fingerprint})
		requestRow.Visitor = projectCollectionActorKey(scope.Actor)
		if err = r.Insert(requestRow); err != nil {
			return err
		}
		return audit(r, out.Owner, "copy_project_collection", scope.Actor, out.ID, now,
			map[string]any{"source_id": sourceID, "source_version": version, "item_count": len(out.Items)})
	})
	return out, err
}
