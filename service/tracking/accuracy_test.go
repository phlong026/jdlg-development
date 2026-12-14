package tracking

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAccuracySameVisitorTwoWorksOneAdminBatch(t *testing.T) {
	ctx := context.Background()
	s, m, scope, now := visitsFixture(t)
	scope.Actor = 100
	visitPV(m, "visit-001", "one", "u:1", "session-a", "content1", "", now.Add(-15*time.Minute), 1000)
	visitPV(m, "visit-002", "one", "u:1", "session-b", "content2", "", now.Add(-5*time.Minute), 1000)
	f := Filter{AsOf: now, Start: now.Add(-time.Hour), Limit: 20, Group: "batch"}
	admin, err := s.Visits(ctx, scope, f)
	if err != nil || len(visitItems(t, admin)) != 1 || admin.Identified != 1 || admin.Anonymous != 0 {
		t.Fatalf("admin: %+v %v", admin, err)
	}
	f.Group = ""
	f.Limit = 1
	feed, err := s.MyVisitFeed(ctx, scope, 100, f)
	if err != nil || len(myVisitFeedItems(t, feed)) != 1 || feed.Cursor == "" || feed.ViewCount != 2 || feed.Identified != 1 || feed.Anonymous != 0 {
		t.Fatalf("workbench, first page: %+v %v", feed, err)
	}
	people, err := s.MyVisitors(ctx, scope, 100, f)
	if err != nil || len(myVisitorItems(t, people)) != 1 || people.ViewCount != 2 || people.Identified != 1 || people.Anonymous != 0 {
		t.Fatalf("by customer: %+v %v", people, err)
	}
	f.Cursor = feed.Cursor
	next, err := s.MyVisitFeed(ctx, scope, 100, f)
	if err != nil || next.ViewCount != 2 || next.Identified != 1 || len(myVisitFeedItems(t, next)) != 1 || myVisitFeedItems(t, next)[0].View == myVisitFeedItems(t, feed)[0].View {
		t.Fatalf("workbench, second page: %+v %v", next, err)
	}
}

