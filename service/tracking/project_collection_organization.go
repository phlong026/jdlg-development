package tracking

import (
	"context"
	"fmt"
)

const (
	MaxProjectCollectionOrganizeItems   = 100
	MaxProjectCollectionOrganizeChanges = 20
)

type ProjectCollectionChange struct {
	CollectionID     string `json:"collection_id"`
	ExpectedRevision int    `json:"expected_revision"`
	Operation        string `json:"operation"`
}

type ProjectCollectionOrganizeRequest struct {
	Items   []ProjectCollectionItemInput `json:"items"`
	Changes []ProjectCollectionChange    `json:"changes"`
}

type ProjectCollectionOrganizeResult struct {
	Collections   []ProjectCollection `json:"collections"`
	AffectedCount int                 `json:"affected_count"`
}

func validateProjectCollectionOrganize(in ProjectCollectionOrganizeRequest) error {
	if len(in.Items) == 0 || len(in.Items) > MaxProjectCollectionOrganizeItems {
		return fail(400, fmt.Sprintf("每次请选择 1 至 %d 篇笔记", MaxProjectCollectionOrganizeItems))
	}
	if len(in.Changes) == 0 || len(in.Changes) > MaxProjectCollectionOrganizeChanges {
		return fail(400, fmt.Sprintf("每次最多调整 %d 个合集", MaxProjectCollectionOrganizeChanges))
	}
	seenItems := map[string]bool{}
	for _, item := range in.Items {
		if !validID(item.ContentID) || item.ContentVersion < 0 || seenItems[item.ContentID] {
			return fail(400, "笔记标识、版本无效或重复")
		}
		seenItems[item.ContentID] = true
	}
	seenCollections := map[string]bool{}
	for _, change := range in.Changes {
		if !validID(change.CollectionID) || change.ExpectedRevision < 1 || (change.Operation != "add" && change.Operation != "remove") || seenCollections[change.CollectionID] {
			return fail(400, "合集调整参数无效或重复")
		}
		seenCollections[change.CollectionID] = true
	}
	return nil
}

func (s *Service) organizeItemsForOwner(r Repository, scope Scope, owner string, input []ProjectCollectionItemInput) ([]ProjectCollectionItem, error) {
	published := make([]ProjectCollectionItemInput, 0, len(input))
	privateIDs := make([]string, 0, len(input))
	for _, item := range input {
		if item.ContentVersion == 0 {
			privateIDs = append(privateIDs, item.ContentID)
		} else {
			published = append(published, item)
		}
	}
	publicItems, err := s.projectCollectionItems(r, scope, owner, published, nil, nil)
	if err != nil {
		return nil, err
	}
	privateItems, err := projectCollectionPrivateItems(r, scope, owner, privateIDs, true)
	if err != nil {
		return nil, err
	}
	publicByID := make(map[string]ProjectCollectionItem, len(publicItems))
	for _, item := range publicItems {
		publicByID[item.ContentID] = item
	}
	resolved := make([]ProjectCollectionItem, 0, len(input))
	missing := make([]ProjectCollectionItemInput, 0)
	for _, item := range input {
		var value ProjectCollectionItem
		var ok bool
		if item.ContentVersion == 0 {
			value, ok = privateItems[item.ContentID]
		} else {
			value, ok = publicByID[item.ContentID]
		}
		if !ok {
			missing = append(missing, item)
			continue
		}
		resolved = append(resolved, value)
	}
	if len(missing) > 0 {
		return nil, &ProjectCollectionSourcesError{UnavailableItems: missing}
	}
	return resolved, nil
}

func addProjectCollectionItems(current, additions []ProjectCollectionItem) ([]ProjectCollectionItem, map[string]bool, error) {
	out := append([]ProjectCollectionItem(nil), current...)
	positions := make(map[string][]int, len(current))
	for index, item := range out {
		positions[item.ContentID] = append(positions[item.ContentID], index)
	}
	changed := map[string]bool{}
additionsLoop:
	for _, item := range additions {
		indices := positions[item.ContentID]
		if len(indices) > 1 {
			// Never replace a historical fixed membership as a side effect of a batch add.
			for _, index := range indices {
				if out[index].ContentVersion == item.ContentVersion {
					continue additionsLoop
				}
			}
			return nil, nil, fail(400, "合集中已有这个作品的多个固定版本，不能重复加入新版本")
		}
		if len(indices) == 1 {
			index := indices[0]
			if out[index].ContentVersion != item.ContentVersion {
				out[index] = item
				changed[item.ContentID] = true
			}
			continue
		}
		positions[item.ContentID] = []int{len(out)}
		out = append(out, item)
		changed[item.ContentID] = true
	}
	if len(out) > MaxProjectCollectionItems {
		return nil, nil, fail(400, fmt.Sprintf("每个合集最多 %d 个作品，请移除部分作品后重试", MaxProjectCollectionItems))
	}
	return out, changed, nil
}

