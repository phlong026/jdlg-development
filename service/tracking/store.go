package tracking

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Repository is always opened with a server-selected tenant. No caller-provided SQL or tenant.
type Repository interface {
	Get(kind, id string) (Record, error)
	List(kind string) ([]Record, error)
	Put(Record) error
	Insert(Record) error
	Remove(kind, id string) error
}
type Store interface {
	Transaction(context.Context, string, func(Repository) error) error
}

// ReadStore runs fn on one consistent snapshot without taking the tenant lock,
// so reads never queue behind (or block) fact acceptance. Repositories passed to
// fn reject every write; a path that must write uses Transaction instead.
type ReadStore interface {
	ReadTransaction(context.Context, string, func(Repository) error) error
}

var ErrNotFound = errors.New("not found")

// ErrReadOnly marks a write attempted inside a read transaction: a programming
// error, never a client condition.
var ErrReadOnly = errors.New("tracking read transaction cannot write")

// SQLStore shares the application's connection pool. The optional slot limits
// cap how many pool connections tracking may hold at once, waiting in Go (not
// on a held connection) when full. Nil slots mean no limit.
type SQLStore struct {
	DB                    *sql.DB
	writeSlots, readSlots chan struct{}
}

func NewSQLStore(db *sql.DB, maxWriters, maxReaders int) *SQLStore {
	s := &SQLStore{DB: db}
	if maxWriters > 0 {
		s.writeSlots = make(chan struct{}, maxWriters)
	}
	if maxReaders > 0 {
		s.readSlots = make(chan struct{}, maxReaders)
	}
	return s
}

func acquireSlot(ctx context.Context, slots chan struct{}) (func(), error) {
	if slots == nil {
		return func() {}, nil
	}
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ErrUnavailable
	}
}

type sqlRepo struct {
	ctx      context.Context
	tx       *sql.Tx
	tenant   string
	budget   readBudget
	readOnly bool
}

func (s *SQLStore) ReadTransaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	release, e := acquireSlot(ctx, s.readSlots)
	if e != nil {
		return e
	}
	defer release()
	// REPEATABLE READ gives every query in fn the same snapshot, which the tenant
	// lock used to provide by excluding writers. READ ONLY makes MySQL reject a
	// write even if the Go-side guard were bypassed.
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if e != nil {
		return e
	}
	defer tx.Rollback()
	repo := &sqlRepo{ctx: ctx, tx: tx, tenant: tenant, readOnly: true}
	if e = fn(repo); e != nil {
		return e
	}
	if repo.budget.err != nil {
		return repo.budget.err
	}
	return tx.Commit()
}

func (s *SQLStore) Transaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	release, e := acquireSlot(ctx, s.writeSlots)
	if e != nil {
		return e
	}
	defer release()
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return e
	}
	defer tx.Rollback()
	// Per-tenant serialization makes fact acceptance + identity/deletion + projection atomic.
	// Load/performance is an explicit release gate; replace with partitioned row locks after profiling.
	// Take the exclusive tenant lock in one statement. INSERT IGNORE followed by
	// SELECT FOR UPDATE lets concurrent writers both hold shared duplicate-key
	// locks and then deadlock while upgrading them.
	if _, e = tx.ExecContext(ctx, "INSERT INTO tracking_tenant_lock(tenant_id) VALUES (?) ON DUPLICATE KEY UPDATE tenant_id=VALUES(tenant_id)", tenant); e != nil {
		return e
	}
	repo := &sqlRepo{ctx: ctx, tx: tx, tenant: tenant}
	if e = fn(repo); e != nil {
		return e
	}
	if repo.budget.err != nil {
		return repo.budget.err
	}
	return tx.Commit()
}
func (r *sqlRepo) Get(kind, id string) (Record, error) {
	if r.budget.err != nil {
		return Record{}, r.budget.err
	}
	var v Record
	var b []byte
	var at string
	e := r.tx.QueryRowContext(r.ctx, `SELECT kind,record_id,owner_id,visitor_key,session_id,content_id,share_id,DATE_FORMAT(occurred_at,'%Y-%m-%d %H:%i:%s.%f'),CASE WHEN OCTET_LENGTH(payload)<=? THEN payload ELSE NULL END FROM tracking_records WHERE tenant_id=? AND kind=? AND record_id=?`, maxQueryPayloadBytes, r.tenant, kind, id).Scan(&v.Kind, &v.ID, &v.Owner, &v.Visitor, &v.Session, &v.Content, &v.Share, &at, &b)
	if e == sql.ErrNoRows {
		return v, ErrNotFound
	}
	if e != nil {
		return v, e
	}
	if b == nil {
		return v, r.budget.reject()
	}
	v.At, e = time.ParseInLocation("2006-01-02 15:04:05.999999", at, time.UTC)
	if e != nil {
		return v, e
	}
	v.Tenant = r.tenant
	v.Payload = b
	return v, r.budget.consume(v)
}
func (r *sqlRepo) List(kind string) ([]Record, error) {
	return r.ListScoped(kind, RecordQuery{})
}

