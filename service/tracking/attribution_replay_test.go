package tracking

import (
	"context"
	"testing"
	"time"
)

// Scene 03. Preheating, an actual open and the later gesture are separate
// operations. The gesture cannot widen a distributor's visibility.
func TestInstitutionCardDelayedGestureDoesNotExpandAccess(t *testing.T) {
	s, owner, work, _, _, _ := publishedCollectionFixture(t)
	s.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 1, nil }
	s.NoticeRules.BrowseEnabled = true
	ctx := t.Context()
	notices := map[int64]int{}
	s.OnNoticeEvent = func(_ context.Context, n NoticeEvent) error {
		notices[n.RecipientID]++
		return nil
	}
	issued := func(account int64, label string) (Entry, string) {
		t.Helper()
		en, err := s.Enter(ctx, EntryInput{Route: publishedReaderRoute, Content: work.ID, Version: work.Version,
			Client: "issuer-client-" + label, Consent: "v1"}, account)
		if err != nil {
			t.Fatal(err)
		}
		card, err := s.CreateShare(ctx, ShareInput{Route: en.Route, Content: work.ID, Version: work.Version,
			Channel: "app_message", Prepared: true, Key: "issue-card-" + label}, en.Token, account)
		if err != nil {
			t.Fatal(err)
		}
		return en, card["share_token"].(string)
	}
	sharer, first := issued(22, "first")
	_, second := issued(23, "second")
	distributor := Scope{Actor: 22, OrganizationID: 1, Tenant: owner.Tenant, Owners: owner.Owners, ContentOwners: []string{}, View: true}
	check := func(scope Scope, want int) {
		t.Helper()
		out, err := s.MyVisitFeed(ctx, scope, scope.Actor, Filter{Limit: 20})
		if err != nil || out.ViewCount != want || len(myVisitFeedItems(t, out)) != want {
			t.Fatalf("actor %d: want %d views, got %d, err=%v", scope.Actor, want, out.ViewCount, err)
		}
		for _, filter := range []Filter{{ReadPage: true}, {ReadSummary: true}} {
			page, pageErr := s.MyVisitFeed(ctx, scope, scope.Actor, filter)
			if pageErr != nil || len(myVisitFeedItems(t, page)) != want || filter.ReadSummary && page.ViewCount != want {
				t.Fatalf("actor %d readPage=%t: want %d views, count=%d, err=%v", scope.Actor, filter.ReadPage, want, page.ViewCount, pageErr)
			}
			if scope.Actor == 22 && want == 1 && myVisitFeedItems(t, page)[0].View != "first-reader-view" {
				t.Fatal("institution view crossed grants")
			}
		}
		if scope.Actor == 22 && want == 1 {
			it := myVisitFeedItems(t, out)[0]
			if it.View != "first-reader-view" || it.Visitor.Key != "u:101" || it.ShareRelation != "self" {
				t.Fatalf("another visitor was attributed to the distributor: %+v", it)
			}
		}
	}
	check(distributor, 0)
	check(owner, 0)
	open := func(account int64, label, token string) Entry {
		t.Helper()
		en, err := s.Enter(ctx, EntryInput{Route: publishedReaderRoute, Content: work.ID, Version: work.Version,
			Client: "reader-client-" + label, Consent: "v1", ShareToken: token}, account)
		if err != nil {
			t.Fatal(err)
		}
		view := ev(s, en, label+"-reader-event", "page_view", s.Now())
		view.View = label + "-reader-view"
		if results := accept(t, s, en, view, view); results[0].Status != "accepted" || results[1].Status != "duplicate" {
			t.Fatalf("reader retry: %+v", results)
		}
		return en
	}
	customer := open(101, "first", first)
	open(102, "second", second)
	check(distributor, 1)
	check(owner, 2)
	gesture := ev(s, sharer, "first-share-action", "share_intent", s.Now())
	gesture.Share, gesture.SourceChannel = customer.Share, "app_message"
	if results := accept(t, s, sharer, gesture, gesture); results[0].Status != "accepted" || results[1].Status != "duplicate" {
		t.Fatalf("gesture retry: %+v", results)
	}
	check(distributor, 1)
	check(owner, 2)
	// Scene 08. Reusing the same idempotency key after moving institutions
	// cannot reissue the old card under the new license.
	s.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 2, nil }
	retry, err := s.CreateShare(ctx, ShareInput{Route: sharer.Route, Content: work.ID, Version: work.Version,
		Channel: "app_message", Prepared: true, Key: "issue-card-first"}, sharer.Token, 22)
	if err != nil || retry["share_token"] != first {
		t.Fatalf("retry changed the card after institution switch: %v", err)
	}
	moved := distributor
	moved.OrganizationID, moved.MultipleOrganizations = 2, true
	check(moved, 0)
	check(distributor, 1)
	granted := moved
	granted.ContentOwners = granted.Owners
	check(granted, 2)
	for _, tc := range []struct {
		scope Scope
		want  bool
	}{{distributor, true}, {moved, false}, {granted, true}} {
		if eligible, err := s.MyNoticeEligible(ctx, "first-reader-event", tc.scope); err != nil || eligible != tc.want {
			t.Errorf("ordinary notice after move: want %v, got %v, err=%v", tc.want, eligible, err)
		}
		if _, eligible, err := s.BrowseNoticePresentation(ctx, tc.scope, 22, "first-reader-event"); err != nil || eligible != tc.want {
			t.Errorf("visitor notice after move: want %v, got %v, err=%v", tc.want, eligible, err)
		}
	}
	if len(notices) != 2 || notices[22] != 1 || notices[23] != 1 {
		t.Fatalf("unexpected browse notifications: %v", notices)
	}
	if err := s.transaction(ctx, func(r Repository) error {
		row, err := r.Get("share", hash(first))
		if err != nil {
			return err
		}
		card, err := decode[Share](r, "share", row.ID)
		if err != nil {
			return err
		}
		card.Revoked = true
		row.Payload = marshal(card)
		return r.Put(row)
	}); err != nil {
		t.Fatal(err)
	}
	check(distributor, 0)
	check(owner, 2)
}

