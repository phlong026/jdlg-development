package tracking

import (
	"context"
	"encoding/json"
	"sort"
	"time"
)

type teamProjectCollectionRoot struct {
	root       ProjectCollection
	cursor     Record
	authorName string
}

const teamProjectCollectionRootSQL = `SELECT ` + recordColumns + `,author_scope.id,author_scope.nickname
 FROM tracking_records r
 JOIN (` + projectCollectionDiscoveryPeerSQL + `) author_scope
  ON author_scope.id=CAST(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.creator_actor')) AS SIGNED)
 WHERE r.tenant_id=? AND r.kind=? AND r.session_id=''
  AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.parent_id')),'')=''
  AND JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.team_shared'))='true'
  AND CAST(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.team_organization_id')) AS SIGNED)=?
  AND JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.status')) IN ('draft','published')`

// teamProjectCollectionRoots pushes organization, active author, shared root,
// revocation, member filter and keyset paging into one bounded query. Joining
// the peer subquery also returns the author name, so the page never asks per
// root for membership.
func (r *sqlRepo) teamProjectCollectionRoots(viewer, organizationID, memberID int64, query RecordQuery) ([]teamProjectCollectionRoot, error) {
	statement := teamProjectCollectionRootSQL
	args := []any{maxQueryPayloadBytes, organizationID, viewer, r.tenant, projectCollectionKind, organizationID}
	if memberID > 0 {
		statement += " AND author_scope.id=?"
		args = append(args, memberID)
	}
	if query.hasBeforeCursor() {
		statement += " AND (r.occurred_at<? OR (r.occurred_at=? AND BINARY r.record_id<BINARY ?))"
		// DATETIME has no timezone. Bind the canonical UTC wall clock so the
		// driver cannot shift the cursor through the connection location.
		before := query.BeforeAt.UTC().Format("2006-01-02 15:04:05.999999")
		args = append(args, before, before, query.BeforeID)
	}
	statement += " ORDER BY r.occurred_at DESC,BINARY r.record_id DESC LIMIT ?"
	args = append(args, query.Limit)
	rows, err := r.tx.QueryContext(r.ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]teamProjectCollectionRoot, 0, query.Limit)
	for rows.Next() {
		var root teamProjectCollectionRoot
		var at string
		var payload []byte
		var authorID int64
		var authorName string
		if err = rows.Scan(&root.cursor.Kind, &root.cursor.ID, &root.cursor.Owner, &root.cursor.Visitor, &root.cursor.Session,
			&root.cursor.Content, &root.cursor.Share, &at, &payload, &authorID, &authorName); err != nil {
			return nil, err
		}
		if payload == nil {
			return nil, ErrQueryTooLarge
		}
		root.cursor.At, err = time.ParseInLocation("2006-01-02 15:04:05.999999", at, time.UTC)
		if err != nil {
			return nil, err
		}
		root.cursor.Tenant = r.tenant
		var stored projectCollectionStored
		if json.Unmarshal(payload, &stored) != nil || stored.ID != root.cursor.ID || stored.Owner != root.cursor.Owner || stored.CreatorActor != authorID {
			return nil, ErrUnavailable
		}
		root.root = stored.ProjectCollection
		root.root.CreatorActor = stored.CreatorActor
		root.root.referenceOwners = stored.ReferenceOwners
		root.root.teamOrganizationID = stored.TeamOrganizationID
		root.authorName = safeDiscoveryMemberName(authorName, authorID)
		out = append(out, root)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) teamProjectCollectionRootsForPage(ctx context.Context, r Repository, viewer, organizationID, memberID int64, query RecordQuery) ([]teamProjectCollectionRoot, error) {
	if indexed, ok := repositoryRoot(r).(interface {
		teamProjectCollectionRoots(viewer, organizationID, memberID int64, query RecordQuery) ([]teamProjectCollectionRoot, error)
	}); ok {
		return indexed.teamProjectCollectionRoots(viewer, organizationID, memberID, query)
	}
	return s.teamProjectCollectionRootsInMemory(ctx, repositoryRoot(r), viewer, organizationID, memberID, query)
}

// teamProjectCollectionRootsInMemory deliberately lists the original store
// rather than the bounded query facade: unrelated shared roots from other
// organizations must not consume the page's read budget. Only candidates in
// the viewer's organization reach the organization/member hooks.
func (s *Service) teamProjectCollectionRootsInMemory(ctx context.Context, r Repository, viewer, organizationID, memberID int64, query RecordQuery) ([]teamProjectCollectionRoot, error) {
	rows, err := r.List(projectCollectionKind)
	if err != nil {
		return nil, err
	}
	orgCache := map[int64]int64{}
	memberCache := map[int64]*ProjectCollectionDiscoveryMember{}
	out := make([]teamProjectCollectionRoot, 0)
	for _, row := range rows {
		if !rowMatchesCursor(row, query) {
			continue
		}
		var stored projectCollectionStored
		if json.Unmarshal(row.Payload, &stored) != nil || stored.ID != row.ID || stored.Owner != row.Owner {
			return nil, ErrUnavailable
		}
		root := stored.ProjectCollection
		root.CreatorActor = stored.CreatorActor
		root.referenceOwners = stored.ReferenceOwners
		root.teamOrganizationID = stored.TeamOrganizationID
		if root.ParentID != "" || root.CreatorActor <= 0 || root.CreatorActor == viewer ||
			(root.Status != "draft" && root.Status != "published") || !root.TeamShared ||
			stored.TeamOrganizationID != organizationID {
			continue
		}
		if memberID > 0 && root.CreatorActor != memberID {
			continue
		}
		creatorOrganization, cached := orgCache[root.CreatorActor]
		if !cached {
			resolved, err := s.projectCollectionDiscoveryOrganization(ctx, r, root.CreatorActor)
			if err != nil {
				// Only a lapsed membership is a legitimate "not eligible" answer.
				// Database and server failures must reach the caller.
				if projectCollectionDiscoveryIneligible(err) {
					orgCache[root.CreatorActor] = 0
					continue
				}
				return nil, err
			}
			creatorOrganization = resolved
			orgCache[root.CreatorActor] = creatorOrganization
		}
		if creatorOrganization != organizationID {
			continue
		}
		member, cached := memberCache[root.CreatorActor]
		if !cached {
			member, err = s.projectCollectionDiscoveryMember(ctx, r, viewer, organizationID, root.CreatorActor)
			if err != nil {
				return nil, err
			}
			memberCache[root.CreatorActor] = member
		}
		if member == nil {
			continue
		}
		out = append(out, teamProjectCollectionRoot{
			root:       root,
			cursor:     Record{At: row.At, ID: row.ID},
			authorName: member.DisplayName,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].cursor.At.Equal(out[j].cursor.At) {
			return out[i].cursor.ID > out[j].cursor.ID
		}
		return out[i].cursor.At.After(out[j].cursor.At)
	})
	limit := query.Limit
	if limit < 1 {
		limit = 1
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
