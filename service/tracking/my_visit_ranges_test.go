package tracking

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func visitResponseFlag(t *testing.T, result any, name string) bool {
	t.Helper()
	var response map[string]any
	if err := json.Unmarshal(marshal(result), &response); err != nil {
		t.Fatal(err)
	}
	return response[name] == true
}

func TestHistoricalReadsAreNotDisplacedByNewerIntentEvents(t *testing.T) {
	ctx := context.Background()
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	s.Config.VisitFeedEventCap = 3
	for day := 1; day <= 6; day++ {
		id := fmt.Sprintf("day-%d", day)
		visitPV(rows, id, "one", "u:1", "session-"+id, "content1", "", now.AddDate(0, 0, -day), 0)
	}
	f := Filter{AsOf: now, Start: now.AddDate(0, 0, -6), End: now.AddDate(0, 0, -4), Limit: 1}
	for _, read := range []func(context.Context, Scope, int64, Filter) (List, error){s.MyVisitFeed, s.MyVisitors} {
		page, err := read(ctx, scope, scope.Actor, f)
		if err != nil || page.EventsTruncated || page.ViewCount != 2 || page.Identified != 1 {
			t.Errorf("earlier two days: reads=%d people=%d incomplete=%t err=%v", page.ViewCount, page.Identified, page.EventsTruncated, err)
		}
		if !visitResponseFlag(t, page, "intent_truncated") {
			t.Error("missing intent warning on complete date range")
		}
	}
	f.Visitor = "u:1"
	first, err := s.MyVisitorEntries(ctx, scope, scope.Actor, f)
	if err != nil || first.EventsTruncated || first.Views != 2 || first.Cursor == "" || len(first.Items) != 1 || first.Items[0].View != "day-5" || !visitResponseFlag(t, first, "intent_truncated") {
		t.Fatalf("earlier detail page: views=%d partial=%t err=%v", first.Views, first.EventsTruncated, err)
	}
	f.Cursor = first.Cursor
	next, err := s.MyVisitorEntries(ctx, scope, scope.Actor, f)
	if err != nil || len(next.Items) != 1 || next.Items[0].View != "day-6" || next.Cursor != "" {
		t.Fatalf("earlier detail second page: %+v %v", next.Items, err)
	}
}

func TestVisitCapReportsOnlyWindowsThatLostEvents(t *testing.T) {
	ctx := context.Background()
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	s.Config.VisitFeedEventCap = 2
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("read-%d", i)
		visitPV(rows, id, "one", "u:1", "session-"+id, "content1", "", now.AddDate(0, 0, -i), 0)
		if i == 2 {
			page, err := s.MyVisitFeed(ctx, scope, 100, Filter{AsOf: now})
			if err != nil || page.EventsTruncated || visitResponseFlag(t, page, "intent_truncated") || page.ViewCount != 2 {
				t.Errorf("exact cap: partial=%t reads=%d err=%v", page.EventsTruncated, page.ViewCount, err)
			}
		}
	}
	f := Filter{AsOf: now, Start: now.AddDate(0, 0, -2), Limit: 1}
	first, err := s.MyVisitFeed(ctx, scope, 100, f)
	if err != nil || first.EventsTruncated || !visitResponseFlag(t, first, "intent_truncated") || first.ViewCount != 2 || first.Cursor == "" {
		t.Fatalf("intent only: partial=%t count=%d err=%v", first.EventsTruncated, first.ViewCount, err)
	}
	f.Cursor = first.Cursor
	visitPV(rows, "later", "one", "u:1", "s-later", "content1", "", now.Add(time.Minute), 0)
	next, err := s.MyVisitFeed(ctx, scope, 100, f)
	if err != nil || next.Cursor != "" || len(myVisitFeedItems(t, next)) != 1 || myVisitFeedItems(t, next)[0].View != "read-2" {
		t.Fatalf("page 2: %+v %v", next.Items, err)
	}
	s.Config.VisitFeedEventCap = 3
	visitPV(rows, "older", "one", "u:1", "session-old", "content1", "", now.AddDate(0, 0, -45), 0)
	page, err := s.MyVisitFeed(ctx, scope, 100, Filter{AsOf: now})
	if err != nil || !page.EventsTruncated || visitResponseFlag(t, page, "intent_truncated") || page.ViewCount != 3 {
		t.Fatalf("reads only: partial=%t count=%d err=%v", page.EventsTruncated, page.ViewCount, err)
	}
}

