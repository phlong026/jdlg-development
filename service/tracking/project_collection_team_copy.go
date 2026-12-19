package tracking

import (
	"context"
	"fmt"
)

// CopyTeamProjectCollection copies all visible folders, including empty ones.
// Team access, live notes and private documents stay with the original owner.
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
		existing, found, err := replayProjectCollectionCopy(r, scope, requestID, fingerprint)
		if err != nil || found {
			out = existing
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
		drafts, err := s.projectCollectionCopyDrafts(r, scope, input.Owner, folders)
		if err != nil {
			return err
		}
		out = drafts[0]
		if out.TotalCount == 0 && out.ChildCount == 0 {
			return fail(409, "这个团队合集没有可复制的固定作品")
		}
		if out.TotalCount > MaxProjectCollectionItems {
			return fail(400, fmt.Sprintf("团队合集最多复制 %d 篇固定作品", MaxProjectCollectionItems))
		}
		if err := insertProjectCollectionCopy(r, drafts, requestID, fingerprint); err != nil {
			return err
		}
		return audit(r, out.Owner, "copy_team_project_collection", scope.Actor, out.ID, out.CreatedAt,
			map[string]any{"source_id": rootID, "item_count": out.TotalCount, "folder_count": len(drafts)})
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
