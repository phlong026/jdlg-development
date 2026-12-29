package tracking

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A malformed event may be outside the visible bindings but still belongs
// to the sessions selected by the query. Validate it before filtering.
func TestReadPageLongSessionValidatesEveryMetric(t *testing.T) {
	s, rows, scope, now := reviewFixture()
	start := now.Add(-time.Hour)
	visitPV(rows, "open", "one", "u:2", "session", "content", "", start, 0)
	for i := 1; i <= 1025; i++ {
		at := start.Add(time.Duration(i) * time.Second)
		ev := Event{ID: fmt.Sprintf("heartbeat-%04d", i), Type: "visible_segment", View: "open", Session: "session", Occurred: at, Received: at, Delta: 1000}
		if i%4 == 0 {
			ev.Flags = []string{"preview"}
		}
		if i%4 == 1 {
			ev.Received = now.Add(time.Minute)
		}
		r := record("event", ev.ID, "one", at, ev)
		r.Visitor, r.Session = "u:2", "session"
		rows.Put(r)
	}
	// A late receipt, an unmatched view, and a repeated open must not
	// contribute visible time or create another visit.
	reviewPV(rows, "unrelated", "one", "u:2", "other-session", "content", start)
	visitEvent(rows, "other-view", "one", "u:2", "session", "other", "content", start.Add(30*time.Minute), Event{Type: "visible_segment", Delta: 5000})
	visitEvent(rows, "repeat", "one", "u:2", "session", "open", "content", start.Add(31*time.Minute), Event{Type: "page_view"})
	f := Filter{AsOf: now, Start: start, End: now}
	open := []Record{rows["event/open"]}
	read := func() ([]readCandidate, error) {
		items, _, err := s.readPageEvents(t.Context(), scope, scope.Actor, f, open, nil)
		return items, err
	}
	items, err := read()
	if err != nil || len(items) != 1 || items[0].key.ID != "open" || items[0].item.Visible != 512000 {
		t.Fatalf("long session %+v, %v", items, err)
	}
	for _, id := range []string{"heartbeat-0002", "heartbeat-0515", "other-view"} {
		key := "event/" + id
		original := rows[key]
		bad := original
		bad.Payload = []byte(`{"event_type":"visible_segment","video_duration_ms":"bad"}`)
		rows[key] = bad
		if items, err := read(); err != ErrUnavailable || len(items) != 0 {
			t.Fatalf("bad event %s returned %d items, %v", id, len(items), err)
		}
		rows[key] = original
	}
	rows.Put(record("deletion_session", "session", "", now, true))
	if items, err := read(); err != nil || len(items) != 0 {
		t.Fatalf("deleted session returned %d items, %v", len(items), err)
	}
}

type cancelAfterMetricRead struct {
	reviewStore
	cancel context.CancelFunc
	reads  int
}

func (r *cancelAfterMetricRead) ReadTransaction(_ context.Context, _ string, fn func(Repository) error) error {
	r.reads++
	err := fn(r.reviewStore)
	r.cancel()
	return err
}

func TestReadPageStopsBeforeIdentityLookupAfterMetricCancellation(t *testing.T) {
	s, rows, scope, now := reviewFixture()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := &cancelAfterMetricRead{reviewStore: rows, cancel: cancel}
	s.Store = store
	start := now.Add(-time.Hour)
	visitPV(rows, "open", "one", "u:2", "session", "content", "", start, 1000)
	items, _, err := s.readPageEvents(ctx, scope, scope.Actor, Filter{Start: start, End: now, AsOf: now}, []Record{rows["event/open"]}, nil)
	if err != context.Canceled || len(items) != 0 || store.reads != 1 {
		t.Fatalf("after cancellation: items=%d snapshots=%d err=%v", len(items), store.reads, err)
	}
}

// Opens count toward the 4096-row metric budget. Going one row over must
// suppress partial dwell, but the original open and its identity must survive.
func TestReadPageMetricBudgetIncludesOpenAndRejectsPartialDwell(t *testing.T) {
	s, rows, scope, now := reviewFixture()
	start := now.Add(-2 * time.Hour)
	visitPV(rows, "open", "one", "a:old", "session", "content", "", start, 0)
	rows.Put(record("identity", "session", "one", start, map[string]string{"original_visitor_key": "a:old", "visitor_key": "u:2"}))
	f := Filter{Start: start, End: now, AsOf: now}
	for i := 1; i <= 4096; i++ {
		visitEvent(rows, fmt.Sprintf("beat-%04d", i), "one", "a:old", "session", "open", "content", start.Add(time.Duration(i)*time.Second), Event{Type: "visible_segment", Delta: 1000})
		if i < 4095 {
			continue
		}
		items, _, err := s.readPageEvents(t.Context(), scope, scope.Actor, f, []Record{rows["event/open"]}, nil)
		want := int64(4095000)
		if i == 4096 {
			want = 0
		}
		if err != nil || len(items) != 1 || items[0].visitor != "u:2" || items[0].item.Visible != want {
			t.Fatalf("at %d metrics: %#v, %v", i, items, err)
		}
	}
}