func TestRetrySamePageViewDifferentEventDoesNotRenotify(t *testing.T) {
	s, _ := fixture(t)
	s.NoticeRules.BrowseEnabled = true
	en := enter(t, s, 22)
	card, err := s.CreateShare(t.Context(), ShareInput{Route: en.Route, Key: "notice-replay-card", Channel: "app_message", Prepared: true}, en.Token, 22)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := s.Enter(t.Context(), EntryInput{Route: en.Route, Client: "notice-replay-reader", Consent: "v1", ShareToken: card["share_token"].(string)}, 101)
	if err != nil {
		t.Fatal(err)
	}
	opened := ev(s, reader, "notice-replay-original", "page_view", s.Now())
	retry := opened
	retry.ID = "notice-replay-second"
	got := accept(t, s, reader, opened, retry)
	if got[0].Status != "accepted" || got[1].Status != "duplicate" {
		t.Errorf("second envelope for one opening = %+v", got)
	}
	if err := s.readTransaction(t.Context(), func(r Repository) error {
		for _, kind := range []string{"event", "notice_event"} {
			rows, err := scopedRecords(r, kind, RecordQuery{Owners: []string{reader.Owner}})
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				t.Errorf("one opening created %d %s rows", len(rows), kind)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestInstitutionPreparedViewRequiresReceiptAndDistinctSession(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.Owners = []string{"company", "partner"}
	scope.ContentOwners = []string{"company"}
	sh := Share{ID: "issuer-card", Session: "issuer-session", Sharer: "u:11", Owner: "partner", Content: "partner-work", Version: 1, Origin: "miniprogram", Channel: "app_message", Prepared: true, Route: publishedReaderRoute, Expires: now.Add(time.Hour)}
	putForwardCard(rows, sh, now.Add(-time.Hour))
	visitPV(rows, "same-session", "partner", "u:101", sh.Session, sh.Content, sh.ID, now.Add(-time.Minute), 0)
	forwardedOpen(rows, "impossible", "u:102", sh, now.Add(-time.Minute))
	rec := rows["event/impossible"]
	e, err := decode[Event](rows, "event", rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.Received = now.Add(-2 * time.Hour)
	rec.Payload = marshal(e)
	rows["event/impossible"] = rec
	forwardedOpen(rows, "correct", "u:103", sh, now.Add(-time.Minute))
	for _, delayed := range []bool{false, true} {
		if delayed {
			seedShareIntent(rows, sh.Owner, sh.Sharer, sh.Session, sh.ID, sh.Channel, now.Add(-30*time.Minute))
		}
		got, err := s.MyVisitFeed(t.Context(), scope, 11, Filter{Owner: sh.Owner, AsOf: now, Limit: 20})
		if err != nil || got.ViewCount != 1 || myVisitFeedItems(t, got)[0].View != "correct" {
			t.Errorf("delayed=%v: expected one verified view, got %d, err=%v", delayed, got.ViewCount, err)
		}
	}
}

func TestInstitutionCollectionChildSurvivesDirectoryReturn(t *testing.T) {
	s, owner, work, other, _, collection := publishedCollectionFixture(t)
	s.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 1, nil }
	distributor := Scope{Actor: 22, OrganizationID: 1, Tenant: owner.Tenant, Owners: owner.Owners, ContentOwners: []string{}, View: true}
	ctx := t.Context()
	page := EntryInput{Route: projectCollectionReaderRoute, Content: collection.ID, Version: collection.Version, Consent: "v1", Client: "collection-card-author"}
	issuer, err := s.Enter(ctx, page, 22)
	if err != nil {
		t.Fatal(err)
	}
	card, err := s.CreateShare(ctx, ShareInput{Route: page.Route, Content: page.Content, Version: page.Version, Key: "collection-issuer-card", Channel: "app_message", Prepared: true}, issuer.Token, 22)
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.Enter(ctx, EntryInput{Route: publishedReaderRoute, Content: work.ID, Version: work.Version, CollectionID: collection.ID, CollectionVersion: collection.Version,
		ShareToken: card["share_token"].(string), Client: "collection-card-visitor", Consent: "v1"}, 101)
	if err != nil {
		t.Fatal(err)
	}
	accepted := ev(s, child, "collection-visitor-read", "page_view", s.Now())
	accepted.CollectionID, accepted.CollectionVersion = "untrusted", 99
	if got := accept(t, s, child, accepted); got[0].Status != "accepted" {
		t.Fatal(got)
	}
	check := func() {
		t.Helper()
		got, err := s.MyVisitFeed(ctx, distributor, 22, Filter{Limit: 20})
		if err != nil || got.ViewCount != 1 || myVisitFeedItems(t, got)[0].Content != work.ID {
			t.Fatalf("expected the authorized child view, got %d views, err=%v", got.ViewCount, err)
		}
	}
	check()
	page.Previous, page.Client = child.Token, child.Client
	returned, err := s.Enter(ctx, page, 101)
	if err != nil || returned.Session != child.Session {
		t.Fatalf("directory did not resume child session: %v", err)
	}
	check()

	// A later page in this session cannot claim that it belonged to the collection.
	unrelated, err := s.Enter(ctx, EntryInput{Route: publishedReaderRoute, Content: other.ID, Version: other.Version,
		Previous: returned.Token, Client: child.Client, Consent: "v1"}, 101)
	if err != nil || unrelated.Session != child.Session {
		t.Fatalf("unrelated page did not resume the session: %v", err)
	}
	forged := ev(s, unrelated, "non-member-visit", "page_view", s.Now())
	forged.View = "unrelated-item-view"
	forged.CollectionID, forged.CollectionVersion = collection.ID, collection.Version
	if got := accept(t, s, unrelated, forged); got[0].Status != "accepted" {
		t.Fatal(got)
	}
	check()
}

func TestInstitutionVisitsSkipGestureHistoryAndExcludeCustomerNewCards(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.ContentOwners = []string{}
	customerCard := newForwardCard(rows, now, "customer-new-card")
	forwardGesture(rows, "customer-gesture", customerCard, now.Add(-35*time.Minute))
	forwardedOpen(rows, "another-reader", "u:901", customerCard, now.Add(-10*time.Minute))
	probe := &myShareQueryStore{reviewStore: rows}
	s.Store = probe
	out, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, Filter{AsOf: now, Limit: 20})
	if err != nil || out.ViewCount != 3 || len(out.ForwardingToday) != 0 {
		t.Fatalf("only own cards should be visible: %d views, %v", out.ViewCount, err)
	}
	for _, query := range probe.queries {
		if query.kind == "event" && len(query.q.Types) == 1 && query.q.Types[0] == "share_intent" && query.q.ExactVisitors && includes(query.q.VisitorKeys, "u:11") {
			t.Error("normal visits queried the issuer's full gesture history")
		}
	}
	if _, err := s.MyVisitorEntries(t.Context(), scope, scope.Actor, Filter{AsOf: now, Visitor: "u:901"}); err == nil {
		t.Fatal("original issuer obtained customer card visitor details")
	}
	scope.OrganizationID, scope.MultipleOrganizations = 2, true
	if got, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, Filter{AsOf: now, Limit: 20}); err != nil || got.ViewCount != 0 {
		t.Fatalf("ambiguous legacy shares exposed %d visits after transfer, err=%v", got.ViewCount, err)
	}
	scope.ContentOwners = scope.Owners
	owner, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, Filter{AsOf: now, Visitor: "u:901"})
	if err != nil || owner.ViewCount != 1 || myVisitFeedItems(t, owner)[0].ShareRelation != "other" {
		t.Fatalf("customer's card should be labeled other: %+v, err=%v", owner.Items, err)
	}
}

func TestLegacyCardRequiresCurrentGrantAtIssuance(t *testing.T) {
	s, id := noticeEligibilityFixture(t)
	scope := Scope{Tenant: s.Config.Tenant, Actor: 42, Owners: []string{"owner-a"}, ContentOwners: []string{}, View: true, OrganizationID: 7}
	var issued time.Time
	if err := s.transaction(t.Context(), func(r Repository) error {
		rows, err := r.List("share")
		if err != nil {
			return err
		}
		row := rows[0]
		card, err := decode[Share](r, "share", row.ID)
		if err != nil {
			return err
		}
		card.IssuerOrganizationID = nil
		row.Payload = marshal(card)
		issued = row.At
		return r.Put(row)
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		since time.Time
		want  bool
	}{{time.Time{}, false}, {issued.Add(time.Microsecond), false}, {issued, true}, {issued.Add(-time.Millisecond), true}} {
		scope.LegacyShareSince = tc.since
		if eligible, err := s.MyNoticeEligible(t.Context(), id, scope); err != nil || eligible != tc.want {
			t.Errorf("notice with grant since %v: eligible=%v, err=%v", tc.since, eligible, err)
		}
		if _, eligible, err := s.BrowseNoticePresentation(t.Context(), scope, 42, id); err != nil || eligible != tc.want {
			t.Errorf("template with grant since %v: eligible=%v, err=%v", tc.since, eligible, err)
		}
		views, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, Filter{AsOf: s.Now()})
		if err != nil || (views.ViewCount == 1) != tc.want {
			t.Errorf("views with grant since %v: count=%d, err=%v", tc.since, views.ViewCount, err)
		}
	}
}
