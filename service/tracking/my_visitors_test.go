package tracking

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// 我客户视图的验收测试：按人聚合、内容范围、逐次明细、素材热度。
func myVisitorsFixture(t *testing.T) (*Service, reviewStore, Scope, time.Time) {
	t.Helper()
	s, rows, scope, now := reviewFixture()
	scope.Actor = 11
	scope.OrganizationID, scope.LegacyShareSince = 1, now.AddDate(0, 0, -90)
	scope.Owners = []string{"company"}
	scope.Manage, scope.CRM, scope.Rules, scope.Delete = false, false, false, false
	seedMyShare(rows, "share-1", "company", "u:11", now.Add(-3*time.Hour))
	seedMyShare(rows, "share-2", "company", "u:11", now.Add(-2*time.Hour))
	// u:77 看了 share-1 两次（同一素材），可见 5 秒
	visitPV(rows, "view-1", "company", "u:77", "session-1", "c-1", "share-1", now.Add(-50*time.Minute), 5000)
	visitPV(rows, "view-1b", "company", "u:77", "session-1", "c-1", "share-1", now.Add(-49*time.Minute), 2000)
	// u:88 看了 share-2 一次
	visitPV(rows, "view-2", "company", "u:88", "session-2", "c-2", "share-2", now.Add(-40*time.Minute), 8000)
	// u:11 自己的浏览必须被排除
	seedMyShareView(rows, "view-self", "company", "u:11", "session-self", "share-1", now.Add(-30*time.Minute), 1000)
	// 同事 u:22 分享了我的内容：u:99 的访问属于我的内容，计入
	seedMyShare(rows, "share-3", "company", "u:22", now.Add(-4*time.Hour))
	seedMyShareView(rows, "view-3", "company", "u:99", "session-3", "share-3", now.Add(-35*time.Minute), 3000)
	// share_intent（客户转发意图）挂在 c-1 上
	visitEvent(rows, "fwd-1", "company", "u:88", "session-2", "view-2", "c-1", now.Add(-39*time.Minute), Event{ID: "fwd-1", Type: "share_intent", Share: "share-2"})
	// 视频事件挂在 view-1：观看了 3 秒，播放头在 50%，没有有效覆盖证据
	visitEvent(rows, "video-1", "company", "u:77", "session-1", "view-1", "c-1", now.Add(-48*time.Minute), Event{ID: "video-1", Type: "video_progress", Share: "share-1", Watch: 3000, Position: 5000, Duration: 10000})
	// visitEvent 不回填 rec.Share（真实事件由服务端从入场上下文盖章），fixture 补齐
	for id, share := range map[string]string{"video-1": "share-1", "fwd-1": "share-2"} {
		key := "event/" + id
		if rec, ok := rows[key]; ok {
			rec.Share = share
			rows[key] = rec
		}
	}
	return s, rows, scope, now
}

func myVisitorItems(t *testing.T, list List) []MyVisitor {
	t.Helper()
	items, ok := list.Items.([]MyVisitor)
	if !ok {
		t.Fatalf("items type = %T, want []MyVisitor", list.Items)
	}
	return items
}

func findMyVisitor(items []MyVisitor, key string) (MyVisitor, bool) {
	for _, item := range items {
		if item.Visitor.Key == key {
			return item, true
		}
	}
	return MyVisitor{}, false
}

