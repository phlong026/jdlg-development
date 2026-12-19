package tracking

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func requestReadPage(f Filter) Filter {
	f.ReadPage = true
	return f
}

func TestReadPageKeepsPagingWhenSummaryCannotRun(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	scope.Actor = 100
	s.Config.VisitFeedEventCap = 6
	for i := 0; i < 157; i++ {
		id := fmt.Sprintf("item-%04d", i)
		visitPV(m, id, "one", fmt.Sprintf("u:%d", i%3+1), "session-"+id, "content1", "", now.Add(-time.Duration(1+i/75)*time.Minute), 1500)
	}
	// A profile service that can only resolve a page must not block the stream.
	s.ResolveVisitorProfiles = func(_ context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		if len(ids) > 3 {
			return nil, ErrQueryTooLarge
		}
		return nil, nil
	}
	f := requestReadPage(Filter{AsOf: now, Start: now.AddDate(0, 0, -90), Limit: 20})
	seen := map[string]bool{}
	for i := 0; i < 12; i++ {
		page, err := s.MyVisitFeed(t.Context(), scope, 100, f)
		if err != nil {
			t.Fatal(err)
		}
		items := myVisitFeedItems(t, page)
		if !visitResponseFlag(t, page, "read_page") || !page.SummaryPending || len(items) != min(20, 157-len(seen)) || page.ViewCount != 0 || page.Identified != 0 {
			t.Fatalf("page %d size %d pending %t count %d", i, len(items), page.SummaryPending, page.ViewCount)
		}
		for _, row := range items {
			if seen[row.View] || row.Visible != 1500 || row.ContentPageViews != 0 || row.CheckCode == "" {
				t.Fatalf("duplicate, missing or incorrect engagement: %s %+v", row.View, row.MyVisitEntry)
			}
			seen[row.View] = true
		}
		if page.Cursor == "" {
			break
		}
		if i == 0 {
			changed := scope
			changed.OrganizationID++
			probe := f
			probe.Cursor = page.Cursor
			if _, err := s.MyVisitFeed(t.Context(), changed, 100, probe); trackingErrorStatus(err) != 400 {
				t.Fatalf("changed grant: %v", err)
			}
			probe.AsOf = now.Add(-time.Millisecond)
			if _, err := s.MyVisitFeed(t.Context(), scope, 100, probe); trackingErrorStatus(err) != 400 {
				t.Fatalf("changed snapshot: %v", err)
			}
			// A newly received old visit only belongs to the next refresh.
			visitPV(m, "later", "one", "u:1", "late-session", "content1", "", now.Add(-2*time.Minute), 0)
			late := m["event/later"]
			var ev Event
			_ = json.Unmarshal(late.Payload, &ev)
			ev.Received = now.Add(time.Second)
			late.Payload = marshal(ev)
			m["event/later"] = late
		}
		f.Cursor = page.Cursor
	}
	if len(seen) != 157 || seen["later"] {
		t.Fatalf("incorrect snapshot, got %d", len(seen))
	}
}

func TestReadSummaryCountsOpensIndependentlyOfHeartbeatLimit(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	scope.Actor = 100
	s.Config.VisitFeedEventCap = 10
	for i := 0; i < 8; i++ {
		id := fmt.Sprintf("open-%d", i)
		visitPV(m, id, "one", fmt.Sprintf("u:%d", 1+i%2), "session-"+id, "content1", "", now.Add(-time.Duration(i+1)*time.Hour), 5000)
	}
	f := Filter{AsOf: now, Start: now.AddDate(0, 0, -7), Limit: 20}
	f.ReadSummary = true
	page, err := s.MyVisitFeed(t.Context(), scope, 100, f)
	if err != nil || !visitResponseFlag(t, page, "read_summary") || page.EventsTruncated || page.IntentTruncated || page.ViewCount != 8 || page.Identified != 2 || page.Cursor != "" {
		t.Fatalf("count=%d people=%d events_partial=%v intent_partial=%v err=%v", page.ViewCount, page.Identified, page.EventsTruncated, page.IntentTruncated, err)
	}
	if got := myVisitFeedItems(t, page); len(got) != 8 || got[0].ContentPageViews != 4 || got[0].Visitor.Intent.Level != "low" {
		t.Fatalf("summary: %d rows", len(got))
	}
}

