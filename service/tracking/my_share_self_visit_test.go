package tracking

import (
	"encoding/json"
	"testing"
	"time"
)

func TestMySharesShowsRealSelfVisitSeparatelyFromCustomers(t *testing.T) {
	s, scope := fixture(t)
	author := enter(t, s, scope.Actor)
	share, err := s.CreateShare(t.Context(), ShareInput{Route: author.Route, Channel: "app_message", Key: "author-shares-card"}, author.Token, scope.Actor)
	if err != nil {
		t.Fatal(err)
	}
	shareID, token := share["share_id"].(string), share["share_token"].(string)
	openedAt := s.Now()
	for _, visit := range []struct {
		account int64
		id      string
		self    bool
	}{
		{scope.Actor, "author-opens-card", true},
		{8, "customer-opens-card", false},
	} {
		entry, err := s.Enter(t.Context(), EntryInput{Route: author.Route, ShareToken: token, Client: visit.id, Consent: "v1"}, visit.account)
		if err != nil || entry.Share != shareID || entry.Attribution != "share" || entry.Self != visit.self {
			t.Fatalf("share entry %+v, %v", entry, err)
		}
		opened := ev(s, entry, visit.id, "page_view", openedAt)
		opened.View = visit.id
		if result := accept(t, s, entry, opened); result[0].Status != "accepted" {
			t.Fatalf("share visit result = %+v", result)
		}
	}
	for _, search := range []string{"", "首页"} {
		list, err := s.MyShares(t.Context(), scope, scope.Actor, Filter{Search: search})
		if err != nil {
			t.Fatal(err)
		}
		items := myShareItems(t, list)
		if len(items) != 1 || items[0].ID != shareID {
			t.Fatalf("search %q share list = %+v", search, items)
		}
		item := items[0]
		if item.SelfPageViews != 1 || item.LastSelfVisit == nil || !item.LastSelfVisit.Equal(openedAt) || item.Visitors != 1 || item.Views != 1 || item.AvgViewsPerVisitor != 1 {
			t.Fatalf("self/customer count = %+v", item)
		}
	}
	detail, err := s.MyShareVisits(t.Context(), scope, scope.Actor, shareID, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if items := myShareVisitItems(t, detail); len(items) != 1 || items[0].Visitor.Key != "u:8" {
		t.Fatalf("self visit leaked to customer details: %+v", items)
	}
	feed, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if items := myVisitFeedItems(t, feed); len(items) != 1 || items[0].Visitor.Key != "u:8" {
		t.Fatalf("self visit leaked to customer feed: %+v", items)
	}
}

func TestMyShareSelfVisitRequiresVerifiedAttributionAndLiveIdentity(t *testing.T) {
	s, rows, scope, now := reviewFixture()
	scope.Actor, scope.Owners = 11, []string{"company"}
	const own = "share-owned"
	seedMyShare(rows, own, "company", "u:11", now.Add(-5*time.Hour))
	seed := func(id, visitor, outcome string, at time.Time, flags ...string) {
		t.Helper()
		visitPV(rows, id, "company", visitor, id+"-session", "", own, at, 0, flags...)
		row, err := rows.Get("event", id)
		if err != nil {
			t.Fatal(err)
		}
		var event Event
		if err := json.Unmarshal(row.Payload, &event); err != nil {
			t.Fatal(err)
		}
		event.Attribution = outcome
		row.Payload = marshal(event)
		if err := rows.Put(row); err != nil {
			t.Fatal(err)
		}
	}
	latest := now.Add(-30 * time.Minute)
	seed("confirmed-self", "u:11", "share", now.Add(-time.Hour), "self")
	seed("linked-self", "a:owner", "share", latest)
	_ = rows.Put(record("identity", "linked-self-session", "company", now.Add(-25*time.Minute), map[string]string{"original_visitor_key": "a:owner", "visitor_key": "u:11"}))
	seed("preview-self", "u:11", "share", now.Add(-10*time.Minute), "self", "preview")
	seed("test-self", "u:11", "share", now.Add(-9*time.Minute), "test")
	seed("abnormal-self", "u:11", "share", now.Add(-8*time.Minute), "abnormal")
	seed("duplicate-self", "u:11", "share", now.Add(-7*time.Minute), "duplicate")
	seed("invalid-source", "u:11", "invalid_share", now.Add(-6*time.Minute), "self")
	seed("foreign-operator", "u:22", "share", now.Add(-5*time.Minute), "self")
	seed("hidden-session", "u:11", "share", now.Add(-4*time.Minute), "self")
	_ = rows.Put(record("deletion_session", "hidden-session-session", "company", now.Add(-3*time.Minute), map[string]bool{"deleted": true}))
	seed("guest", "a:visitor", "share", now.Add(-2*time.Minute))
	seed("later-self", "u:11", "share", now.Add(time.Minute), "self")

	load := func() MyShare {
		t.Helper()
		items, err := s.MyShares(t.Context(), scope, scope.Actor, Filter{AsOf: now})
		if err != nil {
			t.Fatal(err)
		}
		parsed := myShareItems(t, items)
		if len(parsed) != 1 {
			t.Fatalf("expected own share, got %+v", parsed)
		}
		return parsed[0]
	}
	item := load()
	if item.SelfPageViews != 2 || item.LastSelfVisit == nil || !item.LastSelfVisit.Equal(latest) || item.Visitors != 1 || item.Views != 1 {
		t.Fatalf("unexpected share statistics before account deletion: %+v", item)
	}
	_ = rows.Put(record("deletion", "u:11", "company", now.Add(-time.Minute), map[string]any{"deleted_at": now.Add(-time.Minute)}))
	item = load()
	if item.SelfPageViews != 0 || item.LastSelfVisit != nil || item.Visitors != 1 || item.Views != 1 {
		t.Fatalf("unexpected share statistics after account deletion: %+v", item)
	}
}
