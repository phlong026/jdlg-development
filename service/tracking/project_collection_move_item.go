package tracking

import (
	"context"
	"fmt"
	"slices"
	"time"
)

type ProjectCollectionMoveItemInput struct {
	ExpectedRevision int    `json:"expected_revision"`
	TargetID         string `json:"target_id"`
	TargetRevision   int    `json:"target_revision"`
	ContentID        string `json:"content_id"`
	ContentVersion   *int   `json:"content_version"`
}

func writeMovedMembership(r Repository, c *ProjectCollection, items []ProjectCollectionItem, now time.Time) error {
	c.CoverItemIndex, c.Cover = keepProjectCollectionCover(*c, items)
	c.Items = items
	c.referenceOwners = retainedReferenceOwners(items, c.referenceOwners)
	c.Revision++
	c.UpdatedAt = now
	return r.Put(projectCollectionRecord(projectCollectionKind, *c, now))
}

// MoveProjectCollectionItem transfers one existing fixed reference and its
// recorded source ownership without granting access to any other work.
func (s *Service) MoveProjectCollectionItem(ctx context.Context, scope Scope, sourceID string, in ProjectCollectionMoveItemInput) (ProjectCollectionOrganizeResult, error) {
	var out ProjectCollectionOrganizeResult
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if !validID(sourceID) || !validID(in.TargetID) || in.TargetID == sourceID || !validID(in.ContentID) ||
		in.ContentVersion == nil || *in.ContentVersion < 0 || in.ExpectedRevision < 1 || in.TargetRevision < 1 {
		return out, fail(400, "请指定作品的固定版本、源合集和目标合集的修订号")
	}
	ref := ProjectCollectionItemInput{ContentID: in.ContentID, ContentVersion: *in.ContentVersion}
	matches := func(item ProjectCollectionItem) bool {
		return item.ContentID == ref.ContentID && item.ContentVersion == ref.ContentVersion
	}
	err := s.transaction(ctx, func(r Repository) error {
		source, err := projectCollectionOwned(r, scope, sourceID)
		if err != nil {
			return err
		}
		target, err := projectCollectionOwned(r, scope, in.TargetID)
		if err != nil {
			return err
		}
		if source.Owner != target.Owner || target.ParentID != source.ID {
			return fail(409, "请选择同一归属下的直属子合集")
		}
		if source.Status == "revoked" || target.Status == "revoked" || source.Revision != in.ExpectedRevision || target.Revision != in.TargetRevision {
			return fail(409, "合集已更新或不可编辑，请重新读取")
		}
		sourceIndex := slices.IndexFunc(source.Items, matches)
		if sourceIndex < 0 {
			return fail(409, "此版本的作品已不在源合集")
		}
		exists := slices.ContainsFunc(target.Items, matches)
		if !exists && len(target.Items) >= MaxProjectCollectionItems {
			return fail(400, fmt.Sprintf("每个合集最多 %d 个作品", MaxProjectCollectionItems))
		}
		resolved, err := s.projectCollectionItems(r, scope, source.Owner, []ProjectCollectionItemInput{ref}, source.Items, source.referenceOwners)
		if err != nil {
			return err
		}
		key := contentKey(ref.ContentID, ref.ContentVersion)
		sourceOwner := collectionReferenceOwner(source.Owner, source.referenceOwners, key)
		if exists && collectionReferenceOwner(target.Owner, target.referenceOwners, key) != sourceOwner {
			return fail(409, "目标中的作品归属已变化，请重新读取")
		}
		now := s.Now().UTC()
		if !exists {
			if sourceOwner != target.Owner {
				if target.referenceOwners == nil {
					target.referenceOwners = make(map[string]string)
				}
				target.referenceOwners[key] = sourceOwner
			}
			if err := writeMovedMembership(r, &target, append(target.Items, resolved[0]), now); err != nil {
				return err
			}
		}
		remaining := slices.Delete(slices.Clone(source.Items), sourceIndex, sourceIndex+1)
		if err := writeMovedMembership(r, &source, remaining, now); err != nil {
			return err
		}
		if err := audit(r, source.Owner, "move_project_collection_item", scope.Actor, source.ID, now, map[string]any{
			"target_id": target.ID, "content_id": ref.ContentID, "content_version": ref.ContentVersion,
			"revision": source.Revision, "target_revision": target.Revision,
		}); err != nil {
			return err
		}
		tree, err := projectCollectionDescendants(r, scope, []string{source.ID, target.ID})
		if err != nil {
			return err
		}
		out = ProjectCollectionOrganizeResult{Collections: []ProjectCollection{summarizeProjectCollection(source, tree), summarizeProjectCollection(target, tree)}, AffectedCount: 1}
		return nil
	})
	return out, err
}
