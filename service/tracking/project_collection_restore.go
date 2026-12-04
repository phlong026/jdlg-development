package tracking

import (
	"context"
	"errors"
	"fmt"
)

type projectCollectionRestoration struct {
	Collection        ProjectCollection `json:"collection"`
	RequestedRevision int               `json:"requested_revision"`
}

// RestoreProjectCollection reopens the owner's working directory. Capturing the
// last published version also protects snapshots withdrawn before this field existed.
func (s *Service) RestoreProjectCollection(ctx context.Context, scope Scope, id string, revision int, key string) (ProjectCollection, error) {
	var out ProjectCollection
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if revision < 1 || !validID(key) {
		return out, fail(400, "恢复合集需要有效的修订号和幂等标识")
	}
	err := s.transaction(ctx, func(r Repository) error {
		c, err := projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		requestID := hash(fmt.Sprintf("project-collection:restore:%d:%s:%s", scope.Actor, id, key))
		receipt, err := decode[projectCollectionRestoration](r, "project_collection_restore", requestID)
		if err == nil {
			if receipt.Collection.ID != id || receipt.Collection.Owner != c.Owner {
				return ErrUnavailable
			}
			if receipt.RequestedRevision != revision {
				return fail(409, "恢复幂等参数冲突")
			}
			out = receipt.Collection
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if c.Status != "revoked" || c.Revision != revision {
			return fail(409, "合集状态或修订号已变化，请重新读取")
		}
		if c.Version < 1 || c.RevokedThroughVersion > c.Version {
			return ErrUnavailable
		}
		now := s.Now().UTC()
		c.Status = "draft"
		// Legacy revoked records may still carry a grant. Restore always closes
		// team sharing; the author must open the switch again deliberately.
		c.TeamShared = false
		c.teamOrganizationID = 0
		c.RevokedThroughVersion = c.Version
		c.Revision++
		c.UpdatedAt = now
		c.PublishedAt = nil
		if err := r.Put(projectCollectionRecord(projectCollectionKind, c, now)); err != nil {
			return err
		}
		tree, err := projectCollectionDescendants(r, scope, []string{id})
		if err != nil {
			return err
		}
		c = summarizeProjectCollection(c, tree)
		receipt = projectCollectionRestoration{Collection: c, RequestedRevision: revision}
		if err := r.Insert(record("project_collection_restore", requestID, c.Owner, now, receipt)); err != nil {
			return err
		}
		out = c
		return audit(r, c.Owner, "restore_project_collection", scope.Actor, id, now, map[string]any{"revision": c.Revision, "revoked_through_version": c.Version})
	})
	return out, err
}
