package tracking

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"sort"
	"time"
)

// DiscoveredProjectCollection contains only fields from the public snapshot.
type DiscoveredProjectCollectionCover struct {
	URL string `json:"url"`
}

type DiscoveredProjectCollection struct {
	CuratorID   int64                             `json:"-"`
	CuratorName string                            `json:"curator_name,omitempty"`
	ID          string                            `json:"collection_id"`
	Title       string                            `json:"title"`
	Description string                            `json:"description"`
	Version     int                               `json:"version"`
	PublishedAt time.Time                         `json:"published_at"`
	ItemCount   int                               `json:"item_count"`
	Cover       *DiscoveredProjectCollectionCover `json:"cover,omitempty"`
}

type ProjectCollectionDiscoveryPage struct {
	Items      []DiscoveredProjectCollection `json:"items"`
	NextCursor string                        `json:"next_cursor"`
}

type projectCollectionDiscoveryRow struct {
	item   DiscoveredProjectCollection
	cursor Record
}

func (s *Service) DiscoverProjectCollections(ctx context.Context, scope Scope, cursor string, limit int) (ProjectCollectionDiscoveryPage, error) {
	out := ProjectCollectionDiscoveryPage{Items: []DiscoveredProjectCollection{}}
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	query, err := nativeReferenceQuery(Scope{}, cursor, limit)
	if err != nil {
		return out, err
	}
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err = s.readTransaction(readCtx, func(r Repository) error {
		var rows []projectCollectionDiscoveryRow
		var err error
		if indexed, ok := r.(interface {
			discoverProjectCollections(actor int64, query RecordQuery) ([]projectCollectionDiscoveryRow, error)
		}); ok {
			rows, err = indexed.discoverProjectCollections(scope.Actor, query)
		} else {
			rows, err = discoverProjectCollectionsInMemory(boundedQueryRepository(r), scope.Actor, query)
		}
		if err != nil {
			return err
		}
		if len(rows) == query.Limit {
			rows = rows[:len(rows)-1]
			out.NextCursor = nativeReferenceCursor(rows[len(rows)-1].cursor)
		}
		for _, row := range rows {
			out.Items = append(out.Items, row.item)
		}
		return nil
	})
	if err != nil {
		log.Printf("[tracking] project_collection_discovery_read_failed error_type=%T", err)
	}
	return out, err
}

// Public discovery joins the version to its current master before LIMIT. The
// master supplies visibility and authorship checks, never display fields.
// Version rows have an empty session, so the existing tracking_session_time
// index can serve the descending version scan without an index migration.
const projectCollectionDiscoverySQL = `SELECT v.record_id,DATE_FORMAT(v.occurred_at,'%Y-%m-%d %H:%i:%s.%f'),
 CAST(JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.creator_actor')) AS SIGNED), v.content_id,JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.title')),
 COALESCE(JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.description')),''),
 JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.version')),
 JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.published_at')),
 JSON_LENGTH(JSON_EXTRACT(v.payload,'$.items')),
 COALESCE(JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.cover.media_id')),''),
 (SELECT item.position_number - 1
  FROM JSON_TABLE(v.payload, '$.items[*]' COLUMNS (
    position_number FOR ORDINALITY,
    media_id VARCHAR(128) PATH '$.cover.media_id'
  )) AS item
  WHERE BINARY item.media_id=BINARY JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.cover.media_id'))
  ORDER BY ((item.position_number - 1)=JSON_EXTRACT(v.payload,'$.cover_item_index')) DESC, item.position_number
  LIMIT 1)
 FROM tracking_records v
 JOIN tracking_records m ON m.tenant_id=v.tenant_id AND m.kind=? AND m.record_id=v.content_id AND m.owner_id=v.owner_id
 WHERE v.tenant_id=? AND v.kind=? AND v.session_id=''
  AND JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.status'))='published'
  AND JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.status'))='published'
  AND JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.collection_id'))=m.record_id
  AND JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.collection_id'))=v.content_id
  AND JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.owner_id'))=m.owner_id
  AND JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.owner_id'))=v.owner_id
  AND JSON_EXTRACT(m.payload,'$.version')=JSON_EXTRACT(v.payload,'$.version')
  AND v.record_id=CONCAT(v.content_id,':',JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.version')))
  AND CAST(JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.creator_actor')) AS SIGNED)>0
  AND CAST(JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.creator_actor')) AS SIGNED)<>?`

