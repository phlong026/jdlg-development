package tracking

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDeleteMyShareHidesOnlyFromShareList(t *testing.T) {
	s, rows, scope, now := reviewFixture()
	scope.Actor, scope.Owners = 11, []string{"company"}
	s.Config.DefaultOwner, s.Config.ConsentVersion = "company", "v1"
	const ownShare, token = "share-owned", "public-share-token"
	at := now.Add(-time.Hour)
	share := Share{ID: ownShare, Route: "page", Owner: "company", Sharer: "u:11", Origin: "miniprogram", Expires: now.Add(time.Hour)}
	row := record("share", hash(token), share.Owner, at, share)
	row.Share, row.Visitor = share.ID, share.Sharer
	var originalPayload map[string]json.RawMessage
	if err := json.Unmarshal(row.Payload, &originalPayload); err != nil {
		t.Fatal(err)
	}
	originalPayload["future_field"] = json.RawMessage(`{"retain":true}`)
	row.Payload = marshal(originalPayload)
	if err := rows.Put(row); err != nil {
		t.Fatal(err)
	}
	seedMyShare(rows, "share-peer", "company", "u:22", at)
	seedMyShare(rows, "share-foreign-owner", "separate", "u:11", at)
	seedMyShareView(rows, "view-visit", "company", "u:77", "session-visit", ownShare, now.Add(-time.Minute), 15000)

	for _, id := range []string{"share-peer", "share-foreign-owner", "share-unknown", row.ID} {
		err := s.DeleteMyShare(t.Context(), scope, 11, id)
		var denied *Error
		if !errors.As(err, &denied) || denied.Status != 404 {
			t.Fatalf("delete %s = %v, want opaque 404", id, err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := s.DeleteMyShare(t.Context(), scope, 11, ownShare); err != nil {
			t.Fatalf("delete request %d: %v", i+1, err)
		}
	}

	out, err := s.MyShares(t.Context(), scope, 11, Filter{})
	if err != nil || len(myShareItems(t, out)) != 0 {
		t.Fatalf("hidden share remained in list: %+v, %v", out, err)
	}
	detail, err := s.MyShareVisits(t.Context(), scope, 11, ownShare, Filter{})
	if err != nil || len(myShareVisitItems(t, detail)) != 1 {
		t.Fatalf("historical visits changed: %+v, %v", detail, err)
	}
	feed, err := s.MyVisitFeed(t.Context(), scope, 11, Filter{})
	if err != nil || len(myVisitFeedItems(t, feed)) != 1 {
		t.Fatalf("customer visits changed: %+v, %v", feed, err)
	}
	entry, err := s.Enter(t.Context(), EntryInput{Route: "page", Client: "customer-client", ShareToken: token, Consent: "v1"}, 77)
	if err != nil || entry.Share != ownShare {
		t.Fatalf("share stopped attributing new visits: %+v, %v", entry, err)
	}
	stored, err := rows.Get("share", row.ID)
	if err != nil {
		t.Fatal(err)
	}
	var updatedPayload map[string]json.RawMessage
	if err = json.Unmarshal(stored.Payload, &updatedPayload); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(updatedPayload["future_field"], originalPayload["future_field"]) || !stored.At.Equal(at) || stored.Share != ownShare || stored.Visitor != "u:11" {
		t.Fatalf("list deletion rewrote unrelated share fields: %+v", stored)
	}
}

func TestDeleteMyShareConcurrentRetries(t *testing.T) {
	s, scope := fixture(t)
	owner := scope.Owners[0]
	share := Share{ID: "share-concurrent", Route: "pages/home/home", Owner: owner, Sharer: actorVisitorKey(scope.Actor)}
	row := record("share", "token-concurrent", owner, s.Now().Add(-time.Minute), share)
	row.Share, row.Visitor = share.ID, share.Sharer
	if err := s.transaction(t.Context(), func(r Repository) error { return r.Insert(row) }); err != nil {
		t.Fatal(err)
	}
	const requests = 8
	results := make(chan error, requests)
	for i := 0; i < requests; i++ {
		go func() { results <- s.DeleteMyShare(t.Context(), scope, scope.Actor, share.ID) }()
	}
	for i := 0; i < requests; i++ {
		if err := <-results; err != nil {
			t.Fatalf("concurrent deletion failed: %v", err)
		}
	}
	if err := s.readQueryTransaction(t.Context(), func(r Repository) error {
		got, err := decode[Share](r, "share", row.ID)
		if err != nil {
			return err
		}
		if !got.HiddenFromMyShares || got.ID != share.ID || got.Revoked {
			t.Fatalf("concurrent deletion changed the share: %+v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMyShareHiddenRowsDoNotConsumeListPageSlots(t *testing.T) {
	s, rows, scope, now := reviewFixture()
	scope.Actor, scope.Owners = 11, []string{"company"}
	for i, id := range []string{"visible-0", "hidden-1", "visible-2", "hidden-3", "visible-4"} {
		seedMyShare(rows, id, "company", "u:11", now.Add(time.Duration(i-5)*time.Minute))
		if strings.HasPrefix(id, "hidden") {
			if err := s.DeleteMyShare(t.Context(), scope, 11, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, search := range []string{"", "page"} {
		filter := Filter{AsOf: now, Limit: 2, Search: search}
		first, err := s.MyShares(t.Context(), scope, 11, filter)
		if err != nil {
			t.Fatal(err)
		}
		list := myShareItems(t, first)
		if len(list) != 2 || list[0].ID != "visible-4" || list[1].ID != "visible-2" || first.Cursor == "" {
			t.Fatalf("search %q first page = %+v, cursor=%q", search, list, first.Cursor)
		}
		filter.Cursor = first.Cursor
		last, err := s.MyShares(t.Context(), scope, 11, filter)
		if err != nil {
			t.Fatal(err)
		}
		list = myShareItems(t, last)
		if len(list) != 1 || list[0].ID != "visible-0" || last.Cursor != "" {
			t.Fatalf("search %q last page = %+v, cursor=%q", search, list, last.Cursor)
		}
	}
}

func TestMyShareHiddenPredicatePrecedesSQLLimit(t *testing.T) {
	query, _ := buildScopedQuery("tenant", "share", RecordQuery{ExcludeHiddenShares: true, Limit: 3}, 4)
	predicate, limit := strings.Index(query, "$.hidden_from_my_shares"), strings.Index(query, " LIMIT ")
	if predicate < 0 || limit < 0 || predicate > limit {
		t.Fatalf("hidden predicate must run before the page limit: %s", query)
	}
	history, _ := buildScopedQuery("tenant", "share", RecordQuery{Limit: 3}, 4)
	if strings.Contains(history, "$.hidden_from_my_shares") {
		t.Fatalf("default share scans must include hidden list records: %s", history)
	}
}
