package tracking

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func newForwardCard(rows reviewStore, now time.Time, id string) Share {
	sh := Share{ID: id, Channel: "app_message", Prepared: true, Origin: "miniprogram", Sharer: "u:77", Session: "session-1", Parent: "share-1", Owner: "company", Route: publishedReaderRoute, Content: "c-1", Version: 1, Expires: now.Add(time.Hour)}
	putForwardCard(rows, sh, now.Add(-42*time.Minute))
	return sh
}

func putForwardCard(rows reviewStore, sh Share, at time.Time) {
	row := record("share", "token-"+sh.ID, sh.Owner, at, sh)
	row.Share, row.Visitor, row.Session = sh.ID, sh.Sharer, sh.Session
	_ = rows.Put(row)
}

func forwardGesture(rows reviewStore, id string, sh Share, at time.Time) {
	visitEvent(rows, id, sh.Owner, sh.Sharer, sh.Session, "view-1", sh.Content, at, Event{Type: "share_intent", Share: sh.ID, SourceChannel: sh.Channel})
	row := rows["event/"+id]
	row.Share = sh.Parent
	_ = rows.Put(row)
}

func forwardedOpen(rows reviewStore, id, visitor string, sh Share, at time.Time, flags ...string) {
	visitEvent(rows, id, sh.Owner, visitor, "read-"+id, id, sh.Content, at, Event{Type: "page_view", Share: sh.ID, Attribution: "share", Flags: flags})
	row := rows["event/"+id]
	row.Share = sh.ID
	_ = rows.Put(row)
}

func TestCustomerForwardingSeparatesGesturesReadersAndPersonalTraffic(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	ctx := context.Background()
	f := Filter{AsOf: now, Limit: 1, Visitor: "u:77"}
	before, err := s.MyVisitorEntries(ctx, scope, 11, f)
	if err != nil {
		t.Fatal(err)
	}
	sh := newForwardCard(rows, now, "customer-new-card")
	other := newForwardCard(rows, now, "second-outgoing")
	newForwardCard(rows, now, "preheated-only")
	forwardGesture(rows, "gesture", sh, now.Add(-39*time.Minute))
	forwardGesture(rows, "retry", sh, now.Add(-38*time.Minute))
	forwardGesture(rows, "other-gesture", other, now.Add(-33*time.Minute))
	forwardedOpen(rows, "first", "u:501", sh, now.Add(-30*time.Minute))
	forwardedOpen(rows, "second", "u:501", sh, now.Add(-29*time.Minute))
	forwardedOpen(rows, "third", "u:501", other, now.Add(-26*time.Minute))
	forwardedOpen(rows, "existing", "u:88", other, now.Add(-22*time.Minute))
	forwardedOpen(rows, "unknown", "a:anon-secret", other, now.Add(-20*time.Minute))
	forwardedOpen(rows, "preview", "u:700", sh, now.Add(-15*time.Minute), "preview")
	forwardedOpen(rows, "own", "u:11", sh, now.Add(-14*time.Minute))
	// Opening an unchanged incoming card does not establish who passed it on.
	visitPV(rows, "old-card", "company", "u:880", "old-sess", "c-1", "share-1", now.Add(-10*time.Minute), 0)
	got, err := s.MyVisitorEntries(ctx, scope, 11, f)
	if err != nil {
		t.Fatal(err)
	}
	p := got.Forwarding
	if p == nil || p.Initiated != 2 || p.Identified != 2 || p.Anonymous != 1 || p.FirstAccounts != 1 || p.Views != 5 || p.CardCount != 2 || p.Partial || len(p.Recent) != 2 {
		t.Fatalf("propagation = %+v", p)
	}
	if p.Recent[0].Visitors != 3 || p.Recent[0].Views != 3 || p.Recent[1].Visitors != 1 || p.Recent[1].Views != 2 || p.Recent[1].InitiatedAt == nil || !p.Recent[1].InitiatedAt.Equal(now.Add(-39*time.Minute)) || p.Recent[0].Title == "" {
		t.Fatalf("cards = %+v", p.Recent)
	}
	if got.Views != 2 || got.Visible != before.Visible || got.Shares != before.Shares || !reflect.DeepEqual(got.Intent, before.Intent) || got.CanConvertLead != before.CanConvertLead {
		t.Fatalf("issuer changed: %+v => %+v", before, got)
	}
	body, _ := json.Marshal(p)
	for _, secret := range []string{"u:501", "anon-secret", "customer-new-card", "second-outgoing", "session-1", "token-", "u:88"} {
		if strings.Contains(string(body), secret) {
			t.Fatalf("exposed card or visitor in %s", body)
		}
	}
	f.Visitor = ""
	for _, list := range []func(context.Context, Scope, int64, Filter) (List, error){s.MyVisitors, s.MyVisitFeed} {
		page, err := list(ctx, scope, 11, f)
		if err != nil {
			t.Fatal(err)
		}
		if page.ForwardingCustomers != 1 || len(page.ForwardingToday) != 1 {
			t.Fatalf("daily = %+v", page.ForwardingToday)
		}
		item := page.ForwardingToday[0]
		if item.Visitor != "u:77" || item.Identified != 2 || item.Anonymous != 1 || item.Views != 5 || !item.Latest.Equal(now.Add(-20*time.Minute)) {
			t.Fatalf("daily count = %+v", item)
		}
	}
}