const recordColumns = `r.kind,r.record_id,r.owner_id,r.visitor_key,r.session_id,r.content_id,r.share_id,DATE_FORMAT(r.occurred_at,'%Y-%m-%d %H:%i:%s.%f'),CASE WHEN OCTET_LENGTH(r.payload)<=? THEN r.payload ELSE NULL END`

// Legacy kinds keep their authoritative relationship fields in JSON. These
// expressions are fixed server strings, shared by filtering and identity joins.
func recordSessionColumn(kind string) string {
	switch kind {
	case "entry", "session", "share":
		return "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.session_id'))"
	case "identity":
		return "r.record_id"
	case "view_binding":
		return "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.session'))"
	default:
		return "r.session_id"
	}
}
func recordVisitorColumn(kind string) string {
	switch kind {
	case "entry", "session", "identity":
		return "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.visitor_key'))"
	case "share":
		return "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.sharer_id'))"
	case "daily_summary":
		return "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.original_visitor_key'))"
	default:
		return "r.visitor_key"
	}
}

// addShareIn selects share and share_request rows by share ID. New rows carry
// the ID in the indexed share_id column; rows written before that column was
// filled keep it in the payload. The payload is consulted only when the column is
// blank, so with tracking_kind_share and a backfill (share_tracking_share_lookup_up.sql)
// the lookup is an index range, and without them it is still correct.
func addShareIn(where *[]string, args *[]any, values []string) {
	if values == nil {
		return
	}
	if len(values) == 0 {
		*where = append(*where, "1=0")
		return
	}
	slots := strings.TrimSuffix(strings.Repeat("?,", len(values)), ",")
	*where = append(*where, "(r.share_id IN ("+slots+") OR (r.share_id='' AND JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.share_id')) IN ("+slots+")))")
	for i := 0; i < 2; i++ {
		for _, value := range values {
			*args = append(*args, value)
		}
	}
}
func recordShareColumn(kind string) string {
	switch kind {
	case "share", "share_request":
		return "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.share_id'))"
	default:
		return "r.share_id"
	}
}

// A single session batch avoids hundreds of parameter range checks. Match
// ASCII session IDs against the indexed column using its own UTF-8 collation.
// Keep the original comparison for legacy IDs outside the session format.
func useSessionTable(kind string, ids []string) bool {
	if (kind != "identity" && kind != "deletion_session") || len(ids) < 100 || len(ids) > sessionMetaChunk {
		return false
	}
	for _, id := range ids {
		if !validID(id) {
			return false
		}
	}
	return true
}

// scopedRecordSelection only interpolates fixed column names. Every caller value,
// including limits, is bound. Identity aliases remain tenant/session scoped.
func scopedRecordSelection(tenant, kind string, q RecordQuery, limit int) (string, []any) {
	if q.Limit > 0 && q.Limit < limit {
		limit = q.Limit
	}
	where, args := scopedRecordPredicate(tenant, kind, q)
	return " FROM tracking_records r WHERE " + where, append(args, limit)
}

