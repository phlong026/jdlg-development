package tracking

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

const projectCollectionEntryPublishedSnapshot = "published_snapshot"

type DiscoveredProjectCollectionCover struct {
	URL string `json:"url"`
}

// The published snapshot supplies content. Current organization membership supplies the publisher.
type DiscoveredProjectCollection struct {
	CuratorID   int64     `json:"-"`
	CuratorName string    `json:"curator_name,omitempty"`
	ID          string    `json:"collection_id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Version     int       `json:"version"`
	PublishedAt time.Time `json:"published_at"`
	ItemCount   int       `json:"item_count"`
	AuthorID    string    `json:"author_id"`
	AuthorName  string    `json:"author_name"`
	// TeamShared marks the live colleague directory. Public discovery leaves it
	// absent, so old clients see the same payload as before.
	TeamShared bool `json:"team_shared,omitempty"`
	// EntryKind marks an immutable published card in the mixed team listing.
	// Live rows and the existing discovery payload leave it empty.
	EntryKind string                            `json:"entry_kind,omitempty"`
	Cover     *DiscoveredProjectCollectionCover `json:"cover,omitempty"`
}

type ProjectCollectionDiscoveryPage struct {
	Items          []DiscoveredProjectCollection     `json:"items"`
	NextCursor     string                            `json:"next_cursor"`
	Scope          string                            `json:"scope"`
	OrganizationID string                            `json:"organization_id"`
	SelectedMember *ProjectCollectionDiscoveryMember `json:"selected_member,omitempty"`
}

type ProjectCollectionDiscoveryMember struct {
	MemberID    string `json:"member_id"`
	DisplayName string `json:"display_name"`
}

type ProjectCollectionDiscoveryMembersPage struct {
	Items          []ProjectCollectionDiscoveryMember `json:"items"`
	NextCursor     string                             `json:"next_cursor"`
	OrganizationID string                             `json:"organization_id"`
}

// ProjectCollectionDiscoveryMemberResolver is used by non-SQL stores in tests.
// memberID > 0 requests one exact peer; memberID == 0 returns peers after afterID.
type ProjectCollectionDiscoveryMemberResolver func(context.Context, int64, int64, int64, int) ([]ProjectCollectionDiscoveryMember, error)

type projectCollectionDiscoveryRow struct {
	item   DiscoveredProjectCollection
	cursor Record
}

func (s *Service) DiscoverProjectCollections(ctx context.Context, scope Scope, cursor string, limit int, memberID ...int64) (ProjectCollectionDiscoveryPage, error) {
	out := ProjectCollectionDiscoveryPage{Items: []DiscoveredProjectCollection{}, Scope: "organization"}
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	query, err := nativeReferenceQuery(Scope{}, cursor, limit)
	if err != nil {
		return out, err
	}
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	selected := int64(0)
	if len(memberID) > 0 {
		selected = memberID[0]
	}
	if selected < 0 {
		return out, fail(400, "成员标识无效")
	}
	err = s.readTransaction(readCtx, func(r Repository) error {
		organizationID, err := s.projectCollectionDiscoveryOrganization(readCtx, r, scope.Actor)
		if err != nil {
			return err
		}
		out.OrganizationID = strconv.FormatInt(organizationID, 10)
		if selected > 0 {
			out.SelectedMember, err = s.projectCollectionDiscoveryMember(readCtx, r, scope.Actor, organizationID, selected)
			if err != nil || out.SelectedMember == nil {
				return err
			}
		}
		var rows []projectCollectionDiscoveryRow
		if indexed, ok := r.(interface {
			discoverProjectCollections(actor, organizationID, memberID int64, query RecordQuery) ([]projectCollectionDiscoveryRow, error)
		}); ok {
			rows, err = indexed.discoverProjectCollections(scope.Actor, organizationID, selected, query)
		} else {
			rows, err = s.discoverProjectCollectionsInMemory(readCtx, boundedQueryRepository(r), scope.Actor, selected, query)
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

func (s *Service) projectCollectionDiscoveryMember(ctx context.Context, r Repository, actor, organizationID, memberID int64) (*ProjectCollectionDiscoveryMember, error) {
	if indexed, ok := repositoryRoot(r).(interface {
		discoverProjectCollectionMember(actor, organizationID, memberID int64) (*ProjectCollectionDiscoveryMember, error)
	}); ok {
		return indexed.discoverProjectCollectionMember(actor, organizationID, memberID)
	}
	if s.ResolveCollectionDiscoveryMembers == nil {
		return nil, nil
	}
	members, err := s.ResolveCollectionDiscoveryMembers(ctx, actor, memberID, 0, 1)
	if err != nil || len(members) != 1 || members[0].MemberID != strconv.FormatInt(memberID, 10) {
		return nil, err
	}
	members[0].DisplayName = safeDiscoveryMemberName(members[0].DisplayName, memberID)
	return &members[0], nil
}

func (s *Service) ProjectCollectionDiscoveryMembers(ctx context.Context, scope Scope, cursor string, limit int) (ProjectCollectionDiscoveryMembersPage, error) {
	out := ProjectCollectionDiscoveryMembersPage{Items: []ProjectCollectionDiscoveryMember{}}
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	afterID := int64(0)
	if cursor != "" {
		var err error
		afterID, err = strconv.ParseInt(cursor, 10, 64)
		if err != nil || afterID <= 0 {
			return out, fail(400, "分页游标无效")
		}
	}
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := s.readTransaction(readCtx, func(r Repository) error {
		organizationID, err := s.projectCollectionDiscoveryOrganization(readCtx, r, scope.Actor)
		if err != nil {
			return err
		}
		out.OrganizationID = strconv.FormatInt(organizationID, 10)
		var rows []ProjectCollectionDiscoveryMember
		if indexed, ok := repositoryRoot(r).(interface {
			discoverProjectCollectionMembers(actor, organizationID, afterID int64, limit int) ([]ProjectCollectionDiscoveryMember, error)
		}); ok {
			rows, err = indexed.discoverProjectCollectionMembers(scope.Actor, organizationID, afterID, limit+1)
		} else if s.ResolveCollectionDiscoveryMembers != nil {
			rows, err = s.ResolveCollectionDiscoveryMembers(readCtx, scope.Actor, 0, afterID, limit+1)
		}
		if err != nil {
			return err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			out.NextCursor = rows[len(rows)-1].MemberID
		}
		out.Items = append(out.Items, rows...)
		return nil
	})
	if err != nil {
		log.Printf("[tracking] project_collection_discovery_members_read_failed actor=%d cursor_set=%t limit=%d error_type=%T", scope.Actor, cursor != "", limit, err)
	}
	return out, err
}

func (s *Service) projectCollectionDiscoveryOrganization(ctx context.Context, r Repository, actor int64) (int64, error) {
	if indexed, ok := repositoryRoot(r).(interface {
		discoverProjectCollectionOrganization(actor int64, now time.Time) (int64, error)
	}); ok {
		return indexed.discoverProjectCollectionOrganization(actor, s.Now())
	}
	if s.ResolveCollectionDiscoveryOrganization == nil {
		return 0, fail(403, "当前账号不在有效组织中")
	}
	id, err := s.ResolveCollectionDiscoveryOrganization(ctx, actor)
	if err != nil {
		return 0, err
	}
	if id <= 0 {
		return 0, fail(403, "当前账号不在有效组织中")
	}
	return id, nil
}

const projectCollectionDiscoveryOrganizationSQL = `SELECT organization.id
 FROM workbench_organization_members viewer_membership
 JOIN workbench_organizations organization ON organization.id=viewer_membership.organization_id AND organization.enabled=TRUE
  AND organization.starts_at_ms<=? AND organization.expires_at_ms>?
 JOIN users viewer ON viewer.id=viewer_membership.user_id AND viewer.user_type='miniprogram'
  AND COALESCE(viewer.status,'active')='active' AND COALESCE(viewer.merge_status,'normal')<>'merged_source'
 WHERE viewer_membership.user_id=? AND viewer_membership.enabled=TRUE`

const projectCollectionDiscoveryPeerSQL = `SELECT author.id,COALESCE(profile.nickname,'') AS nickname
 FROM workbench_organization_members author_membership
 JOIN users author ON author.id=author_membership.user_id AND author.user_type='miniprogram'
  AND COALESCE(author.status,'active')='active' AND COALESCE(author.merge_status,'normal')<>'merged_source'
 LEFT JOIN user_profiles profile ON profile.user_id=author.id
 WHERE author_membership.organization_id=? AND author_membership.enabled=TRUE AND author.id<>?`

// The published-card projection is shared by public discovery and the team
// mixed stream. The team stream appends extra eligibility predicates before
// ORDER BY/LIMIT, so an ineligible row can never consume a page slot.
const projectCollectionDiscoverySelect = `SELECT v.record_id,v.owner_id,DATE_FORMAT(v.occurred_at,'%Y-%m-%d %H:%i:%s.%f'),
 v.content_id,JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.title')),
 COALESCE(JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.description')),''),
 JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.version')),
 JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.published_at')),
 JSON_LENGTH(JSON_EXTRACT(v.payload,'$.items')),
 COALESCE(JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.cover.media_id')),''),
 author_scope.id,author_scope.nickname,
 (SELECT item.position_number - 1
  FROM JSON_TABLE(v.payload, '$.items[*]' COLUMNS (
    position_number FOR ORDINALITY,
    media_id VARCHAR(128) PATH '$.cover.media_id'
  )) AS item
  WHERE BINARY item.media_id=BINARY JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.cover.media_id'))
  ORDER BY ((item.position_number - 1)=JSON_EXTRACT(v.payload,'$.cover_item_index')) DESC, item.position_number
  LIMIT 1)`

const projectCollectionDiscoveryFrom = ` FROM tracking_records v
 JOIN tracking_records m ON m.tenant_id=v.tenant_id AND m.kind=? AND m.record_id=v.content_id AND m.owner_id=v.owner_id`

const projectCollectionDiscoveryAuthorJoin = ` JOIN (` + projectCollectionDiscoveryPeerSQL + `) author_scope
  ON author_scope.id=CAST(JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.creator_actor')) AS SIGNED)`

// Match the current published version and its creator's membership before applying the page limit.
const projectCollectionDiscoveryWhere = ` WHERE v.tenant_id=? AND v.kind=? AND v.session_id=''
  AND JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.status'))='published'
  AND JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.status')) IN ('published','published_chapters')
  AND JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.collection_id'))=m.record_id
  AND JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.collection_id'))=v.content_id
  AND JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.owner_id'))=m.owner_id
  AND JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.owner_id'))=v.owner_id
  AND JSON_EXTRACT(m.payload,'$.version')=JSON_EXTRACT(v.payload,'$.version')
  AND v.record_id=CONCAT(v.content_id,':',JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.version')))
  AND CAST(JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.creator_actor')) AS SIGNED)>0`

const projectCollectionDiscoverySQL = projectCollectionDiscoverySelect + projectCollectionDiscoveryFrom +
	projectCollectionDiscoveryAuthorJoin + projectCollectionDiscoveryWhere

func (r *sqlRepo) discoverProjectCollectionOrganization(actor int64, now time.Time) (int64, error) {
	var organizationID int64
	err := r.tx.QueryRowContext(r.ctx, projectCollectionDiscoveryOrganizationSQL, now.UnixMilli(), now.UnixMilli(), actor).Scan(&organizationID)
	if err == sql.ErrNoRows {
		return 0, fail(403, "当前账号不在有效组织中")
	}
	if err != nil {
		return 0, err
	}
	return organizationID, nil
}

func (r *sqlRepo) discoverProjectCollections(actor, organizationID, memberID int64, query RecordQuery) ([]projectCollectionDiscoveryRow, error) {
	return r.queryProjectCollectionDiscoveryRows(projectCollectionDiscoverySQL,
		[]any{projectCollectionKind, organizationID, actor, r.tenant, projectCollectionVersionKind}, memberID, query)
}

// queryProjectCollectionDiscoveryRows appends the shared member/cursor/order
// tail and scans the shared projection, so public discovery and the team mixed
// stream keep identical decoding and cursor semantics.
func (r *sqlRepo) queryProjectCollectionDiscoveryRows(statement string, args []any, memberID int64, query RecordQuery) ([]projectCollectionDiscoveryRow, error) {
	if memberID > 0 {
		statement += " AND author_scope.id=?"
		args = append(args, memberID)
	}
	if query.hasBeforeCursor() {
		statement += " AND (v.occurred_at<? OR (v.occurred_at=? AND BINARY v.record_id<BINARY ?))"
		// DATETIME has no timezone. Bind its canonical UTC wall-clock string so
		// go-sql-driver cannot shift the cursor through the connection location.
		before := query.BeforeAt.UTC().Format("2006-01-02 15:04:05.999999")
		args = append(args, before, before, query.BeforeID)
	}
	statement += " ORDER BY v.occurred_at DESC,BINARY v.record_id DESC LIMIT ?"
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
		if err = rows.Scan(&row.cursor.ID, &row.cursor.Owner, &cursorAt, &item.ID, &item.Title, &item.Description, &item.Version, &publishedAt, &item.ItemCount, &coverMediaID, &item.CuratorID, &item.AuthorName, &coverItemIndex); err != nil {
			return nil, err
		}
		item.AuthorID = strconv.FormatInt(item.CuratorID, 10)
		item.AuthorName = safeDiscoveryMemberName(item.AuthorName, item.CuratorID)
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

const projectCollectionDiscoveryMembersSQL = projectCollectionDiscoveryPeerSQL + ` AND author.id>?
 ORDER BY author.id LIMIT ?`

const projectCollectionDiscoveryMemberSQL = projectCollectionDiscoveryPeerSQL + ` AND author.id=? LIMIT 1`

func (r *sqlRepo) discoverProjectCollectionMember(actor, organizationID, memberID int64) (*ProjectCollectionDiscoveryMember, error) {
	var id int64
	var item ProjectCollectionDiscoveryMember
	err := r.tx.QueryRowContext(r.ctx, projectCollectionDiscoveryMemberSQL, organizationID, actor, memberID).Scan(&id, &item.DisplayName)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query selected project collection discovery member: %w", err)
	}
	item.MemberID = strconv.FormatInt(id, 10)
	item.DisplayName = safeDiscoveryMemberName(item.DisplayName, id)
	return &item, nil
}

func (r *sqlRepo) discoverProjectCollectionMembers(actor, organizationID, afterID int64, limit int) ([]ProjectCollectionDiscoveryMember, error) {
	rows, err := r.tx.QueryContext(r.ctx, projectCollectionDiscoveryMembersSQL, organizationID, actor, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("query project collection discovery members: %w", err)
	}
	defer rows.Close()
	out := make([]ProjectCollectionDiscoveryMember, 0, limit)
	for rows.Next() {
		var id int64
		var item ProjectCollectionDiscoveryMember
		if err = rows.Scan(&id, &item.DisplayName); err != nil {
			return nil, fmt.Errorf("scan project collection discovery member: %w", err)
		}
		item.MemberID = strconv.FormatInt(id, 10)
		item.DisplayName = safeDiscoveryMemberName(item.DisplayName, id)
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read project collection discovery members: %w", err)
	}
	return out, nil
}

// Small test and in-memory repositories apply the same current-master checks.
func (s *Service) discoverProjectCollectionsInMemory(ctx context.Context, r Repository, actor, memberID int64, query RecordQuery, eligible ...func(projectCollectionStored) bool) ([]projectCollectionDiscoveryRow, error) {
	if s.ResolveCollectionDiscoveryMembers == nil {
		return []projectCollectionDiscoveryRow{}, nil
	}
	masters, err := r.List(projectCollectionKind)
	if err != nil {
		return nil, err
	}
	current := make(map[string]projectCollectionStored, len(masters))
	names := map[int64]string{}
	for _, row := range masters {
		var master projectCollectionStored
		if json.Unmarshal(row.Payload, &master) != nil {
			return nil, ErrUnavailable
		}
		if master.ID == row.ID && master.Owner == row.Owner && master.Status == "published" && master.CreatorActor > 0 && master.CreatorActor != actor && (memberID == 0 || memberID == master.CreatorActor) {
			if _, checked := names[master.CreatorActor]; !checked {
				members, resolveErr := s.ResolveCollectionDiscoveryMembers(ctx, actor, master.CreatorActor, 0, 1)
				if resolveErr != nil {
					return nil, resolveErr
				}
				if len(members) == 1 && members[0].MemberID == strconv.FormatInt(master.CreatorActor, 10) {
					names[master.CreatorActor] = safeDiscoveryMemberName(members[0].DisplayName, master.CreatorActor)
				}
			}
			if names[master.CreatorActor] != "" {
				current[row.ID] = master
			}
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
		// The team stream applies its eligibility before the page limit, exactly
		// like the SQL predicate that runs before ORDER BY/LIMIT.
		if len(eligible) > 0 && !eligible[0](master) {
			continue
		}
		var version publishedProjectCollectionStored
		if json.Unmarshal(row.Payload, &version) != nil {
			return nil, ErrUnavailable
		}
		if version.ID != master.ID || version.Owner != master.Owner || version.Version != master.Version ||
			(version.Status != "published" && version.Status != projectCollectionChapterVersionStatus) {
			continue
		}
		out = append(out, projectCollectionDiscoveryRow{
			item: DiscoveredProjectCollection{
				CuratorID: master.CreatorActor, ID: version.ID, Title: version.Title, Description: version.Description,
				Version: version.Version, PublishedAt: version.PublishedAt, ItemCount: len(version.Items),
				AuthorID: strconv.FormatInt(master.CreatorActor, 10), AuthorName: names[master.CreatorActor], Cover: discoverySnapshotCover(version.PublishedProjectCollection),
			},
			cursor: Record{At: row.At, ID: row.ID, Owner: row.Owner},
		})
		if len(out) == query.Limit {
			break
		}
	}
	return out, nil
}

func safeDiscoveryMemberName(name string, id int64) string {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 40 || looksLikePhone(name) {
		return "成员 #" + strconv.FormatInt(id, 10)
	}
	return name
}

func looksLikePhone(value string) bool {
	if len([]rune(value)) < 8 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && !strings.ContainsRune("+ ()-", r) {
			return false
		}
	}
	return true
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