func TestVisitMaterialSourceAndRepeatedViewMatchFeed(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	scope.Actor = 100
	for i, reason := range []string{"direct", "unattributed", "direct"} {
		id := fmt.Sprintf("read-%d", i)
		visitPV(m, id, "one", "u:1", "session-1", "content1", "", now.Add(-time.Duration(i+1)*time.Minute), 0)
		row := m["event/"+id]
		var ev Event
		if err := json.Unmarshal(row.Payload, &ev); err != nil {
			t.Fatal(err)
		}
		ev.Attribution = reason
		if i == 2 {
			ev.View = "read-0"
		}
		row.Payload = marshal(ev)
		m["event/"+id] = row
	}
	for _, channel := range []string{"direct", "unknown"} {
		f := Filter{AsOf: now, Channel: channel, MaterialKind: "content"}
		page, err := s.MyContentStats(context.Background(), scope, scope.Actor, f)
		items := page.Items.([]MyContentStat)
		if err != nil || len(items) != 1 || items[0].Views != 1 {
			t.Errorf("%s counts=%+v err=%v", channel, items, err)
		}
	}
}

func TestVisitPreviewKeepsSnapshotAndFiltersBeforePagination(t *testing.T) {
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	for i := 1; i <= 360; i++ {
		id := fmt.Sprintf("open-%04d", i)
		visitPV(rows, id, "one", fmt.Sprintf("u:%d", i+1000), id, "content1", "", now.Add(-time.Duration(i)*time.Minute), 1500)
	}
	idsRead := 0
	s.ResolveVisitorProfiles = func(_ context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		idsRead += len(ids)
		return map[int64]VisitorProfile{1360: {Nickname: "只在末页"}}, nil
	}
	f := Filter{RecentOnly: true, Limit: 20}
	ctx := context.Background()
	first, err := s.MyVisitFeed(ctx, scope, 100, f)
	if err != nil {
		t.Fatal(err)
	}
	if !visitResponseFlag(t, first, "summary_pending") || len(myVisitFeedItems(t, first)) != 20 || first.Cursor != "" || first.ViewCount != 0 || first.Identified != 0 || idsRead > 100 {
		t.Errorf("preview profiles=%d pending=%t total=%d cursor=%t", idsRead, visitResponseFlag(t, first, "summary_pending"), first.ViewCount, first.Cursor != "")
	}
	s.Now = func() time.Time { return now.Add(time.Minute) }
	visitPV(rows, "late-open", "one", "u:4444", "late-session", "content1", "", s.Now(), 0)
	complete, err := s.MyVisitFeed(ctx, scope, 100, Filter{AsOf: first.AsOf, Limit: 20})
	if err != nil || complete.ViewCount != 360 || complete.Cursor == "" {
		t.Fatalf("complete count=%d %v", complete.ViewCount, err)
	}
	for i, it := range myVisitFeedItems(t, first) {
		if it.View != myVisitFeedItems(t, complete)[i].View {
			t.Fatal("different first page for same snapshot")
		}
	}
	f.Search = "只在末页"
	search, err := s.MyVisitFeed(ctx, scope, 100, f)
	if err != nil || visitResponseFlag(t, search, "summary_pending") || search.ViewCount != 1 || myVisitFeedItems(t, search)[0].View != "open-0360" {
		t.Fatalf("search hidden by preview: count=%d err=%v", search.ViewCount, err)
	}
	f.Search = ""
	f.Intent = "low"
	filtered, err := s.MyVisitFeed(ctx, scope, 100, f)
	if err != nil || visitResponseFlag(t, filtered, "summary_pending") || filtered.ViewCount != 361 {
		t.Fatalf("intent filter limited to preview count=%d err=%v", filtered.ViewCount, err)
	}
}

