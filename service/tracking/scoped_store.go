package tracking

import (
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
)

// A request must fail, rather than compute a plausible partial aggregate, when
// its facts exceed this in-process safety envelope. These are safety limits,
// not a claim of tested production throughput. 2026-10-29 生产校准：投影路径下
// 一次列表请求的全部辅助读取约 1 万行且随会话数线性增长，30k 为当前流量的
// ~3 倍余量；再往上应做读取去重而不是继续调大。
const maxQueryRecords = 30000
const maxQueryPayloadBytes = 32 << 20

var ErrQueryTooLarge = fail(422, "查询范围过大，请缩小时间或归属、素材、访客范围")

// RecordQuery is server constructed. Non-nil empty slices select no records;
// nil slices impose no restriction. AtThrough is inclusive, AtBefore exclusive.
// VisitorKeys selects original OR snapshot-linked identities; the fact layer
// still resolves the exact identity before exposing any result.
type RecordQuery struct {
	// CollectionSourceMetadata returns only fields needed by fixed collection
	// references. SQL excludes body/media before charging the shared read budget.
	CollectionSourceMetadata bool
	// Fixed references only use the mutable master for authorization.
	collectionSourceMaster                     bool
	CatalogMetadata                            catalogProjection
	ProjectDesigner                            int64     // Server-selected actor; filters project fact ownership before LIMIT.
	ProjectNoteActiveInvitationsAt             time.Time // Server time; excludes revoked/expired invitations before LIMIT.
	Owners, IDs, Sessions, VisitorKeys, Shares []string
	Content, View                              string
	RecordIDDigest                             string   // Only for resolving an opaque, exact-time page boundary.
	ContentIDs                                 []string // Sorted values for the indexed record content_id column.
	// ProjectNoteVersionLatest orders project-note versions by their business
	// revision before record creation time; opaque IDs are never semantic order.
	ProjectNoteVersionLatest bool
	// TitleSearch and AssetKinds are catalog predicates. SQL repositories push
	// them into the query so media/content pagination never scans a whole tenant.
	TitleSearch string
	AssetKinds  []string
	// SearchPublishedTitle resolves the latest fixed version of a content row
	// before matching its title. Only applies to a nonempty TitleSearch.
	SearchPublishedTitle bool
	// ProjectNoteActiveMembers excludes revoked memberships before paging.
	ProjectNoteActiveMembers bool
	// PublishedMaterialCandidates keeps only content rows that can still be a
	// published material (not read-only, version >= 1, not revoked), so the
	// material picker pages through candidates with Limit and a cursor instead
	// of reading every content of the owner. Everything else is still checked
	// per candidate by the service.
	PublishedMaterialCandidates bool
	// Private project search/status predicates apply before keyset pagination.
	ProjectSearch, ProjectStatus string
	// Types narrows kind="event" scans to payloads whose event_type is listed.
	// It must be pushed into the SQL WHERE clause: scanning a share-covered
	// session set without it pulls every filler segment into the read budget
	// (the 2026-10-29 422 incident).
	Types                                     []string
	AtFrom, AtBefore, AtThrough, IdentityAsOf time.Time
	CatalogAsOf                               time.Time // Immutable catalog membership; never mutable occurred_at.
	// ExactVisitors disables identity-link expansion. It is used when a server
	// selected principal (for example Share.Sharer) must match exactly.
	ExactVisitors bool
	// ExcludeVisitorKeys drops rows whose original visitor key is listed. The
	// workbench uses it to skip the designer's own visits inside SQL: those rows
	// are the larger half of one designer's events and never become cards.
	ExcludeVisitorKeys []string
	// ShareScope filters the issuer organization before the sharer's page limit.
	ShareScope *Scope
	// ExcludeHiddenShares affects only the sharer's management list.
	ExcludeHiddenShares bool
	// ExcludePreparedShares keeps only share rows that are not preheated tokens.
	// Forward counting reads real shares by creation window and resolves preheated
	// tokens by their share_intent IDs, so preheat volume never enters the read budget.
	// It must be pushed into the SQL WHERE clause for the same reason as Types.
	ExcludePreparedShares bool
	// Candidate IDs only. The caller still checks the actual accepted view,
	// version, time, actor and authorization before exposing any traffic.
	PreparedWithViewSince time.Time
	// WithoutExactSummary keeps only rows whose session lacks a complete
	// projection without a legacy deferred marker. Current projections include
	// future accepted events and create all their buckets; BuiltAt gates their use.
	WithoutExactSummary bool
	// Limit caps the rows returned (0: only the read budget applies). A cursor
	// (AfterAt, AfterID) resumes after a row of the same ORDER BY occurred_at,
	// record_id ordering, so a caller can page through a result larger than the
	// read budget in separate transactions.
	Limit   int
	AfterAt time.Time
	AfterID string
	// Descending plus BeforeAt/BeforeID provides newest-first keyset paging.
	// It is intentionally opt-in so established ascending callers do not move.
	Descending bool
	BeforeAt   time.Time
	BeforeID   string
}

