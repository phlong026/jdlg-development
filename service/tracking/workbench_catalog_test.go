package tracking

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestWorkbenchExcludesTemplateAndAIToolVisitsBeforePagingButKeepsSavedWorkAndTracking(t *testing.T) {
	s, rows, scope, at := reviewFixture()
	ctx := context.Background()
	draft := Content{ID: "saved-gallery", Owner: "one", Title: "外立面方案", Type: "article", Status: "draft",
		BodyFormat: "article_v2", Body: `{"schema":1,"blocks":[{"kind":"image","media_id":"image-a"}]}`, SourceNote: "来自AI生成任务 task-001"}
	rows.Put(record("content", draft.ID, draft.Owner, at.Add(-3*time.Hour), draft))
	published := catalogSeed(rows, "published-article", draft.Title, "one", 1, at.Add(-2*time.Hour))
	snapshot := func(route, kind string, created time.Time) string {
		t.Helper()
		c := Content{ID: LegacyID(route, 1), Title: draft.Title, Type: kind, Version: 1, Status: "published", ReadOnly: true, Route: route}
		if err := saveLegacy(rows, c, "one", created); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	template := snapshot(templateTrackingRoute, "template", at.Add(-90*time.Minute))
	detail := snapshot("pages/aitooldetail/aitooldetail", "ai_tool", at.Add(-time.Hour))
	tool := snapshot("pages/aitoolworkbench/aitoolworkbench", "ai_tool", at.Add(-time.Minute))
	catalogVisit(rows, "tool-view", "one", "u:4", "session-tool", tool, 1, at.Add(-time.Minute), 0)
	catalogVisit(rows, "template-view", "one", "u:4", "session-template", template, 1, at.Add(-80*time.Minute), 0)

	for _, order := range []string{"", "created_at", "page_views", "collection", "last_visit", "shares", "visible_ms"} {
		t.Run("sort="+order, func(t *testing.T) {
			f := Filter{Sort: order, AsOf: at, Limit: 1}
			for _, id := range []string{published.ID, draft.ID} {
				page, err := s.WorkbenchContents(ctx, scope, f)
				if err != nil {
					t.Fatal(err)
				}
				wantMore := id == published.ID
				if items := page.Items.([]Content); len(items) != 1 || items[0].ID != id || (page.Cursor != "") != wantMore {
					t.Fatalf("wanted %q, got %+v with cursor %q", id, items, page.Cursor)
				}
				f.Cursor = page.Cursor
			}
		})
	}
	for _, tc := range []struct {
		filter Filter
		want   []string
	}{
		{Filter{ContentSearch: "外立面", TypeFilter: "article"}, []string{published.ID}},
		{Filter{Content: template}, nil},
		{Filter{Content: detail}, nil},
		{Filter{UnassignedOnly: true}, []string{published.ID, draft.ID}},
		{Filter{TypeFilter: "gallery"}, []string{draft.ID}},
	} {
		page, err := s.WorkbenchContents(ctx, scope, tc.filter)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, item := range page.Items.([]Content) {
			got = append(got, item.ID)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("filter %+v returned %v, want %v", tc.filter, got, tc.want)
		}
	}
	for _, id := range []string{template, tool} {
		tracked, err := s.Contents(ctx, scope, Filter{AsOf: at}, id)
		if err != nil {
			t.Fatal(err)
		}
		if items := tracked.Items.([]Content); len(items) != 1 || items[0].ID != id || items[0].PageViews != 1 {
			t.Fatalf("visits to %s must still be available for tracking: %+v", id, items)
		}
	}
}

func TestWorkbenchContentsSortsBeforePaging(t *testing.T) {
	s, rows, scope, at := reviewFixture()
	scope.View = false
	first := catalogSeed(rows, "content-a", "同一主题一", "one", 2, at.Add(-3*time.Hour))
	first.Shares, first.PageViews = 50, 60
	rows.Put(record("content", first.ID, first.Owner, at.Add(-3*time.Hour), first))
	catalogSeed(rows, "content-b", "同一主题二", "one", 1, at.Add(-2*time.Hour))
	catalogSeed(rows, "content-c", "同一主题三", "one", 1, at.Add(-time.Hour))
	catalogSeed(rows, "ignored", "另一个主题", "one", 1, at.Add(-time.Minute))
	catalogSeed(rows, "foreign", "同一主题外部", "two", 1, at.Add(-time.Minute))

	// Two visits by the same person on different versions both count.
	catalogVisit(rows, "page-a1", "one", "u:4", "session-a1", "content-a", 1, at.Add(-30*time.Minute), 2000)
	catalogVisit(rows, "page-a2", "one", "u:4", "session-a2", "content-a", 2, at.Add(-28*time.Minute), 0)
	catalogVisit(rows, "page-b1", "one", "u:5", "session-b", "content-b", 1, at.Add(-30*time.Minute), 0)
	catalogVisit(rows, "page-c1", "one", "u:5", "session-c", "content-c", 1, at.Add(-30*time.Minute), 0)
	catalogVisit(rows, "other-view", "two", "u:6", "session-other", "content-b", 1, at.Add(-30*time.Minute), 0)
	previewAt := at.Add(-20 * time.Minute)
	preview := Event{ID: "preview-visit", Type: "page_view", View: "preview-visit", Session: "session-preview", Content: "content-b", Occurred: previewAt, Received: previewAt, Flags: []string{"preview"}}
	row := record("event", preview.ID, "one", previewAt, preview)
	row.Visitor, row.Session, row.Content = "u:5", preview.Session, preview.Content
	rows.Put(row)
	// Mix retained data with raw traffic and assert that title filtering is
	// pushed into the repositories that supply each source.
	if err := s.RebuildSessionSummaries(rows, "session-a1", at); err != nil {
		t.Fatal(err)
	}
	rows.Put(record("summary_state", "session-a1", "one", at, summaryState{Metric: MetricVersion, RawExpired: true}))
	rows.Remove("event", "page-a1")
	rows.Remove("event", "page-a1-visible")
	indexed := &indexedTestStore{rows: rows, t: t}
	s.Store = indexed

	for _, tt := range []struct {
		sort string
		ids  []string
	}{
		{"", []string{"content-c", "content-b", "content-a"}},
		{"page_views", []string{"content-a", "content-c", "content-b"}},
	} {
		filter := Filter{Sort: tt.sort, Owner: "one", ContentSearch: "同一主题", TypeFilter: "article", AsOf: at, Limit: 1}
		var got []string
		for range tt.ids {
			page, err := s.WorkbenchContents(context.Background(), scope, filter)
			if err != nil {
				t.Fatal(err)
			}
			items := page.Items.([]Content)
			if len(items) != 1 {
				t.Fatalf("got page %+v", page)
			}
			item := items[0]
			if item.CreatedAt == nil {
				t.Fatalf("pre-upgrade content has no creation time: %+v", item)
			}
			if tt.sort == "page_views" {
				want := map[string]int{"content-a": 2, "content-b": 1, "content-c": 1}[item.ID]
				if item.PageViews != want || item.Identified != 0 || item.Anonymous != 0 || item.LastVisit != nil || item.VisibleMS != 0 || item.Shares != 0 {
					t.Fatalf("invalid count or extraneous visitor metrics: %+v", item)
				}
			}
			got = append(got, item.ID)
			filter.Cursor = page.Cursor
		}
		if !slices.Equal(got, tt.ids) || filter.Cursor != "" {
			t.Fatalf("%s order = %v, cursor = %q; want %v", tt.sort, got, filter.Cursor, tt.ids)
		}
	}

	for _, call := range indexed.calls {
		query := call.query
		if call.kind == "daily_summary" || call.kind == "event" && query.Sessions == nil {
			if !slices.Equal(query.ContentIDs, []string{"content-a", "content-b", "content-c"}) {
				t.Fatalf("unbounded %s candidate query: %+v", call.kind, query)
			}
		}
	}

	_, err := s.WorkbenchContents(context.Background(), scope, Filter{Sort: "page_views", VisitorSearch: "some visitor"})
	requireQueryError(t, err, 403)
	_, err = s.Visitors(context.Background(), scope, Filter{})
	requireQueryError(t, err, 403)
}

func TestWorkbenchContentsGroupsByOwnedCollectionAcrossPages(t *testing.T) {
	s, rows, scope, at := reviewFixture()
	scope.View = false
	for i, id := range []string{"ungrouped", "first-old", "first-new", "item-latest", "deleted-group"} {
		catalogSeed(rows, id, id, "one", 1, at.Add(-time.Duration(i+1)*time.Hour))
	}
	seed := func(id, title string, actor int64, status string, created time.Time, ids ...string) ProjectCollection {
		items := make([]ProjectCollectionItem, 0, len(ids))
		for _, id := range ids {
			items = append(items, ProjectCollectionItem{ContentID: id, ContentVersion: 1})
		}
		col := ProjectCollection{ID: id, Title: title, Owner: "one", CreatorActor: actor, Status: status, CreatedAt: created, Items: items}
		rows.Put(projectCollectionRecord(projectCollectionKind, col, created))
		return col
	}
	seed("collection-b", "B", scope.Actor, "published", at.Add(-30*time.Minute), "first-old", "item-latest")
	group := seed("collection-a", "A", scope.Actor, "draft", at.Add(-20*time.Minute), "first-old", "first-new")
	seed("collection-foreign", "Hidden", scope.Actor+1, "published", at.Add(-10*time.Minute), "ungrouped")
	seed("collection-deleted", "Deleted", scope.Actor, "deleted", at.Add(-5*time.Minute), "deleted-group")
	seed("collection-revoked", "已撤回", scope.Actor, "revoked", at.Add(-time.Minute), "first-old", "ungrouped")
	seed("collection-c", "C", scope.Actor, "draft", group.CreatedAt, "first-new")
	seed("collection-future", "Future", scope.Actor, "draft", at.Add(time.Minute), "item-latest")

	indexed := &indexedTestStore{rows: rows, t: t}
	s.Store = indexed
	filter := Filter{Sort: "collection", AsOf: at, Limit: 1}
	wantIDs := []string{"first-old", "first-new", "item-latest", "ungrouped", "deleted-group"}
	wantTitles := []string{"A", "A", "B", "", ""}
	var firstCursor string
	for index, id := range wantIDs {
		page, err := s.WorkbenchContents(context.Background(), scope, filter)
		if err != nil {
			t.Fatal(err)
		}
		items := page.Items.([]Content)
		if len(items) != 1 || items[0].ID != id || items[0].CollectionTitle != wantTitles[index] {
			t.Fatalf("page %d = %+v, want id=%s collection=%q", index, items, id, wantTitles[index])
		}
		filter.Cursor = page.Cursor
		if index == 0 {
			firstCursor = page.Cursor
		}
	}
	if filter.Cursor != "" || firstCursor == "" {
		t.Fatalf("invalid cursor after grouping: first=%q last=%q", firstCursor, filter.Cursor)
	}
	group.Title = "C"
	rows.Put(projectCollectionRecord(projectCollectionKind, group, at.Add(time.Minute)))
	filter.Cursor = firstCursor
	_, err := s.WorkbenchContents(context.Background(), scope, filter)
	requireQueryError(t, err, 409)
	var folderReads int
	for _, call := range indexed.calls {
		if call.kind == projectCollectionKind {
			folderReads++
			if !call.query.CollectionSourceMetadata {
				t.Fatal("grouping read full collection bodies")
			}
		}
	}
	if folderReads != len(wantIDs)+1 {
		t.Fatalf("grouping read folders %d times for %d requests", folderReads, len(wantIDs)+1)
	}
}

func TestWorkbenchCollectionMembershipUsesAuthorizedCrossOwnerCopies(t *testing.T) {
	s, author, work, other, source, published := publishedCollectionFixture(t)
	ctx := context.Background()
	copyOwner := author
	copyOwner.Actor++
	copyOwner.Owners = []string{work.Owner, "design-team"}
	draft, err := s.CopyPublishedProjectCollection(ctx, copyOwner, source.ID, published.Version, ProjectCollectionCopyInput{
		Owner: "design-team", IdempotencyKey: "catalog-cross-owner-copy",
	})
	if err != nil || len(draft.Items) != 1 || !draft.Items[0].Copied {
		t.Fatalf("could not create a cross-owner copy: %+v, %v", draft, err)
	}
	lostFolderAccess := copyOwner
	lostFolderAccess.Owners = []string{work.Owner}
	otherActor := copyOwner
	otherActor.Actor++
	for _, tt := range []struct {
		name      string
		scope     Scope
		wantGroup string
	}{
		{"own-copy", copyOwner, draft.ID},
		{"folder-outside-scope", lostFolderAccess, ""},
		{"different-actor", otherActor, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			filter := Filter{Owner: work.Owner, Content: work.ID, ContentSearch: work.Title, Sort: "collection"}
			page, err := s.WorkbenchContents(ctx, tt.scope, filter)
			if err != nil {
				t.Fatal(err)
			}
			items := page.Items.([]Content)
			if len(items) != 1 || items[0].ID != work.ID {
				t.Fatalf("expected the original work, got %+v", items)
			}
			if item := items[0]; item.CollectionID != tt.wantGroup || (item.CollectionTitle == "") != (tt.wantGroup == "") {
				t.Errorf("group = %q (%q), want %q", item.CollectionID, item.CollectionTitle, tt.wantGroup)
			}
			filter.UnassignedOnly = true
			page, err = s.WorkbenchContents(ctx, tt.scope, filter)
			if err != nil {
				t.Fatal(err)
			}
			if matches := page.Items.([]Content); (len(matches) == 1) != (tt.wantGroup == "") {
				t.Errorf("unassigned matches = %d, assigned group = %q", len(matches), tt.wantGroup)
			}
		})
	}
	for _, filter := range []Filter{
		{Owner: draft.Owner, Content: work.ID, Sort: "collection"},
		{Owner: work.Owner, Content: work.ID, ContentSearch: "无关院落风格", Sort: "collection"},
	} {
		page, err := s.WorkbenchContents(ctx, copyOwner, filter)
		if err != nil || len(page.Items.([]Content)) != 0 {
			t.Fatalf("folder membership broadened catalog candidates: %+v, %v", page, err)
		}
	}
	t.Run("combined-tag-membership-and-cursor", func(t *testing.T) {
		tag, err := s.SaveContentTag(ctx, copyOwner, "", "风格", "catalog-tag-create", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.BatchContentTags(ctx, copyOwner, []string{work.ID, other.ID}, []string{tag.ID}, "add"); err != nil {
			t.Fatal(err)
		}
		filter := Filter{Owner: work.Owner, Sort: "collection", TagID: tag.ID, Limit: 1}
		page, err := s.WorkbenchContents(ctx, copyOwner, filter)
		if err != nil {
			t.Fatal(err)
		}
		items := page.Items.([]Content)
		if len(items) != 1 || items[0].ID != work.ID || items[0].CollectionID != draft.ID || page.Cursor == "" {
			t.Fatalf("missing grouped tagged work or cursor: %+v", page)
		}
		filter.UnassignedOnly = true
		unassigned, err := s.WorkbenchContents(ctx, copyOwner, filter)
		if err != nil {
			t.Fatal(err)
		}
		items = unassigned.Items.([]Content)
		if len(items) != 1 || items[0].ID != other.ID || items[0].CollectionID != "" || unassigned.Cursor != "" {
			t.Fatalf("unexpected intersection of tag and unassigned: %+v", unassigned)
		}
		if _, err = s.BatchContentTags(ctx, copyOwner, []string{other.ID}, []string{tag.ID}, "remove"); err != nil {
			t.Fatal(err)
		}
		filter.UnassignedOnly, filter.Cursor = false, page.Cursor
		_, err = s.WorkbenchContents(ctx, copyOwner, filter)
		requireQueryError(t, err, 409)
	})
}

func TestWorkbenchUnassignedPagesActualMatchesAcrossAllFolders(t *testing.T) {
	s, rows, scope, at := reviewFixture()
	ctx := context.Background()
	var members []ProjectCollectionItem
	for i, id := range []string{"in-folder-a", "in-folder-b", "only-withdrawn", "unassigned-draft", "only-other-actor", "revoked-note", "legacy:material"} {
		c := catalogSeed(rows, id, "案例", "one", 1, at.Add(-time.Duration(i+1)*time.Hour))
		switch id {
		case "in-folder-a", "in-folder-b":
			members = append(members, ProjectCollectionItem{ContentID: id, ContentVersion: 1})
		case "unassigned-draft":
			c.Status = "draft"
		case "revoked-note":
			c.Status = "revoked"
		case "legacy:material":
			c.ReadOnly = true
		}
		rows.Put(record("content", id, "one", at.Add(-time.Duration(i+1)*time.Hour), c))
	}
	put := func(id, status string, actor int64, items []ProjectCollectionItem) {
		c := ProjectCollection{ID: id, Owner: "one", CreatorActor: actor, Status: status, Items: items, CreatedAt: at.Add(-time.Hour)}
		rows.Put(projectCollectionRecord(projectCollectionKind, c, at))
	}
	put("grandchild", "draft", scope.Actor, members)
	put("withdrawn-folder", "revoked", scope.Actor, []ProjectCollectionItem{{ContentID: "only-withdrawn"}})
	put("someone-elses", "published", scope.Actor+1, []ProjectCollectionItem{{ContentID: "only-other-actor"}})
	for _, order := range []string{"created_at", "collection", "page_views"} {
		f := Filter{AsOf: at, Owner: "one", Sort: order, ContentSearch: "案例", Limit: 2, UnassignedOnly: true}
		page, err := s.WorkbenchContents(ctx, scope, f)
		if err != nil {
			t.Fatal(err)
		}
		first := page.Items.([]Content)
		if len(first) != 2 || first[0].ID != "only-withdrawn" || first[1].ID != "unassigned-draft" || page.Cursor == "" {
			t.Fatalf("wrong first filtered page for %s: %#v", order, page)
		}
		f.Cursor = page.Cursor
		next, err := s.WorkbenchContents(ctx, scope, f)
		if err != nil {
			t.Fatal(err)
		}
		tail := next.Items.([]Content)
		if len(tail) != 1 || tail[0].ID != "only-other-actor" || next.Cursor != "" {
			t.Fatalf("wrong filtered tail: %#v", next)
		}
		created := at.Add(time.Minute)
		s.Now = func() time.Time { return created }
		changed := ProjectCollection{ID: "changed-membership", Owner: "one", CreatorActor: scope.Actor, Status: "draft", CreatedAt: created, Items: []ProjectCollectionItem{{ContentID: "only-other-actor"}}}
		rows.Put(projectCollectionRecord(projectCollectionKind, changed, created))
		_, err = s.WorkbenchContents(ctx, scope, f)
		requireQueryError(t, err, 409)
		rows.Remove(projectCollectionKind, "changed-membership")
	}
}

func TestWorkbenchWindowKeepsTwentyCardCursorAndScope(t *testing.T) {
	s, rows, scope, at := reviewFixture()
	for i := 0; i < 110; i++ {
		catalogSeed(rows, fmt.Sprintf("window-card-%03d", i), "本地示例", "one", 1, at.Add(-time.Duration(i+1)*time.Minute))
	}
	catalogSeed(rows, "other-tenant-card", "不可见", "another", 1, at.Add(-time.Second))
	for _, order := range []string{"created_at", "page_views", "collection"} {
		f := Filter{AsOf: at, Limit: 20, Sort: order, WorkbenchPages: 4}
		first, err := s.WorkbenchContents(context.Background(), scope, f)
		if err != nil {
			t.Fatal(err)
		}
		firstRows := first.Items.([]Content)
		if len(firstRows) != 80 || first.Cursor == "" {
			t.Fatalf("bad %s window length %d", order, len(firstRows))
		}
		f.Cursor = first.Cursor
		f.WorkbenchPages = 0
		next, err := s.WorkbenchContents(context.Background(), scope, f)
		if err != nil {
			t.Fatal(err)
		}
		cards := append(firstRows, next.Items.([]Content)...)
		seen := map[string]bool{}
		for _, card := range cards {
			if card.Owner != "one" || seen[card.ID] {
				t.Fatalf("unexpected identity %q", card.ID)
			}
			seen[card.ID] = true
		}
		if len(seen) != 100 {
			t.Fatal(len(seen))
		}
	}
}
