package tracking

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

// 2026-12-08 用户决策：设计师工作台的客户查看按内容统计，与后台把归属选到这位设计师
// 时一致——只要是我的内容，客户经我的分享、同事的分享、直接打开进来都显示；我分享
// 出去的链接带来谁的访问照旧显示（机构设计师分享的是机构内容，那不是他们的内容）。
// 此前按分享人统计，且只看最新 400 条分享记录：其中约 81% 是打开页面就写入、从未
// 真正发出去的预热令牌，窗口只回溯到约 1 天；生产抽样 257 次客户访问只显示 73 次。

func TestMyVisitFeedCountsDirectVisitsToOwnContent(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	visitPV(rows, "view-direct", "company", "u:66", "session-direct", "c-1", "", now.Add(-20*time.Minute), 4000)
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitFeedItems(t, out)
	if len(items) != 5 || items[0].View != "view-direct" {
		t.Fatalf("direct visit to own content missing: %+v", items)
	}
	if items[0].Source.Kind != "direct" || items[0].Visitor.Key != "u:66" || items[0].Visible != 4000 {
		t.Fatalf("direct visit card = %+v", items[0])
	}
}

func TestMyVisitFeedCountsVisitsViaColleagueShares(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitFeedItems(t, out)
	if len(items) != 4 || items[0].View != "view-3" {
		t.Fatalf("visit brought by a colleague's share missing: %+v", items)
	}
	for _, item := range items {
		if item.Visitor.Key == "u:11" {
			t.Fatalf("self visit leaked: %+v", item)
		}
		want := item.View != "view-3"
		if item.Source.Kind != "share" || item.SharedByMe != want {
			t.Fatalf("%s source/shared_by_me = %s/%v, want share/%v", item.View, item.Source.Kind, item.SharedByMe, want)
		}
	}
}

// 入场分享的记录已经读不到（例如保留期清理只删了分享行）时，分不清链接是我的
// 还是同事的：不能写成「同事分享」，也不能沿用旧口径写成「来自我的分享」。
func TestMyVisitFeedMarksVisitsWhoseEntryShareIsUnknown(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	visitPV(rows, "view-orphan", "company", "u:55", "session-55", "c-9", "share-vanished", now.Add(-5*time.Minute), 0)
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	var item MyVisitFeedItem
	for _, candidate := range myVisitFeedItems(t, out) {
		if candidate.View == "view-orphan" {
			item = candidate
		}
	}
	if item.View != "view-orphan" || item.Source.Kind != "share" || item.Source.Reason != "share_unresolved" || item.SharedByMe {
		t.Fatalf("visit with a missing entry share = %+v, want kind=share reason=share_unresolved", item)
	}
}

// 独立设计师最常见：我分享出去的都是我自己的内容，内容这一路已经全部读到，
// 再按我的分享扫一遍只是重复读取。
func TestMyVisitFeedScansOnceWhenEverythingPermittedIsMyContent(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.ContentOwners = []string{"company"}
	seedShareMetric(rows, "sent", "company", "u:11", "designer-session", "c-7", 1, now.Add(-3*time.Hour))
	seedShareIntent(rows, "company", "u:11", "designer-session", "sid-sent", "app_message", now.Add(-179*time.Minute))
	visitPV(rows, "view-sent", "company", "u:56", "session-56", "c-7", "sid-sent", now.Add(-6*time.Minute), 1500)
	probe := &myShareQueryStore{reviewStore: rows}
	s.Store = probe

	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	broad, sent := 0, MyVisitFeedItem{}
	for _, item := range myVisitFeedItems(t, out) {
		if item.View == "view-sent" {
			sent = item
		}
	}
	// 工作台扫描的标志是「排除本人访问」；入场分享的兜底查询是另一类读取。
	for _, query := range probe.queries {
		if query.kind == "event" && len(query.q.Types) == 0 && len(query.q.ExcludeVisitorKeys) > 0 {
			broad++
		}
	}
	if broad != 1 || sent.View != "view-sent" || !sent.SharedByMe {
		t.Fatalf("broad scans = %d, visit via my own share = %+v", broad, sent)
	}
}

// ContentOwners 只能在许可范围内收窄：范围对象即使被错误构造，也不能借它读到
// 没被许可的归属。
func TestMyVisitFeedNeverReadsContentOwnersOutsideThePermittedOwners(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.Owners = []string{"company"}
	scope.ContentOwners = []string{"company", "stranger"}
	visitPV(rows, "view-stranger", "stranger", "u:70", "session-70", "c-1", "", now.Add(-8*time.Minute), 1000)
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if items := myVisitFeedItems(t, out); len(items) != 4 {
		t.Fatalf("items = %+v, want only my four visits and nothing from an unpermitted owner", items)
	}
}

// shared_by_me 的 false 必须真的下发：omitempty 会把 false 吞掉，旧小程序没有
// 该键会把同事的链接当成我的分享。走一遍 JSON 序列化，别只断言结构体字段。
func TestMyVisitFeedSerializesSharedByMeFalse(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	wire := map[string]string{}
	for _, item := range myVisitFeedItems(t, out) {
		blob, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if json.Unmarshal(blob, &fields) != nil {
			t.Fatal("feed item must serialize to JSON")
		}
		if item.View != "" {
			if _, ok := fields["shared_by_me"]; !ok {
				t.Fatalf("%s omits shared_by_me; a false must reach the client: %s", item.View, blob)
			}
		}
		if item.Source.Kind == "share" {
			wire[item.View] = fmt.Sprint(fields["shared_by_me"])
		}
	}
	if wire["view-3"] != "false" || wire["view-1"] != "true" {
		t.Fatalf("share-entered visits on the wire = %v, want view-3 false (colleague) and view-1 true (mine)", wire)
	}
}

