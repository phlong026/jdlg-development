package tracking

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
)

type teamPublishedMasterKey struct {
	owner string
	id    string
}

type teamPublishedCandidate struct {
	root      *teamProjectCollectionRoot
	published *projectCollectionDiscoveryRow
}

func (c teamPublishedCandidate) cursor() Record {
	if c.root != nil {
		return c.root.cursor
	}
	return c.published.cursor
}

// The explicit-switch history is materialized once per request. Correlated
// NOT EXISTS subqueries read the author's audit rows again for every candidate;
// this DISTINCT CTE reads them once and the three equality joins only probe the
// materialized key set. The two parent joins cover the project's existing
// maxProjectCollectionDepth = 3 (root, child, grandchild).
const projectCollectionTeamSnapshotSQL = `WITH switched_keys AS (
 SELECT DISTINCT a.owner_id,
  CAST(JSON_UNQUOTE(JSON_EXTRACT(a.payload,'$.target')) AS CHAR(128) CHARACTER SET utf8mb4) COLLATE utf8mb4_bin AS target
 FROM tracking_records a
 WHERE a.tenant_id=? AND a.kind='audit'
  AND JSON_UNQUOTE(JSON_EXTRACT(a.payload,'$.action'))='set_project_collection_team_sharing'
) ` + projectCollectionDiscoverySelect + projectCollectionDiscoveryFrom + `
 LEFT JOIN tracking_records p ON p.tenant_id=v.tenant_id AND p.kind=m.kind
  AND p.record_id=JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.parent_id')) AND p.owner_id=m.owner_id
 LEFT JOIN tracking_records gp ON gp.tenant_id=v.tenant_id AND gp.kind=m.kind
  AND gp.record_id=JSON_UNQUOTE(JSON_EXTRACT(p.payload,'$.parent_id')) AND gp.owner_id=p.owner_id` +
	projectCollectionDiscoveryAuthorJoin + `
 LEFT JOIN switched_keys switched_m ON switched_m.owner_id=m.owner_id AND switched_m.target=m.record_id
 LEFT JOIN switched_keys switched_p ON switched_p.owner_id=p.owner_id AND switched_p.target=p.record_id
 LEFT JOIN switched_keys switched_gp ON switched_gp.owner_id=gp.owner_id AND switched_gp.target=gp.record_id` +
	projectCollectionDiscoveryWhere + `
  AND switched_m.target IS NULL
  AND switched_p.target IS NULL
  AND switched_gp.target IS NULL
  AND (
   COALESCE(JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.parent_id')),'')=''
   OR (p.record_id IS NOT NULL
    AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(p.payload,'$.status')),'') IN ('draft','published')
    AND (COALESCE(JSON_UNQUOTE(JSON_EXTRACT(p.payload,'$.parent_id')),'')=''
     OR (gp.record_id IS NOT NULL
      AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(gp.payload,'$.status')),'') IN ('draft','published')
      AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(gp.payload,'$.parent_id')),'')='')))
  )
  AND (p.record_id IS NULL
   OR CAST(JSON_UNQUOTE(JSON_EXTRACT(p.payload,'$.creator_actor')) AS SIGNED)
    =CAST(JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.creator_actor')) AS SIGNED))
  AND (gp.record_id IS NULL
   OR CAST(JSON_UNQUOTE(JSON_EXTRACT(gp.payload,'$.creator_actor')) AS SIGNED)
    =CAST(JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.creator_actor')) AS SIGNED))
  AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.team_shared')),'false')<>'true'
  AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(p.payload,'$.team_shared')),'false')<>'true'
  AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(gp.payload,'$.team_shared')),'false')<>'true'`