func (q RecordQuery) hasAfterCursor() bool  { return q.AfterID != "" || !q.AfterAt.IsZero() }
func (q RecordQuery) hasBeforeCursor() bool { return q.BeforeID != "" || !q.BeforeAt.IsZero() }
func (q RecordQuery) hasCursor() bool       { return q.hasAfterCursor() || q.hasBeforeCursor() }

// pageRecords is the portable way to read one page. Repositories (and test
// doubles) that ignore Limit or the cursor still return exactly the same page,
// because the result is ordered, resumed and truncated here as well.
func pageRecords(r Repository, kind string, q RecordQuery) ([]Record, error) {
	rows, err := scopedRecords(r, kind, q)
	if err != nil {
		return nil, err
	}
	if q.ProjectNoteVersionLatest {
		rows, err = orderProjectNoteVersionRecords(rows, q.Descending)
		if err != nil {
			return nil, err
		}
	} else {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].At.Equal(rows[j].At) {
				if q.Descending {
					return rows[i].ID > rows[j].ID
				}
				return rows[i].ID < rows[j].ID
			}
			if q.Descending {
				return rows[i].At.After(rows[j].At)
			}
			return rows[i].At.Before(rows[j].At)
		})
	}
	if q.hasCursor() {
		kept := rows[:0]
		for _, row := range rows {
			if rowMatchesCursor(row, q) {
				kept = append(kept, row)
			}
		}
		rows = kept
	}
	if q.Limit > 0 && len(rows) > q.Limit {
		rows = rows[:q.Limit]
	}
	return rows, nil
}

func orderProjectNoteVersionRecords(rows []Record, descending bool) ([]Record, error) {
	revisions := make(map[string]int, len(rows))
	for _, row := range rows {
		var version ProjectNoteVersion
		if err := json.Unmarshal(row.Payload, &version); err != nil {
			return nil, ErrUnavailable
		}
		revisions[row.ID] = version.Revision
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if revisions[rows[i].ID] != revisions[rows[j].ID] {
			if descending {
				return revisions[rows[i].ID] > revisions[rows[j].ID]
			}
			return revisions[rows[i].ID] < revisions[rows[j].ID]
		}
		if descending {
			return rows[i].At.After(rows[j].At)
		}
		return rows[i].At.Before(rows[j].At)
	})
	return rows, nil
}
func rowAfterCursor(row Record, q RecordQuery) bool {
	return row.At.After(q.AfterAt) || row.At.Equal(q.AfterAt) && row.ID > q.AfterID
}
func rowBeforeCursor(row Record, q RecordQuery) bool {
	return row.At.Before(q.BeforeAt) || row.At.Equal(q.BeforeAt) && row.ID < q.BeforeID
}
func rowMatchesCursor(row Record, q RecordQuery) bool {
	return (!q.hasAfterCursor() || rowAfterCursor(row, q)) && (!q.hasBeforeCursor() || rowBeforeCursor(row, q))
}