func scopedRecordPredicate(tenant, kind string, q RecordQuery) (string, []any) {
	stamp := func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05.999999") }
	where := []string{"r.tenant_id=?", "r.kind=?"}
	args := []any{tenant, kind}
	addIn := func(column string, values []string) {
		if values == nil {
			return
		}
		if len(values) == 0 {
			where = append(where, "1=0")
			return
		}
		where = append(where, column+" IN ("+strings.TrimSuffix(strings.Repeat("?,", len(values)), ",")+")")
		for _, value := range values {
			args = append(args, value)
		}
	}
	if q.ProjectDesigner > 0 {
		where = append(where, "EXISTS(SELECT 1 FROM tracking_records project_owner WHERE project_owner.tenant_id=r.tenant_id AND project_owner.kind='note_project' AND project_owner.record_id=JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.project_id')) AND project_owner.owner_id=r.owner_id AND JSON_UNQUOTE(JSON_EXTRACT(project_owner.payload,'$.designer_id'))=?)")
		args = append(args, q.ProjectDesigner)
	}
	addIn("r.owner_id", q.Owners)
	if q.RecordIDDigest != "" {
		where = append(where, "SHA2(r.record_id,256)=?")
		args = append(args, q.RecordIDDigest)
	}
	if useSessionTable(kind, q.IDs) {
		where = append(where, "r.record_id IN (SELECT j.id FROM JSON_TABLE(?, '$[*]' COLUMNS(id VARCHAR(128) CHARACTER SET ascii PATH '$' ERROR ON ERROR)) AS j)")
		args = append(args, string(marshal(q.IDs)))
	} else {
		addIn("r.record_id", q.IDs)
	}
	addIn("r.content_id", q.ContentIDs)
	addIn(recordSessionColumn(kind), q.Sessions)
	if kind == "share" || kind == "share_request" {
		addShareIn(&where, &args, q.Shares)
	} else {
		addIn(recordShareColumn(kind), q.Shares)
	}
	if scope := q.ShareScope; kind == "share" && scope != nil && scope.ContentOwners != nil {
		// Match allowsShareOrganization before LIMIT, including same-owner cards.
		issuer := "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.issuer_organization_id'))"
		conditions := []string{}
		if len(scope.ContentOwners) > 0 {
			conditions = append(conditions, "r.owner_id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(scope.ContentOwners)), ",")+")")
			for _, owner := range scope.ContentOwners {
				args = append(args, owner)
			}
		}
		if scope.OrganizationID > 0 {
			conditions = append(conditions, issuer+"=?")
			args = append(args, strconv.FormatInt(scope.OrganizationID, 10))
		}
		if scope.CanUseLegacyShares() {
			conditions = append(conditions, "("+issuer+" IS NULL AND r.occurred_at>=?)")
			args = append(args, stamp(scope.LegacyShareSince))
		}
		if len(conditions) == 0 {
			conditions = append(conditions, "1=0")
		}
		where = append(where, "("+strings.Join(conditions, " OR ")+")")
	}
	if kind == "share" && q.ExcludeHiddenShares {
		hidden := "JSON_EXTRACT(r.payload,'$.hidden_from_my_shares')"
		where = append(where, "COALESCE(JSON_TYPE("+hidden+")='BOOLEAN' AND JSON_UNQUOTE("+hidden+")='true',FALSE)=FALSE")
	}
	if !q.PreparedWithViewSince.IsZero() {
		if kind != "share" || q.AtThrough.IsZero() {
			where = append(where, "1=0")
		} else {
			where = append(where, "r.share_id<>'' AND JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.prepared'))='true' AND EXISTS(SELECT 1 FROM tracking_records opened WHERE opened.tenant_id=r.tenant_id AND opened.kind='event' AND opened.owner_id=r.owner_id AND opened.share_id=r.share_id AND opened.occurred_at>=? AND opened.occurred_at<=? AND JSON_UNQUOTE(JSON_EXTRACT(opened.payload,'$.event_type'))='page_view')")
			args = append(args, stamp(q.PreparedWithViewSince), stamp(q.AtThrough))
		}
	}
	if q.ExcludePreparedShares {
		// Rows written before preheating existed carry no prepared field.
		if kind != "share" {
			where = append(where, "1=0")
		} else {
			where = append(where, "COALESCE(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.prepared')),'false')<>'true'")
		}
	}
	if q.Content != "" {
		column := "r.content_id"
		if kind == "content" || kind == "legacy_catalog" {
			column = "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.content_id'))"
		}
		where = append(where, column+"=?")
		args = append(args, q.Content)
	}
	if q.View != "" {
		path := "$.page_view_id"
		if kind == "daily_summary" {
			path = "$.page_view.page_view_id"
		}
		where = append(where, "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'"+path+"'))=?")
		args = append(args, q.View)
	}
	if q.TitleSearch != "" {
		if kind == "content" && q.SearchPublishedTitle {
			// Preserve the content catalog's owner/keyset scan. A primary-key
			// lookup resolves the title before LIMIT, using the version it links.
			where = append(where, `EXISTS (
				SELECT 1 FROM tracking_records AS published
				WHERE published.tenant_id=r.tenant_id AND published.kind='version'
				  AND published.record_id=CONCAT(r.record_id,':',JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.version')))
				  AND published.owner_id=r.owner_id
				  AND LOCATE(LOWER(?),LOWER(COALESCE(JSON_UNQUOTE(JSON_EXTRACT(published.payload,'$.title')),'')))>0
			)`)
			args = append(args, q.TitleSearch)
		} else if kind != "media" && kind != "content" {
			where = append(where, "1=0")
		} else {
			where = append(where, "LOCATE(LOWER(?),LOWER(COALESCE(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.title')),'')))>0")
			args = append(args, q.TitleSearch)
		}
	}
	if q.AssetKinds != nil {
		if kind != "media" {
			where = append(where, "1=0")
		} else {
			addIn("JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.kind'))", q.AssetKinds)
		}
	}
	if q.ProjectNoteActiveMembers {
		if kind != projectNoteMemberKind {
			where = append(where, "1=0")
		} else {
			where = append(where, "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.active'))='true'")
		}
	}
	if q.PublishedMaterialCandidates {
		if kind != "content" {
			where = append(where, "1=0")
		} else {
			where = append(where,
				"COALESCE(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.read_only')),'false')<>'true'",
				"CAST(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.version')) AS SIGNED)>=1",
				"COALESCE(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.status')),'')<>'revoked'")
		}
	}
	if q.ProjectSearch != "" || q.ProjectStatus != "" {
		if kind != projectNoteProjectKind {
			where = append(where, "1=0")
		} else {
			projectWhere, projectArgs := projectNoteProjectPredicates(q.ProjectSearch, q.ProjectStatus)
			where, args = append(where, projectWhere...), append(args, projectArgs...)
		}
	}
	if !q.ProjectNoteActiveInvitationsAt.IsZero() {
		if kind != projectNoteInvitationKind {
			where = append(where, "1=0")
		} else {
			// Invitation writes always persist expires_at in UTC RFC3339Nano.
			// Pad the optional fractional seconds before comparing: raw RFC3339
			// strings misorder a whole second (Z) and its fractional instants (.).
			expires := "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.expires_at'))"
			where = append(where, "COALESCE(JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.revoked')),'false')<>'true'",
				"JSON_TYPE(JSON_EXTRACT(r.payload,'$.expires_at'))='STRING'",
				"RIGHT("+expires+",1)='Z'",
				"CONCAT(LEFT("+expires+",19),'.',RPAD(SUBSTRING_INDEX(SUBSTRING("+expires+",21),'Z',1),9,'0'))>?")
			args = append(args, q.ProjectNoteActiveInvitationsAt.UTC().Format("2006-01-02T15:04:05.000000000"))
		}
	}
	if !q.AtFrom.IsZero() {
		where = append(where, "r.occurred_at>=?")
		args = append(args, stamp(q.AtFrom.Truncate(time.Microsecond)))
	}
	if !q.AtBefore.IsZero() {
		where = append(where, "r.occurred_at<?")
		args = append(args, stamp(ceilMicrosecond(q.AtBefore)))
	}
	if !q.AtThrough.IsZero() {
		where = append(where, "r.occurred_at<=?")
		args = append(args, stamp(q.AtThrough))
	}
	if !q.CatalogAsOf.IsZero() && (kind == "content" || kind == "legacy_catalog") {
		where = append(where, catalogCreatedAtSQL+"<=?")
		args = append(args, stamp(q.CatalogAsOf))
	}
	if q.VisitorKeys != nil {
		if len(q.VisitorKeys) == 0 {
			where = append(where, "1=0")
		} else {
			original := recordVisitorColumn(kind)
			slots := strings.TrimSuffix(strings.Repeat("?,", len(q.VisitorKeys)), ",")
			direct := original + " IN (" + slots + ")"
			copies := 1
			if kind == "share" && q.ExactVisitors {
				// Current shares use the indexed scalar. The JSON fallback is only
				// for older blank-scalar rows and remains bounded by the other fixed
				// predicates plus LIMIT while the additive backfill is rolling out.
				direct = "(r.visitor_key IN (" + slots + ") OR (r.visitor_key='' AND JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.sharer_id')) IN (" + slots + ")))"
				copies = 2
			}
			if kind == "daily_summary" {
				// Persisted projected identity is an additional candidate for
				// deletion; snapshot reads still resolve OriginalVisitor.
				direct += " OR r.visitor_key IN (" + slots + ")"
				copies++
			}
			clause := "(" + direct
			for i := 0; i < copies; i++ {
				for _, key := range q.VisitorKeys {
					args = append(args, key)
				}
			}
			if !q.ExactVisitors {
				clause += " OR EXISTS (SELECT 1 FROM tracking_records identity_link WHERE identity_link.tenant_id=r.tenant_id AND identity_link.kind='identity' AND identity_link.record_id=" + recordSessionColumn(kind) + " AND JSON_UNQUOTE(JSON_EXTRACT(identity_link.payload,'$.original_visitor_key'))=" + original + " AND JSON_UNQUOTE(JSON_EXTRACT(identity_link.payload,'$.visitor_key')) LIKE 'u:%' AND JSON_UNQUOTE(JSON_EXTRACT(identity_link.payload,'$.visitor_key')) IN (" + slots + ")"
				for _, key := range q.VisitorKeys {
					args = append(args, key)
				}
				if !q.IdentityAsOf.IsZero() {
					clause += " AND identity_link.occurred_at<=?"
					args = append(args, stamp(q.IdentityAsOf))
				}
				clause += ")"
			}
			where = append(where, clause+")")
		}
	}
	if len(q.ExcludeVisitorKeys) > 0 {
		// Exact scalar match: a designer's own visits are written under their own key.
		where = append(where, recordVisitorColumn(kind)+" NOT IN ("+strings.TrimSuffix(strings.Repeat("?,", len(q.ExcludeVisitorKeys)), ",")+")")
		for _, key := range q.ExcludeVisitorKeys {
			args = append(args, key)
		}
	}
	if q.hasAfterCursor() {
		// MySQL's default utf8mb4 collation is case-insensitive, while Go compares
		// record IDs bytewise. Keep SQL cursor comparison and ordering bytewise too,
		// otherwise pageRecords can move the boundary past mixed-case IDs.
		where = append(where, "(r.occurred_at>? OR (r.occurred_at=? AND BINARY r.record_id>BINARY ?))")
		args = append(args, stamp(q.AfterAt), stamp(q.AfterAt), q.AfterID)
	}
	if q.hasBeforeCursor() {
		where = append(where, "(r.occurred_at<? OR (r.occurred_at=? AND BINARY r.record_id<BINARY ?))")
		args = append(args, stamp(q.BeforeAt), stamp(q.BeforeAt), q.BeforeID)
	}
	if q.WithoutExactSummary {
		where = append(where, "NOT EXISTS (SELECT 1 FROM tracking_records summary_state WHERE summary_state.tenant_id=r.tenant_id AND summary_state.kind='summary_state' AND summary_state.record_id="+recordSessionColumn(kind)+" AND JSON_UNQUOTE(JSON_EXTRACT(summary_state.payload,'$.complete'))='true' AND JSON_EXTRACT(summary_state.payload,'$.deferred_from') IS NULL)")
	}
	// Match the optional tracking_visit_open generated expression exactly.
	// The original JSON predicate still works on databases without the index.
	if kind == "event" && len(q.Owners) > 0 && q.Descending && len(q.Types) == 1 && q.Types[0] == "page_view" {
		where = append(where, "(CASE WHEN JSON_UNQUOTE(JSON_EXTRACT(r.payload,_utf8mb4'$.event_type'))=_utf8mb4'page_view' THEN 1 ELSE 0 END)=1")
	} else if len(q.Types) > 0 && kind == "event" {
		slots := strings.TrimSuffix(strings.Repeat("?,", len(q.Types)), ",")
		where = append(where, "JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.event_type')) IN ("+slots+")")
		for _, eventType := range q.Types {
			args = append(args, eventType)
		}
	}
	return strings.Join(where, " AND "), args
}