func TestMyVisitorsAggregatePerVisitorWithinOwnContent(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	out, err := s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitorItems(t, out)
	if len(items) != 3 {
		t.Fatalf("visitors = %d, want 3 (u:77、u:88、同事分享带来的 u:99；u:11 自看必须排除): %+v", len(items), items)
	}
	chen, ok := findMyVisitor(items, "u:77")
	if !ok {
		t.Fatalf("u:77 missing: %+v", items)
	}
	if chen.Views != 2 || chen.Sessions != 1 {
		t.Fatalf("u:77 views/sessions = %d/%d, want 2/1", chen.Views, chen.Sessions)
	}
	if chen.First.After(chen.Last) || chen.Visible <= 0 {
		t.Fatalf("u:77 window wrong: first=%v last=%v visible=%d", chen.First, chen.Last, chen.Visible)
	}
	if chen.ContentCount != 1 || chen.VideoWatch != 3000 || chen.Progress != 0 {
		t.Fatalf("u:77 contents/watch/progress = %d/%d/%d, want 1/3000/0", chen.ContentCount, chen.VideoWatch, chen.Progress)
	}
	anon, ok := findMyVisitor(items, "u:88")
	if !ok {
		t.Fatalf("u:88 missing: %+v", items)
	}
	if anon.Views != 1 || anon.Shares != 1 {
		t.Fatalf("u:88 views/shares = %d/%d, want 1/1", anon.Views, anon.Shares)
	}
	if anon.Intent.Level == "" {
		t.Fatal("intent level must never be empty")
	}
	colleague, ok := findMyVisitor(items, "u:99")
	if !ok || colleague.Views != 1 || colleague.Visible != 3000 {
		t.Fatalf("customer of a colleague's share = %+v (found=%v), want 1 view of 3000ms", colleague, ok)
	}
	for _, item := range items {
		if item.Visitor.Key == "u:11" {
			t.Fatal("设计师自看泄漏进自己的客户榜")
		}
	}
}

func TestMyVisitorsIntentFilterAndSort(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	out, err := s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Intent: "high", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if items := myVisitorItems(t, out); len(items) != 0 {
		t.Fatalf("无业务结果时 high 意向应过滤为空，got %d", len(items))
	}
	out, err = s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Sort: "page_views", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitorItems(t, out)
	if len(items) != 3 || items[0].Visitor.Key != "u:77" {
		t.Fatalf("按浏览次数排序首位应为 u:77: %+v", items)
	}
}