func (r *sqlRepo) discoverProjectCollections(actor int64, query RecordQuery) ([]projectCollectionDiscoveryRow, error) {
	statement := projectCollectionDiscoverySQL
	args := []any{projectCollectionKind, r.tenant, projectCollectionVersionKind, actor}
	if query.hasBeforeCursor() {
		statement += " AND (v.occurred_at<? OR (v.occurred_at=? AND v.record_id<?))"
		before := query.BeforeAt.UTC()
		args = append(args, before, before, query.BeforeID)
	}
	statement += " ORDER BY v.occurred_at DESC,v.record_id DESC LIMIT ?"
	rows, err := r.tx.QueryContext(r.ctx, statement, append(args, query.Limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]projectCollectionDiscoveryRow, 0, query.Limit)
	for rows.Next() {
		var row projectCollectionDiscoveryRow
		var cursorAt, publishedAt, coverMediaID string
		var coverItemIndex sql.NullInt64
		item := &row.item
		if err = rows.Scan(&row.cursor.ID, &cursorAt, &item.CuratorID, &item.ID, &item.Title, &item.Description, &item.Version, &publishedAt, &item.ItemCount, &coverMediaID, &coverItemIndex); err != nil {
			return nil, err
		}
		row.cursor.At, err = time.ParseInLocation("2006-01-02 15:04:05.999999", cursorAt, time.UTC)
		if err != nil {
			return nil, err
		}
		item.PublishedAt, err = time.Parse(time.RFC3339Nano, publishedAt)
		if err != nil {
			return nil, err
		}
		if coverItemIndex.Valid && coverItemIndex.Int64 >= 0 && coverItemIndex.Int64 < int64(item.ItemCount) {
			position := int(coverItemIndex.Int64)
			item.Cover = discoveryProjectCollectionCover(item.ID, item.Version, item.ItemCount, coverMediaID, position)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// Small test and in-memory repositories apply the same current-master checks.
func discoverProjectCollectionsInMemory(r Repository, actor int64, query RecordQuery) ([]projectCollectionDiscoveryRow, error) {
	masters, err := r.List(projectCollectionKind)
	if err != nil {
		return nil, err
	}
	current := make(map[string]projectCollectionStored, len(masters))
	for _, row := range masters {
		var master projectCollectionStored
		if json.Unmarshal(row.Payload, &master) != nil {
			return nil, ErrUnavailable
		}
		if master.ID == row.ID && master.Owner == row.Owner && master.Status == "published" &&
			master.CreatorActor > 0 && master.CreatorActor != actor {
			current[row.ID] = master
		}
	}
	versions, err := r.List(projectCollectionVersionKind)
	if err != nil {
		return nil, err
	}
	sort.Slice(versions, func(i, j int) bool {
		if versions[i].At.Equal(versions[j].At) {
			return versions[i].ID > versions[j].ID
		}
		return versions[i].At.After(versions[j].At)
	})
	out := make([]projectCollectionDiscoveryRow, 0, query.Limit)
	for _, row := range versions {
		master, ok := current[row.Content]
		if !ok || row.Session != "" || master.Owner != row.Owner ||
			row.ID != projectCollectionVersionKey(master.ID, master.Version) || !rowMatchesCursor(row, query) {
			continue
		}
		var version publishedProjectCollectionStored
		if json.Unmarshal(row.Payload, &version) != nil {
			return nil, ErrUnavailable
		}
		if version.ID != master.ID || version.Owner != master.Owner || version.Version != master.Version || version.Status != "published" {
			continue
		}
		out = append(out, projectCollectionDiscoveryRow{
			item: DiscoveredProjectCollection{
				CuratorID: master.CreatorActor, ID: version.ID, Title: version.Title, Description: version.Description,
				Version: version.Version, PublishedAt: version.PublishedAt, ItemCount: len(version.Items), Cover: discoverySnapshotCover(version.PublishedProjectCollection),
			},
			cursor: Record{At: row.At, ID: row.ID},
		})
		if len(out) == query.Limit {
			break
		}
	}
	return out, nil
}

func discoverySnapshotCover(version PublishedProjectCollection) *DiscoveredProjectCollectionCover {
	if version.Cover == nil {
		return nil
	}
	mediaID := version.Cover.ID
	match := func(item ProjectCollectionItem) bool {
		return item.Cover != nil && item.Cover.ID == mediaID
	}
	if version.CoverItemIndex != nil {
		if i := *version.CoverItemIndex; i >= 0 && i < len(version.Items) && match(version.Items[i]) {
			return discoveryProjectCollectionCover(version.ID, version.Version, len(version.Items), mediaID, i)
		}
	}
	for i, item := range version.Items {
		if match(item) {
			return discoveryProjectCollectionCover(version.ID, version.Version, len(version.Items), mediaID, i)
		}
	}
	return nil
}

func discoveryProjectCollectionCover(id string, version, itemCount int, mediaID string, position int) *DiscoveredProjectCollectionCover {
	if position < 0 || position >= itemCount || !validID(mediaID) {
		return nil
	}
	return &DiscoveredProjectCollectionCover{
		URL: projectCollectionCoverPath(id, version, position, mediaID),
	}
}