// Probe timestamps and IDs only. The definitive read re-applies all
// predicates, exact binary ordering, projections and payload budgets.
func visitOpenFloorQuery(tenant string, q RecordQuery, limit int) (string, []any) {
	from, args := scopedRecordSelection(tenant, "event", q, limit)
	selectAt := "SELECT "
	// With prepared statements MySQL can scan back from the newest event
	// instead of seeking to BeforeAt. Keep both owner/time indexes eligible.
	// Other filters may have a more selective index; leave those plans alone.
	if q.hasBeforeCursor() && q.Shares == nil && q.IDs == nil && q.Sessions == nil && q.VisitorKeys == nil &&
		q.Content == "" && q.ContentIDs == nil && q.View == "" && q.RecordIDDigest == "" {
		selectAt = "SELECT /*+ NO_INDEX(r PRIMARY) */ "
	}
	return selectAt + "DATE_FORMAT(r.occurred_at,'%Y-%m-%d %H:%i:%s.%f'),r.record_id" + from + " ORDER BY r.occurred_at DESC LIMIT ?", args
}

// visitOpenPage bounds the definitive fetch on this same repeatable-read
// snapshot. One extra timestamp distinguishes a complete last group from a
// cut through equal timestamps. In the latter case the index order may not
// be binary, so read the full timestamp band and let MySQL resolve the tie.
func (r *sqlRepo) visitOpenPage(q RecordQuery, limit int) (RecordQuery, bool, error) {
	n := min(q.Limit, limit)
	probe := q
	probe.Limit = n + 1
	query, args := visitOpenFloorQuery(r.tenant, probe, probe.Limit)
	rows, err := r.tx.QueryContext(r.ctx, query, args...)
	if err != nil {
		return q, false, err
	}
	defer rows.Close()
	ids := make([]string, 0, n)
	var floor, extra string
	for rows.Next() {
		var at, id string
		if err := rows.Scan(&at, &id); err != nil {
			return q, false, err
		}
		if len(ids) == n {
			extra = at
			continue
		}
		ids = append(ids, id)
		floor = at
	}
	if err := rows.Err(); err != nil {
		return q, false, err
	}
	if len(ids) == 0 {
		return q, false, nil
	}
	if q.IDs == nil && floor != extra {
		q.IDs = ids
	} else {
		q.AtFrom, err = time.ParseInLocation("2006-01-02 15:04:05.999999", floor, time.UTC)
	}
	return q, true, err
}