func TestCustomerForwardingRequiresEvidenceAndPermission(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	ctx := context.Background()
	f := Filter{AsOf: now, Limit: 20, Visitor: "u:77"}
	get := func() *CustomerForwarding {
		detail, err := s.MyVisitorEntries(ctx, scope, 11, f)
		if err != nil {
			t.Fatal(err)
		}
		return detail.Forwarding
	}
	sh := newForwardCard(rows, now, "customer-new-card")
	forwardGesture(rows, "late", sh, now.Add(-30*time.Minute))
	rec := rows["event/late"]
	var late Event
	_ = json.Unmarshal(rec.Payload, &late)
	late.Received = now.Add(time.Minute)
	rec.Payload = marshal(late)
	_ = rows.Put(rec)
	for _, id := range []string{"wrong-parent", "revoked", "other-session", "wrong-version", "console"} {
		bad := newForwardCard(rows, now, id)
		switch id {
		case "wrong-parent":
			bad.Parent = "share-2"
		case "revoked":
			bad.Revoked = true
		case "other-session":
			bad.Session = "session-2"
		case "wrong-version":
			bad.Version = 2
		case "console":
			bad.Origin = "console"
		}
		putForwardCard(rows, bad, now.Add(-42*time.Minute))
		forwardGesture(rows, "g-"+id, bad, now.Add(-26*time.Minute))
		forwardedOpen(rows, "v-"+id, "u:900", bad, now.Add(-20*time.Minute))
	}
	visitPV(rows, "unattributed", "company", "u:902", "s-902", "c-1", sh.ID, now.Add(-32*time.Minute), 0)
	forwardedOpen(rows, "self-read", "u:77", sh, now.Add(-25*time.Minute))
	if p := get(); p == nil || p.Initiated != 0 || p.Views != 0 || p.CardCount != 0 {
		t.Fatalf("false evidence = %+v", p)
	}
	forwardedOpen(rows, "valid", "u:501", sh, now.Add(-18*time.Minute))
	if p := get(); p == nil || p.Initiated != 0 || p.Views != 1 || len(p.Recent) != 1 || p.Recent[0].InitiatedAt != nil {
		t.Fatalf("open without gesture = %+v", p)
	}
	forwardGesture(rows, "confirmed", sh, now.Add(-21*time.Minute))
	if p := get(); p == nil || p.Initiated != 1 || p.Views != 1 {
		t.Fatalf("verified = %+v", p)
	}
	f.End = now.Add(-20 * time.Minute)
	if p := get(); p == nil || p.Initiated != 1 || p.Views != 0 {
		t.Fatalf("date bound = %+v", p)
	}
	f.End = time.Time{}
	scope.ContentOwners = []string{}
	if p := get(); p != nil {
		t.Fatalf("distributor got private analysis: %+v", p)
	}
	page, err := s.MyVisitFeed(ctx, scope, 11, Filter{AsOf: now, Limit: 10})
	if err != nil || len(page.ForwardingToday) != 0 {
		t.Fatalf("distributor got daily prompt: %+v %v", page.ForwardingToday, err)
	}
}

