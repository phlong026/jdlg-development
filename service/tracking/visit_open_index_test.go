package tracking

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestVisitOpenFloorPreservesSelection(t *testing.T) {
	at := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	q := RecordQuery{Owners: []string{"one"}, Types: []string{"page_view"}, ExcludeVisitorKeys: []string{"u:1"}, Shares: []string{"owner-card"},
		AtFrom: at.AddDate(0, 0, -90), AtBefore: at, AtThrough: at, BeforeAt: at.Add(-time.Hour), BeforeID: "open-09", Descending: true, Limit: 65}
	page, args := buildScopedQuery("tenant", "event", q, 200)
	floor, boundArgs := visitOpenFloorQuery("tenant", q, 200)
	// The probe can walk tracking_scope_time backwards. The definitive page
	// must still resolve every equal-time tie by the binary record ID.
	start, end := strings.Index(page, " FROM tracking_records r WHERE "), strings.LastIndex(page, " ORDER BY ")
	if start < 0 || end <= start {
		t.Fatalf("missing ordered page selection: %s", page)
	}
	predicate := page[start:end]
	if !strings.Contains(floor, predicate+" ORDER BY r.occurred_at DESC LIMIT ?") || !slices.Equal(boundArgs, args[1:]) || !strings.Contains(page, "ORDER BY r.occurred_at DESC,BINARY r.record_id DESC LIMIT ?") {
		t.Fatalf("page and timestamp probe disagree: %s %v / %s %v", page, args, floor, boundArgs)
	}
}

func TestVisitOpenProbeSkipsWriteTransactionsAndOtherScans(t *testing.T) {
	open := RecordQuery{Owners: []string{"one"}, Types: []string{"page_view"}, Limit: 65, Descending: true}
	for _, tc := range []struct {
		name     string
		readOnly bool
		change   func(*RecordQuery)
	}{
		{"write", false, func(*RecordQuery) {}},
		{"multiple owners", true, func(q *RecordQuery) { q.Owners = []string{"one", "two"} }},
		{"multiple types", true, func(q *RecordQuery) { q.Types = []string{"page_view", "visible_segment"} }},
		{"ascending", true, func(q *RecordQuery) { q.Descending = false }},
		{"unbounded", true, func(q *RecordQuery) { q.Limit = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &scopedSQLState{}
			r, closeDB := sqlReadFixture(t, state)
			defer closeDB()
			r.readOnly = tc.readOnly
			q := open
			tc.change(&q)
			if _, err := r.ListScoped("event", q); err != nil || !strings.HasPrefix(state.query, "SELECT r.kind,") {
				t.Fatalf("unexpected timestamp probe: %s, error=%v", state.query, err)
			}
		})
	}
}

