package tracking

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func myVisitFeedItems(t *testing.T, list List) []MyVisitFeedItem {
	t.Helper()
	items, ok := list.Items.([]MyVisitFeedItem)
	if !ok {
		t.Fatalf("items type = %T, want []MyVisitFeedItem", list.Items)
	}
	return items
}

func TestMyVisitFeedListsEveryPageViewOnActorContent(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitFeedItems(t, out)
	if len(items) != 4 {
		t.Fatalf("items = %d, want 4 (含同事分享带来的 view-3): %+v", len(items), items)
	}
	if items[0].View != "view-3" || items[1].View != "view-2" || items[2].View != "view-1b" || items[3].View != "view-1" {
		t.Fatalf("order = %s/%s/%s/%s, want newest page views", items[0].View, items[1].View, items[2].View, items[3].View)
	}
	if items[2].ContentPageViews != 2 || items[3].ContentPageViews != 2 {
		t.Fatalf("u:77 c-1 cumulative views = %d/%d, want 2/2", items[2].ContentPageViews, items[3].ContentPageViews)
	}
	for _, item := range items {
		if item.Visitor.Key == "u:11" {
			t.Fatalf("self visit leaked: %+v", item)
		}
	}
}

func TestMyVisitFeedIncludesOwnNamedProjectViewsWithoutPublicMetrics(t *testing.T) {
	ctx := context.Background()
	s, designer, project, version, _ := projectPackageFixture(t)
	s.ResolveVisitorProfiles = func(_ context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		return map[int64]VisitorProfile{101: {Nickname: "王女士", AvatarURL: "https://cdn.example.com/avatar/customer-101.jpg"}}, nil
	}
	draft, err := s.ProjectPackageSaveDraft(ctx, designer, ProjectPackageDraftInput{ProjectID: project.ID, VersionIDs: []string{version.ID}, RecipientIDs: []int64{101}, IdempotencyKey: "visit-feed-package-draft"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.ProjectPackagePreview(ctx, designer, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := s.ProjectPackagePublish(ctx, designer, ProjectPackagePublishInput{PackageID: draft.ID, ExpectedRevision: draft.Revision, PreviewSignature: preview.Signature, ExpiresAt: s.Now().Add(time.Hour), IdempotencyKey: "visit-feed-package-publish"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectPackageViewDirectory(ctx, delivery.Token, 101, "visit-feed-directory", true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectPackageViewVersion(ctx, delivery.Token, 101, version.ID, "visit-feed-version", true); err != nil {
		t.Fatal(err)
	}

	first, err := s.MyVisitFeed(ctx, designer, designer.Actor, Filter{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	firstItems := myVisitFeedItems(t, first)
	if len(firstItems) != 1 || first.Cursor == "" {
		t.Fatalf("first private page = %+v cursor=%q", firstItems, first.Cursor)
	}
	second, err := s.MyVisitFeed(ctx, designer, designer.Actor, Filter{Limit: 1, Cursor: first.Cursor, AsOf: first.Snapshot.AsOf})
	if err != nil {
		t.Fatal(err)
	}
	items := append(firstItems, myVisitFeedItems(t, second)...)
	if len(items) != 2 {
		t.Fatalf("private view items = %+v", items)
	}
	byID := map[string]MyVisitFeedItem{items[0].View: items[0], items[1].View: items[1]}
	directory, versionView := byID["visit-feed-directory"], byID["visit-feed-version"]
	if directory.Kind != projectNoteViewKind || directory.ProjectID != project.ID || directory.ProjectName != project.Name || directory.VersionID != "" || directory.Revision != 0 {
		t.Fatalf("directory card metadata = %+v", directory)
	}
	if versionView.Kind != projectNoteViewKind || versionView.ProjectID != project.ID || versionView.ProjectName != project.Name || versionView.VersionID != version.ID || versionView.Revision != version.Revision {
		t.Fatalf("version card metadata = %+v", versionView)
	}
	for _, item := range items {
		if item.Visitor.Key != "u:101" || item.Visitor.Nickname != "王女士" || item.Visitor.AvatarURL != "https://cdn.example.com/avatar/customer-101.jpg" {
			t.Fatalf("named visitor missing: %+v", item.Visitor)
		}
		if item.ShareID != "" || item.Content != "" || item.Route != "" || item.Source.Kind != "" || item.ContentPageViews != 0 || item.Visible != 0 || item.VideoWatch != 0 || item.Visitor.Views != 0 || item.Visitor.Shares != 0 {
			t.Fatalf("private view fabricated/leaked public tracking data: %+v", item)
		}
	}

	searched, err := s.MyVisitFeed(ctx, designer, designer.Actor, Filter{Search: "王女士", Limit: 20})
	if err != nil || len(myVisitFeedItems(t, searched)) != 2 {
		t.Fatalf("private search = %+v, %v", searched.Items, err)
	}
	channel, err := s.MyVisitFeed(ctx, designer, designer.Actor, Filter{Channel: "unknown", Limit: 20})
	if err != nil || len(myVisitFeedItems(t, channel)) != 0 {
		t.Fatalf("private views were fabricated as unknown source: %+v, %v", channel.Items, err)
	}
	material, err := s.MyVisitFeed(ctx, designer, designer.Actor, Filter{Content: "public-material", Limit: 20})
	if err != nil || len(myVisitFeedItems(t, material)) != 0 {
		t.Fatalf("private views leaked into public material filter: %+v, %v", material.Items, err)
	}

	other := designer
	other.Actor = 8
	otherFeed, err := s.MyVisitFeed(ctx, other, other.Actor, Filter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(myVisitFeedItems(t, otherFeed)) != 0 {
		t.Fatalf("same-owner other designer read project views: %+v", otherFeed.Items)
	}
	crossTenant := designer
	crossTenant.Tenant = "other-org"
	if _, err = s.MyVisitFeed(ctx, crossTenant, crossTenant.Actor, Filter{Limit: 20}); err == nil {
		t.Fatal("cross-tenant project view feed accepted")
	}
}

func TestMyVisitFeedListsPrivateProjectViewsOnce(t *testing.T) {
	ctx := context.Background()
	s, designer, project, version, _ := projectPackageFixture(t)
	draft, err := s.ProjectPackageSaveDraft(ctx, designer, ProjectPackageDraftInput{ProjectID: project.ID, VersionIDs: []string{version.ID}, RecipientIDs: []int64{101}, IdempotencyKey: "window-package-draft"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.ProjectPackagePreview(ctx, designer, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := s.ProjectPackagePublish(ctx, designer, ProjectPackagePublishInput{PackageID: draft.ID, ExpectedRevision: draft.Revision, PreviewSignature: preview.Signature, ExpiresAt: s.Now().Add(time.Hour), IdempotencyKey: "window-package-publish"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectPackageViewDirectory(ctx, delivery.Token, 101, "window-private-directory", true); err != nil {
		t.Fatal(err)
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	// 打开页面就会写入预热令牌；它们不带访问，不能挤掉项目私有查看。
	for i := 0; i < 401; i++ {
		seedMyShare(rows, fmt.Sprintf("window-share-%04d", i), project.Owner, actorVisitorKey(designer.Actor), s.Now().Add(-time.Duration(i+1)*time.Second))
	}
	out, err := s.MyVisitFeed(ctx, designer, designer.Actor, Filter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if items := myVisitFeedItems(t, out); len(items) != 1 {
		t.Fatalf("private project view = %+v, want exactly one activity card", items)
	}
}

func TestMyVisitFeedFiltersBeforePaginationAndBindsCursor(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	s.ResolveVisitorProfiles = func(_ context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		return map[int64]VisitorProfile{77: {Nickname: "张先生"}, 88: {Nickname: "李女士"}}, nil
	}
	for _, id := range []string{"share-1", "share-2"} {
		rec := rows["share/token-"+id]
		var share Share
		if err := json.Unmarshal(rec.Payload, &share); err != nil {
			t.Fatal(err)
		}
		share.Channel = "app_message"
		rec.Payload = marshal(share)
		rows["share/token-"+id] = rec
	}
	first, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Search: "", Channel: "app_message", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitFeedItems(t, first)
	if len(items) != 1 || first.Cursor == "" {
		t.Fatalf("first page = %+v cursor=%q", items, first.Cursor)
	}
	second, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Channel: "app_message", Limit: 1, Cursor: first.Cursor})
	secondItems := myVisitFeedItems(t, second)
	if err != nil || len(secondItems) != 1 || secondItems[0].View != "view-1b" {
		t.Fatalf("stable second page: items=%+v err=%v", second.Items, err)
	}
	if _, err := s.MyVisitFeed(context.Background(), scope, 12, Filter{AsOf: now, Channel: "app_message", Limit: 1, Cursor: first.Cursor}); err == nil {
		t.Fatal("cursor must be bound to actor")
	}
	if _, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Channel: "timeline", Limit: 1, Cursor: first.Cursor}); err == nil {
		t.Fatal("cursor must be bound to source filter")
	}
	if _, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Search: "张先生", Channel: "app_message", Limit: 1, Cursor: first.Cursor}); err == nil {
		t.Fatal("cursor must be bound to customer search")
	}
	if _, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Intent: "low", Channel: "app_message", Limit: 1, Cursor: first.Cursor}); err == nil {
		t.Fatal("cursor must be bound to intent filter")
	}
	searched, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Search: "张先生", Intent: "low", Channel: "app_message", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	filtered := myVisitFeedItems(t, searched)
	if len(filtered) != 2 {
		t.Fatalf("filtered page items = %d, want full page of 2: %+v", len(filtered), filtered)
	}
	for _, item := range filtered {
		if item.Visitor.Nickname != "张先生" || item.Visitor.Intent.Level != "low" || item.Source.Channel != "app_message" {
			t.Fatalf("q/intent/channel filtering happened after pagination: %+v", item)
		}
	}
}

func TestMyVisitFeedScansEventsOnceForDisplayAndIntentWindows(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	probe := &myShareQueryStore{reviewStore: rows}
	s.Store = probe
	if _, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Start: now.Add(-time.Hour), Limit: 20}); err != nil {
		t.Fatal(err)
	}
	broadEventScans := 0
	for _, query := range probe.queries {
		if query.kind != "event" || len(query.q.Types) > 0 {
			continue
		}
		broadEventScans++
		if len(query.q.ExcludeVisitorKeys) != 1 || query.q.ExcludeVisitorKeys[0] != "u:11" {
			t.Fatalf("the designer's own visits must be skipped inside the query: %+v", query.q)
		}
	}
	if broadEventScans != 1 {
		t.Fatalf("broad event scans = %d, want 1: %+v", broadEventScans, probe.queries)
	}
}

func TestMyVisitFeedReusesOneScanWithinReadBudget(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	for i := 0; i < maxQueryRecords/2; i++ {
		visitPV(rows, fmt.Sprintf("budget-view-%05d", i), "company", "u:77", "budget-session", "budget-content", "share-1", now.Add(-30*time.Minute+time.Duration(i)*time.Nanosecond), 0)
	}
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Start: now.Add(-time.Hour), Limit: 1})
	if err != nil {
		t.Fatalf("single scan should remain inside read budget: %v", err)
	}
	if len(myVisitFeedItems(t, out)) != 1 {
		t.Fatalf("budget page = %+v, want one item", out.Items)
	}
}

// 扫描到顶就停，后面是否还有更旧的访问不再读取：这种情况必须如实标记，否则
// 客户端把「只取到最近的访问」当成全部。窗口内的事件数少于上限时不标记。
func TestMyVisitFeedFlagsTruncationWhenTheScanReachesItsCap(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if out.EventsTruncated {
		t.Fatal("a window smaller than the event cap must not be flagged truncated")
	}
	s.Config.VisitFeedEventCap = 3
	out, err = s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitFeedItems(t, out)
	if !out.EventsTruncated || len(items) == 0 || items[0].View != "view-3" {
		t.Fatalf("capped scan = truncated:%v items:%+v, want truncated with the newest visit kept", out.EventsTruncated, items)
	}
}

func TestMyVisitFeedDeduplicatesMaterialReadsWithinOwner(t *testing.T) {
	base := Share{Route: projectCollectionReaderRoute, Content: "collection-a", Version: 1, Owner: "company"}
	shares := []Share{
		base,
		base,
		{Route: base.Route, Content: base.Content, Version: base.Version, Owner: "other-company"},
		{Route: base.Route, Content: "collection-b", Version: base.Version, Owner: base.Owner},
	}
	rows := myVisitMaterialRows(shares, nil, Filter{})
	if len(rows) != 3 {
		t.Fatalf("material rows = %d, want 3 owner/content scoped reads: %+v", len(rows), rows)
	}
}

func TestMyVisitFeedContentCountUsesSelectedDateWindow(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{
		AsOf:  now,
		Start: now.Add(-49*time.Minute - 30*time.Second),
		Limit: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitFeedItems(t, out)
	if len(items) != 3 {
		t.Fatalf("date-window items = %d, want 3 (窗口外的 view-1 不计): %+v", len(items), items)
	}
	for _, item := range items {
		if item.View == "view-1b" && item.ContentPageViews != 1 {
			t.Fatalf("windowed cumulative views = %d, want 1: %+v", item.ContentPageViews, item)
		}
	}
}

func TestMyVisitFeedAppliesDeletionBeforeCards(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	_ = rows.Put(record("deletion", "u:77", "company", now.Add(-time.Minute), map[string]any{"deleted_at": now.Add(-time.Minute)}))
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range myVisitFeedItems(t, out) {
		if item.Visitor.Key == "u:77" {
			t.Fatalf("deleted visitor reappeared: %+v", item)
		}
	}
}

func TestMyVisitFeedMergesAnonymousHistoryIntoIdentifiedCustomer(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	visitPV(rows, "anonymous-view", "company", "a:device", "anonymous-session", "c-1", "share-1", now.Add(-45*time.Minute), 0)
	_ = rows.Put(record("identity", "anonymous-session", "company", now.Add(-44*time.Minute), map[string]string{
		"original_visitor_key": "a:device",
		"visitor_key":          "u:77",
	}))

	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range myVisitFeedItems(t, out) {
		if item.Visitor.Key == "a:device" {
			t.Fatalf("anonymous identity was not merged: %+v", item)
		}
		if item.View == "anonymous-view" {
			found = true
			if item.Visitor.Key != "u:77" || item.ContentPageViews != 3 {
				t.Fatalf("merged card = %+v, want u:77 with three c-1 views", item)
			}
		}
	}
	if !found {
		t.Fatal("merged anonymous page view missing")
	}
}

func TestMyVisitFeedRejectsActorAndTenantScopeMismatch(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	if _, err := s.MyVisitFeed(context.Background(), scope, 12, Filter{AsOf: now}); err == nil {
		t.Fatal("scope actor mismatch accepted")
	}
	scope.Tenant = "other-tenant"
	if _, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now}); err == nil {
		t.Fatal("cross-tenant scope accepted")
	}
}

func TestMyVisitFeedUsesUniquePlayedCoverageInsteadOfSeekPosition(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	rec := rows["event/video-1"]
	var event Event
	if err := json.Unmarshal(rec.Payload, &event); err != nil {
		t.Fatal(err)
	}
	event.Media = "video-1"
	event.Position = 9000
	event.Duration = 10000
	event.Unique = 2000
	event.Ranges = [][2]int64{{0, 2000}}
	rec.Payload = marshal(event)
	rows["event/video-1"] = rec
	visitEvent(rows, "video-seek", "company", "u:77", "session-1", "view-1", "c-1", now.Add(-47*time.Minute), Event{ID: "video-seek", Type: "video_progress", Share: "share-1", Media: "video-1", Watch: 1000, Position: 9000, Duration: 10000})
	seek := rows["event/video-seek"]
	seek.Share = "share-1"
	rows["event/video-seek"] = seek

	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitFeedItems(t, out)
	for _, item := range items {
		if item.View == "view-1" {
			detail, err := s.MyVisitorEntries(context.Background(), scope, 11, Filter{AsOf: now, Visitor: "u:77", Limit: 20})
			if err != nil || detail.Progress != 20 || len(detail.Items) != 2 || !detail.Items[1].ProgressAvailable || detail.Items[1].Progress != 20 {
				t.Fatalf("detail must also use played coverage: %+v %v", detail, err)
			}
			if !item.ProgressAvailable || item.Progress != 20 || item.VideoWatch != 4000 {
				t.Fatalf("video progress = available:%v pct:%d watch:%d, want true/20/4000", item.ProgressAvailable, item.Progress, item.VideoWatch)
			}
			return
		}
	}
	t.Fatal("view-1 missing")
}

func TestMyVisitFeedBackfilledCollectionContentKeysDoNotCrossCount(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	collections := map[string]string{"share-1": "collection-a", "share-2": "collection-b"}
	for shareID, collectionID := range collections {
		key := "share/token-" + shareID
		rec := rows[key]
		var share Share
		if err := json.Unmarshal(rec.Payload, &share); err != nil {
			t.Fatal(err)
		}
		share.Route, share.Content, share.Version = projectCollectionReaderRoute, collectionID, 1
		rec.Payload = marshal(share)
		rows[key] = rec
	}
	visitPV(rows, "view-2b", "company", "u:77", "session-3", "", "share-2", now.Add(-38*time.Minute), 0)
	for _, viewID := range []string{"view-1", "view-1b", "view-2", "view-2b"} {
		key := "event/" + viewID
		rec := rows[key]
		var event Event
		if err := json.Unmarshal(rec.Payload, &event); err != nil {
			t.Fatal(err)
		}
		event.Route, event.Content, event.Version = projectCollectionReaderRoute, "", 0
		rec.Content, rec.Payload = "", marshal(event)
		rows[key] = rec
	}

	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, item := range myVisitFeedItems(t, out) {
		if item.Visitor.Key != "u:77" {
			continue
		}
		seen++
		want := 2
		if item.ShareID == "share-2" {
			want = 1
		}
		if item.ContentPageViews != want {
			t.Fatalf("share-backfilled collection count = %d, want %d: %+v", item.ContentPageViews, want, item)
		}
	}
	if seen != 3 {
		t.Fatalf("u:77 collection cards = %d, want 3", seen)
	}
}

func TestMyVisitFeedDoesNotInventProgressWithoutCoverage(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range myVisitFeedItems(t, out) {
		if item.View == "view-1" && item.ProgressAvailable {
			t.Fatalf("legacy position-only event exposed as coverage: %+v", item)
		}
	}
}

func TestMyVisitFeedEmptyItemsAreConcreteSlice(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	resolvedIDs := []int64{}
	s.ResolveVisitorProfiles = func(_ context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		resolvedIDs = append(resolvedIDs, ids...)
		return map[int64]VisitorProfile{}, nil
	}
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Start: now.Add(-10 * time.Minute), Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if items := myVisitFeedItems(t, out); items == nil || len(items) != 0 {
		t.Fatalf("items = %#v, want non-nil empty slice", items)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"items":[]`) {
		t.Fatalf("empty feed JSON = %s, want items:[]", raw)
	}
	if len(resolvedIDs) != 0 {
		t.Fatalf("rule-window-only visitors reached profile resolver: %v", resolvedIDs)
	}
}

func TestGalleryCoverageCountsDistinctVisibleMediaInOneVisit(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	for i, media := range []string{"photo-a", "photo-a", "photo-b"} {
		id := fmt.Sprintf("gallery-event-%d", i)
		at := now.Add(-5*time.Second + time.Duration(i)*time.Millisecond)
		visitEvent(rows, id, "company", "u:77", "session-1", "view-1", "c-1", at, Event{Type: "gallery_view", Share: "share-1", Media: media, GalleryTotal: 3})
		row := rows["event/"+id]
		row.Share = "share-1"
		rows["event/"+id] = row
	}
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range myVisitFeedItems(t, out) {
		if item.View == "view-1" && item.ProgressAvailable && item.Progress == 66 {
			return
		}
	}
	t.Fatalf("wanted 2 of 3 photos in one visit: %+v", out.Items)
}

func TestGallerySizeExcludesCoverDuplicatesAndArticleImages(t *testing.T) {
	doc := ArticleDocument{Schema: 1, Presentation: "gallery", Blocks: []ArticleBlock{
		{Kind: "image", MediaID: "image-0001"}, {Kind: "image", MediaID: "image-0001"}, {Kind: "image", MediaID: "image-0002"},
	}}
	content := Content{Type: "article", BodyFormat: "article_v2", Body: string(marshal(doc))}
	if gallerySizeForMedia(content, "image-0001") != 2 || gallerySizeForMedia(content, "standalone-cover") != 0 {
		t.Fatal("invalid size for version media")
	}
	doc.Presentation = "article"
	content.Body = string(marshal(doc))
	if gallerySizeForMedia(content, "image-0001") != 0 {
		t.Fatal("articles must not generate gallery progress")
	}
}

func TestGalleryObservationUsesPublishedVersionAndForeground(t *testing.T) {
	s, _ := fixture(t)
	en := Entry{Route: publishedReaderRoute, Session: "session-gallery", Content: "fixed-gallery", Version: 7, Started: s.Now()}
	gallery := Content{Type: "article", BodyFormat: "article_v2", Body: string(marshal(ArticleDocument{Schema: 1, Presentation: "gallery", Blocks: []ArticleBlock{
		{Kind: "image", MediaID: "photo-one"}, {Kind: "image", MediaID: "photo-two"},
	}}))}
	repo := &memoryRepo{data: make(map[string]Record)}
	if err := repo.Insert(record("version", contentKey(en.Content, en.Version), "owner-a", s.Now(), gallery)); err != nil {
		t.Fatal(err)
	}
	available := func(string, string, int) error { return nil }
	for _, tc := range []struct {
		media, state string
		version      int
		wantValid    bool
	}{
		{"photo-one", "foreground", 7, true}, {"photo-one", "background", 7, false},
		{"outside-gallery", "foreground", 7, false}, {"photo-two", "foreground", 6, false},
	} {
		event := ev(s, en, "gallery-view-01", "gallery_view", s.Now())
		event.Media, event.AppState, event.Version, event.GalleryTotal = tc.media, tc.state, tc.version, 777
		err := s.validateEvent(context.Background(), repo, en, &event, available)
		if (err == nil) != tc.wantValid || (tc.wantValid && event.GalleryTotal != 2) {
			t.Errorf("gallery observation for %+v: error=%v total=%d", tc, err, event.GalleryTotal)
		}
	}
}

func TestMyCustomerTrackingResolvesTemplateOpenedFromHomepageShare(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	home := "pages/home/home"
	template := templateTrackingRoute
	templateID := LegacyID(template, 17)
	s.Config.Routes[template] = Route{Title: template, Type: "detail", Public: true}
	coverURL := "https://example.com/public-template.jpg"
	metadata := LegacyMetadata{Title: "访问时的模板标题", Type: "template", CoverURL: "https://example.com/old-original.jpg", VersionSeed: "version-one"}
	public := true
	s.ResolveLegacy = func(route string, id int64) (LegacyMetadata, error) {
		if !public || route != template || id != 17 {
			return LegacyMetadata{}, fail(404, "原内容不可访问")
		}
		return metadata, nil
	}
	author := enter(t, s, scope.Actor)
	share, err := s.CreateShare(ctx, ShareInput{Route: home, Channel: "app_message", Key: "share-home-template"}, author.Token, scope.Actor)
	if err != nil {
		t.Fatal(err)
	}
	reader := EntryInput{Route: home, Client: "reader-template", Consent: "v1", ShareToken: share["share_token"].(string)}
	root, err := s.Enter(ctx, reader, 77)
	if err != nil || root.Share == "" {
		t.Fatalf("homepage referral: entry=%+v err=%v", root, err)
	}
	homeView := ev(s, root, "home-template-view", "page_view", s.Now())
	if got := accept(t, s, root, homeView); got[0].Status != "accepted" {
		t.Fatalf("homepage view: %+v", got)
	}
	reader.Route, reader.Content, reader.Previous, reader.ShareToken = template, templateID, root.Token, ""
	next, err := s.Enter(ctx, reader, 77)
	if err != nil || next.Share != root.Share || next.Session != root.Session {
		t.Fatalf("template navigation lost homepage referral: entry=%+v err=%v", next, err)
	}
	templateView := ev(s, next, "template-view-entry", "page_view", s.Now())
	templateView.View, templateView.Previous = "pageview-template", homeView.View
	if got := accept(t, s, next, templateView); got[0].Status != "accepted" {
		t.Fatalf("template view: %+v", got)
	}

	metadata.Title, metadata.VersionSeed, metadata.CoverURL = "后来改过的标题", "version-two", coverURL
	f := Filter{AsOf: s.Now(), Limit: 20}
	t.Run("visit feed", func(t *testing.T) {
		out, err := s.MyVisitFeed(ctx, scope, scope.Actor, f)
		if err != nil {
			t.Fatal(err)
		}
		items := myVisitFeedItems(t, out)
		if len(items) != 2 || items[0].Title != "首页" {
			t.Fatalf("actual homepage visit should be preserved: %+v", items)
		}
		item := items[1]
		if item.Title != "访问时的模板标题" || item.Status != "published" || item.Cover == nil || item.Cover.URL != coverURL || item.Source.Channel != "app_message" {
			t.Fatalf("template visit missing original metadata or referral: %+v", item)
		}
	})
	t.Run("customer details", func(t *testing.T) {
		detailFilter := f
		detailFilter.Visitor = "u:77"
		out, err := s.MyVisitorEntries(ctx, scope, scope.Actor, detailFilter)
		if err != nil || len(out.Items) != 2 {
			t.Fatalf("customer details: items=%+v err=%v", out.Items, err)
		}
		item := out.Items[1]
		if item.Title != "访问时的模板标题" || item.Status != "published" || item.Cover == nil || item.Cover.URL != coverURL {
			t.Fatalf("customer details missing template metadata: %+v", item)
		}
	})
	t.Run("material drill-down", func(t *testing.T) {
		out, err := s.MyContentStats(ctx, scope, scope.Actor, f)
		if err != nil {
			t.Fatal(err)
		}
		items := out.Items.([]MyContentStat)
		if len(items) != 1 || items[0].ContentID != templateID || items[0].Version != next.Version ||
			items[0].Title != "访问时的模板标题" || items[0].Cover == nil || items[0].Cover.URL != coverURL {
			t.Fatalf("material metadata or drill-down identity missing: %+v", items)
		}
		item := items[0]
		drill := Filter{AsOf: out.AsOf, Limit: 20, Route: item.Route, Content: item.ContentID, ContentVersion: item.Version}
		customers, err := s.MyVisitors(ctx, scope, scope.Actor, drill)
		if err != nil {
			t.Fatal(err)
		}
		visitors := myVisitorItems(t, customers)
		if len(visitors) != 1 || visitors[0].Key != "u:77" || visitors[0].Views != 1 {
			t.Fatalf("material drill-down did not find the template visitor: %+v", visitors)
		}
	})
	t.Run("template cover is public at query time", func(t *testing.T) {
		s.ResolveLegacyBatchContext = func(_ context.Context, route string, ids []string) (map[string]LegacyMetadata, error) {
			if route != template || len(ids) != 1 || ids[0] != templateID {
				t.Fatalf("unexpected metadata lookup: route=%q ids=%v", route, ids)
			}
			if !public {
				return map[string]LegacyMetadata{}, nil
			}
			return map[string]LegacyMetadata{templateID: metadata}, nil
		}
		for _, publicCover := range []string{coverURL, ""} {
			metadata.CoverURL = publicCover
			out, err := s.MyVisitFeed(ctx, scope, scope.Actor, f)
			if err != nil {
				t.Fatal(err)
			}
			item := myVisitFeedItems(t, out)[1]
			if item.Title != "访问时的模板标题" || item.Version != next.Version {
				t.Fatalf("template visit lost its fixed title or version: %+v", item)
			}
			if publicCover == "" && item.Cover != nil || publicCover != "" && (item.Cover == nil || item.Cover.URL != publicCover) {
				t.Fatalf("cover = %+v, want current public cover %q", item.Cover, publicCover)
			}
			contents, err := s.VisitorContents(ctx, scope, "u:77", f)
			if err != nil {
				t.Fatal(err)
			}
			global := contents.Items.([]VisitorContent)
			if len(global) != 1 || global[0].Title != item.Title || global[0].Version != item.Version ||
				publicCover == "" && global[0].Cover != nil || publicCover != "" && (global[0].Cover == nil || global[0].Cover.URL != publicCover) {
				t.Fatalf("visitor contents = %+v, want fixed template with current public cover %q", global, publicCover)
			}
		}
	})
	t.Run("unpublished template", func(t *testing.T) {
		public = false
		out, err := s.MyVisitFeed(ctx, scope, scope.Actor, f)
		if err != nil {
			t.Fatal(err)
		}
		items := myVisitFeedItems(t, out)
		if len(items) != 2 || items[1].Status != "unavailable" || items[1].Title != "素材暂不可访问" || items[1].Cover != nil {
			t.Fatalf("unpublished template must retain the visit without exposing its old metadata: %+v", items)
		}
	})
}

func TestMyVisitorEntriesIncludeAuthorizedVersionCover(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	row := rows["share/token-share-1"]
	var share Share
	if err := json.Unmarshal(row.Payload, &share); err != nil {
		t.Fatal(err)
	}
	share.Route, share.Content, share.Version = publishedReaderRoute, "c-1", 1
	row.Payload = marshal(share)
	rows["share/token-share-1"] = row
	cover := Asset{ID: "contentcoveroneabcdefghijklmnopq", Kind: "image"}
	cover.URL = "/api/v1/miniprogram/tracking/media/" + cover.ID
	content := Content{ID: share.Content, Version: share.Version, Title: "图文分享", Status: "published", Owner: share.Owner, Cover: &cover}
	for _, r := range []Record{
		record("content", content.ID, content.Owner, now, content),
		record("version", contentKey(content.ID, content.Version), content.Owner, now, content),
		record("media", cover.ID, content.Owner, now, cover),
	} {
		if err := rows.Put(r); err != nil {
			t.Fatal(err)
		}
	}

	f := Filter{AsOf: now, Visitor: "u:77", Limit: 20}
	detail, err := s.MyVisitorEntries(context.Background(), scope, scope.Actor, f)
	if err != nil || len(detail.Items) != 2 {
		t.Fatalf("customer details: items=%+v err=%v", detail.Items, err)
	}
	for _, item := range detail.Items {
		// Native image components load the /cover rendition anonymously; the
		// bare media path would 401 for workbench content.
		if item.Status != "published" || item.Version != 1 || item.Cover == nil || item.Cover.URL != cover.URL+"/cover" {
			t.Fatalf("expected the authorized visit version cover, got %+v", item)
		}
	}

	if err := rows.Put(record("media", cover.ID, "other-company", now, cover)); err != nil {
		t.Fatal(err)
	}
	detail, err = s.MyVisitorEntries(context.Background(), scope, scope.Actor, f)
	if err != nil || len(detail.Items) != 2 {
		t.Fatalf("customer details: items=%+v err=%v", detail.Items, err)
	}
	for _, item := range detail.Items {
		if item.Cover != nil {
			t.Fatalf("foreign cover leaked into authorized visit: %+v", item)
		}
	}
}

func TestMyVisitorEntriesShowsRevokedReadingStatusWithoutCover(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	row := rows["share/token-share-1"]
	var share Share
	if err := json.Unmarshal(row.Payload, &share); err != nil {
		t.Fatal(err)
	}
	share.Route, share.Content, share.Version = publishedReaderRoute, "c-1", 1
	row.Payload = marshal(share)
	rows["share/token-share-1"] = row
	if err := rows.Put(record("content_revoked", share.Content, share.Owner, now, map[string]bool{"revoked": true})); err != nil {
		t.Fatal(err)
	}

	detail, err := s.MyVisitorEntries(context.Background(), scope, scope.Actor, Filter{AsOf: now, Visitor: "u:77", Limit: 20})
	if err != nil || len(detail.Items) != 2 {
		t.Fatalf("customer details: items=%+v err=%v", detail.Items, err)
	}
	for _, item := range detail.Items {
		if item.Status != "revoked" || item.Title != "素材已撤回" || item.Cover != nil {
			t.Fatalf("revoked reading exposes preview data or misses its status: %+v", item)
		}
	}
}

func TestSameMyVisitFoldWindowRequiresExactDisplayInputs(t *testing.T) {
	at := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	a := Filter{Start: at.Add(-24 * time.Hour), End: at, AsOf: at, Owner: "one", Route: "reader", Content: "content", ContentVersion: 2}
	if !sameMyVisitFoldWindow(a, a) {
		t.Fatal("identical fold windows should be reusable")
	}
	for name, mutate := range map[string]func(*Filter){
		"start":   func(f *Filter) { f.Start = f.Start.Add(-time.Second) },
		"end":     func(f *Filter) { f.End = f.End.Add(time.Second) },
		"as_of":   func(f *Filter) { f.AsOf = f.AsOf.Add(time.Second) },
		"owner":   func(f *Filter) { f.Owner = "two" },
		"route":   func(f *Filter) { f.Route = "other" },
		"content": func(f *Filter) { f.Content = "other" },
		"version": func(f *Filter) { f.ContentVersion++ },
		"channel": func(f *Filter) { f.Channel = "timeline" },
	} {
		copy := a
		mutate(&copy)
		if sameMyVisitFoldWindow(a, copy) {
			t.Fatalf("%s changed fold input but was still reusable", name)
		}
	}
}

func TestClonedIntentAggregateIsolatedFromProjectCustomers(t *testing.T) {
	display := myVisitorAggregates{visitors: map[string]*myVisitorAccumulator{
		"u:11": {first: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)},
	}}
	rules := cloneMyVisitorAggregates(display)
	includeProjectCustomers(display.visitors, map[string][]MyProjectCustomerActivity{
		"u:11": {{Kind: projectNoteViewKind, At: time.Date(2026, 12, 19, 11, 0, 0, 0, time.UTC)}},
		"u:22": {{Kind: projectNoteViewKind, At: time.Date(2026, 12, 19, 11, 0, 0, 0, time.UTC)}},
	})
	if rules.visitors["u:11"].projectViews != 0 || rules.visitors["u:22"] != nil {
		t.Fatalf("project customers leaked into intent aggregate: %+v", rules.visitors)
	}
}