func TestVisitProjectChannelOnlyIncludesProjectReads(t *testing.T) {
	ctx := context.Background()
	s, d, _ := projectNoteFixture(t)
	p, _, v, _ := seedProjectNote(t, s, d, 101)
	if _, err := s.ProjectNoteViewMemberVersion(ctx, 101, p.ID, v.ID, "project-filter-view"); err != nil {
		t.Fatal(err)
	}
	m := reviewStore{}
	visitPV(m, "public-filter", p.Owner, "u:102", "public-session", "content1", "", s.Now().Add(-time.Minute), 0)
	if err := s.transaction(ctx, func(r Repository) error { return r.Put(m["event/public-filter"]) }); err != nil {
		t.Fatal(err)
	}
	f := Filter{Limit: 20, Channel: "project"}
	for _, read := range []func(context.Context, Scope, int64, Filter) (List, error){s.MyVisitFeed, s.MyVisitors} {
		list, err := read(ctx, d, d.Actor, f)
		if err != nil || list.ViewCount != 1 || list.ProjectOnlyCount != 1 || list.EventsTruncated {
			t.Errorf("project customer filter counts=%d project=%d err=%v", list.ViewCount, list.ProjectOnlyCount, err)
		}
	}
	f.Visitor = "u:101"
	detail, err := s.MyVisitorEntries(ctx, d, d.Actor, f)
	if err != nil || detail.Views != 0 || detail.ProjectViews != 1 {
		t.Fatalf("project detail counts=%d project=%d err=%v", detail.Views, detail.ProjectViews, err)
	}
}