// TeamProjectCollectionsIncludingPublished merges two already-eligible,
// individually ordered streams: live team roots and immutable published cards.
// Fetching one extra row per stream is enough because every fetched row is
// already eligible; the merged page never has to skip a suppressed row.
func (s *Service) TeamProjectCollectionsIncludingPublished(ctx context.Context, scope Scope, cursor string, limit int, memberID int64) (ProjectCollectionDiscoveryPage, error) {
	out := ProjectCollectionDiscoveryPage{Items: []DiscoveredProjectCollection{}, Scope: "organization"}
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if memberID < 0 {
		return out, fail(400, "成员标识无效")
	}
	query, err := nativeReferenceQuery(Scope{}, cursor, limit)
	if err != nil {
		return out, err
	}
	pageSize := query.Limit - 1
	if pageSize < 1 {
		pageSize = 1
	}
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		organizationID, err := s.projectCollectionDiscoveryOrganization(ctx, r, scope.Actor)
		if err != nil {
			return err
		}
		out.OrganizationID = strconv.FormatInt(organizationID, 10)
		if memberID > 0 {
			out.SelectedMember, err = s.projectCollectionDiscoveryMember(ctx, r, scope.Actor, organizationID, memberID)
			if err != nil {
				return err
			}
		}
		streamQuery := RecordQuery{Descending: true, Limit: pageSize + 1, BeforeAt: query.BeforeAt, BeforeID: query.BeforeID}
		roots, err := s.teamProjectCollectionRootsForPage(ctx, r, scope.Actor, organizationID, memberID, streamQuery)
		if err != nil {
			return err
		}
		snapshots, err := s.teamPublishedSnapshotsForPage(ctx, r, scope.Actor, organizationID, memberID, streamQuery)
		if err != nil {
			return err
		}
		merged := make([]teamPublishedCandidate, 0, len(roots)+len(snapshots))
		for index := range roots {
			merged = append(merged, teamPublishedCandidate{root: &roots[index]})
		}
		for index := range snapshots {
			merged = append(merged, teamPublishedCandidate{published: &snapshots[index]})
		}
		sort.SliceStable(merged, func(i, j int) bool {
			left, right := merged[i].cursor(), merged[j].cursor()
			if left.At.Equal(right.At) {
				return left.ID > right.ID
			}
			return left.At.After(right.At)
		})
		// The streams are disjoint by construction: a live root must have
		// team_shared=true, and the snapshot stream rejects every chain node
		// carrying that flag. Keep a defensive live-root preference anyway.
		liveIDs := make(map[string]bool, len(roots))
		for index := range roots {
			liveIDs[roots[index].root.ID] = true
		}
		kept := merged[:0]
		for _, candidate := range merged {
			if candidate.published != nil && liveIDs[candidate.published.item.ID] {
				continue
			}
			kept = append(kept, candidate)
		}
		if len(kept) > pageSize {
			out.NextCursor = nativeReferenceCursor(kept[pageSize-1].cursor())
			kept = kept[:pageSize]
		}

		liveRoots := make([]ProjectCollection, 0, len(kept))
		for _, entry := range kept {
			if entry.root != nil {
				liveRoots = append(liveRoots, entry.root.root)
			}
		}
		trees, err := s.teamProjectCollectionTrees(ctx, r, liveRoots)
		if err != nil {
			return err
		}
		for _, entry := range kept {
			if entry.root != nil {
				tree := trees[entry.root.root.ID]
				out.Items = append(out.Items, DiscoveredProjectCollection{
					CuratorID:   entry.root.root.CreatorActor,
					CuratorName: entry.root.authorName,
					ID:          entry.root.root.ID,
					Title:       entry.root.root.Title,
					Version:     entry.root.root.Version,
					PublishedAt: entry.root.root.UpdatedAt,
					ItemCount:   tree.ItemCount,
					AuthorID:    strconv.FormatInt(entry.root.root.CreatorActor, 10),
					AuthorName:  entry.root.authorName,
					TeamShared:  true,
				})
				continue
			}
			item := entry.published.item
			item.EntryKind = projectCollectionEntryPublishedSnapshot
			item.TeamShared = false
			out.Items = append(out.Items, item)
		}
		return nil
	})
	return out, err
}

func (s *Service) teamPublishedSnapshotsForPage(ctx context.Context, r Repository, viewer, organizationID, memberID int64, query RecordQuery) ([]projectCollectionDiscoveryRow, error) {
	root := repositoryRoot(r)
	if indexed, ok := root.(interface {
		teamPublishedSnapshots(actor, organizationID, memberID int64, query RecordQuery) ([]projectCollectionDiscoveryRow, error)
	}); ok {
		return indexed.teamPublishedSnapshots(viewer, organizationID, memberID, query)
	}
	eligible, err := s.teamPublishedSnapshotEligibility(root)
	if err != nil {
		return nil, err
	}
	return s.discoverProjectCollectionsInMemory(ctx, root, viewer, memberID, query, eligible)
}

func (r *sqlRepo) teamPublishedSnapshots(actor, organizationID, memberID int64, query RecordQuery) ([]projectCollectionDiscoveryRow, error) {
	// The CTE tenant is the first placeholder, then the shared discovery tail:
	// m.kind, author organization, author id, v.tenant and v.kind.
	return r.queryProjectCollectionDiscoveryRows(projectCollectionTeamSnapshotSQL,
		[]any{r.tenant, projectCollectionKind, organizationID, actor, r.tenant, projectCollectionVersionKind}, memberID, query)
}

// teamPublishedSnapshotEligibility batches the master tree and explicit switch
// audits once, then returns the predicate the in-memory discovery walk applies
// before its page limit. The project hierarchy is exactly three levels.
func (s *Service) teamPublishedSnapshotEligibility(r Repository) (func(projectCollectionStored) bool, error) {
	masters, err := r.List(projectCollectionKind)
	if err != nil {
		return nil, err
	}
	byKey := make(map[teamPublishedMasterKey]projectCollectionStored, len(masters))
	for _, row := range masters {
		var stored projectCollectionStored
		if json.Unmarshal(row.Payload, &stored) != nil || stored.ID != row.ID || stored.Owner != row.Owner {
			return nil, ErrUnavailable
		}
		byKey[teamPublishedMasterKey{owner: row.Owner, id: row.ID}] = stored
	}
	audits, err := r.List("audit")
	if err != nil {
		return nil, err
	}
	switched := map[teamPublishedMasterKey]bool{}
	for _, row := range audits {
		var event struct {
			Action string `json:"action"`
			Target string `json:"target"`
		}
		if json.Unmarshal(row.Payload, &event) != nil {
			return nil, ErrUnavailable
		}
		if event.Action == "set_project_collection_team_sharing" && event.Target != "" {
			switched[teamPublishedMasterKey{owner: row.Owner, id: event.Target}] = true
		}
	}
	return func(master projectCollectionStored) bool {
		if master.Status != "published" {
			return false
		}
		owner := master.Owner
		key := teamPublishedMasterKey{owner: owner, id: master.ID}
		current, ok := byKey[key]
		if !ok {
			return false
		}
		for depth := 0; ; depth++ {
			if current.TeamShared || switched[key] {
				return false
			}
			if current.Status != "draft" && current.Status != "published" {
				return false
			}
			if current.ParentID == "" {
				return true
			}
			if depth >= maxProjectCollectionDepth-1 {
				return false
			}
			parent, ok := byKey[teamPublishedMasterKey{owner: owner, id: current.ParentID}]
			if !ok || parent.CreatorActor != master.CreatorActor {
				return false
			}
			current = parent
			key = teamPublishedMasterKey{owner: owner, id: parent.ID}
		}
	}, nil
}