// Use signed entry contexts and the same publish/share/ingest/read path as
// the mini program. The third generation is not a second visit for u:77.
func TestCustomerForwardingSignedJourney(t *testing.T) {
	for _, route := range []string{publishedReaderRoute, projectCollectionReaderRoute} {
		t.Run(route, func(t *testing.T) {
			s, scope, work, _, _, collection := publishedCollectionFixture(t)
			ctx := context.Background()
			id, version := work.ID, work.Version
			if route == projectCollectionReaderRoute {
				id, version = collection.ID, collection.Version
			}
			clock := s.Now()
			s.Now = func() time.Time { return clock }
			read := func(account int64, label, token string) Entry {
				t.Helper()
				clock = clock.Add(time.Minute)
				en, err := s.Enter(ctx, EntryInput{Route: route, Content: id, Version: version, Client: "customer-client-" + label, Consent: "v1", ShareToken: token}, account)
				if err != nil {
					t.Fatal(err)
				}
				v := ev(s, en, "forward-open-"+label, "page_view", clock)
				v.View = "forward-view-" + label
				if got := accept(t, s, en, v); got[0].Status != "accepted" {
					t.Fatalf("open: %+v", got)
				}
				return en
			}
			send := func(en Entry, label string) string {
				t.Helper()
				clock = clock.Add(time.Second)
				card, err := s.CreateShare(ctx, ShareInput{Route: route, Content: id, Version: version, Parent: en.Share, Channel: "app_message", Key: "send-card-" + label, Prepared: true}, en.Token, en.Account)
				if err != nil {
					t.Fatal(err)
				}
				clock = clock.Add(time.Second)
				gesture := ev(s, en, "forward-gesture-"+label, "share_intent", clock)
				gesture.View = "forward-view-" + label
				gesture.SourceChannel = "app_message"
				gesture.Share = card["share_id"].(string)
				if got := accept(t, s, en, gesture); got[0].Status != "accepted" {
					t.Fatalf("gesture: %+v", got)
				}
				return card["share_token"].(string)
			}
			author := read(scope.Actor, "author", "")
			colleague := read(22, "colleague", send(author, "author"))
			original := send(colleague, "colleague")
			customer := read(77, "customer", original)
			newCard := send(customer, "customer")
			reader := read(501, "reader", newCard)
			read(502, "following", send(reader, "reader"))
			read(503, "copy", original)
			detail, err := s.MyVisitorEntries(ctx, scope, scope.Actor, Filter{Visitor: "u:77", Channel: "app_message"})
			if err != nil {
				t.Fatal(err)
			}
			p := detail.Forwarding
			if detail.Views != 1 || p == nil || p.Views != 1 || p.Identified != 1 || p.Initiated != 1 || p.FirstAccounts != 1 || p.SameCardOthers != 1 || len(p.Recent) != 1 || p.Recent[0].Version != version || (route == publishedReaderRoute && p.Recent[0].Title != work.Title) {
				t.Fatalf("views=%d forwarding=%+v", detail.Views, p)
			}
			after, err := s.ReadContent(ctx, work.ID, work.Version)
			if err != nil || after.CreatorID != scope.Actor || after.Owner != work.Owner {
				t.Fatalf("creator=%d owner=%s err=%v", after.CreatorID, after.Owner, err)
			}
			page, err := s.MyVisitFeed(ctx, scope, scope.Actor, Filter{Limit: 1})
			if err != nil || page.ForwardingCustomers != 3 || len(page.ForwardingToday) != 3 {
				t.Fatalf("daily = %+v err=%v", page.ForwardingToday, err)
			}
		})
	}
}