func TestReadPageIsIndependentOfGlobalProfileAndIntentLimits(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	scope.Actor = 100
	for i := 1; i <= 160; i++ {
		id := fmt.Sprintf("open-%d", i)
		visitPV(m, id, "one", fmt.Sprintf("u:%d", 100+i), "session-"+id, "content1", "", now.Add(-time.Duration(i)*time.Minute), 0)
	}
	s.ResolveVisitorProfiles = func(_ context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		if len(ids) > 20 {
			return nil, ErrQueryTooLarge
		}
		return nil, nil
	}
	if _, err := s.MyVisitFeed(t.Context(), scope, 100, Filter{Limit: 20}); trackingErrorStatus(err) != 422 {
		t.Fatalf("expected full request to be rejected, got %v", err)
	}
	f := requestReadPage(Filter{Limit: 20})
	for i := 0; i < 2; i++ {
		page, err := s.MyVisitFeed(t.Context(), scope, 100, f)
		if err != nil || len(myVisitFeedItems(t, page)) != 20 || page.Cursor == "" {
			t.Fatalf("page %d: %v", i, err)
		}
		f.AsOf, f.Cursor = page.AsOf, page.Cursor
	}
}

func TestReadPageCombinedTiesAndSummaryAreIndependentOfProjectCap(t *testing.T) {
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	at := now.Add(-time.Minute)
	p := ProjectNoteProject{ID: "project-first", Owner: "one", DesignerID: 100, Name: "项目"}
	rows.Put(projectNoteRecord(projectNoteProjectKind, p.ID, p.Owner, at, p, "u:100", "", p.ID, ""))
	for i := 0; i < 109; i++ {
		id := fmt.Sprintf("view-%03d", i)
		v := ProjectNoteViewFact{ID: id, ProjectID: p.ID, ActorID: 101, Source: "project", ViewedAt: at, Recorded: true}
		rows.Put(projectNoteRecord(projectNoteViewKind, id, p.Owner, at, v, "u:101", "", "", ""))
	}
	// Equal record ID and timestamp across independent streams. Limit one
	// forces a boundary in the middle of this pair.
	visitPV(rows, "view-108", "one", "u:101", "shared-session", "content1", "", at, 0)
	visitPV(rows, "view-000", "one", "u:102", "another-session", "content2", "", at, 0)
	f := Filter{ReadPage: true, AsOf: now, Limit: 1}
	for i, kind := range []string{"", projectNoteViewKind, projectNoteViewKind} {
		page, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, f)
		if err != nil {
			t.Fatal(err)
		}
		items := myVisitFeedItems(t, page)
		if len(items) != 1 || items[0].Kind != kind || items[0].View != fmt.Sprintf("view-%03d", 108-i/2) || page.Cursor == "" {
			t.Fatalf("tie at page %d: %+v", i, items)
		}
		f.Cursor = page.Cursor
	}
	summary, err := s.MyVisitFeed(t.Context(), scope, 100, Filter{ReadSummary: true, Limit: 1, AsOf: now})
	if err != nil || summary.Identified != 2 || summary.ProjectOnlyCount != 0 || summary.ViewCount != 111 || summary.ProjectActivitiesTruncated || summary.Cursor != "" {
		t.Fatalf("summary: %d people, %d opens, truncated=%v err=%v", summary.Identified, summary.ViewCount, summary.ProjectActivitiesTruncated, err)
	}
	items := myVisitFeedItems(t, summary)
	if len(items) != 1 || items[0].View != "view-108" || items[0].Kind != "" {
		t.Fatalf("summary lost first visible key: %+v", items)
	}
}

func TestReadSummaryRequestsProfilesOnlyForVisibleFirstPage(t *testing.T) {
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	for i := 0; i < 125; i++ {
		id := fmt.Sprintf("visit-%03d", i)
		visitPV(rows, id, "one", fmt.Sprintf("u:%d", i+300), "session-"+id, "content1", "", now.Add(-time.Minute), 0)
	}
	profiles := 0
	s.ResolveVisitorProfiles = func(_ context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		profiles += len(ids)
		if profiles > 20 {
			return nil, ErrQueryTooLarge
		}
		return nil, nil
	}
	summary, err := s.MyVisitFeed(t.Context(), scope, 100, Filter{ReadSummary: true, AsOf: now, Limit: 20})
	if err != nil || summary.ViewCount != 125 || summary.Identified != 125 || profiles > 20 || summary.Cursor != "" {
		t.Fatalf("summary opens=%d people=%d profiles=%d err=%v", summary.ViewCount, summary.Identified, profiles, err)
	}
	for i, item := range myVisitFeedItems(t, summary) {
		if item.View != fmt.Sprintf("visit-%03d", 124-i) || item.Visitor.Intent.Level != "low" {
			t.Fatalf("summary did not match first page: %s", item.View)
		}
	}
}