func TestVisitOpenMixedCaseBoundaryMySQL(t *testing.T) {
	db, ctx := mysqlTempRecords(t)
	at := time.Date(2026, 10, 11, 12, 0, 0, 735000, time.UTC)
	seed := func(id, owner, visitor, kind string, delta time.Duration) {
		t.Helper()
		_, err := db.ExecContext(ctx, `INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,visitor_key,occurred_at,payload) VALUES ('tenant','event',?,?,?,?,JSON_OBJECT('event_type',?))`, id, owner, visitor, at.Add(delta).Format("2006-01-02 15:04:05.000000"), kind)
		if err != nil {
			t.Fatal(err)
		}
	}
	seed("self", "one", "u:1", "page_view", 2*time.Second)
	seed("segment", "one", "u:2", "visible_segment", 2*time.Second)
	seed("other", "two", "u:2", "page_view", 2*time.Second)
	seed("newest", "one", "u:2", "page_view", time.Second)
	for _, id := range []string{"Zulu", "alpha", "Yankee", "bravo"} {
		seed(id, "one", "u:2", "page_view", 0)
	}
	seed("older", "one", "u:2", "page_view", -time.Microsecond)
	seed("oldest", "one", "u:2", "page_view", -2*time.Microsecond)
	q := RecordQuery{Owners: []string{"one"}, Types: []string{"page_view"}, ExcludeVisitorKeys: []string{"u:1"}, AtFrom: at.Add(-time.Hour), AtThrough: at.Add(3 * time.Second), Descending: true, Limit: 2}
	store := NewSQLStore(db, 0, 0)
	if err := store.ReadTransaction(ctx, "tenant", func(r Repository) error {
		found, err := scopedRecords(r, "event", RecordQuery{Owners: []string{"one"}, AtFrom: at, AtThrough: at, RecordIDDigest: hash("alpha"), Limit: 1})
		if err != nil {
			return err
		}
		if len(found) != 1 || found[0].ID != "alpha" {
			t.Fatal("incorrect empty-page boundary")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range [][]string{{"newest", "bravo"}, {"alpha", "Zulu"}, {"Yankee", "older"}, {"oldest"}, {}} {
		err := store.ReadTransaction(ctx, "tenant", func(r Repository) error {
			rows, err := pageRecords(r, "event", q)
			if err != nil {
				return err
			}
			var got []string
			for _, row := range rows {
				got = append(got, row.ID)
				q.BeforeAt, q.BeforeID = row.At, row.ID
			}
			if !slices.Equal(got, want) {
				t.Fatalf("got %v want %v", got, want)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadPageAndSummaryUseOptionalIndexedExpression(t *testing.T) {
	q := RecordQuery{Owners: []string{"one"}, Descending: true, Types: []string{"page_view"}, Limit: 5000}
	query, _ := buildScopedQuery("tenant", "event", q, maxQueryRecords)
	if !strings.Contains(query, "(CASE WHEN JSON_UNQUOTE(JSON_EXTRACT(r.payload,_utf8mb4'$.event_type'))=_utf8mb4'page_view' THEN 1 ELSE 0 END)=1") || strings.Contains(query, "tracking_is_open") {
		t.Fatal("opening queries must match the generated expression without requiring a schema upgrade")
	}
	q.Types = []string{"page_view", "share_intent"}
	query, args := buildScopedQuery("tenant", "event", q, maxQueryRecords)
	if strings.Contains(query, "CASE WHEN JSON_UNQUOTE") || !slices.Contains(args, any("share_intent")) {
		t.Fatal("mixed events were incorrectly narrowed")
	}
}

func TestReadSessionBatchBoundParameters(t *testing.T) {
	ids := make([]string, sessionMetaChunk)
	for i := range ids {
		ids[i] = fmt.Sprintf("session-%04d", i)
	}
	for _, kind := range []string{"deletion_session", "identity"} {
		query, args := buildScopedQuery("tenant", kind, RecordQuery{IDs: ids}, 1000)
		if len(args) != 5 || strings.Contains(query, ids[0]) || args[3] != string(marshal(ids)) {
			t.Fatalf("%s uses %d parameters for %d sessions", kind, len(args), len(ids))
		}
	}
	ids[0] = "会话"
	_, args := buildScopedQuery("tenant", "deletion_session", RecordQuery{IDs: ids}, 1000)
	if !slices.Contains(args, any("会话")) {
		t.Fatal("legacy non-ASCII IDs require the original lookup")
	}
}

func TestReadSessionBatchMySQL(t *testing.T) {
	db, ctx := mysqlTempRecords(t)
	ids := make([]string, sessionMetaChunk+2)
	for i := range ids {
		ids[i] = fmt.Sprintf("session-%04d", i)
	}
	for _, collation := range []string{"utf8mb4_general_ci", "utf8mb4_bin", "utf8mb4_0900_ai_ci"} {
		if _, err := db.ExecContext(ctx, "ALTER TABLE tracking_records MODIFY record_id VARCHAR(128) COLLATE "+collation+" NOT NULL"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO tracking_records(tenant_id,kind,record_id,occurred_at,payload) VALUES
 ('tenant','identity','session-0499',NOW(),'{}'),('tenant','identity','session-0500',NOW(),'{}'),
 ('tenant','deletion_session','session-0000',NOW(),'{}'),('tenant','deletion_session','session-0501',NOW(),'{}'),
 ('other','deletion_session','session-0001',NOW(),'{}'),('tenant','identity','session-9999',NOW(),'{}')`); err != nil {
			t.Fatal(err)
		}
		err := NewSQLStore(db, 0, 0).ReadTransaction(ctx, "tenant", func(r Repository) error {
			meta, e := loadSessionMeta(r, ids, true, true, false)
			if e != nil {
				return e
			}
			if len(meta.identity) != 2 || meta.identity[ids[499]].ID != ids[499] || meta.identity[ids[500]].ID != ids[500] || len(meta.deleted) != 2 || !meta.deleted[ids[0]] || !meta.deleted[ids[501]] {
				t.Fatalf("incorrect session lookup for %s", collation)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "DELETE FROM tracking_records"); err != nil {
			t.Fatal(err)
		}
	}
}

// Selective content/share filters can benefit from their own indexes. The
// general visit cursor should seek by time instead of walking from the head.
func TestVisitOpenHintOnlyForUnfilteredContinuation(t *testing.T) {
	at := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	q := RecordQuery{Owners: []string{"one"}, Types: []string{"page_view"}, Descending: true, Limit: 65, AtThrough: at}
	const hint = "NO_INDEX(r PRIMARY)"
	first, _ := visitOpenFloorQuery("tenant", q, 200)
	if strings.Contains(first, hint) {
		t.Fatal("first-page plan changed")
	}
	q.BeforeAt = at.Add(-time.Hour)
	q.BeforeID = "cursor"
	floor, args := visitOpenFloorQuery("tenant", q, 200)
	if !strings.Contains(floor, hint) || !strings.Contains(floor, "BINARY r.record_id<BINARY ?") || !slices.Contains(args, any("cursor")) || !slices.Contains(args, any("2026-10-11 12:00:00")) {
		t.Fatal("cursor, snapshot or range plan lost")
	}
	page, _ := buildScopedQuery("tenant", "event", q, 200)
	if strings.Contains(page, hint) {
		t.Fatal("definitive binary sort should keep its original plan")
	}
	for _, change := range []func(*RecordQuery){
		func(r *RecordQuery) { r.Shares = []string{"s"} },
		func(r *RecordQuery) { r.Content = "work" },
		func(r *RecordQuery) { r.Sessions = []string{"session"} },
		func(r *RecordQuery) { r.VisitorKeys = []string{"u:2"} },
		func(r *RecordQuery) { r.IDs = []string{"id"} },
	} {
		filtered := q
		change(&filtered)
		query, _ := visitOpenFloorQuery("tenant", filtered, 200)
		if strings.Contains(query, hint) {
			t.Fatal("selective filter forced onto owner/time plan")
		}
	}
}