// 截断标记必须透传到按客户汇总、访客详情与素材热度：扫描范围扩大后这三个端点
// 也可能到顶，静默缺数比报错更难发现。
func TestTruncationFlagSurfacesOnEveryWorkbenchEndpoint(t *testing.T) {
	s, _, scope, now := myVisitorsFixture(t)
	s.Config.VisitFeedEventCap = 3
	visitors, err := s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil || !visitors.EventsTruncated {
		t.Fatalf("customer list truncated flag = %v err = %v", visitors.EventsTruncated, err)
	}
	// 到顶保留的是最近的访问：详情取仍在新窗口里的 u:99。
	detail, err := s.MyVisitorEntries(context.Background(), scope, 11, Filter{Visitor: "u:99", AsOf: now, Limit: 20})
	if err != nil || !detail.EventsTruncated {
		t.Fatalf("visitor detail truncated flag = %v err = %v", detail.EventsTruncated, err)
	}
	stats, err := s.MyContentStats(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil || !stats.EventsTruncated {
		t.Fatalf("content stats truncated flag = %v err = %v", stats.EventsTruncated, err)
	}
	s.Config.VisitFeedEventCap = 0
	if visitors, err = s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20}); err != nil || visitors.EventsTruncated {
		t.Fatalf("an uncapped window must not be flagged: %v %v", visitors.EventsTruncated, err)
	}
}

// 分享过期后会话还能再报最长 72 小时：窗口起点之前创建的分享也要能带到窗口
// 内的访问（分享刚过期前入场，事件延续到窗口内）。访问放在仅转发过的归属上，
// 分享一路是唯一通路，内容一路救不了它。
func TestMyVisitFeedKeepsVisitsFromSharesCreatedBeforeTheLookback(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	// 扫描窗被 30 天意向规则放大到 now-30d：旧回溯起点 = now-60d。分享创建于
	// now-62d（旧回溯读不到），过期于 now-32d，客户在过期前入场、会话尾内
	// （now-29d+2h）产生访问——只有补上 72 小时会话尾才读得到它。
	created := now.AddDate(0, 0, -62)
	share := Share{ID: "share-old", Route: publishedReaderRoute, Content: "p-9", Version: 1, Owner: "partner", Sharer: "u:11", Session: "old-session", Channel: "app_message", Origin: "miniprogram", Expires: created.AddDate(0, 0, 30)}
	row := record("share", "token-share-old", "partner", created, share)
	row.Visitor, row.Session, row.Share = share.Sharer, share.Session, share.ID
	if err := rows.Put(row); err != nil {
		t.Fatal(err)
	}
	intent := Event{ID: "intent-old", Type: "share_intent", Session: "old-session", Route: publishedReaderRoute, Share: "share-old", SourceChannel: "app_message", Occurred: created.Add(time.Hour), Received: created.Add(time.Hour)}
	row = record("event", intent.ID, "partner", intent.Occurred, intent)
	row.Visitor, row.Session, row.Share = "u:11", intent.Session, "share-old"
	if err := rows.Put(row); err != nil {
		t.Fatal(err)
	}
	visitPV(rows, "view-old", "partner", "u:60", "old-session", "p-9", "share-old", now.AddDate(0, 0, -29).Add(2*time.Hour), 0)
	scope.Owners = []string{"company", "partner"}
	scope.ContentOwners = []string{"company"}

	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Start: now.AddDate(0, 0, -30), Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range myVisitFeedItems(t, out) {
		if item.View == "view-old" {
			if !item.SharedByMe {
				t.Fatalf("a visit from my share created before the lookback must count as mine: %+v", item)
			}
			return
		}
	}
	t.Fatalf("visit behind an expired-but-entered share missing: %+v", out.Items)
}