func TestAccuracyMemberReadAndCardReadAreOneCustomerAndTwoViews(t *testing.T) {
	ctx := context.Background()
	s, d, _ := projectNoteFixture(t)
	p, _, v, link := seedProjectNote(t, s, d, 101)
	if _, err := s.ProjectNoteMemberVersion(ctx, 101, p.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	f := Filter{Limit: 20}
	if feed, err := s.MyVisitFeed(ctx, d, d.Actor, f); err != nil || len(myVisitFeedItems(t, feed)) != 0 {
		t.Fatalf("GET counted: %+v %v", feed, err)
	}
	for i := 0; i < 2; i++ {
		member, err := s.ProjectNoteViewMemberVersion(ctx, 101, p.ID, v.ID, "member-view-001")
		if err != nil || !member.Recorded || member.Source != "project" || member.ShareID != "" || member.Notify {
			t.Fatalf("member read: %+v %v", member, err)
		}
		card, err := s.ProjectNoteViewShare(ctx, link.Token, 101, v.ID, "card-read-001", true)
		if err != nil || !card.Recorded || card.Source != "share" {
			t.Fatalf("card read: %+v %v", card, err)
		}
	}
	if _, err := s.ProjectNoteViewMemberVersion(ctx, 101, p.ID, v.ID, "card-read-001"); err == nil {
		t.Fatal("reused a card event ID")
	}
	if _, err := s.ProjectNoteViewMemberVersion(ctx, 202, p.ID, v.ID, "unknown-account"); err == nil {
		t.Fatal("uninvited reader")
	}
	feed, err := s.MyVisitFeed(ctx, d, d.Actor, f)
	if err != nil || len(myVisitFeedItems(t, feed)) != 2 || feed.ViewCount != 2 || feed.Identified != 1 || feed.ProjectOnlyCount != 1 {
		t.Fatalf("feed: %+v %v", feed, err)
	}
	sources := map[string]int{}
	for _, it := range myVisitFeedItems(t, feed) {
		if it.VersionID != v.ID {
			t.Fatal("wrong version")
		}
		sources[it.ViewSource]++
	}
	if sources["project"] != 1 || sources["share"] != 1 {
		t.Fatal(sources)
	}
	people, err := s.MyVisitors(ctx, d, d.Actor, f)
	if err != nil || len(myVisitorItems(t, people)) != 1 || myVisitorItems(t, people)[0].ProjectViews != 2 || people.ViewCount != 2 || people.Identified != 1 || people.ProjectOnlyCount != 1 {
		t.Fatalf("people: %+v %v", people, err)
	}
	detail, err := s.MyVisitorEntries(ctx, d, d.Actor, Filter{Visitor: "u:101", Limit: 20})
	if err != nil || len(detail.ProjectActivities) != 2 || detail.ProjectViews != 2 || detail.Views != 0 {
		t.Fatalf("unexpected receipt or confirmation: %+v %v", detail, err)
	}
	f.Channel = "direct"
	if filtered, err := s.MyVisitors(ctx, d, d.Actor, f); err != nil || filtered.ViewCount != 0 || len(myVisitorItems(t, filtered)) != 0 {
		t.Fatalf("private views counted as public direct visits: %+v %v", filtered, err)
	}
	if err := s.ProjectNoteRevokeMember(ctx, d, p.ID, 101); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteViewMemberVersion(ctx, 101, p.ID, v.ID, "member-view-001"); err == nil {
		t.Fatal("revoked member could replay view")
	}
}

func TestAccuracyGuestFeedbackCannotReopenConfirmedProject(t *testing.T) {
	ctx := context.Background()
	s, d, _ := projectNoteFixture(t)
	p, _, v, link := seedProjectNote(t, s, d, 101)
	if err := s.ProjectNoteSetConfirmer(ctx, d, p.ID, 101); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteConfirmShare(ctx, link.Token, 101, "confirm-test-1", v.ID); err != nil {
		t.Fatal(err)
	}
	first, err := s.ProjectNoteAddFeedbackWithSatisfaction(ctx, link.Token, 202, "请核实", ProjectNoteSatisfactionNeedsAdjustment, "feedback-id-202")
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := s.ProjectNoteAddFeedbackWithSatisfaction(ctx, link.Token, 202, "请核实", ProjectNoteSatisfactionNeedsAdjustment, "feedback-id-202")
	if err != nil || first.ID == "" || first.ID != repeat.ID || first.VersionID != v.ID {
		t.Fatalf("guest feedback retry: %+v %+v %v", first, repeat, err)
	}
	current, err := s.ProjectNoteGetProject(ctx, d, p.ID)
	if err != nil || current.Status != ProjectNoteProjectStatusConfirmed {
		t.Fatalf("guest changed confirmation: %+v %v", current, err)
	}
	if _, err = s.ProjectNoteAddFeedbackWithSatisfaction(ctx, link.Token, 101, "同意调整", ProjectNoteSatisfactionNeedsAdjustment, "feedback-id-101"); err != nil {
		t.Fatal(err)
	}
	current, err = s.ProjectNoteGetProject(ctx, d, p.ID)
	if err != nil || current.Status != ProjectNoteProjectStatusRevising {
		t.Fatalf("confirmer unable to revise: %+v %v", current, err)
	}
}

func TestAccuracyPreparedLinkNeedsVerifiedOpenAndCurrentPermission(t *testing.T) {
	ctx := context.Background()
	s, rows, scope, now := myVisitorsFixture(t)
	scope.Owners = []string{"company", "partner"}
	scope.ContentOwners = []string{"company"}
	sh := Share{ID: "share-partner", Route: publishedReaderRoute, Content: "p-1", Version: 1, Owner: "partner", Sharer: "u:11", Session: "designer-session", Channel: "app_message", Prepared: true, Origin: "miniprogram", Expires: now.Add(time.Hour)}
	store := func() {
		r := record("share", "token-share-partner", sh.Owner, now.Add(-3*time.Hour), sh)
		r.Visitor, r.Session, r.Share = sh.Sharer, sh.Session, sh.ID
		if err := rows.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int) {
		t.Helper()
		list, err := s.MyVisitFeed(ctx, scope, 11, Filter{AsOf: now, Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for _, it := range myVisitFeedItems(t, list) {
			if it.Visitor.Key == "u:55" {
				if it.View != "view-mine" || !it.SharedByMe || it.Source.Channel != "app_message" {
					t.Fatalf("unexpected attribution %+v", it)
				}
				got++
			}
		}
		if got != want {
			t.Fatalf("verified views = %d, want %d", got, want)
		}
	}
	store()
	check(0)
	visitPV(rows, "view-mine", "partner", "u:55", "session-55", "p-1", sh.ID, now.Add(-10*time.Minute), 2000)
	check(1)
	sh.Version = 2
	store()
	check(0)
	sh.Version = 1
	sh.Revoked = true
	store()
	check(0)
	sh.Revoked = false
	sh.Expires = now.Add(-time.Hour)
	store()
	check(0)
	sh.Expires = now.Add(time.Hour)
	sh.Sharer = "u:12"
	store()
	check(0)
	sh.Sharer = "u:11"
	store()
	check(1)
	seedShareIntent(rows, sh.Owner, sh.Sharer, sh.Session, sh.ID, sh.Channel, now.Add(-179*time.Minute))
	check(1)
	scope.Owners = []string{"company"}
	check(0)
}

func TestAccuracyAttributionMatchesAdminAcrossListsAndDetail(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	scope.Actor = 100
	ctx := context.Background()
	for i, reason := range []string{"unattributed", "invalid_share", "expired_share", "mismatched_share", "revoked_share", "direct"} {
		id := fmt.Sprintf("source-%d", i)
		visitPV(m, id, "one", fmt.Sprintf("u:%d", i+1), "session-"+id, "content1", "", now.Add(-time.Duration(i+2)*time.Minute), 0)
		rec := m["event/"+id]
		var ev Event
		if err := json.Unmarshal(rec.Payload, &ev); err != nil {
			t.Fatal(err)
		}
		ev.Attribution = reason
		rec.Payload = marshal(ev)
		m["event/"+id] = rec
	}
	for channel, want := range map[string]int{"unknown": 5, "direct": 1} {
		f := Filter{AsOf: now, Limit: 20, Channel: channel}
		admin, err := s.Visits(ctx, scope, f)
		if err != nil || len(visitItems(t, admin)) != want {
			t.Fatalf("admin %s: %+v %v", channel, admin, err)
		}
		feed, err := s.MyVisitFeed(ctx, scope, 100, f)
		if err != nil || len(myVisitFeedItems(t, feed)) != want || feed.ViewCount != want {
			t.Fatalf("feed %s: %+v %v", channel, feed, err)
		}
		people, err := s.MyVisitors(ctx, scope, 100, f)
		if err != nil || len(myVisitorItems(t, people)) != want || people.ViewCount != want {
			t.Fatalf("people %s: %+v %v", channel, people, err)
		}
		f.Visitor = "u:1"
		detail, err := s.MyVisitorEntries(ctx, scope, 100, f)
		if channel == "direct" && err == nil || channel == "unknown" && (err != nil || detail.Views != 1) {
			t.Fatalf("detail %s: %+v %v", channel, detail, err)
		}
	}
}

func TestAccuracyOnlyVerifiedColleaguesGetColleagueLabel(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.OrganizationID = 42
	card, err := decode[Share](rows, "share", "token-share-3")
	if err != nil {
		t.Fatal(err)
	}
	card.IssuerOrganizationID = &scope.OrganizationID
	row := rows["share/token-share-3"]
	row.Payload = marshal(card)
	rows["share/token-share-3"] = row
	verified := false
	s.ResolveColleagues = func(_ context.Context, actor int64, ids []int64) (map[int64]bool, error) {
		if actor != 11 || len(ids) != 1 || ids[0] != 22 {
			t.Fatalf("unexpected issuer lookup: %v %v", actor, ids)
		}
		return map[int64]bool{22: verified}, nil
	}
	for _, label := range []string{"other", "colleague"} {
		list, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
		if err != nil || myVisitFeedItems(t, list)[0].ShareRelation != label {
			t.Fatalf("want %s: %+v %v", label, list, err)
		}
		verified = true
	}
}

func BenchmarkWorkbenchFirstPage(b *testing.B) {
	s, rows, scope, now := reviewFixture()
	scope.Actor = 100
	for i := 0; i < 1500; i++ {
		link := fmt.Sprintf("share-%04d", i)
		seedMyShare(rows, link, "one", "u:100", now.Add(-29*24*time.Hour))
		if i < 500 {
			visitPV(rows, fmt.Sprintf("view-%04d", i), "one", fmt.Sprintf("u:%d", i%80+1), fmt.Sprintf("session-%04d", i), fmt.Sprintf("article-%03d", i%150), link, now.Add(-time.Duration(1+i)*time.Hour), 3000)
		}
	}
	for _, d := range []int{7, 30} {
		b.Run(fmt.Sprintf("days%d", d), func(b *testing.B) {
			f := Filter{Start: now.AddDate(0, 0, -d), AsOf: now, Limit: 20}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				list, err := s.MyVisitFeed(context.Background(), scope, scope.Actor, f)
				if err != nil || len(list.Items.([]MyVisitFeedItem)) != 20 {
					b.Fatalf("feed %v %v", err, list.Cursor)
				}
			}
		})
	}
}

func TestAccuracyProjectBreakdownDoesNotDoubleCountPublicReaders(t *testing.T) {
	ctx := context.Background()
	s, d, _ := projectNoteFixture(t)
	p, _, v, link := seedProjectNote(t, s, d, 101)
	if _, err := s.ProjectNoteViewMemberVersion(ctx, 101, p.ID, v.ID, "member-mixed-001"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteViewShare(ctx, link.Token, 102, v.ID, "card-mixed-001", true); err != nil {
		t.Fatal(err)
	}
	m := reviewStore{}
	visitPV(m, "public-101", p.Owner, "u:101", "session-public-101", "content1", "", s.Now().Add(-2*time.Minute), 0)
	visitPV(m, "public-103", p.Owner, "u:103", "session-public-103", "content1", "", s.Now().Add(-time.Minute), 0)
	visitPV(m, "public-anon", p.Owner, "a:anonymous-one", "session-anon-0001", "content1", "", s.Now().Add(-time.Minute), 0)
	if err := s.transaction(ctx, func(r Repository) error {
		for _, row := range m {
			if err := r.Put(row); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, read := range []func(context.Context, Scope, int64, Filter) (List, error){s.MyVisitFeed, s.MyVisitors} {
		list, err := read(ctx, d, d.Actor, Filter{Limit: 1})
		if err != nil || list.ViewCount != 5 || list.Identified != 3 || list.Anonymous != 1 || list.ProjectOnlyCount != 1 || list.Cursor == "" {
			t.Fatalf("mixed cross-page totals: %+v %v", list, err)
		}
	}
	admin, err := s.Visits(ctx, d, Filter{Limit: 1, Group: "batch"})
	if err != nil || admin.Identified != 2 || admin.Anonymous != 1 {
		t.Fatalf("admin public visitors: %+v %v", admin, err)
	}
}

func TestAccuracyPartialProjectsAndEventsNeverImplyZero(t *testing.T) {
	ctx := context.Background()
	s, d, _ := projectNoteFixture(t)
	p, _, v, _ := seedProjectNote(t, s, d, 101)
	if err := s.transaction(ctx, func(r Repository) error {
		for i := 0; i <= myProjectActivityLimit; i++ {
			at := s.Now().Add(-time.Duration(i) * time.Minute)
			id := fmt.Sprintf("project-view-%04d", i)
			view := ProjectNoteViewFact{ID: id, ProjectID: p.ID, ActorID: 101, VersionID: v.ID, ViewedAt: at, Recorded: true, Source: "project"}
			if err := r.Insert(projectNoteRecord(projectNoteViewKind, id, p.Owner, at, view, "u:101", "", v.ID, "")); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, read := range []func(context.Context, Scope, int64, Filter) (List, error){s.MyVisitFeed, s.MyVisitors} {
		list, err := read(ctx, d, d.Actor, Filter{Limit: 20})
		if err != nil || !list.ProjectActivitiesTruncated || list.EventsTruncated || list.Identified != 1 || list.ViewCount != myProjectActivityLimit {
			t.Fatalf("partial project total: %+v %v", list, err)
		}
		list, err = read(ctx, d, d.Actor, Filter{Limit: 20, Start: s.Now().Add(-29 * time.Minute)})
		if err != nil || list.ProjectActivitiesTruncated || list.ViewCount != 30 {
			t.Fatalf("narrowed range: %+v %v", list, err)
		}
	}
	other, _, scope, now := myVisitorsFixture(t)
	other.Config.VisitFeedEventCap = 2
	_, err := other.MyVisitorEntries(ctx, scope, scope.Actor, Filter{AsOf: now, Visitor: "u:77", Limit: 20})
	if trackingErrorStatus(err) != 422 {
		t.Fatalf("missing visitor in capped scan must be a range warning: %v", err)
	}
}

func TestAccuracyOnlyConfirmerCanReopenViaPackage(t *testing.T) {
	ctx := context.Background()
	s, d, p, _, v := projectPackageFixture(t)
	if err := s.ProjectNoteSetConfirmer(ctx, d, p.ID, 101); err != nil {
		t.Fatal(err)
	}
	draft, err := s.ProjectPackageSaveDraft(ctx, d, ProjectPackageDraftInput{ProjectID: p.ID, VersionIDs: []string{v.ID}, RecipientIDs: []int64{101, 102}, IdempotencyKey: "feedback-package-draft"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.ProjectPackagePreview(ctx, d, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	link, err := s.ProjectPackagePublish(ctx, d, ProjectPackagePublishInput{PackageID: draft.ID, ExpectedRevision: draft.Revision, PreviewSignature: preview.Signature, ExpiresAt: s.Now().Add(time.Hour), IdempotencyKey: "feedback-package-publish"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectPackageConfirmVersion(ctx, link.Token, 101, v.ID, "confirm-package-101"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err = s.ProjectPackageAddFeedback(ctx, link.Token, 102, v.ID, "请调整", ProjectNoteSatisfactionNeedsAdjustment, "feedback-package-102"); err != nil {
			t.Fatal(err)
		}
	}
	current, err := s.ProjectNoteGetProject(ctx, d, p.ID)
	if err != nil || current.Status != ProjectNoteProjectStatusConfirmed {
		t.Fatalf("second recipient reopened confirmed project: %v %v", current.Status, err)
	}
}

func TestAccuracyPreparedSQLRequiresScopedEvidence(t *testing.T) {
	_, _, _, now := reviewFixture()
	query := RecordQuery{VisitorKeys: []string{"u:11"}, ExactVisitors: true, Owners: []string{"partner"}, PreparedWithViewSince: now.Add(-time.Hour), AtThrough: now}
	sql, args := buildScopedQuery("tenant", "share", query, 10)
	for _, part := range []string{"opened.tenant_id=r.tenant_id", "opened.owner_id=r.owner_id", "opened.share_id=r.share_id", "opened.kind='event'", "opened.occurred_at>=?", "opened.occurred_at<=?", "'page_view'"} {
		if !strings.Contains(sql, part) {
			t.Fatalf("missing %q in SQL", part)
		}
	}
	if strings.Count(sql, "?") != len(args) {
		t.Fatalf("argument count: %v", args)
	}
	query.AtThrough = time.Time{}
	if sql, _ := buildScopedQuery("tenant", "share", query, 10); !strings.Contains(sql, "1=0") {
		t.Fatal("unbounded recovery")
	}
}