func removeProjectCollectionItems(current []ProjectCollectionItem, ids map[string]bool) ([]ProjectCollectionItem, map[string]bool) {
	out := make([]ProjectCollectionItem, 0, len(current))
	changed := map[string]bool{}
	for _, item := range current {
		if ids[item.ContentID] {
			changed[item.ContentID] = true
			continue
		}
		out = append(out, item)
	}
	return out, changed
}

func keepProjectCollectionCover(current ProjectCollection, items []ProjectCollectionItem) (*int, *Asset) {
	if current.CoverItemIndex == nil || *current.CoverItemIndex < 0 || *current.CoverItemIndex >= len(current.Items) {
		return nil, projectCollectionSavedCover(items, nil, current.Cover)
	}
	selected := current.Items[*current.CoverItemIndex]
	sameContent := -1
	for index, item := range items {
		if item.ContentID != selected.ContentID {
			continue
		}
		if item.ContentVersion == selected.ContentVersion {
			preferred := index
			return &preferred, projectCollectionCover(items, &preferred)
		}
		if sameContent < 0 {
			sameContent = index
		}
	}
	if sameContent >= 0 {
		return &sameContent, projectCollectionCover(items, &sameContent)
	}
	return nil, projectCollectionCover(items, nil)
}

// OrganizeProjectCollections changes only draft membership. Published manifests
// and the source notes remain untouched.
func (s *Service) OrganizeProjectCollections(ctx context.Context, scope Scope, in ProjectCollectionOrganizeRequest) (ProjectCollectionOrganizeResult, error) {
	var out ProjectCollectionOrganizeResult
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if err := validateProjectCollectionOrganize(in); err != nil {
		return out, err
	}
	err := s.transaction(ctx, func(r Repository) error {
		collections := make([]ProjectCollection, len(in.Changes))
		for index, change := range in.Changes {
			collection, err := projectCollectionOwned(r, scope, change.CollectionID)
			if err != nil {
				return err
			}
			if collection.Status == "revoked" || collection.Revision != change.ExpectedRevision {
				return fail(409, "合集已更新或不可编辑，请重新读取")
			}
			collections[index] = collection
		}
		affected := map[string]bool{}
		now := s.Now().UTC()
		for index, change := range in.Changes {
			collection := collections[index]
			var items []ProjectCollectionItem
			var changed map[string]bool
			if change.Operation == "add" {
				resolved, err := s.organizeItemsForOwner(r, scope, collection.Owner, in.Items)
				if err != nil {
					return err
				}
				items, changed, err = addProjectCollectionItems(collection.Items, resolved)
				if err != nil {
					return err
				}
			} else {
				ids := map[string]bool{}
				for _, item := range in.Items {
					ids[item.ContentID] = true
				}
				items, changed = removeProjectCollectionItems(collection.Items, ids)
			}
			for id := range changed {
				affected[id] = true
			}
			if len(changed) > 0 {
				collection.Items = items
				collection.referenceOwners = retainedReferenceOwners(items, collection.referenceOwners)
				collection.CoverItemIndex, collection.Cover = keepProjectCollectionCover(collections[index], items)
				collection.Revision++
				collection.UpdatedAt = now
				if err := r.Put(projectCollectionRecord(projectCollectionKind, collection, now)); err != nil {
					return err
				}
				if err := audit(r, collection.Owner, "organize_project_collection", scope.Actor, collection.ID, now, map[string]any{"operation": change.Operation, "affected_count": len(changed), "revision": collection.Revision}); err != nil {
					return err
				}
			}
			collections[index] = collection
		}
		ids := make([]string, 0, len(collections))
		for _, collection := range collections {
			ids = append(ids, collection.ID)
		}
		children, err := projectCollectionDescendants(r, scope, ids)
		if err != nil {
			return err
		}
		organizationID, organizationResolved := int64(0), false
		for index, collection := range collections {
			collections[index] = summarizeProjectCollection(collection, children)
			if collections[index].TeamShared {
				if !organizationResolved {
					organizationID, err = s.teamOrganization(ctx, r, scope.Actor)
					if err != nil {
						return err
					}
					organizationResolved = true
				}
				applyTeamOrganization(&collections[index], organizationID)
			}
		}
		out = ProjectCollectionOrganizeResult{Collections: collections, AffectedCount: len(affected)}
		return nil
	})
	return out, err
}