func TestReadPageAdvancesAcrossDeletedSessionsInBoundedBatches(t *testing.T) {
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	for i := 0; i < 600; i++ {
		id := fmt.Sprintf("hidden-%04d", i)
		visitPV(rows, id, "one", "u:1", "s-"+id, "content1", "", now.Add(-time.Minute), 0)
		rows.Put(record("deletion_session", "s-"+id, "", now, true))
	}
	visitPV(rows, "first", "one", "u:2", "s-first", "content1", "", now.Add(-time.Second), 0)
	visitPV(rows, "last", "one", "u:3", "s-last", "content1", "", now.Add(-time.Hour), 0)
	f := Filter{ReadPage: true, Limit: 20, AsOf: now}
	var views []string
	empty := 0
	for i := 0; i < 15; i++ {
		p, err := s.MyVisitFeed(t.Context(), scope, 100, f)
		if err != nil {
			t.Fatal(err)
		}
		items := myVisitFeedItems(t, p)
		if len(items) == 0 {
			empty++
		}
		for _, row := range items {
			views = append(views, row.View)
		}
		if p.Cursor == "" {
			break
		}
		raw, err := base64.RawURLEncoding.DecodeString(p.Cursor)
		if err != nil || bytes.Contains(raw, []byte("hidden-")) {
			t.Fatal("cursor disclosed a deleted record ID")
		}
		if p.Cursor == f.Cursor {
			t.Fatal("non-advancing cursor")
		}
		f.Cursor = p.Cursor
	}
	if empty == 0 || len(views) != 2 || views[0] != "first" || views[1] != "last" {
		t.Fatalf("empty pages=%d visits=%v", empty, views)
	}
}

func TestReadPageReplayAndProjectSummaryTruncation(t *testing.T) {
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	s.Config.VisitFeedEventCap = 3
	for i := 0; i < 70; i++ {
		id := fmt.Sprintf("event-%04d", i)
		visitPV(rows, id, "one", "u:1", "shared-session", "content1", "", now.Add(-time.Duration(i+1)*time.Minute), 0)
	}
	first := rows["event/event-0000"]
	var replay Event
	if err := json.Unmarshal(first.Payload, &replay); err != nil {
		t.Fatal(err)
	}
	replay.View = "event-0069"
	first.Payload = marshal(replay)
	rows["event/event-0000"] = first
	project := ProjectNoteProject{ID: "project-a", Owner: "one", DesignerID: scope.Actor, Name: "项目"}
	rows.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, now, project, "u:100", "", project.ID, ""))
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("visit-%03d", i)
		at := now.Add(-time.Duration(i+1) * time.Hour)
		view := ProjectNoteViewFact{ID: id, ProjectID: project.ID, ActorID: 102, Source: "project", ViewedAt: at, Recorded: true}
		rows.Put(projectNoteRecord(projectNoteViewKind, id, project.Owner, at, view, "u:102", "", "", ""))
	}
	f := Filter{AsOf: now, Limit: 20, ReadPage: true}
	seen := map[string]bool{}
	for i := 0; i < 6; i++ {
		out, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range myVisitFeedItems(t, out) {
			if seen[item.View] || item.View == "event-0069" && !item.Occurred.Equal(now.Add(-70*time.Minute)) {
				t.Fatalf("duplicate or incorrect opening %q", item.View)
			}
			seen[item.View] = true
		}
		if out.Cursor == "" {
			break
		}
		f.Cursor = out.Cursor
	}
	if len(seen) != 73 {
		t.Fatalf("views=%d", len(seen))
	}
	sum, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, Filter{ReadSummary: true, AsOf: now})
	if err != nil || !sum.EventsTruncated || !sum.IntentTruncated || !sum.ProjectActivitiesTruncated || sum.ViewCount != 6 || sum.ProjectOnlyCount != 1 {
		t.Fatalf("summary opens=%d events=%t projects=%t intent=%t err=%v", sum.ViewCount, sum.EventsTruncated, sum.ProjectActivitiesTruncated, sum.IntentTruncated, err)
	}
}