// 分享人条件必须下推到 SQL：按分享取数只读本人作为分享人的行，不整窗读
// 别人的意图再在内存里挑。
func TestMySharedIDsPushesSharerFilterDownToSQL(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.ContentOwners = []string{"company"}
	seedShareMetric(rows, "mine", "company", "u:11", "designer-session", "c-7", 1, now.Add(-3*time.Hour))
	seedShareMetric(rows, "colleague", "company", "u:22", "colleague-session", "c-8", 1, now.Add(-3*time.Hour))
	seedShareIntent(rows, "company", "u:22", "colleague-session", "sid-colleague", "app_message", now.Add(-179*time.Minute))
	probe := &myShareQueryStore{reviewStore: rows}
	s.Store = probe

	var shared []string
	f := Filter{AsOf: now, Start: now.Add(-time.Hour)}
	if err := s.readTransaction(context.Background(), func(r Repository) error {
		var err error
		shared, err = mySharedIDs(r, scope, 11, f)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(shared)
	if strings.Join(shared, ",") != "share-1,share-2,sid-mine" {
		t.Fatalf("my shares = %v, want the fixture's own shares plus sid-mine; the colleague's intent-backed share must stay out", shared)
	}
	intents, shareRows := 0, 0
	for _, query := range probe.queries {
		exact := len(query.q.VisitorKeys) == 1 && query.q.VisitorKeys[0] == "u:11" && query.q.ExactVisitors
		if query.kind == "event" && len(query.q.Types) == 1 && query.q.Types[0] == "share_intent" {
			intents++
			if !exact {
				t.Fatalf("intent read must be limited to the actor: %+v", query.q)
			}
		}
		if query.kind == "share" && len(query.q.Shares) == 0 {
			shareRows++
			if !exact {
				t.Fatalf("share read must be limited to the actor: %+v", query.q)
			}
		}
	}
	if intents == 0 || shareRows == 0 {
		t.Fatalf("expected one intent and one share read, got intents=%d shares=%d (assertions would pass vacuously)", intents, shareRows)
	}
}

// share_id 列为空的历史行（回填上线前的旧数据）不能丢：decodeActorShare 容忍
// 空列，分享集合也要同样容忍。
func TestMySharedIDsKeepsLegacyRowsWithEmptyShareColumn(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.ContentOwners = []string{"company"}
	share := Share{ID: "share-legacy", Route: publishedReaderRoute, Content: "c-9", Version: 1, Owner: "company", Sharer: "u:11", Session: "legacy-session", Channel: "", Origin: "console", Expires: now.Add(time.Hour)}
	row := record("share", "token-legacy", "company", now.Add(-2*time.Hour), share)
	// 回填前的旧行：share_id 列为空，真实 ID 只在 payload 里。
	row.Visitor, row.Session = share.Sharer, share.Session
	if err := rows.Put(row); err != nil {
		t.Fatal(err)
	}
	var shared []string
	if err := s.readTransaction(context.Background(), func(r Repository) error {
		var err error
		shared, err = mySharedIDs(r, scope, 11, Filter{AsOf: now, Start: now.Add(-time.Hour)})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(shared)
	if !includes(shared, "share-legacy") {
		t.Fatalf("my shares = %v, want the legacy row with an empty share_id column kept", shared)
	}
}

// 预热令牌占本人分享行的约八成：按分享取数不得把回溯窗内的整窗令牌读进内存，
// 否则重度用户选长窗口时四个端点一起撞读预算（422）。先读意图，再用背书名单
// 精确补读令牌，未预热的分享单独一读。
func TestMySharedIDsDoesNotReadWholeWindowOfPreheatTokens(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.ContentOwners = []string{"company"}
	for i := 0; i < 35000; i++ {
		id := fmt.Sprintf("preheat-%06d", i)
		share := Share{ID: id, Route: publishedReaderRoute, Content: "c-x", Version: 1, Owner: "company", Sharer: "u:11", Session: "preheat-session", Channel: "app_message", Prepared: true, Origin: "miniprogram", Expires: now.Add(time.Hour)}
		row := record("share", "tokhash-"+id, "company", now.Add(-time.Duration(i+1)*time.Second), share)
		row.Visitor, row.Session, row.Share = share.Sharer, share.Session, id
		if err := rows.Put(row); err != nil {
			t.Fatal(err)
		}
	}
	share := Share{ID: "share-real", Route: publishedReaderRoute, Content: "c-9", Version: 1, Owner: "company", Sharer: "u:11", Session: "real-session", Channel: "app_message", Origin: "console", Expires: now.Add(time.Hour)}
	row := record("share", "tokhash-share-real", "company", now.Add(-2*time.Hour), share)
	row.Visitor, row.Session, row.Share = share.Sharer, share.Session, "share-real"
	if err := rows.Put(row); err != nil {
		t.Fatal(err)
	}
	seedShareMetric(rows, "backed", "company", "u:11", "backed-session", "c-8", 1, now.Add(-3*time.Hour))
	seedShareIntent(rows, "company", "u:11", "backed-session", "sid-backed", "app_message", now.Add(-179*time.Minute))

	var shared []string
	if err := s.readQueryTransaction(context.Background(), func(r Repository) error {
		var err error
		shared, err = mySharedIDs(r, scope, 11, Filter{AsOf: now, Start: now.Add(-time.Hour)})
		return err
	}); err != nil {
		t.Fatalf("the preheat window must not exhaust the read budget: %v", err)
	}
	sort.Strings(shared)
	// share-1/share-2 是夹具里本人的非预热分享；3.5 万条预热令牌全部不读，
	// 只有意图背书的 sid-backed 与控制台复制的 share-real 进结果。
	if strings.Join(shared, ",") != "share-1,share-2,share-real,sid-backed" {
		t.Fatalf("my shares = %v, want real shares only and none of the 35000 preheat tokens", shared)
	}
}

// 按分享取数只查「仅被我转发过的归属」：我自己的内容已由内容这一路全量读到，
// 再按分享重读一遍只是重复。断言前先确认分享一路确实发出过查询（阳性对照）。
func TestMyVisitFeedShareProngOnlyReadsBorrowedOwners(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.Owners = []string{"company", "partner"}
	scope.ContentOwners = []string{"company"}
	// Exercise the borrowed prong with a real borrowed share. Own shares alone
	// no longer trigger a partner scan.
	seedMyShare(rows, "share-partner", "partner", "u:11", now.Add(-2*time.Hour))
	seedShareMetric(rows, "sent", "company", "u:11", "designer-session", "c-7", 1, now.Add(-3*time.Hour))
	seedShareIntent(rows, "company", "u:11", "designer-session", "sid-sent", "app_message", now.Add(-179*time.Minute))
	visitPV(rows, "view-sent", "company", "u:56", "session-56", "c-7", "sid-sent", now.Add(-6*time.Minute), 1500)
	probe := &myShareQueryStore{reviewStore: rows}
	s.Store = probe

	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	sent := MyVisitFeedItem{}
	for _, item := range myVisitFeedItems(t, out) {
		if item.View == "view-sent" {
			sent = item
		}
	}
	if sent.View != "view-sent" || !sent.SharedByMe {
		t.Fatalf("visit via my own share of my content = %+v", sent)
	}
	shareProngs := 0
	for _, query := range probe.queries {
		if query.kind != "event" || len(query.q.Shares) == 0 {
			continue
		}
		shareProngs++
		for _, owner := range query.q.Owners {
			if owner == "company" {
				t.Fatalf("share scan re-reads my own content owner: %+v", query.q.Owners)
			}
		}
	}
	if shareProngs == 0 {
		t.Fatal("the share prong never queried; the assertions above would pass vacuously")
	}
}

func TestMyVisitFeedKeepsOwnShareTrafficOnBorrowedContentOnly(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	// 机构内容：这个归属只因「我分享过」进入 Owners，不是我的内容。
	scope.Owners = []string{"company", "partner"}
	scope.ContentOwners = []string{"company"}
	share := Share{ID: "share-partner", Route: publishedReaderRoute, Content: "p-1", Version: 1, Owner: "partner", Sharer: "u:11", Session: "designer-session", Channel: "app_message", Prepared: true, Origin: "miniprogram", Expires: now.Add(time.Hour)}
	row := record("share", "token-share-partner", "partner", now.Add(-3*time.Hour), share)
	row.Visitor, row.Session, row.Share = share.Sharer, share.Session, share.ID
	if err := rows.Put(row); err != nil {
		t.Fatal(err)
	}
	intent := Event{ID: "intent-partner", Type: "share_intent", Session: share.Session, Route: share.Route, Share: share.ID, SourceChannel: share.Channel, Occurred: now.Add(-179 * time.Minute), Received: now.Add(-179 * time.Minute)}
	row = record("event", intent.ID, share.Owner, intent.Occurred, intent)
	row.Visitor, row.Session = share.Sharer, share.Session
	if err := rows.Put(row); err != nil {
		t.Fatal(err)
	}
	visitPV(rows, "view-mine", "partner", "u:55", "session-55", "p-1", share.ID, now.Add(-10*time.Minute), 2000)
	// 同事分享同一份机构内容带来的访问：不是我的内容，也不经我的分享。
	seedMyShare(rows, "share-theirs", "partner", "u:22", now.Add(-2*time.Hour))
	visitPV(rows, "view-theirs", "partner", "u:44", "session-44", "p-1", "share-theirs", now.Add(-9*time.Minute), 1000)
	probe := &myShareQueryStore{reviewStore: rows}
	s.Store = probe

	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]MyVisitFeedItem{}
	for _, item := range myVisitFeedItems(t, out) {
		seen[item.View] = item
	}
	if mine, ok := seen["view-mine"]; !ok || mine.Source.Kind != "share" || !mine.SharedByMe {
		t.Fatalf("visit brought by my share of borrowed content must stay: %+v", out.Items)
	}
	if _, ok := seen["view-theirs"]; ok {
		t.Fatalf("borrowed content is not mine: only my own shares may expose it: %+v", out.Items)
	}
	for _, query := range probe.queries {
		if query.kind == "event" && len(query.q.Types) == 0 && len(query.q.Shares) == 0 && includes(query.q.Owners, "partner") {
			t.Fatalf("content scan widened to an owner I only distributed: %+v", query.q.Owners)
		}
	}
	visitors, err := s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findMyVisitor(myVisitorItems(t, visitors), "u:44"); ok {
		t.Fatalf("colleague's customer on borrowed content leaked into my customers: %+v", visitors.Items)
	}
	if _, ok := findMyVisitor(myVisitorItems(t, visitors), "u:55"); !ok {
		t.Fatalf("customer brought by my share of borrowed content missing: %+v", visitors.Items)
	}
}

func TestMyVisitFeedIsNotLimitedToNewestShareTokens(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	// 打开页面就会写入预热令牌：401 条从未发出去的令牌比 share-1/share-2 都新。
	for i := 0; i < 401; i++ {
		seedMyShare(rows, fmt.Sprintf("recent-%04d", i), "company", "u:11", now.Add(-time.Duration(i+1)*time.Second))
	}
	out, err := s.MyVisitFeed(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitFeedItems(t, out)
	if len(items) != 4 || items[0].View != "view-3" || items[3].View != "view-1" {
		t.Fatalf("visits behind never-shared tokens must still be listed: %+v", items)
	}
}

func TestMyVisitorsSeparateDirectVisitsFromShares(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	visitPV(rows, "view-direct", "company", "u:66", "session-direct", "c-1", "", now.Add(-20*time.Minute), 4000)
	out, err := s.MyVisitors(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items := myVisitorItems(t, out)
	direct, ok := findMyVisitor(items, "u:66")
	if !ok || direct.Views != 1 || direct.Shares != 0 {
		t.Fatalf("direct visitor = %+v (found=%v), want 1 view and no share", direct, ok)
	}
	colleague, ok := findMyVisitor(items, "u:99")
	if !ok || colleague.Shares != 1 {
		t.Fatalf("customer of a colleague's share = %+v (found=%v), want listed with 1 share", colleague, ok)
	}
}

func TestMyVisitorEntriesOpenForEveryCustomerOfMyContent(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	visitPV(rows, "view-direct", "company", "u:66", "session-direct", "c-1", "", now.Add(-20*time.Minute), 4000)
	for visitor, view := range map[string]string{"u:99": "view-3", "u:66": "view-direct"} {
		detail, err := s.MyVisitorEntries(context.Background(), scope, 11, Filter{AsOf: now, Visitor: visitor, Limit: 20})
		if err != nil || len(detail.Items) != 1 || detail.Items[0].View != view {
			t.Fatalf("%s detail = %+v err=%v, want the single visit %s", visitor, detail.Items, err, view)
		}
	}
}

func TestMyContentStatsCountEveryVisitToMyMaterial(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	visitPV(rows, "view-direct", "company", "u:66", "session-direct", "c-2", "", now.Add(-20*time.Minute), 0)
	out, err := s.MyContentStats(context.Background(), scope, 11, Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	items, ok := out.Items.([]MyContentStat)
	if !ok || len(items) != 2 {
		t.Fatalf("items = %+v, want two materials", out.Items)
	}
	// 直接访问让 c-2 变成 2 次浏览、2 位访客，热度超过 c-1。
	if top := items[0]; top.ContentID != "c-2" || top.Views != 2 || top.Visitors != 2 {
		t.Fatalf("c-2 = %+v, want the direct visit counted (2 views / 2 visitors) and ranked first", top)
	}
}

// 自访在 SQL 里就跳过：它是单个设计师事件里更大的一半，而且永远不会变成卡片。
func TestScopedQueryPushesVisitorExclusionDownToSQL(t *testing.T) {
	const predicate = "r.visitor_key NOT IN (?)"
	if query, _ := buildScopedQuery("tenant", "event", RecordQuery{ExcludeVisitorKeys: []string{"u:11"}}, 10); !strings.Contains(query, predicate) {
		t.Fatalf("visitor exclusion not pushed into SQL: %s", query)
	}
	if query, _ := buildScopedQuery("tenant", "event", RecordQuery{}, 10); strings.Contains(query, predicate) {
		t.Fatal("exclusion predicate generated without excluded keys")
	}
}

func TestVisitorExclusionRejectsListedRowsInMemory(t *testing.T) {
	r := &memoryRepo{data: map[string]Record{}}
	at := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	for _, row := range []Record{
		record("event", "event-self", "owner-a", at, Event{ID: "event-self", Type: "page_view"}),
		record("event", "event-customer", "owner-a", at, Event{ID: "event-customer", Type: "page_view"}),
	} {
		row.Visitor = "u:" + strings.TrimPrefix(row.ID, "event-")
		if e := r.Insert(row); e != nil {
			t.Fatal(e)
		}
	}
	run := func(ctx context.Context, fn func(Repository) error) error { return fn(r) }
	err := boundedTransaction(run, context.Background(), func(rr Repository) error {
		// 阳性对照：不带排除时两条种子都能读到，避免种子失效后空转通过。
		all, e := scopedRecords(rr, "event", RecordQuery{})
		if e != nil {
			return e
		}
		if len(all) != 2 {
			t.Fatalf("without exclusion both seeded events must be readable: %+v", all)
		}
		kept, e := scopedRecords(rr, "event", RecordQuery{ExcludeVisitorKeys: []string{"u:self"}})
		if e != nil {
			return e
		}
		if len(kept) != 1 || kept[0].ID != "event-customer" {
			t.Fatalf("memory fallback must drop the listed visitor: %+v", kept)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// mysqlTempRecords opens the opt-in loopback MySQL and creates the tracking
// table as a session-level temporary table, shaped like the production columns.
// MySQL cannot reference a TEMPORARY table twice in a single statement.
// Tests keep a second session-local snapshot for the 'opened' side of
// the share-to-view lookup. Only the table name changes, all production
// predicates and parameters still run against MySQL. No permanent DDL.
type tempTrackingConnector struct{ driver.Connector }
type tempTrackingConn struct {
	driver.Conn
	driver.ConnBeginTx
}

func (c tempTrackingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return tempTrackingConn{conn, conn.(driver.ConnBeginTx)}, nil
}
func (c tempTrackingConn) Prepare(query string) (driver.Stmt, error) {
	return c.Conn.Prepare(strings.ReplaceAll(query, "FROM tracking_records opened ", "FROM tracking_opened_snapshot opened "))
}

func mysqlTempRecords(t testing.TB) (*sql.DB, context.Context) {
	t.Helper()
	dsn := os.Getenv("JDLG_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set JDLG_TEST_MYSQL_DSN to a disposable loopback MySQL database")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse JDLG_TEST_MYSQL_DSN: %v", err)
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || cfg.Net != "tcp" || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
		t.Fatalf("JDLG_TEST_MYSQL_DSN must use loopback TCP, got network=%q", cfg.Net)
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(tempTrackingConnector{connector})
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1) // 会话级临时表只在创建它的连接上可见
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	if _, err = db.ExecContext(ctx, `CREATE TEMPORARY TABLE tracking_records (
		tenant_id VARCHAR(64) NOT NULL, kind VARCHAR(24) NOT NULL, record_id VARCHAR(128) NOT NULL,
		owner_id VARCHAR(64) NOT NULL DEFAULT '', visitor_key VARCHAR(128) NOT NULL DEFAULT '',
		session_id VARCHAR(128) NOT NULL DEFAULT '', content_id VARCHAR(128) NOT NULL DEFAULT '',
		share_id VARCHAR(128) NOT NULL DEFAULT '', occurred_at DATETIME(6) NOT NULL, payload JSON NOT NULL,
		PRIMARY KEY (tenant_id, kind, record_id),
		INDEX tracking_scope_time (tenant_id, kind, owner_id, occurred_at),
		INDEX tracking_share_time (tenant_id, share_id, occurred_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`); err != nil {
		t.Fatal(err)
	}
	return db, ctx
}

// SQL 路径必须在真库上验证：最终输出证明不了自访是在 MySQL 里跳过的。
func TestVisitorExclusionWithMySQL(t *testing.T) {
	db, ctx := mysqlTempRecords(t)
	const tenant = "local-visitor-exclusion-fixture"
	now := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	for i, visitor := range []string{"u:11", "u:11", "u:77"} {
		ev := Event{ID: fmt.Sprintf("event-%02d", i), Type: "page_view"}
		if _, err := db.ExecContext(ctx, `INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,visitor_key,occurred_at,payload) VALUES (?,?,?,?,?,?,?)`,
			tenant, "event", ev.ID, "owner-a", visitor, now.Add(time.Duration(i)*time.Second).UTC().Format("2006-01-02 15:04:05.999999"), string(marshal(ev))); err != nil {
			t.Fatal(err)
		}
	}
	store := NewSQLStore(db, 0, 0)
	read := func(q RecordQuery) ([]Record, error) {
		var rows []Record
		err := store.ReadTransaction(ctx, tenant, func(r Repository) error {
			var e error
			rows, e = scopedRecords(r, "event", q)
			return e
		})
		return rows, err
	}
	if all, err := read(RecordQuery{Owners: []string{"owner-a"}}); err != nil || len(all) != 3 {
		t.Fatalf("positive control: rows=%+v err=%v, want all three seeded events", all, err)
	}
	kept, err := read(RecordQuery{Owners: []string{"owner-a"}, ExcludeVisitorKeys: []string{"u:11"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0].ID != "event-02" {
		t.Fatalf("MySQL must not return the excluded visitor's rows: %+v", kept)
	}
}

// 两路合并扫描的取数条件（归属 IN、分享 IN、排除本人 NOT IN、按键集倒序分页、时间
// 边界）在内存兜底和 SQL 里是两套实现，只有放到真 MySQL 上跑一遍才算验证过。
func TestMyWorkbenchEventScanWithMySQL(t *testing.T) {
	db, ctx := mysqlTempRecords(t)
	const tenant = "local-workbench-scan-fixture"
	now := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	insert := func(tenant string, recs ...Record) {
		t.Helper()
		// 一条语句的参数个数有上限，分批写。
		for len(recs) > 0 {
			n := 5000
			if n > len(recs) {
				n = len(recs)
			}
			var statement strings.Builder
			statement.WriteString("INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,visitor_key,session_id,content_id,share_id,occurred_at,payload) VALUES ")
			args := make([]any, 0, n*10)
			for i, rec := range recs[:n] {
				if i > 0 {
					statement.WriteString(",")
				}
				statement.WriteString("(?,?,?,?,?,?,?,?,?,?)")
				args = append(args, tenant, rec.Kind, rec.ID, rec.Owner, rec.Visitor, rec.Session, rec.Content, rec.Share,
					rec.At.UTC().Format("2006-01-02 15:04:05.999999"), string(rec.Payload))
			}
			if _, err := db.ExecContext(ctx, statement.String(), args...); err != nil {
				t.Fatal(err)
			}
			recs = recs[n:]
		}
	}
	share := func(id, owner, sharer, session, content string, at time.Time) Record {
		sh := Share{ID: id, Route: publishedReaderRoute, Content: content, Version: 1, Owner: owner, Sharer: sharer, Session: session, Channel: "app_message", Origin: "miniprogram", Expires: at.Add(30 * 24 * time.Hour)}
		row := record("share", "token-"+id, owner, at, sh)
		row.Share, row.Visitor, row.Session = id, sharer, session
		return row
	}
	intent := func(id, owner, shareID string, at time.Time) Record {
		ev := Event{ID: id, Type: "share_intent", Session: "designer-session", Route: publishedReaderRoute, Share: shareID, SourceChannel: "app_message", Occurred: at, Received: at}
		row := record("event", id, owner, at, ev)
		row.Visitor, row.Session, row.Share = "u:11", ev.Session, shareID
		return row
	}
	view := func(id, owner, visitor, content, shareID string, at time.Time) Record {
		ev := Event{ID: id, Type: "page_view", View: id, Session: "s-" + visitor, Route: publishedReaderRoute, Content: content, Version: 1, Share: shareID, Occurred: at, Received: at}
		row := record("event", id, owner, at, ev)
		row.Visitor, row.Session, row.Content, row.Share = visitor, ev.Session, content, shareID
		return row
	}
	insert(tenant,
		share("share-mine", "company", "u:11", "designer-session", "c-1", now.Add(-3*time.Hour)),
		intent("intent-mine", "company", "share-mine", now.Add(-179*time.Minute)),
		share("share-theirs", "company", "u:22", "colleague-session", "c-2", now.Add(-4*time.Hour)),
		share("share-partner", "partner", "u:11", "designer-session", "p-1", now.Add(-3*time.Hour)),
		intent("intent-partner", "partner", "share-partner", now.Add(-178*time.Minute)),
		share("share-partner-theirs", "partner", "u:22", "colleague-session", "p-1", now.Add(-5*time.Hour)),
		view("view-mine", "company", "u:55", "c-1", "share-mine", now.Add(-50*time.Minute)),
		view("view-theirs", "company", "u:44", "c-2", "share-theirs", now.Add(-40*time.Minute)),
		view("view-direct", "company", "u:66", "c-1", "", now.Add(-20*time.Minute)),
		view("view-self", "company", "u:11", "c-1", "share-mine", now.Add(-30*time.Minute)),
		view("view-partner-mine", "partner", "u:55", "p-1", "share-partner", now.Add(-10*time.Minute)),
		view("view-partner-theirs", "partner", "u:44", "p-1", "share-partner-theirs", now.Add(-9*time.Minute)),
		view("view-old", "company", "u:77", "c-1", "", now.Add(-30*time.Hour)),
	)
	prepared := share("share-recovered", "partner", "u:11", "designer-session", "p-1", now.Add(-2*time.Hour))
	var card Share
	if err := json.Unmarshal(prepared.Payload, &card); err != nil {
		t.Fatal(err)
	}
	card.Prepared = true
	prepared.Payload = marshal(card)
	insert(tenant, prepared, view("view-recovered", "partner", "u:88", "p-1", card.ID, now.Add(-15*time.Minute)))
	insert("local-workbench-other-tenant", view("view-other-tenant", "company", "u:88", "c-1", "", now.Add(-15*time.Minute)))
	// 一页（5000 行）装不下的量，且每 7 行共用同一时间戳：页边界落在同一时间戳
	// 中间，按键集倒序分页必须靠记录 ID 续读，在 SQL 里不丢不重。
	bulk := make([]Record, 0, 12000)
	for i := 0; i < 12000; i++ {
		bulk = append(bulk, view(fmt.Sprintf("bulk-%05d", i), "company", "u:77", "c-1", "", now.Add(-3*time.Hour+time.Duration(i/7)*time.Second)))
	}
	insert(tenant, bulk...)
	if _, err := db.ExecContext(ctx, "CREATE TEMPORARY TABLE tracking_opened_snapshot LIKE tracking_records"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO tracking_opened_snapshot SELECT * FROM tracking_records WHERE kind='event'"); err != nil {
		t.Fatal(err)
	}

	s := New(NewSQLStore(db, 0, 0), Config{Tenant: tenant, Enabled: true})
	scope := Scope{Tenant: tenant, Actor: 11, View: true, OrganizationID: 1, LegacyShareSince: now.AddDate(0, 0, -90), Owners: []string{"company", "partner"}, ContentOwners: []string{"company"}}
	f := Filter{Start: now.Add(-24 * time.Hour), End: now, AsOf: now}
	kept, shares, truncated, err := s.myWorkbenchEventScan(ctx, scope, 11, f)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for i, item := range kept {
		if seen[item.row.ID] {
			t.Fatalf("keyset paging returned %s twice", item.row.ID)
		}
		seen[item.row.ID] = true
		if i > 0 && (kept[i-1].row.At.After(item.row.At) || kept[i-1].row.At.Equal(item.row.At) && kept[i-1].row.ID >= item.row.ID) {
			t.Fatalf("scan is not strictly ascending at %d: %s then %s", i, kept[i-1].row.ID, item.row.ID)
		}
	}
	want := []string{"view-mine", "view-theirs", "view-direct", "view-recovered", "view-partner-mine"}
	hidden := []string{"view-self", "view-partner-theirs", "view-old", "view-other-tenant", "intent-mine", "intent-partner"}
	if len(kept) != 12005 || truncated {
		t.Fatalf("kept = %d rows truncated = %v, want 12005 complete", len(kept), truncated)
	}
	for _, id := range want {
		if !seen[id] {
			t.Fatalf("visit %s must be listed: %v", id, want)
		}
	}
	for _, id := range hidden {
		if seen[id] {
			t.Fatalf("row %s must stay out of my workbench", id)
		}
	}
	tail := make([]string, 0, len(want))
	for _, item := range kept[len(kept)-len(want):] {
		tail = append(tail, item.ev.View)
	}
	if strings.Join(tail, ",") != strings.Join(want, ",") {
		t.Fatalf("newest visits = %v, want %v", tail, want)
	}
	ids := make([]string, 0, len(shares))
	for _, sh := range shares {
		ids = append(ids, sh.ID)
	}
	if strings.Join(ids, ",") != "share-mine,share-partner,share-recovered,share-theirs" {
		t.Fatalf("entry shares = %v, want mine, my two partner shares and the colleague's", ids)
	}
	s.Config.VisitFeedEventCap = 100
	if kept, _, truncated, err = s.myWorkbenchEventScan(ctx, scope, 11, f); err != nil || !truncated || len(kept) != 100 || kept[99].ev.View != "view-partner-mine" {
		t.Fatalf("capped scan: rows = %d truncated = %v newest = %v err = %v", len(kept), truncated, kept[len(kept)-1].ev.View, err)
	}
}

func TestCollectionEventKeyResolvesDirectDirectoryVisit(t *testing.T) {
	// 直接打开的合集目录没有入场分享：事件自身带合集与版本。
	key, ok := myCollectionEventKey(Event{Route: projectCollectionReaderRoute, Content: "collection-a", Version: 2}, map[string]Share{})
	if !ok || key != projectCollectionReaderRoute+"\x00"+contentKey("collection-a", 2) {
		t.Fatalf("direct collection directory key = %q ok=%v", key, ok)
	}
	// 合集里的作品页只带作品自身：没有入场分享就认不出属于哪个合集，不能猜。
	if key, ok := myCollectionEventKey(Event{Route: publishedReaderRoute, Content: "child", Version: 1}, map[string]Share{}); ok {
		t.Fatalf("collection child guessed without an entry share: %q", key)
	}
}

func TestMyMaterialReadersKeepAuthorizedScopeBeyondOlderShareLimit(t *testing.T) {
	s, rows, scope, now := myVisitorsFixture(t)
	scope.ContentOwners = []string{"company"}
	for i := 0; i < 401; i++ {
		seedMyShare(rows, fmt.Sprintf("new-material-%04d", i), "company", "u:11", now.Add(-time.Duration(i+1)*time.Second))
	}
	// 同一素材、同一客户经另一渠道打开，另有同事带来的访客。
	visitPV(rows, "direct-same-reader", "company", "u:77", "s-direct", "c-1", "", now.Add(-20*time.Minute), 100)
	visitPV(rows, "colleague-reader", "company", "u:99", "s-other", "c-1", "share-3", now.Add(-15*time.Minute), 100)
	f := Filter{AsOf: now, Route: publishedReaderRoute, Content: "c-1", ContentVersion: 1, Channel: "unknown", Limit: 1}
	first, err := s.MyVisitors(t.Context(), scope, 11, f)
	if err != nil || first.Cursor == "" || len(myVisitorItems(t, first)) != 1 || myVisitorItems(t, first)[0].Key != "u:99" {
		t.Fatalf("first material readers: %+v err=%v", first, err)
	}
	f.Cursor = first.Cursor
	next, err := s.MyVisitors(t.Context(), scope, 11, f)
	if err != nil || next.Cursor != "" || len(myVisitorItems(t, next)) != 1 {
		t.Fatalf("older material readers: %+v err=%v", next, err)
	}
	reader := myVisitorItems(t, next)[0]
	if reader.Key != "u:77" || reader.Views != 2 || reader.Intent.Level == "" {
		t.Fatalf("older reader lost its source or intent scope: %+v", reader)
	}
	borrowed := scope
	borrowed.ContentOwners = []string{}
	if _, err = s.MyVisitors(t.Context(), borrowed, 11, f); trackingErrorStatus(err) != 400 {
		t.Fatalf("reader cursor survived a change in content grants: %v", err)
	}
	f.Visitor, f.Cursor = reader.Key, ""
	detail, err := s.MyVisitorEntries(t.Context(), scope, 11, f)
	if err != nil || detail.Views != 2 || len(detail.Items) != 1 || detail.Items[0].View != "view-1b" || detail.Cursor == "" {
		t.Fatalf("scoped material detail: %+v err=%v", detail, err)
	}
	f.Cursor = detail.Cursor
	older, err := s.MyVisitorEntries(t.Context(), scope, 11, f)
	if err != nil || len(older.Items) != 1 || older.Items[0].View != "view-1" || older.Cursor != "" {
		t.Fatalf("older material detail: %+v err=%v", older, err)
	}
	if _, err = s.MyVisitorEntries(t.Context(), borrowed, 11, f); trackingErrorStatus(err) != 400 {
		t.Fatalf("entry cursor survived a change in content grants: %v", err)
	}
	f.Channel = ""
	if _, err = s.MyVisitorEntries(t.Context(), scope, 11, f); trackingErrorStatus(err) != 400 {
		t.Fatalf("entry cursor reused across sources: %v", err)
	}
	f.Cursor = ""
	if detail, err = s.MyVisitorEntries(t.Context(), borrowed, 11, f); err != nil || detail.Views != 2 {
		t.Fatalf("borrowed content must retain only my own shared traffic: %+v err=%v", detail, err)
	}
	f.Visitor = "u:99"
	if _, err = s.MyVisitorEntries(t.Context(), borrowed, 11, f); trackingErrorStatus(err) != 404 {
		t.Fatalf("borrowed content disclosed a colleague's reader: %v", err)
	}
}