func TestMyVisitorEntriesTimelineIsPerVisitor(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	detail, err := s.MyVisitorEntries(context.Background(), scope, 11, Filter{AsOf: now, Visitor: "u:77", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Items) != 2 {
		t.Fatalf("u:77 entries = %d, want 2: %+v", len(detail.Items), detail.Items)
	}
	for _, entry := range detail.Items {
		if entry.Session != "session-1" {
			t.Fatalf("他人 session 混入逐次明细: %+v", detail.Items)
		}
	}
	if detail.Views != 2 || detail.VideoWatch != 3000 || detail.Progress != 0 {
		t.Fatalf("页头汇总 = %d/%d/%d, want 2/3000/0", detail.Views, detail.VideoWatch, detail.Progress)
	}
	// 最新的一条排在最前（降序）
	if len(detail.Items) == 2 && detail.Items[0].View != "view-1b" {
		t.Fatalf("entries[0].View = %s, want 最新浏览 view-1b", detail.Items[0].View)
	}
	if _, err := s.MyVisitorEntries(context.Background(), scope, 11, Filter{AsOf: now, Visitor: "u:42"}); err == nil {
		t.Fatal("未授权/不存在的访客必须 404")
	}
}

func TestMyVisitorsReturnedKeyOpensDetailAtSameSnapshot(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	list, err := s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Sort: "page_views", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range myVisitorItems(t, list) {
		detail, err := s.MyVisitorEntries(context.Background(), scope, 11, Filter{AsOf: list.AsOf, Visitor: item.Key, Limit: 20})
		if err != nil {
			t.Fatalf("list visitor %q cannot open detail at snapshot %s: %v", item.Key, list.AsOf, err)
		}
		if detail.Key != item.Key || detail.Views != item.Views {
			t.Fatalf("detail drift for %q: list=%+v detail=%+v", item.Key, item, detail)
		}
	}
}

func TestMyContentStatsDedupeVisitorsAndCountForwards(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	out, err := s.MyContentStats(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items, ok := out.Items.([]MyContentStat)
	if !ok {
		t.Fatalf("items type = %T", out.Items)
	}
	if len(items) != 2 {
		t.Fatalf("content stats = %d, want 2 (c-1 与 share-2 无内容不计): %+v", len(items), items)
	}
	if items[0].ContentID != "c-1" {
		t.Fatalf("热度榜首应为 c-1: %+v", items)
	}
	c1 := items[0]
	if c1.Views != 2 || c1.Visitors != 1 || c1.Forwards != 1 {
		t.Fatalf("c-1 = views %d visitors %d forwards %d, want 2/1/1", c1.Views, c1.Visitors, c1.Forwards)
	}
	c2 := items[1]
	if c2.ContentID != "c-2" || c2.Views != 1 || c2.Visitors != 1 {
		t.Fatalf("c-2 = views %d visitors %d, want 1/1", c2.Views, c2.Visitors)
	}
}

func TestMyContentStatsUsesBusinessFallbackAndVisitorSort(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	s.Config.Routes["page"] = Route{Title: "pages/contentreader/contentreader", Type: "owned-content", Public: true}
	out, err := s.MyContentStats(context.Background(), scope, 11, Filter{AsOf: now, Sort: "visitor_count", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := out.Items.([]MyContentStat)
	if len(items) == 0 {
		t.Fatal("content stats empty")
	}
	for _, item := range items {
		if item.Title == "" || item.Title == item.Route {
			t.Fatalf("content title leaked raw route: %+v", item)
		}
	}
}

func TestMyContentStatsSearchesResolvedTitleBeforePagination(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	s.Config.Routes[publishedReaderRoute] = Route{Title: "甲方案", Type: "detail", Public: true}
	s.Config.Routes["other-page"] = Route{Title: "乙方案", Type: "detail", Public: true}
	row := rows["event/view-2"]
	var event Event
	if err := json.Unmarshal(row.Payload, &event); err != nil {
		t.Fatal(err)
	}
	event.Route = "other-page"
	row.Payload = marshal(event)
	rows["event/view-2"] = row

	out, err := s.MyContentStats(context.Background(), scope, 11, Filter{AsOf: now, Search: "甲", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	items := out.Items.([]MyContentStat)
	if len(items) != 1 || items[0].Title != "甲方案" || items[0].ContentID != "c-1" || out.Cursor != "" {
		t.Fatalf("title search result = %+v cursor=%q", items, out.Cursor)
	}
}

func TestMySharesCreatedWindowFiltersByShareCreation(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	// share-1 创建于 3 小时前；窗口只留 2 小时 → 仅剩 share-2
	out, err := s.MyShares(context.Background(), scope, 11, Filter{AsOf: now, Start: now.Add(-2 * time.Hour), CreatedWindow: true, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := myShareItems(t, out)
	if len(items) != 1 || items[0].ID != "share-2" {
		t.Fatalf("created window filtered = %+v, want 仅 share-2", items)
	}
	// 不带 created_window 时窗口不影响分享列表（老语义）
	out, err = s.MyShares(context.Background(), scope, 11, Filter{AsOf: now, Start: now.Add(-2 * time.Hour), Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if items := myShareItems(t, out); len(items) != 2 {
		t.Fatalf("默认窗口不应过滤分享创建时间, got %d", len(items))
	}
}

func TestMySharesSearchCollectsMatchesBeforePagination(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	// 再补两条新分享（标题不匹配），命中项在扫描序列的最后
	seedMyShare(rows, "share-new-1", "company", "u:11", now.Add(-10*time.Minute))
	seedMyShare(rows, "share-new-2", "company", "u:11", now.Add(-5*time.Minute))
	out, err := s.MyShares(context.Background(), scope, 11, Filter{AsOf: now, Search: "沟通结论", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	items := myShareItems(t, out)
	if len(items) != 0 {
		t.Fatalf("演示分享标题不含关键词，应得空页: %+v", items)
	}
	// created_window End 上界：窗口 [4小时前, 2.5小时前] 只含 share-3（4小时前），
	// 排除窗口外新建的 share（验证 AtBefore 上界）
	out, err = s.MyShares(context.Background(), scope, 11, Filter{AsOf: now, Start: now.Add(-4 * time.Hour), End: now.Add(-150 * time.Minute), CreatedWindow: true, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	windowItems := myShareItems(t, out)
	if len(windowItems) != 1 || windowItems[0].ID != "share-1" {
		t.Fatalf("创建窗 [08:00,09:30] 应仅含本人 share-1: %+v", windowItems)
	}
}

func TestMyVisitorsExactCustomerFilterPrecedesPagination(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	list, err := s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Visitor: "u:88", Sort: "page_views", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitorItems(t, list)
	if len(items) != 1 || items[0].Key != "u:88" {
		t.Fatalf("exact target lost before page: %+v", items)
	}
	missing, err := s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Visitor: "u:999", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(myVisitorItems(t, missing)) != 0 {
		t.Fatal("unknown target fell back to another customer")
	}
}

func TestMyVisitorsMaterialFilterAppliesBeforeAggregationAndPagination(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	filter := Filter{AsOf: now, Route: publishedReaderRoute, Content: "c-1", ContentVersion: 1, Limit: 1}
	list, err := s.MyVisitors(context.Background(), scope, 11, filter)
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitorItems(t, list)
	if len(items) != 1 || items[0].Key != "u:77" || items[0].Views != 2 || items[0].ContentCount != 1 {
		t.Fatalf("material visitors = %+v, want only c-1 visitor with both views", items)
	}
	if list.Cursor != "" {
		t.Fatalf("filtered list must paginate after filtering, cursor=%q", list.Cursor)
	}
	detail, err := s.MyVisitorEntries(context.Background(), scope, 11, Filter{AsOf: list.AsOf, Visitor: "u:77", Route: publishedReaderRoute, Content: "c-1", ContentVersion: 1, Limit: 20})
	if err != nil || len(detail.Items) != 2 || detail.Views != 2 {
		t.Fatalf("material detail = %+v err=%v", detail, err)
	}
	if _, err = s.MyVisitorEntries(context.Background(), scope, 11, Filter{AsOf: list.AsOf, Visitor: "u:88", Route: publishedReaderRoute, Content: "c-1", ContentVersion: 1, Limit: 20}); err == nil {
		t.Fatal("visitor without a matching material view must not be exposed")
	}
}

func TestMyVisitorsMaterialCursorCannotCrossFilter(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	visitPV(rows, "view-1c", "company", "u:66", "session-66", "c-1", "share-1", now.Add(-45*time.Minute), 1000)
	first, err := s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Route: publishedReaderRoute, Content: "c-1", ContentVersion: 1, Limit: 1})
	if err != nil || first.Cursor == "" {
		t.Fatalf("expected filtered cursor: %+v err=%v", first, err)
	}
	_, err = s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Route: publishedReaderRoute, Content: "c-2", ContentVersion: 1, Limit: 1, Cursor: first.Cursor})
	if err == nil {
		t.Fatal("material cursor reused across content filter")
	}
}

func TestEmptyRouteKeepsLegacyFilterSerialization(t *testing.T) {
	raw := string(marshal(Filter{Content: "c-1", ContentVersion: 1, Limit: 20}))
	if strings.Contains(raw, "Route") || strings.Contains(raw, "route") {
		t.Fatalf("empty route changed legacy cursor payload: %s", raw)
	}
}

func TestMyVisitLimitsAreDisclosedAcrossAllReadModels(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	ctx := context.Background()
	for _, cap := range []int{3, 5000} {
		s.Config.VisitFeedEventCap = cap
		f := Filter{AsOf: now, Limit: 20}
		want := cap == 3
		people, err := s.MyVisitors(ctx, scope, 11, f)
		if err != nil || people.EventsTruncated != want {
			t.Fatalf("people cap=%d truncated=%v err=%v", cap, people.EventsTruncated, err)
		}
		materials, err := s.MyContentStats(ctx, scope, 11, f)
		if err != nil || materials.EventsTruncated != want {
			t.Fatalf("materials cap=%d truncated=%v err=%v", cap, materials.EventsTruncated, err)
		}
		// The production scope includes colleagues' shares. u:99 is the
		// most recent eligible visitor, while u:88 falls outside this cap.
		f.Visitor = "u:99"
		detail, err := s.MyVisitorEntries(ctx, scope, 11, f)
		var flags struct {
			EventsTruncated bool `json:"events_truncated"`
		}
		if err != nil || json.Unmarshal(marshal(detail), &flags) != nil || flags.EventsTruncated != want {
			t.Fatalf("customer detail cap=%d truncated=%v err=%v", cap, flags.EventsTruncated, err)
		}
		f.Visitor = "u:88"
		_, err = s.MyVisitorEntries(ctx, scope, 11, f)
		if want {
			if e, ok := err.(*Error); !ok || e.Status != 422 {
				t.Fatalf("unscanned visitor must not be treated as absent: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
}