func TestCustomerForwardingBeijingDayDeletionAndIdentity(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	ctx := context.Background()
	sh := newForwardCard(rows, now, "two-days")
	forwardGesture(rows, "confirmed", sh, now.Add(-40*time.Minute))
	midnight := businessDay(now).AddDate(0, 0, 1)
	forwardedOpen(rows, "before", "u:501", sh, midnight.Add(-time.Second))
	forwardedOpen(rows, "after", "a:linked", sh, midnight)
	forwardedOpen(rows, "again", "u:502", sh, midnight.Add(time.Minute))
	forwardedOpen(rows, "removed", "u:503", sh, midnight.Add(time.Minute))
	sh.Expires = midnight.Add(time.Hour)
	putForwardCard(rows, sh, now.Add(-42*time.Minute))
	_ = rows.Put(record("identity", "read-after", "company", midnight.Add(time.Second), map[string]string{"original_visitor_key": "a:linked", "visitor_key": "u:502"}))
	_ = rows.Put(record("deletion", "u:503", "company", midnight.Add(2*time.Minute), map[string]string{}))
	s.Now = func() time.Time { return midnight.Add(3 * time.Minute) }
	page, err := s.MyVisitors(ctx, scope, 11, Filter{})
	if err != nil || len(page.ForwardingToday) != 1 {
		t.Fatalf("missing prompt %+v %v", page.ForwardingToday, err)
	}
	daily := page.ForwardingToday[0]
	if daily.Views != 2 || daily.Identified != 1 || daily.Anonymous != 0 {
		t.Fatalf("day or identity leak %+v", daily)
	}
	detail, err := s.MyVisitorEntries(ctx, scope, 11, Filter{Visitor: "u:77"})
	if err != nil || detail.Forwarding == nil || detail.Forwarding.Views != 3 || detail.Forwarding.Identified != 2 || detail.Forwarding.Anonymous != 0 {
		t.Fatalf("whole window %+v %v", detail.Forwarding, err)
	}
	for _, f := range []Filter{{AsOf: midnight.Add(-time.Second)}, {End: midnight}, {Channel: "direct"}, {Content: "c-2"}} {
		page, err = s.MyVisitFeed(ctx, scope, 11, f)
		if err != nil || len(page.ForwardingToday) > 0 {
			t.Fatalf("stale/mismatched prompt %+v %v", page.ForwardingToday, err)
		}
	}
	s.Config.VisitFeedEventCap = 2
	page, err = s.MyVisitors(ctx, scope, 11, Filter{})
	if err != nil || !page.EventsTruncated || len(page.ForwardingToday) != 0 {
		t.Fatalf("truncated snapshot %+v %v", page.ForwardingToday, err)
	}
}

func TestCustomerForwardingPartialAndRecentLimits(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	ctx := context.Background()
	get := func() *CustomerForwarding {
		d, err := s.MyVisitorEntries(ctx, scope, 11, Filter{Visitor: "u:77", Limit: 1})
		if err != nil || d.Forwarding == nil {
			t.Fatalf("detail: %v %+v", err, d.Forwarding)
		}
		return d.Forwarding
	}
	for i := 0; i < maxRecentCards+1; i++ {
		sh := newForwardCard(rows, now, fmt.Sprintf("plain-card-%02d", i))
		sh.Prepared = false
		at := now.Add(time.Duration(i-30) * time.Minute)
		putForwardCard(rows, sh, at)
		forwardGesture(rows, "sent-"+sh.ID, sh, at.Add(time.Second))
	}
	p := get()
	if p.Partial || p.Initiated != maxRecentCards+1 || len(p.Recent) != maxRecentCards || p.Views != 0 || p.Recent[0].card.ID != "plain-card-05" {
		t.Fatalf("duplicate plain sends or incorrect ordering: %+v", p)
	}
	sh := newForwardCard(rows, now, "many-events")
	for i := 0; i <= maxForwardEvents; i++ {
		forwardGesture(rows, fmt.Sprintf("gesture-%04d", i), sh, now.Add(-10*time.Minute))
	}
	forwardedOpen(rows, "arrival", "u:600", sh, now.Add(-time.Minute))
	p = get()
	if !p.Partial || p.FirstAccounts != 0 || p.Views != 1 || p.Initiated != maxRecentCards+2 {
		t.Fatalf("incomplete gestures must not claim first arrivals: %+v", p)
	}
}
