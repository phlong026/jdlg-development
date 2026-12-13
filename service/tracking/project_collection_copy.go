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

// CopyPublishedProjectCollection rebuilds the visible published categories. The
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
		existing, found, err := replayProjectCollectionCopy(r, scope, requestID, fingerprint)
		if err != nil || found {
			out = existing
			return err
		}
		source, err := s.projectCollectionVersion(r, sourceID, version)
		if err != nil {
			return err
		}
		drafts, err := s.projectCollectionCopyDrafts(r, scope, input.Owner, publishedCollectionCopyFolders(source))
		if err != nil {
			return err
		}
		drafts[0].Description = source.Description
		out = drafts[0]
		if out.TotalCount == 0 {
			return fail(409, "这个合集没有可复制的公开作品")
		}
		if err := insertProjectCollectionCopy(r, drafts, requestID, fingerprint); err != nil {
			return err
		}
		return audit(r, out.Owner, "copy_project_collection", scope.Actor, out.ID, out.CreatedAt,
			map[string]any{"source_id": sourceID, "source_version": version, "item_count": out.TotalCount, "folder_count": len(drafts)})
	})
	return out, err
}

// projectCollectionVersion has already removed withdrawn chapters. The remaining
// sections still point at their original slots, which may have gaps.
func publishedCollectionCopyFolders(source publishedProjectCollectionStored) []ProjectCollection {
	root := ProjectCollection{ID: source.ID, Title: source.Title, Owner: source.Owner}
	if source.Layout != projectCollectionChapterLayout {
		root.Items, root.CoverItemIndex, root.referenceOwners = source.Items, source.CoverItemIndex, source.ReferenceOwners
		return []ProjectCollection{root}
	}
	folders := []ProjectCollection{root}
	for i, chapter := range source.Chapters {
		src := source.ChapterSources[i]
		folders = append(folders, ProjectCollection{
			ID: src.ID, ParentID: src.ParentID, Title: chapter.Title, Owner: source.Owner,
			Items: source.Items[chapter.Start : chapter.Start+chapter.Count], referenceOwners: source.ReferenceOwners,
		})
	}
	return folders
}

func replayProjectCollectionCopy(r Repository, scope Scope, requestID, fingerprint string) (ProjectCollection, bool, error) {
	request, err := decode[projectCollectionCreateRequest](r, "project_collection_copy", requestID)
	if errors.Is(err, ErrNotFound) {
		return ProjectCollection{}, false, nil
	}
	if err != nil {
		return ProjectCollection{}, false, err
	}
	if request.Fingerprint != fingerprint {
		return ProjectCollection{}, false, fail(409, "合集幂等参数冲突")
	}
	root, err := projectCollectionOwned(r, scope, request.CollectionID)
	if err != nil {
		return ProjectCollection{}, false, err
	}
	tree, err := projectCollectionDescendants(r, scope, []string{root.ID})
	if err != nil {
		return ProjectCollection{}, false, err
	}
	return summarizeProjectCollection(root, tree), true, nil
}

func insertProjectCollectionCopy(r Repository, drafts []ProjectCollection, requestID, fingerprint string) error {
	for _, draft := range drafts {
		if err := r.Insert(projectCollectionRecord(projectCollectionKind, draft, draft.CreatedAt)); err != nil {
			return err
		}
	}
	root := drafts[0]
	request := record("project_collection_copy", requestID, root.Owner, root.CreatedAt, projectCollectionCreateRequest{CollectionID: root.ID, Fingerprint: fingerprint})
	request.Visitor = projectCollectionActorKey(root.CreatorActor)
	return r.Insert(request)
}

