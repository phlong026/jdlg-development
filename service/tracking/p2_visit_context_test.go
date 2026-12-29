package tracking

import (
	"context"
	"fmt"
	"testing"
	"time"
)

type visitSnapshotCounter struct {
	reviewStore
	reads int
}

func (c *visitSnapshotCounter) ReadTransaction(_ context.Context, _ string, fn func(Repository) error) error {
	c.reads++
	return fn(c.reviewStore)
}

func TestVisitVisibilityBatchChecksRawAndLinkedTombstones(t *testing.T) {
	s, rows, scope, now := reviewFixture()
	c := &visitSnapshotCounter{reviewStore: rows}
	s.Store = c
	events := func(n int) []myShareScanEvent {
		out := make([]myShareScanEvent, n)
		for i := range out {
			key := fmt.Sprint(i)
			out[i] = myShareScanEvent{row: Record{ID: key, Owner: "one", Visitor: "a:" + key, Session: "session" + key}, ev: Event{Type: "page_view", Occurred: now.Add(-time.Duration(i) * time.Second)}}
		}
		return out
	}
	resolve := func(n int) []myShareScanEvent {
		t.Helper()
		c.reads = 0
		got, _, err := s.resolveWorkbenchEvents(t.Context(), scope, scope.Actor, Filter{AsOf: now}, nil, nil, events(n))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	_ = rows.Put(record("deletion", "a:0", "one", now, "deleted"))
	if kept := resolve(sessionMetaChunk); len(kept) != sessionMetaChunk-1 || kept[0].row.ID != "499" || kept[len(kept)-1].row.ID != "1" || c.reads != 1 {
		t.Errorf("plain batch kept=%d snapshots=%d, want 499 and 1", len(kept), c.reads)
	}
	_ = rows.Put(record("identity", "session1", "one", now, map[string]string{"original_visitor_key": "a:1", "visitor_key": "u:17"}))
	_ = rows.Put(record("deletion", "u:17", "one", now, "deleted"))
	_ = rows.Put(record("deletion_session", "session2", "one", now, "deleted"))
	_ = rows.Put(record("identity", "session3", "one", now.Add(time.Second), map[string]string{"original_visitor_key": "a:3", "visitor_key": "u:17"}))
	for _, n := range []int{5, 500, 501, 2001} {
		kept := resolve(n)
		if len(kept) != n-3 || kept[len(kept)-1].visitor != "a:3" {
			t.Errorf("at %d: kept %d, want %d with future identity ignored", n, len(kept), n-3)
		}
	}
}

func TestLargeShareFilterPreservesLegacyPayloadValidation(t *testing.T) {
	_, rows, _, now := reviewFixture()
	keys := make([]string, sessionMetaChunk)
	for i := range keys {
		keys[i] = fmt.Sprint("share-", i)
	}
	seedMyShare(rows, keys[0], "one", "u:1", now)
	seedMyShare(rows, keys[499], "one", "u:1", now)
	seedMyShare(rows, "other", "one", "u:1", now)
	q := RecordQuery{Shares: keys, Owners: []string{"one"}}
	got, err := scopedRecords(rows, "share", q)
	if err != nil || len(got) != 2 {
		t.Fatalf("matched=%d %v", len(got), err)
	}
	bad := record("share", "legacy", "one", now, Share{ID: "other"})
	bad.Payload = []byte("{")
	_ = rows.Put(bad)
	if _, err := scopedRecords(rows, "share", q); err != ErrUnavailable {
		t.Fatalf("bad JSON not rejected: %v", err)
	}
}

// A deep continuation should seek through heartbeats only once. The old
// definitive binary sort range walked every segment a second time.
func TestVisitOpenDefinitiveReadSkipsInterveningHeartbeatsMySQL(t *testing.T) {
	db, ctx := mysqlTempRecords(t)
	_, err := db.ExecContext(ctx, `INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,visitor_key,occurred_at,payload)
 WITH RECURSIVE numbers(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM numbers WHERE n<900)
 SELECT 'tenant','event',CONCAT('open-',n),'one','u:2',DATE_SUB('2026-10-01 12:00:00', INTERVAL n SECOND),
 JSON_OBJECT('event_type',IF(MOD(n,20)=0,'page_view','visible_segment')) FROM numbers`)
	if err != nil {
		t.Fatal(err)
	}
	get := func() int64 {
		var variable string
		var n int64
		if err := db.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Handler_read_next'").Scan(&variable, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	q := RecordQuery{Owners: []string{"one"}, Types: []string{"page_view"}, AtFrom: now.Add(-time.Hour), AtThrough: now, BeforeAt: now.Add(-100 * time.Second), BeforeID: "open-100", Limit: 20, Descending: true}
	before := get()
	err = NewSQLStore(db, 0, 0).ReadTransaction(ctx, "tenant", func(r Repository) error {
		got, err := pageRecords(r, "event", q)
		if err != nil {
			return err
		}
		if len(got) != q.Limit {
			t.Fatalf("got %d opens", len(got))
		}
		for i, row := range got {
			if row.ID != fmt.Sprint("open-", 120+i*20) {
				t.Fatalf("at %d got %s", i, row.ID)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reads := get() - before
	t.Logf("forward index reads=%d", reads)
	if reads > 100 {
		t.Fatalf("second pass scanned %d rows for 20 openings", reads)
	}
}