func TestLateProjectViewDoesNotShiftSnapshotOrConsumeItsLimit(t *testing.T) {
	s, d, _ := projectNoteFixture(t)
	ctx := context.Background()
	p, _, v, _ := seedProjectNote(t, s, d, 101)
	now := s.Now()
	if err := s.transaction(ctx, func(r Repository) error {
		for i := 0; i <= myProjectActivityLimit; i++ {
			at := now.Add(-time.Duration(i+1) * time.Second)
			id := fmt.Sprintf("read-in-project-%03d", i)
			view := ProjectNoteViewFact{ID: id, ProjectID: p.ID, ActorID: 101, VersionID: v.ID, ViewedAt: at, Source: "project", Recorded: true}
			if i == 0 {
				view.ReceivedAt = now.Add(2 * time.Second)
			}
			if err := r.Insert(projectNoteRecord(projectNoteViewKind, id, p.Owner, at, view, "u:101", "", v.ID, "")); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, read := range []func(context.Context, Scope, int64, Filter) (List, error){s.MyVisitFeed, s.MyVisitors} {
		page, err := read(ctx, d, d.Actor, Filter{AsOf: now, Limit: 20})
		if err != nil || page.ProjectActivitiesTruncated || page.ViewCount != 100 {
			t.Errorf("old snapshot: count=%d truncated=%t err=%v", page.ViewCount, page.ProjectActivitiesTruncated, err)
		}
		if rows, ok := page.Items.([]MyVisitFeedItem); ok && rows[0].View != "read-in-project-001" {
			t.Errorf("late opening shifted first page: %q", rows[0].View)
		}
	}
	s.Now = func() time.Time { return now.Add(3 * time.Second) }
	page, err := s.MyVisitFeed(ctx, d, d.Actor, Filter{Limit: 20})
	if err != nil || !page.ProjectActivitiesTruncated || myVisitFeedItems(t, page)[0].View != "read-in-project-000" {
		t.Errorf("fresh snapshot missing late record: %v", err)
	}
}

func TestViewReplayDoesNotChangeLegacyBinding(t *testing.T) {
	s, _ := fixture(t)
	en := enter(t, s, 22)
	view := ev(s, en, "old-view-format", "page_view", s.Now())
	if result := accept(t, s, en, view); result[0].Status != "accepted" {
		t.Fatalf("not accepted: %+v", result)
	}
	if err := s.readTransaction(t.Context(), func(r Repository) error {
		b, err := decode[map[string]string](r, "view_binding", view.View)
		if err != nil {
			return err
		}
		if len(b) != 4 || b["route"] != view.Route || b["session"] != en.Session {
			t.Errorf("rollback reader rejects new view binding: %v", b)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type visitProjectQueryCounter struct {
	reviewStore
	individual, batches int
}

func (r *visitProjectQueryCounter) Get(kind, id string) (Record, error) {
	if kind == projectNoteProjectKind || kind == projectNoteProjectDeletionKind {
		r.individual++
	}
	return r.reviewStore.Get(kind, id)
}

func (r *visitProjectQueryCounter) ListScoped(kind string, q RecordQuery) ([]Record, error) {
	if kind == projectNoteProjectKind || kind == projectNoteProjectDeletionKind {
		r.batches++
		if len(q.IDs) == 0 {
			return nil, ErrQueryTooLarge
		}
	}
	return scopedRecords(r.reviewStore, kind, q)
}

func TestProjectReadPageBatchesProjectsAndStillHonorsDeletion(t *testing.T) {
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	grants := 0
	s.IsContentOperator = func(_ context.Context, actor int64, owner string) (bool, error) {
		grants++
		return actor == scope.Actor && owner == "one", nil
	}
	for i := 0; i < 90; i++ {
		id := fmt.Sprintf("project-%d", i)
		at := now.Add(-time.Duration(i+1) * time.Minute)
		p := ProjectNoteProject{ID: id, Owner: "one", Name: id, DesignerID: scope.Actor}
		rows.Put(projectNoteRecord(projectNoteProjectKind, id, p.Owner, at, p, "u:100", "", id, ""))
		v := ProjectNoteViewFact{ID: "event-" + id, ProjectID: id, ActorID: 101, ViewedAt: at, Source: "project", Recorded: true}
		rows.Put(projectNoteRecord(projectNoteViewKind, v.ID, p.Owner, at, v, "u:101", id, "version", ""))
		if i == 0 {
			d := ProjectNoteProjectDeletion{ProjectID: id, Revision: 2, DeletedBy: scope.Actor, DeletedAt: now}
			rows.Put(projectNoteRecord(projectNoteProjectDeletionKind, id, p.Owner, now, d, "u:100", id, id, ""))
		}
	}
	r := &visitProjectQueryCounter{reviewStore: rows}
	f := Filter{Start: now.AddDate(0, 0, -1), End: now, AsOf: now}
	acts, partial, err := s.projectReadActivities(t.Context(), r, scope, scope.Actor, f, false)
	if err != nil || partial || len(acts["u:101"]) != 89 || acts["u:101"][0].ProjectName != "project-1" || grants != 1 {
		t.Fatalf("visible projects=%d grants=%d partial=%t err=%v", len(acts["u:101"]), grants, partial, err)
	}
	if r.individual != 0 || r.batches != 2 {
		t.Fatalf("project and deletion reads: %d individual, %d batches", r.individual, r.batches)
	}
}

func TestAuthorizedVisitReferenceSurvivesPreviewAndContainsNoRawID(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	var first string
	for _, preview := range []bool{true, false} {
		page, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, Filter{AsOf: now, RecentOnly: preview})
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for j, item := range myVisitFeedItems(t, page) {
			var data struct {
				Code string `json:"check_code"`
			}
			if err := json.Unmarshal(marshal(item), &data); err != nil {
				t.Fatal(err)
			}
			if data.Code != "V-"+hash(scope.Tenant + "|page_view|" + item.View)[:16] || seen[data.Code] {
				t.Fatalf("missing or invalid public code %q", data.Code)
			}
			seen[data.Code] = true
			if j == 0 {
				if !preview && first != data.Code {
					t.Fatal("reference changed after summary")
				}
				first = data.Code
			}
		}
	}
	projectService, d, _ := projectNoteFixture(t)
	p, _, v, _ := seedProjectNote(t, projectService, d, 101)
	if _, err := projectService.ProjectNoteViewMemberVersion(t.Context(), 101, p.ID, v.ID, "private-member-open"); err != nil {
		t.Fatal(err)
	}
	page, err := projectService.MyVisitFeed(t.Context(), d, d.Actor, Filter{Channel: "project"})
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Code string `json:"check_code"`
	}
	if json.Unmarshal(marshal(myVisitFeedItems(t, page)[0]), &data) != nil || data.Code != "P-"+hash(d.Tenant + "|note_view|private-member-open")[:16] {
		t.Fatalf("invalid private code %q", data.Code)
	}
}

func TestJoiningLaterDoesNotRelabelCustomerCardsAsColleague(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.OrganizationID = 42
	s.ResolveColleagues = func(_ context.Context, actor int64, ids []int64) (map[int64]bool, error) {
		return map[int64]bool{22: true}, nil
	}
	// A legacy card has no organization snapshot, even if its issuer is now a peer.
	legacy, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, Filter{AsOf: now})
	if err != nil || myVisitFeedItems(t, legacy)[0].ShareRelation != "other" {
		t.Errorf("current membership changed an unverified legacy card: %v", err)
	}
	for _, org := range []int64{0, 9, 42} {
		rec := rows["share/token-share-3"]
		var card Share
		if err := json.Unmarshal(rec.Payload, &card); err != nil {
			t.Fatal(err)
		}
		card.IssuerOrganizationID = &org
		rec.Payload = marshal(card)
		rows["share/token-share-3"] = rec
		list, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, Filter{AsOf: now})
		if err != nil {
			t.Fatal(err)
		}
		label := myVisitFeedItems(t, list)[0].ShareRelation
		if (label == "colleague") != (org == scope.OrganizationID) {
			t.Errorf("org at issuance %d now %d label %s", org, scope.OrganizationID, label)
		}
	}
}

func TestVisitSameNicknameStaysSeparateAfterDeletionAtOriginalSnapshot(t *testing.T) {
	ctx := t.Context()
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	s.ResolveVisitorProfiles = func(context.Context, []int64) (map[int64]VisitorProfile, error) {
		return map[int64]VisitorProfile{1: {Nickname: "王女士"}, 2: {Nickname: "王女士"}}, nil
	}
	visitPV(rows, "first-open", "one", "u:1", "first-session", "content1", "", now.Add(-time.Minute), 1000)
	visitPV(rows, "second-open", "one", "u:2", "second-session", "content2", "", now.Add(-2*time.Minute), 1000)
	filter := Filter{Search: "王女士", AsOf: now, Limit: 20}
	for _, read := range []func(context.Context, Scope, int64, Filter) (List, error){s.MyVisitFeed, s.MyVisitors} {
		got, err := read(ctx, scope, scope.Actor, filter)
		if err != nil || got.Identified != 2 || got.ViewCount != 2 {
			t.Fatalf("namesakes: people=%d views=%d err=%v", got.Identified, got.ViewCount, err)
		}
	}
	for key, want := range map[string]string{"u:1": "first-open", "u:2": "second-open"} {
		detail, err := s.MyVisitorEntries(ctx, scope, scope.Actor, Filter{Visitor: key, AsOf: now})
		if err != nil || len(detail.Items) != 1 || detail.Items[0].View != want {
			t.Fatalf("detail for %s includes another account: %+v, %v", key, detail.Items, err)
		}
	}
	deletedAt := now.Add(time.Second)
	s.Now = func() time.Time { return deletedAt }
	if err := rows.Put(record("deletion", "u:1", "one", deletedAt, map[string]any{"deleted_at": deletedAt})); err != nil {
		t.Fatal(err)
	}
	for _, f := range []Filter{filter, {RecentOnly: true, AsOf: now}} {
		list, err := s.MyVisitFeed(ctx, scope, scope.Actor, f)
		if err != nil {
			t.Fatal(err)
		}
		if items := myVisitFeedItems(t, list); len(items) != 1 || items[0].Visitor.Key != "u:2" || items[0].View != "second-open" {
			t.Fatalf("stale snapshot leaked deleted visitor: %+v", items)
		}
	}
	if _, err := s.MyVisitorEntries(ctx, scope, scope.Actor, Filter{Visitor: "u:1", AsOf: now}); trackingErrorStatus(err) != 404 {
		t.Fatalf("deleted visitor should be unavailable at old snapshot: %v", err)
	}
}