type ScopedRecordLister interface {
	ListScoped(kind string, q RecordQuery) ([]Record, error)
}

type readBudget struct {
	rows, bytes int
	lastKind    string
	err         error
}

func (b *readBudget) reject() error { b.err = ErrQueryTooLarge; return b.err }
func (b *readBudget) consume(row Record) error {
	if b.err != nil {
		return b.err
	}
	b.rows++
	b.bytes += len(row.Payload)
	b.lastKind = row.Kind
	if b.rows > maxQueryRecords || b.bytes > maxQueryPayloadBytes {
		return b.reject()
	}
	return nil
}

// Query endpoints share one budget over their primary facts, enrichment facts,
// and point lookups. SQL repositories also apply it to non-query callers.
type queryRepository struct {
	Repository
	budget readBudget
}

func boundedQueryRepository(r Repository) Repository {
	if _, ok := r.(*queryRepository); ok {
		return r
	}
	if _, indexed := r.(ScopedRecordLister); !indexed {
		r = &memoryQuerySnapshot{Repository: r, lists: map[string][]Record{}}
	}
	return &queryRepository{Repository: r}
}

// repositoryRoot exposes the concrete repository under the bounded query
// facade. Server-only lookups that live on the store (organization and member
// resolution) must see the SQL implementation, not the wrapper.
func repositoryRoot(r Repository) Repository {
	for {
		switch value := r.(type) {
		case *queryRepository:
			r = value.Repository
		case *memoryQuerySnapshot:
			r = value.Repository
		default:
			return r
		}
	}
}
func (r *queryRepository) Get(kind, id string) (Record, error) {
	if r.budget.err != nil {
		return Record{}, r.budget.err
	}
	row, err := r.Repository.Get(kind, id)
	if err == nil {
		err = r.budget.consume(row)
	}
	if errors.Is(err, ErrQueryTooLarge) {
		r.budget.reject()
	}
	return row, err
}
func (r *queryRepository) List(kind string) ([]Record, error) {
	return r.ListScoped(kind, RecordQuery{})
}
func (r *queryRepository) ListSession(kind, session string) ([]Record, error) {
	return r.ListScoped(kind, RecordQuery{Sessions: []string{session}})
}
func (r *queryRepository) ListScoped(kind string, q RecordQuery) ([]Record, error) {
	if r.budget.err != nil {
		return nil, r.budget.err
	}
	rows, err := scopedRecords(r.Repository, kind, q)
	if errors.Is(err, ErrQueryTooLarge) {
		r.budget.reject()
	}
	if err != nil {
		return nil, err
	}
	// The SQL scanner and the in-memory fallback both apply the collection
	// allowlist before their own budgets. Other listers can return full rows.
	project := true
	if q.CollectionSourceMetadata && q.CatalogMetadata == fullCatalog {
		switch r.Repository.(type) {
		case *sqlRepo, *memoryQuerySnapshot:
			project = false
		}
	}
	for index, row := range rows {
		if project {
			row, err = q.projectMetadata(row)
			if err != nil {
				return nil, err
			}
			rows[index] = row
		}
		if err = r.budget.consume(row); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func includes(values []string, value string) bool {
	if values == nil {
		return true
	}
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
func queryHasNoRows(q RecordQuery) bool {
	return q.Owners != nil && len(q.Owners) == 0 || q.IDs != nil && len(q.IDs) == 0 || q.Sessions != nil && len(q.Sessions) == 0 || q.VisitorKeys != nil && len(q.VisitorKeys) == 0 || q.Shares != nil && len(q.Shares) == 0 || q.ContentIDs != nil && len(q.ContentIDs) == 0
}

// The fallback is for small in-memory/test repositories. Production SQL uses
// ListScoped, so filtering happens before JSON rows enter Go memory.
func scopedRecords(r Repository, kind string, q RecordQuery) ([]Record, error) {
	if queryHasNoRows(q) {
		return []Record{}, nil
	}
	if indexed, ok := r.(ScopedRecordLister); ok {
		return indexed.ListScoped(kind, q)
	}
	limit := q.Limit
	if q.ProjectNoteVersionLatest {
		limit = 0
	}
	rows, err := r.List(kind)
	if err != nil {
		return nil, err
	}
	if limit > 0 {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].At.Equal(rows[j].At) {
				if q.Descending {
					return rows[i].ID > rows[j].ID
				}
				return rows[i].ID < rows[j].ID
			}
			if q.Descending {
				return rows[i].At.After(rows[j].At)
			}
			return rows[i].At.Before(rows[j].At)
		})
	}
	out := []Record{}
	budget := readBudget{}
	// Legacy share records carry the authoritative ID in JSON. Index the
	// requested values, but still validate every payload as before.
	var shares map[string]bool
	if kind == "share" && len(q.Shares) >= 16 {
		shares = make(map[string]bool, len(q.Shares))
		for _, id := range q.Shares {
			shares[id] = true
		}
	}
	for _, row := range rows {
		match, err := matchRecord(r, row, q, shares)
		if err != nil {
			return nil, err
		}
		if !match {
			continue
		}
		row, err = q.projectMetadata(row)
		if err != nil {
			return nil, err
		}
		if err = budget.consume(row); err != nil {
			return nil, err
		}
		if len(out) == 0 && kind == "event" && limit > 0 {
			out = make([]Record, 0, min(limit, len(rows), 5000))
		}
		out = append(out, row)
		if limit > 0 && len(out) == limit {
			break
		}
	}
	return out, nil
}