func buildScopedQuery(tenant, kind string, q RecordQuery, limit int) (string, []any) {
	from, args := scopedRecordSelection(tenant, kind, q, limit)
	order := " ORDER BY r.occurred_at,BINARY r.record_id LIMIT ?"
	if q.Descending {
		order = " ORDER BY r.occurred_at DESC,BINARY r.record_id DESC LIMIT ?"
	}
	if q.ProjectNoteVersionLatest {
		order = fmt.Sprintf(" ORDER BY COALESCE(JSON_EXTRACT(r.payload,'$.revision'),0) %s,r.occurred_at %s,BINARY r.record_id %s LIMIT ?",
			sqlDirection(q.Descending), sqlDirection(q.Descending), sqlDirection(q.Descending))
	}
	columns := recordColumns
	var projection string
	switch {
	case q.CatalogMetadata != fullCatalog && (kind == "content" || kind == "legacy_catalog"):
		projection = contentMetadataSQL(q.CatalogMetadata)
	case q.CollectionSourceMetadata && q.collectionSourceMaster && kind == "content":
		projection = collectionSourceMasterSQL()
	case q.CollectionSourceMetadata && kind == projectCollectionKind:
		projection = projectCollectionIndexSQL()
	case q.CollectionSourceMetadata && (kind == "content" || kind == "version"):
		projection = contentMetadataSQL(fullCatalog)
	}
	if projection != "" {
		// Keep the usual per-record guard, but measure the metadata actually read.
		columns = strings.ReplaceAll(columns, "r.payload", projection)
	}
	return "SELECT " + columns + from + order, append([]any{maxQueryPayloadBytes}, args...)
}