// Resolve each source once across the whole tree. Membership and ordering are
// local to a folder: the same work can be filed under several categories.
func (s *Service) projectCollectionCopyDrafts(r Repository, scope Scope, owner string, folders []ProjectCollection) ([]ProjectCollection, error) {
	ids := make(map[string]string, len(folders))
	targets := map[string][]NativeReferenceTarget{}
	seen := map[string]bool{}
	for _, folder := range folders {
		if ids[folder.ID] != "" {
			return nil, ErrUnavailable
		}
		ids[folder.ID] = opaque()
		for _, saved := range folder.Items {
			if !validID(saved.ContentID) || saved.ContentVersion < 1 || saved.RouteKey != publishedReaderRoute {
				continue
			}
			ref := contentKey(saved.ContentID, saved.ContentVersion)
			sourceOwner := collectionReferenceOwner(folder.Owner, folder.referenceOwners, ref)
			key := sourceOwner + "\x00" + ref
			if sourceOwner == "" || seen[key] {
				continue
			}
			seen[key] = true
			targets[sourceOwner] = append(targets[sourceOwner], NativeReferenceTarget{ContentID: saved.ContentID, ContentVersion: saved.ContentVersion})
		}
	}
	fixed, err := s.teamResolveFixedSources(r, targets)
	if err != nil {
		return nil, err
	}

	now := s.Now().UTC()
	drafts := make([]ProjectCollection, len(folders))
	children := map[string][]projectCollectionIndex{}
	for i, folder := range folders {
		draft := ProjectCollection{
			ID: ids[folder.ID], Title: folder.Title, Owner: owner, CreatorActor: scope.Actor,
			Status: "draft", Revision: 1, CreatedAt: now, UpdatedAt: now, SortOrder: now.UnixMilli()*1000 - int64(i),
			Items: []ProjectCollectionItem{}, referenceOwners: map[string]string{},
		}
		if i > 0 {
			// A chapter can precede its parent. Older snapshots and surviving
			// chapters without a visible parent belong directly under the root.
			draft.ParentID = ids[folder.ParentID]
			if draft.ParentID == "" {
				draft.ParentID = drafts[0].ID
			}
		}
		copyProjectCollectionItems(&draft, folder, fixed, folders[0].TeamShared)
		drafts[i] = draft
		if i > 0 {
			index := projectCollectionIndex{ID: draft.ID, ParentID: draft.ParentID, Owner: owner}
			for _, item := range draft.Items {
				index.ContentIDs = append(index.ContentIDs, item.ContentID)
			}
			children[draft.ParentID] = append(children[draft.ParentID], index)
		}
	}
	for i, draft := range drafts {
		drafts[i] = summarizeProjectCollection(draft, children)
	}
	return drafts, nil
}

func copyProjectCollectionItems(draft *ProjectCollection, folder ProjectCollection, fixed map[string]NativeReferenceTarget, liveTeam bool) {
	positions := make(map[string]int, len(folder.Items))
	for i, saved := range folder.Items {
		if saved.ContentVersion < 1 || saved.RouteKey != publishedReaderRoute {
			continue
		}
		ref := contentKey(saved.ContentID, saved.ContentVersion)
		sourceOwner := collectionReferenceOwner(folder.Owner, folder.referenceOwners, ref)
		source, ok := fixed[sourceOwner+"\x00"+ref]
		if !ok || source.ContentID != saved.ContentID || source.ContentVersion != saved.ContentVersion ||
			source.Type == "document" || source.BodyFormat == "document_v1" {
			continue
		}
		// Published manifests can pin several versions of one note. Live team
		// folders expose only the first transferable version of each note.
		membership := ref
		if liveTeam {
			membership = saved.ContentID
		}
		position, duplicate := positions[membership]
		if !duplicate {
			position = len(draft.Items)
			positions[membership] = position
			if sourceOwner != draft.Owner {
				draft.referenceOwners[ref] = sourceOwner
			}
			draft.Items = append(draft.Items, ProjectCollectionItem{
				Type: source.Type, Presentation: source.Presentation, RouteKey: source.RouteKey,
				ContentID: source.ContentID, ContentVersion: source.ContentVersion, Title: source.Title,
				Cover: source.Cover, PublishedAt: source.PublishedAt, Available: true, Copied: sourceOwner != draft.Owner,
			})
		}
		if folder.CoverItemIndex != nil && *folder.CoverItemIndex == i {
			draft.CoverItemIndex = &position
		}
	}
	draft.Cover = projectCollectionCover(draft.Items, draft.CoverItemIndex)
}
