package tracking

import (
	"encoding/json"
	"testing"
)

func TestMySharesAndCustomerViewsExcludeAuthorVisit(t *testing.T) {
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
		if item.Visitors != 1 || item.Views != 1 || item.AvgViewsPerVisitor != 1 {
			t.Fatalf("customer count = %+v", item)
		}
		var response map[string]json.RawMessage
		if err := json.Unmarshal(marshal(item), &response); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"self_page_views", "last_self_visit"} {
			if _, present := response[field]; present {
				t.Fatalf("share list exposed %s", field)
			}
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