func sqlDirection(descending bool) string {
	if descending {
		return "DESC"
	}
	return "ASC"
}
func (r *sqlRepo) ListScoped(kind string, q RecordQuery) ([]Record, error) {
	if queryHasNoRows(q) {
		return []Record{}, nil
	}
	if r.budget.err != nil {
		return nil, r.budget.err
	}
	limit := maxQueryRecords - r.budget.rows + 1
	// Only read transactions run at REPEATABLE READ. Both statements must
	// see exactly the same rows, including concurrent inserts and deletions.
	if r.readOnly && kind == "event" && q.Descending && q.Limit > 0 && q.Limit <= 200 &&
		len(q.Owners) == 1 && len(q.Types) == 1 && q.Types[0] == "page_view" {
		var ok bool
		var err error
		q, ok, err = r.visitOpenPage(q, limit)
		if err != nil {
			return nil, err
		}
		if !ok {
			return []Record{}, nil
		}
	}
	query, args := buildScopedQuery(r.tenant, kind, q, limit)
	rows, err := r.tx.QueryContext(r.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		if kind == "event" && len(out) == 0 && q.Limit > 0 {
			out = make([]Record, 0, min(5000, q.Limit))
		}
		row, err := r.scanScoped(rows, q, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sqlRepo) scanScoped(rows *sql.Rows, q RecordQuery, group *int) (Record, error) {
	var row Record
	var at string
	var payload []byte
	dest := []any{&row.Kind, &row.ID, &row.Owner, &row.Visitor, &row.Session, &row.Content, &row.Share, &at, &payload}
	if group != nil {
		dest = append([]any{group}, dest...)
	}
	if err := rows.Scan(dest...); err != nil {
		return Record{}, err
	}
	row.Payload = payload
	// Oversized JSON is never returned by the database into Go memory.
	if row.Payload == nil {
		return Record{}, r.budget.reject()
	}
	var err error
	row.At, err = time.ParseInLocation("2006-01-02 15:04:05.999999", at, time.UTC)
	if err != nil {
		return Record{}, err
	}
	row.Tenant = r.tenant
	row, err = q.projectMetadata(row)
	if err != nil {
		return Record{}, err
	}
	if err = r.budget.consume(row); err != nil {
		return Record{}, err
	}

	return row, nil
}

func (r *sqlRepo) write(v Record, upsert bool) error {
	if r.readOnly {
		return ErrReadOnly
	}
	if v.At.IsZero() {
		v.At = time.Now().UTC()
	}
	q := `INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,visitor_key,session_id,content_id,share_id,occurred_at,payload) VALUES (?,?,?,?,?,?,?,?,?,?)`
	if upsert {
		q += ` ON DUPLICATE KEY UPDATE owner_id=VALUES(owner_id),visitor_key=VALUES(visitor_key),session_id=VALUES(session_id),content_id=VALUES(content_id),share_id=VALUES(share_id),occurred_at=VALUES(occurred_at),payload=VALUES(payload)`
	}
	_, e := r.tx.ExecContext(r.ctx, q, r.tenant, v.Kind, v.ID, v.Owner, v.Visitor, v.Session, v.Content, v.Share, v.At.UTC().Format("2006-01-02 15:04:05.999999"), string(v.Payload))
	return e
}
func (r *sqlRepo) Put(v Record) error    { return r.write(v, true) }
func (r *sqlRepo) Insert(v Record) error { return r.write(v, false) }
func (r *sqlRepo) Remove(kind, id string) error {
	if r.readOnly {
		return ErrReadOnly
	}
	_, e := r.tx.ExecContext(r.ctx, "DELETE FROM tracking_records WHERE tenant_id=? AND kind=? AND record_id=?", r.tenant, kind, id)
	return e
}
func decode[T any](r Repository, kind, id string) (T, error) {
	var v T
	x, e := r.Get(kind, id)
	if e != nil {
		return v, e
	}
	e = json.Unmarshal(x.Payload, &v)
	return v, e
}
func record(kind, id, owner string, at time.Time, v any) Record {
	return Record{Kind: kind, ID: id, Owner: owner, At: at, Payload: marshal(v)}
}

// ListSession uses the tenant/session index and the same fail-closed budget.
func (r *sqlRepo) ListSession(kind, session string) ([]Record, error) {
	return r.ListScoped(kind, RecordQuery{Sessions: []string{session}})
}