func (q RecordQuery) projectMetadata(row Record) (Record, error) {
	if q.CatalogMetadata != fullCatalog && (row.Kind == "content" || row.Kind == "legacy_catalog") {
		return projectCatalogRecord(row, q.CatalogMetadata)
	}
	if q.CollectionSourceMetadata {
		if q.collectionSourceMaster && row.Kind == "content" {
			var master collectionSourceMaster
			if json.Unmarshal(row.Payload, &master) != nil {
				return row, ErrUnavailable
			}
			row.Payload = marshal(master)
			return row, nil
		}
		return projectCollectionMetadataRecord(row)
	}
	return row, nil
}
func matchesRecordQuery(r Repository, row Record, q RecordQuery) (bool, error) {
	return matchRecord(r, row, q, nil)
}
func matchRecord(r Repository, row Record, q RecordQuery, shares map[string]bool) (bool, error) {
	if !includes(q.Owners, row.Owner) || !includes(q.IDs, row.ID) || q.RecordIDDigest != "" && hash(row.ID) != q.RecordIDDigest {
		return false, nil
	}
	// 预热排除只对分享记录有意义：其它类型与 SQL 的 1=0 一样一行都不返回。
	if (q.ExcludePreparedShares || !q.PreparedWithViewSince.IsZero()) && row.Kind != "share" {
		return false, nil
	}
	if q.ProjectDesigner > 0 {
		var fact struct {
			ProjectID string `json:"project_id"`
		}
		if json.Unmarshal(row.Payload, &fact) != nil {
			return false, ErrUnavailable
		}
		p, err := projectNoteLoadProjectRaw(r, fact.ProjectID)
		if err != nil {
			var missing *Error
			if errors.As(err, &missing) && missing.Status == 404 {
				return false, nil
			}
			return false, err
		}
		if p.DesignerID != q.ProjectDesigner || p.Owner != row.Owner {
			return false, nil
		}
	}
	// SQL DATETIME(6) truncates sub-microsecond precision. Use equally broad
	// index bounds in memory; exact event and business-day clipping follows.
	if !q.AtFrom.IsZero() && row.At.Before(q.AtFrom.Truncate(time.Microsecond)) {
		return false, nil
	}
	if !q.AtBefore.IsZero() && !row.At.Before(ceilMicrosecond(q.AtBefore)) {
		return false, nil
	}
	if !q.AtThrough.IsZero() && row.At.Truncate(time.Microsecond).After(q.AtThrough.Truncate(time.Microsecond)) {
		return false, nil
	}
	if q.hasCursor() && !rowMatchesCursor(row, q) {
		return false, nil
	}
	// Apply authoritative scalar predicates before touching JSON. This keeps
	// unrelated large event payloads out of the fallback budget just as SQL WHERE
	// does. JSON-only legacy relationships remain bounded before decoding.
	if q.ContentIDs != nil {
		if _, included := slices.BinarySearch(q.ContentIDs, row.Content); !included {
			return false, nil
		}
	}
	if q.Content != "" && row.Kind != "content" && row.Kind != "legacy_catalog" && row.Content != q.Content {
		return false, nil
	}
	switch row.Kind {
	case "entry", "session", "share", "view_binding":
	case "identity":
		if !includes(q.Sessions, row.ID) {
			return false, nil
		}
	default:
		if !includes(q.Sessions, row.Session) {
			return false, nil
		}
	}
	if row.Kind != "share" && row.Kind != "share_request" && !includes(q.Shares, row.Share) {
		return false, nil
	}
	if len(row.Payload) > maxQueryPayloadBytes {
		return false, ErrQueryTooLarge
	}
	if q.ProjectNoteActiveMembers {
		if row.Kind != projectNoteMemberKind {
			return false, nil
		}
		var member ProjectNoteMember
		if json.Unmarshal(row.Payload, &member) != nil {
			return false, ErrUnavailable
		}
		if !member.Active {
			return false, nil
		}
	}
	if q.PublishedMaterialCandidates {
		if row.Kind != "content" {
			return false, nil
		}
		var content Content
		if json.Unmarshal(row.Payload, &content) != nil {
			return false, ErrUnavailable
		}
		if content.ReadOnly || content.Version < 1 || content.Status == "revoked" {
			return false, nil
		}
	}
	if !q.ProjectNoteActiveInvitationsAt.IsZero() {
		if row.Kind != projectNoteInvitationKind {
			return false, nil
		}
		var invitation ProjectNoteInvitation
		if json.Unmarshal(row.Payload, &invitation) != nil {
			return false, ErrUnavailable
		}
		if invitation.Revoked || !q.ProjectNoteActiveInvitationsAt.Before(invitation.ExpiresAt) {
			return false, nil
		}
	}
	if q.TitleSearch != "" || q.AssetKinds != nil {
		switch row.Kind {
		case "media":
			var asset Asset
			if json.Unmarshal(row.Payload, &asset) != nil {
				return false, ErrUnavailable
			}
			if (q.TitleSearch != "" && !strings.Contains(strings.ToLower(asset.Title), strings.ToLower(q.TitleSearch))) || !includes(q.AssetKinds, asset.Kind) {
				return false, nil
			}
		case "content":
			var content Content
			if json.Unmarshal(row.Payload, &content) != nil {
				return false, ErrUnavailable
			}
			title := content.Title
			if q.TitleSearch != "" && q.SearchPublishedTitle {
				if content.Version < 1 {
					return false, nil
				}
				version, err := r.Get("version", contentKey(row.ID, content.Version))
				if errors.Is(err, ErrNotFound) {
					return false, nil
				}
				if err != nil {
					return false, err
				}
				var published Content
				if version.Owner != row.Owner || json.Unmarshal(version.Payload, &published) != nil {
					return false, ErrUnavailable
				}
				title = published.Title
			}
			if (q.TitleSearch != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(q.TitleSearch))) || q.AssetKinds != nil {
				return false, nil
			}
		default:
			return false, nil
		}
	}
	if !q.CatalogAsOf.IsZero() && (row.Kind == "content" || row.Kind == "legacy_catalog") {
		var c struct {
			CreatedAt *time.Time `json:"created_at"`
		}
		if json.Unmarshal(row.Payload, &c) != nil {
			return false, ErrUnavailable
		}
		if catalogCreatedAt(Content{CreatedAt: c.CreatedAt}, row.At).After(q.CatalogAsOf) {
			return false, nil
		}
	}
	original, session, share := row.Visitor, row.Session, row.Share
	// Legacy entry/share records did not populate their denormalized columns.
	// Select their established JSON fields, never silently skip dependencies.
	switch row.Kind {
	case "entry", "session":
		if q.VisitorKeys != nil || q.Sessions != nil || q.ExcludeVisitorKeys != nil {
			var en Entry
			if json.Unmarshal(row.Payload, &en) != nil {
				return false, ErrUnavailable
			}
			original, session = en.Visitor, en.Session
		}
	case "identity":
		session = row.ID
		if q.VisitorKeys != nil || q.ExcludeVisitorKeys != nil {
			var link map[string]string
			if json.Unmarshal(row.Payload, &link) != nil {
				return false, ErrUnavailable
			}
			original = link["visitor_key"]
		}
	case "share":
		if q.ShareScope != nil || q.VisitorKeys != nil || q.Shares != nil || q.Sessions != nil || q.ExcludeHiddenShares || q.ExcludePreparedShares || !q.PreparedWithViewSince.IsZero() || q.ExcludeVisitorKeys != nil {
			var sh Share
			if json.Unmarshal(row.Payload, &sh) != nil {
				return false, ErrUnavailable
			}
			if q.ShareScope != nil && !q.ShareScope.allowsShareOrganization(sh, row.At) {
				return false, nil
			}
			if q.ExcludeHiddenShares && sh.HiddenFromMyShares {
				return false, nil
			}
			if !q.PreparedWithViewSince.IsZero() {
				if q.AtThrough.IsZero() || !sh.Prepared || row.Share == "" || q.VisitorKeys != nil && !includes(q.VisitorKeys, sh.Sharer) {
					return false, nil
				}
				events, err := scopedRecords(r, "event", RecordQuery{Owners: []string{row.Owner}, Shares: []string{row.Share}, Types: []string{"page_view"}, AtFrom: q.PreparedWithViewSince, AtThrough: q.AtThrough, Limit: 1})
				if err != nil || len(events) == 0 {
					return false, err
				}
			}
			if q.ExcludePreparedShares && sh.Prepared {
				return false, nil
			}
			original, share, session = sh.Sharer, sh.ID, sh.Session
		}
	case "view_binding":
		if q.Sessions != nil {
			var binding map[string]string
			if json.Unmarshal(row.Payload, &binding) != nil {
				return false, ErrUnavailable
			}
			session = binding["session"]
		}
	case "share_request":
		if q.Shares != nil {
			var request map[string]json.RawMessage
			if json.Unmarshal(row.Payload, &request) != nil {
				return false, ErrUnavailable
			}
			if b, ok := request["share_id"]; ok && json.Unmarshal(b, &share) != nil {
				return false, ErrUnavailable
			}
		}
	}
	// 与 SQL 的 NOT IN 一致：只看原始访客键，不展开身份链接。
	if len(q.ExcludeVisitorKeys) > 0 && includes(q.ExcludeVisitorKeys, original) {
		return false, nil
	}
	if !includes(q.Sessions, session) || (shares != nil && !shares[share]) || (shares == nil && !includes(q.Shares, share)) {
		return false, nil
	}
	content := row.Content
	view := ""
	if (row.Kind == "content" || row.Kind == "legacy_catalog") && q.Content != "" {
		var c Content
		if json.Unmarshal(row.Payload, &c) != nil {
			return false, ErrUnavailable
		}
		content = c.ID
	}
	if row.Kind == "daily_summary" && (q.View != "" || q.VisitorKeys != nil) {
		var x DailySummary
		if json.Unmarshal(row.Payload, &x) != nil {
			return false, ErrUnavailable
		}
		original, view = x.OriginalVisitor, x.View.ID
	}
	if row.Kind == "event" && (q.View != "" || len(q.Types) > 0) {
		var x Event
		if json.Unmarshal(row.Payload, &x) != nil {
			return false, ErrUnavailable
		}
		if q.View != "" {
			view = x.View
		}
		if len(q.Types) > 0 && !includes(q.Types, x.Type) {
			return false, nil
		}
	}
	if q.Content != "" && content != q.Content || q.View != "" && view != q.View {
		return false, nil
	}
	if q.VisitorKeys != nil && !includes(q.VisitorKeys, original) && !(row.Kind == "daily_summary" && includes(q.VisitorKeys, row.Visitor)) {
		if q.ExactVisitors {
			return false, nil
		}
		rec, err := r.Get("identity", session)
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !q.IdentityAsOf.IsZero() && rec.At.After(q.IdentityAsOf) {
			return false, nil
		}
		var link map[string]string
		if json.Unmarshal(rec.Payload, &link) != nil {
			return false, ErrUnavailable
		}
		if link["original_visitor_key"] != original || !strings.HasPrefix(link["visitor_key"], "u:") || !includes(q.VisitorKeys, link["visitor_key"]) {
			return false, nil
		}
	}
	if q.WithoutExactSummary {
		state, err := decode[summaryState](r, "summary_state", session)
		if err == nil && state.Complete && state.DeferredFrom == nil {
			return false, nil
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return false, err
		}
	}
	if q.ProjectSearch != "" || q.ProjectStatus != "" {
		if row.Kind != projectNoteProjectKind {
			return false, nil
		}
		var project ProjectNoteProject
		if json.Unmarshal(row.Payload, &project) != nil {
			return false, ErrUnavailable
		}
		if q.ProjectStatus != "" && projectNoteNormalizeProject(project).Status != q.ProjectStatus {
			return false, nil
		}
		if search := strings.ToLower(q.ProjectSearch); search != "" &&
			!strings.Contains(strings.ToLower(project.Name), search) &&
			!strings.Contains(strings.ToLower(project.Location), search) &&
			!strings.Contains(strings.ToLower(project.Style), search) {
			return false, nil
		}
	}
	return true, nil
}
func ceilMicrosecond(t time.Time) time.Time {
	x := t.Truncate(time.Microsecond)
	if x.Before(t) {
		x = x.Add(time.Microsecond)
	}
	return x
}
func permittedOwners(scope Scope, owner string) []string {
	out := []string{}
	for _, o := range scope.Owners {
		if owner == "" || o == owner {
			out = append(out, o)
		}
	}
	return out
}

// A non-SQL fallback takes one stable in-memory snapshot per kind per request,
// rather than repeatedly invoking an unindexed full List for enrichment.
type memoryQuerySnapshot struct {
	Repository
	lists map[string][]Record
}

func (r *memoryQuerySnapshot) List(kind string) ([]Record, error) {
	if rows, ok := r.lists[kind]; ok {
		return rows, nil
	}
	rows, err := r.Repository.List(kind)
	if err == nil {
		r.lists[kind] = rows
	}
	return rows, err
}

func (r *memoryQuerySnapshot) Put(row Record) error {
	err := r.Repository.Put(row)
	if err == nil {
		delete(r.lists, row.Kind)
	}
	return err
}
func (r *memoryQuerySnapshot) Insert(row Record) error {
	err := r.Repository.Insert(row)
	if err == nil {
		delete(r.lists, row.Kind)
	}
	return err
}
func (r *memoryQuerySnapshot) Remove(kind, id string) error {
	err := r.Repository.Remove(kind, id)
	if err == nil {
		delete(r.lists, kind)
	}
	return err
}
