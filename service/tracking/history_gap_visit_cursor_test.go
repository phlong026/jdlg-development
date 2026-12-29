package tracking

import (
	"context"
	"testing"
	"time"
)

// #12256. Read a real continuation after a delayed intent arrives. A fresh
// query must see the new attribution, while the continuation keeps the old one.
func TestHistoryGapVisitChannelAcrossCursor(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-3 * time.Hour)
	seedShareMetric(m, "slow", "one", "u:3", "sender-slow", "content1", 1, at)
	seedTimedShareIntent(m, "one", "u:3", "sender-slow", "sid-slow", "timeline", at.Add(-72*time.Hour+time.Minute), at)
	visitPV(m, "pv-slow", "one", "u:1", "reader-slow", "content1", "sid-slow", at.Add(time.Minute), 1000)

	late := now.Add(-2 * time.Hour)
	seedShareMetric(m, "late", "one", "u:3", "sender-late", "content1", 1, late)
	visitPV(m, "pv-late", "one", "u:2", "reader-late", "content1", "sid-late", late.Add(time.Minute), 1000)
	visitPV(m, "pv-new", "one", "u:1", "reader-new", "content2", "", now.Add(-time.Hour), 1000)

	page := func(f Filter) List {
		t.Helper()
		list, err := s.Visits(context.Background(), scope, f)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	first := page(Filter{Owner: "one", Limit: 1})
	if got := visitItems(t, first); len(got) != 1 || got[0].Content.ID != "content2" || first.Cursor == "" {
		t.Fatalf("expected newest visit and continuation, got %+v", got)
	}
	received := now.Add(time.Minute)
	s.Now = func() time.Time { return received }
	seedTimedShareIntent(m, "one", "u:3", "sender-late", "sid-late", "timeline", late, received)
	second := page(Filter{Owner: "one", Limit: 1, Cursor: first.Cursor, AsOf: first.AsOf})
	if got := visitItems(t, second); len(got) != 1 || got[0].Visitor.Key != "u:2" || got[0].Source.Channel != "" || second.Cursor == "" {
		t.Fatalf("late intent changed the pinned page: %+v", got)
	}
	last := page(Filter{Owner: "one", Limit: 1, Cursor: second.Cursor, AsOf: first.AsOf})
	if got := visitItems(t, last); len(got) != 1 || got[0].Visitor.Key != "u:1" || got[0].Source.Channel != "timeline" || last.Cursor != "" {
		t.Fatalf("slow sender lost attribution on the last page: %+v", got)
	}

	pinned := page(Filter{Owner: "one", Channel: "timeline", AsOf: first.AsOf})
	if got := visitItems(t, pinned); len(got) != 1 || got[0].Visitor.Key != "u:1" {
		t.Fatalf("pinned timeline membership changed: %+v", got)
	}
	fresh := page(Filter{Owner: "one", Channel: "timeline"})
	if got := visitItems(t, fresh); len(got) != 2 || got[0].Visitor.Key != "u:2" || got[1].Visitor.Key != "u:1" {
		t.Fatalf("fresh timeline must include both visits: %+v", got)
	}
}
