package tracking

import (
	"context"
	"errors"
	"fmt"
)

// CopyTeamProjectCollection creates one independent draft for the caller. Only
// still-readable fixed public versions are transferable; live version-zero
// notes, private documents, media bytes and team-only access are not copied.
// Retrying with the same key returns the same draft.
func (s *Service) CopyTeamProjectCollection(ctx context.Context, scope Scope, rootID string, input ProjectCollectionCopyInput) (ProjectCollection, error) {
	var out ProjectCollection
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if !scope.Allows(input.Owner) || !validID(input.IdempotencyKey) {
		return out, fail(400, "合集归属或幂等标识无效")
	}
	if !validID(rootID) {
		return out, fail(404, "团队合集不可访问")
	}
	requestID := hash(fmt.Sprintf("project-collection:team-copy:%d:%s", scope.Actor, input.IdempotencyKey))
	fingerprint := hash(fmt.Sprintf("%s:%s", rootID, input.Owner))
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
		root, _, err := s.teamProjectCollectionForReader(ctx, r, scope, rootID)
		if err != nil {
			return err
		}
		folders, err := s.teamProjectCollectionStructure(r, root)
		if err != nil {
			return err
		}
		copyable, err := s.teamCopyableItems(r, folders)
		if err != nil {
			return err
		}
		if len(copyable) == 0 {
			return fail(409, "这个团队合集没有可复制的固定作品")
		}
		if len(copyable) > MaxProjectCollectionItems {
			return fail(400, fmt.Sprintf("团队合集最多复制 %d 篇固定作品", MaxProjectCollectionItems))
		}
		now := s.Now().UTC()
		out = ProjectCollection{
			ID: opaque(), SortOrder: now.UnixMilli() * 1000, Owner: input.Owner, CreatorActor: scope.Actor,
			Title: root.Title, Status: "draft", Revision: 1, CreatedAt: now, UpdatedAt: now,
			referenceOwners: map[string]string{},
		}
		for _, value := range copyable {
			item := value.item
			item.Copied = value.sourceOwner != input.Owner
			if item.Copied {
				out.referenceOwners[contentKey(item.ContentID, item.ContentVersion)] = value.sourceOwner
			}
			out.Items = append(out.Items, item)
		}
		out.Cover = projectCollectionCover(out.Items, nil)
		out = summarizeProjectCollection(out, nil)
		if err = r.Insert(projectCollectionRecord(projectCollectionKind, out, now)); err != nil {
			return err
		}
		requestRow := record("project_collection_copy", requestID, out.Owner, now, projectCollectionCreateRequest{CollectionID: out.ID, Fingerprint: fingerprint})
		requestRow.Visitor = projectCollectionActorKey(scope.Actor)
		if err = r.Insert(requestRow); err != nil {
			return err
		}
		return audit(r, out.Owner, "copy_team_project_collection", scope.Actor, out.ID, now,
			map[string]any{"source_id": rootID, "item_count": len(out.Items)})
	})
	return out, err
}

// teamProjectCollectionStructure returns the root and every live nested folder
// in saved sibling order. It is the copy-side counterpart of the read tree and
// does not resolve item contents.
func (s *Service) teamProjectCollectionStructure(r Repository, root ProjectCollection) ([]ProjectCollection, error) {
	author := Scope{Actor: root.CreatorActor, Owners: []string{root.Owner}}
	descendants, err := projectCollectionDescendants(r, author, []string{root.ID})
	if err != nil {
		return nil, err
	}
	nested, err := projectCollectionFolders(r, author, root.Owner, descendantFolderIndexes(root, descendants))
	if err != nil {
		return nil, err
	}
	folderByID := map[string]ProjectCollection{root.ID: root}
	children := map[string][]ProjectCollection{}
	for _, folder := range nested {
		if folder.Status != "draft" && folder.Status != "published" {
			continue
		}
		folderByID[folder.ID] = folder
		children[folder.ParentID] = append(children[folder.ParentID], folder)
	}
	return teamTraversal(root.ID, folderByID, children), nil
}

// teamCopyableItems keeps the first transferable fixed version of each note in
// directory order. A live version-zero note is skipped even when it is the
// first readable entry, because only fixed references can be transferred.
func (s *Service) teamCopyableItems(r Repository, folders []ProjectCollection) ([]teamReadableItem, error) {
	targets := map[string][]NativeReferenceTarget{}
	seen := map[string]bool{}
	for _, folder := range folders {
		for _, saved := range folder.Items {
			if !validID(saved.ContentID) || saved.ContentVersion < 1 || saved.RouteKey != publishedReaderRoute {
				continue
			}
			owner := collectionReferenceOwner(folder.Owner, folder.referenceOwners, contentKey(saved.ContentID, saved.ContentVersion))
			if owner == "" {
				continue
			}
			key := owner + "\x00" + contentKey(saved.ContentID, saved.ContentVersion)
			if seen[key] {
				continue
			}
			seen[key] = true
			targets[owner] = append(targets[owner], NativeReferenceTarget{ContentID: saved.ContentID, ContentVersion: saved.ContentVersion})
		}
	}
	fixed, err := s.teamResolveFixedSources(r, targets)
	if err != nil {
		return nil, err
	}
	out := make([]teamReadableItem, 0)
	seenContent := map[string]bool{}
	for _, folder := range folders {
		for _, saved := range folder.Items {
			if !validID(saved.ContentID) || saved.ContentVersion < 1 || saved.RouteKey != publishedReaderRoute || seenContent[saved.ContentID] {
				continue
			}
			sourceOwner := collectionReferenceOwner(folder.Owner, folder.referenceOwners, contentKey(saved.ContentID, saved.ContentVersion))
			source, ok := fixed[sourceOwner+"\x00"+contentKey(saved.ContentID, saved.ContentVersion)]
			if !ok || source.ContentID != saved.ContentID || source.ContentVersion != saved.ContentVersion || source.Type == "document" || source.BodyFormat == "document_v1" {
				continue
			}
			seenContent[saved.ContentID] = true
			out = append(out, teamReadableItem{
				item: ProjectCollectionItem{
					Type: source.Type, Presentation: source.Presentation, RouteKey: source.RouteKey,
					ContentID: source.ContentID, ContentVersion: source.ContentVersion, Title: source.Title,
					Cover: source.Cover, PublishedAt: source.PublishedAt, Available: true,
				},
				sourceOwner: sourceOwner,
			})
		}
	}
	return out, nil
}
