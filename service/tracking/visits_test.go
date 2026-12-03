package tracking

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// visitPV seeds one reader page view entered through share (empty = direct),
// plus a visible segment when visible > 0.
func visitPV(m reviewStore, id, owner, key, session, content, share string, at time.Time, visible int64, flags ...string) {
	ev := Event{ID: id, Type: "page_view", View: id, Session: session, Route: publishedReaderRoute, Content: content, Version: 1, Share: share, Occurred: at, Received: at, Flags: flags}
	rec := record("event", id, owner, at, ev)
	rec.Visitor, rec.Session, rec.Content, rec.Share = key, session, content, share
	_ = m.Put(rec)
	if visible > 0 {
		seg := Event{ID: id + "-visible", Type: "visible_segment", View: id, Session: session, Route: publishedReaderRoute, Content: content, Version: 1, Share: share, Occurred: at.Add(time.Duration(visible) * time.Millisecond), Delta: visible, Flags: flags}
		seg.Received = seg.Occurred
		rec = record("event", seg.ID, owner, seg.Occurred, seg)
		rec.Visitor, rec.Session, rec.Content, rec.Share = key, session, content, share
		_ = m.Put(rec)
	}
}

// visitEvent seeds an engagement event (video/scroll) on an existing view.
func visitEvent(m reviewStore, id, owner, key, session, view, content string, at time.Time, ev Event) {
	ev.ID, ev.View, ev.Session, ev.Route, ev.Content, ev.Version, ev.Occurred, ev.Received = id, view, session, publishedReaderRoute, content, 1, at, at
	rec := record("event", id, owner, at, ev)
	rec.Visitor, rec.Session, rec.Content = key, session, content
	_ = m.Put(rec)
}

func visitsFixture(t *testing.T) (*Service, reviewStore, Scope, time.Time) {
	t.Helper()
	s, m, scope, now := reviewFixture()
	s.ResolveVisitorProfiles = func(_ context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		names := map[int64]string{1: "灿坤", 2: "雪峰行者", 3: "心随我动", 100: "销售小王"}
		out := map[int64]VisitorProfile{}
		for _, id := range ids {
			if name, ok := names[id]; ok {
				out[id] = VisitorProfile{Nickname: name}
			}
		}
		return out, nil
	}
	// u:100 is the salesperson operating owner "one".
	s.IsContentOperator = func(_ context.Context, account int64, owner string) (bool, error) {
		return account == 100 && owner == "one", nil
	}
	catalogSeed(m, "content1", "南安石堤寺规划", "one", 1, now.Add(-48*time.Hour))
	catalogSeed(m, "content2", "闽南古厝改造", "one", 1, now.Add(-48*time.Hour))
	return s, m, scope, now
}

func visitItems(t *testing.T, list List) []Visit {
	t.Helper()
	items, ok := list.Items.([]Visit)
	if !ok {
		t.Fatalf("items type = %T, want []Visit", list.Items)
	}
	return items
}

func findVisit(t *testing.T, items []Visit, visitor, content string) Visit {
	t.Helper()
	for _, item := range items {
		if item.Visitor.Key == visitor && item.Content.ID == content {
			return item
		}
	}
	t.Fatalf("visit %s/%s missing in %+v", visitor, content, items)
	return Visit{}
}

// Check the API response so a withheld sharer stays absent for older clients.
func requireVisitSharer(t *testing.T, source VisitSource, want *VisitForwarder) {
	t.Helper()
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(marshal(source), &wire); err != nil {
		t.Fatal(err)
	}
	raw, present := wire["sharer"]
	if want == nil {
		if present {
			t.Fatalf("unexpected source.sharer = %s", raw)
		}
		return
	}
	var got VisitForwarder
	if !present || json.Unmarshal(raw, &got) != nil || got != *want {
		t.Fatalf("source.sharer = %s, want %+v", raw, *want)
	}
}

func TestVisitsOneCardPerSessionAndContent(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	// Session 1: two views of content1 (a refresh) merge into one card.
	visitPV(m, "pv-a1", "one", "u:1", "session1", "content1", "", now.Add(-5*time.Hour), 30000)
	visitPV(m, "pv-a2", "one", "u:1", "session1", "content1", "", now.Add(-5*time.Hour+time.Minute), 20000)
	// A legitimate public page also has its own route-based card.
	reviewPV(m, "pv-home", "one", "u:1", "session1", "", now.Add(-5*time.Hour+2*time.Minute))
	// Session 2: the same person comes back the next day.
	visitPV(m, "pv-a3", "one", "u:1", "session2", "content1", "", now.Add(-time.Hour), 10000)
	visitPV(m, "pv-b1", "one", "u:2", "session3", "content2", "", now.Add(-3*time.Hour), 5000)

	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	items := visitItems(t, list)
	if len(items) != 4 {
		t.Fatalf("visits = %d, want 4 (refresh merged, public page included): %+v", len(items), items)
	}
	if items[0].Visitor.Key != "u:1" || items[1].Visitor.Key != "u:2" || items[2].Visitor.Key != "u:1" {
		t.Fatalf("order = %s,%s,%s, want newest first", items[0].Visitor.Key, items[1].Visitor.Key, items[2].Visitor.Key)
	}
	older := items[3]
	if older.Visible != 50000 {
		t.Fatalf("merged visible = %d, want 50000", older.Visible)
	}
	if !older.Started.Equal(now.Add(-5 * time.Hour)) {
		t.Fatalf("merged start = %s, want first view", older.Started)
	}
	if older.ContentViews != 3 || items[0].ContentViews != 3 {
		t.Fatalf("content_page_views = %d/%d, want 3 for both cards of u:1", older.ContentViews, items[0].ContentViews)
	}
	if older.Content.Title != "南安石堤寺规划" || older.Visitor.Nickname != "灿坤" {
		t.Fatalf("card = %q by %q, want seeded title and nickname", older.Content.Title, older.Visitor.Nickname)
	}
	if older.Source.Kind != "direct" {
		t.Fatalf("source = %q, want direct", older.Source.Kind)
	}
	requireVisitSharer(t, older.Source, nil)
	if list.Identified != 2 || list.Anonymous != 0 {
		t.Fatalf("counts = %d/%d, want 2 identified visitors", list.Identified, list.Anonymous)
	}
}

func TestVisitsSourceChannelAndForwarder(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	resolveProfiles := s.ResolveVisitorProfiles
	issuerBatches := 0
	s.ResolveVisitorProfiles = func(ctx context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		if slices.Contains(ids, int64(100)) {
			issuerBatches++
			if !slices.Equal(ids, []int64{3, 100}) {
				t.Errorf("issuer profile batch = %v, want both verified accounts", ids)
			}
		}
		return resolveProfiles(ctx, ids)
	}
	at := now.Add(-6 * time.Hour)
	// The salesperson sends privately: no forwarder shown.
	seedShareMetric(m, "sales", "one", "u:100", "session-sales", "content1", 1, at)
	seedShareIntent(m, "one", "u:100", "session-sales", "sid-sales", "app_message", at)
	visitPV(m, "pv-1", "one", "u:3", "session-3", "content1", "sid-sales", at.Add(time.Minute), 1000)
	// 心随我动 (u:3) forwards to Moments; 雪峰行者 (u:2) opens it.
	seedShareMetric(m, "fwd", "one", "u:3", "session-3", "content1", 1, at.Add(2*time.Minute))
	seedShareIntent(m, "one", "u:3", "session-3", "sid-fwd", "timeline", at.Add(2*time.Minute))
	visitPV(m, "pv-2", "one", "u:2", "session-2", "content1", "sid-fwd", at.Add(3*time.Minute), 1000)
	// An anonymous reader forwards without a reported channel.
	visitPV(m, "pv-anon", "one", "a:reader", "session-anon", "content2", "", at.Add(4*time.Minute), 1000)
	seedShareMetric(m, "anon", "one", "a:reader", "session-anon", "content2", 1, at.Add(5*time.Minute))
	visitPV(m, "pv-3", "one", "u:1", "session-1", "content2", "sid-anon", at.Add(6*time.Minute), 1000)
	// A backend-minted code/link has no mini-program session.
	seedShareMetric(m, "code", "one", "u:100", "", "content2", 1, at)
	visitPV(m, "pv-4", "one", "u:2", "session-2b", "content2", "sid-code", at.Add(7*time.Minute), 1000)

	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	items := visitItems(t, list)
	private := findVisit(t, items, "u:3", "content1")
	if issuerBatches != 1 {
		t.Fatalf("issuer profile batches = %d, want 1", issuerBatches)
	}
	if private.Source.Kind != "share" || private.Source.Channel != "app_message" || private.Source.Forwarder != nil {
		t.Fatalf("salesperson share = %+v, want share/app_message without forwarder", private.Source)
	}
	requireVisitSharer(t, private.Source, &VisitForwarder{Key: "u:100", Nickname: "销售小王", State: "identified"})
	forwarded := findVisit(t, items, "u:2", "content1")
	if forwarded.Source.Channel != "timeline" || forwarded.Source.Forwarder == nil || forwarded.Source.Forwarder.Nickname != "心随我动" {
		t.Fatalf("forwarded = %+v, want timeline via 心随我动", forwarded.Source)
	}
	requireVisitSharer(t, forwarded.Source, forwarded.Source.Forwarder)
	anon := findVisit(t, items, "u:1", "content2")
	if anon.Source.Kind != "share" || anon.Source.Channel != "" || anon.Source.Forwarder == nil || anon.Source.Forwarder.State != "anonymous" {
		t.Fatalf("anonymous forward = %+v, want unreported channel and anonymous forwarder", anon.Source)
	}
	requireVisitSharer(t, anon.Source, anon.Source.Forwarder)
	code := findVisit(t, items, "u:2", "content2")
	if code.Source.Kind != "code_link" || code.Source.Forwarder != nil {
		t.Fatalf("code visit = %+v, want code_link", code.Source)
	}
	requireVisitSharer(t, code.Source, nil)

	only, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Channel: "timeline"})
	if e != nil {
		t.Fatal(e)
	}
	if got := visitItems(t, only); len(got) != 1 || got[0].Visitor.Key != "u:2" {
		t.Fatalf("timeline filter = %+v, want only 雪峰行者", got)
	}
	codes, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Channel: "code_link"})
	if e != nil {
		t.Fatal(e)
	}
	if got := visitItems(t, codes); len(got) != 1 || got[0].Source.Kind != "code_link" {
		t.Fatalf("code_link filter = %+v", got)
	}
	if _, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Channel: "fax"}); e == nil {
		t.Fatal("unknown channel accepted")
	}
}

func TestVisitsProgressPlaysAndEngagement(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-2 * time.Hour)
	// Video: 60s long, 48s unique coverage, watched 150s in total (replays).
	visitPV(m, "pv-video", "one", "u:1", "session1", "content1", "", at, 20000)
	for i := 0; i < 10; i++ {
		visitEvent(m, "video-"+string(rune('a'+i)), "one", "u:1", "session1", "pv-video", "content1", at.Add(time.Duration(i+1)*time.Second), Event{Type: "video_progress", Media: "media1", Duration: 60000, Unique: int64(4800 * (i + 1)), Watch: 15000})
	}
	// Article: scrolled to 80%, a short but repeated reader.
	visitPV(m, "pv-read", "one", "u:2", "session2", "content2", "", at, 5000)
	visitEvent(m, "scroll-1", "one", "u:2", "session2", "pv-read", "content2", at.Add(time.Second), Event{Type: "scroll_depth", Scroll: 40})
	visitEvent(m, "scroll-2", "one", "u:2", "session2", "pv-read", "content2", at.Add(2*time.Second), Event{Type: "scroll_depth", Scroll: 80})
	// A long single visit without progress data.
	visitPV(m, "pv-long", "one", "u:3", "session3", "content2", "", at, 75000)

	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	items := visitItems(t, list)
	video := findVisit(t, items, "u:1", "content1")
	if video.Progress == nil || video.Progress.Kind != "video" || video.Progress.Percent != 80 || video.Progress.Plays != 2 {
		t.Fatalf("video progress = %+v, want 80%% and 2 plays", video.Progress)
	}
	if !video.Engaged {
		t.Fatal("video at 80% should be engaged")
	}
	article := findVisit(t, items, "u:2", "content2")
	if article.Progress == nil || article.Progress.Kind != "article" || article.Progress.Percent != 80 || article.Progress.Plays != 0 {
		t.Fatalf("article progress = %+v, want read to 80%%", article.Progress)
	}
	if article.Engaged {
		t.Fatal("5s single read should not be engaged")
	}
	long := findVisit(t, items, "u:3", "content2")
	if long.Progress != nil {
		t.Fatalf("progress = %+v, want omitted without data", long.Progress)
	}
	if !long.Engaged {
		t.Fatal("75s visit should be engaged")
	}
}

func TestVisitsOmitProgressWhenPageEnrichmentExceedsReadBudget(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-time.Hour)
	const session = "session-progress-budget"
	visitPV(m, "pv-progress-budget", "one", "u:1", session, "content1", "", at, 1000)
	for i := 0; i < maxQueryRecords; i++ {
		id := time.Unix(0, int64(i)+1).UTC().Format("150405.000000000")
		visitEvent(m, "progress-"+id, "one", "u:1", session, "pv-progress-budget", "content1", at.Add(time.Duration(i+1)*time.Nanosecond), Event{Type: "video_progress", Media: "media1", Duration: 60000, Unique: 48000, Watch: 1000})
	}

	summary := DailySummary{
		Metric: MetricVersion, Day: businessDay(at).Format("2006-01-02"), Timezone: "Asia/Shanghai",
		View:    PageView{ID: "pv-progress-budget", Route: publishedReaderRoute, Content: "content1", Version: 1, Started: at, Visible: 1000},
		Visitor: "u:1", OriginalVisitor: "u:1", Owner: "one", Session: session, Count: true,
		Last: at.Add(time.Second), BuiltAt: now, Ranges: [][2]int64{{at.UnixMilli(), at.Add(time.Second).UnixMilli()}},
	}
	row := record("daily_summary", summaryID(summary), "one", businessDay(at).AddDate(0, 0, 1).Add(-time.Nanosecond), summary)
	row.Session, row.Visitor, row.Content = session, "u:1", "content1"
	_ = m.Put(row)
	state := record("summary_state", session, "one", now, summaryState{Metric: MetricVersion, Complete: true, BuiltAt: now})
	state.Session, state.Visitor = session, "u:1"
	_ = m.Put(state)

	list, err := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if err != nil {
		t.Fatalf("visit list failed instead of omitting oversized progress: %v", err)
	}
	items := visitItems(t, list)
	if len(items) != 1 {
		t.Fatalf("visits = %d, want 1", len(items))
	}
	if items[0].Progress != nil {
		t.Fatalf("progress = %+v, want omitted after enrichment budget failure", items[0].Progress)
	}
	if !items[0].ProgressOmitted {
		t.Fatal("oversized progress read must be explicit instead of looking like no engagement events")
	}
	if items[0].Content.Title != "南安石堤寺规划" || items[0].Visitor.Nickname != "灿坤" || items[0].Visible != 1000 || items[0].ContentViews != 1 {
		t.Fatalf("degraded card lost authorized list data: %+v", items[0])
	}
}

func TestVisitsKeepNormalMissingProgressDistinctFromBudgetOmission(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	visitPV(m, "pv-no-progress", "one", "u:1", "session-no-progress", "content1", "", now.Add(-time.Hour), 1000)

	list, err := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if err != nil {
		t.Fatal(err)
	}
	items := visitItems(t, list)
	if len(items) != 1 || items[0].Progress != nil || items[0].ProgressOmitted {
		t.Fatalf("normal visit without progress events = %+v", items)
	}
}

func TestVisitsEngagedByRepeatViewsAndCappedVideo(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	for i, session := range []string{"s1", "s2", "s3"} {
		visitPV(m, "pv-r"+session, "one", "u:1", session, "content1", "", now.Add(-time.Duration(i+1)*time.Hour), 1000)
	}
	// Coverage reported above duration never exceeds 100%.
	visitEvent(m, "video-cap", "one", "u:1", "s1", "pv-rs1", "content1", now.Add(-time.Hour+time.Second), Event{Type: "video_progress", Media: "media1", Duration: 10000, Unique: 12000, Watch: 9000})
	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	items := visitItems(t, list)
	if len(items) != 3 {
		t.Fatalf("visits = %d, want 3", len(items))
	}
	for _, item := range items {
		if !item.Engaged || item.ContentViews != 3 {
			t.Fatalf("repeat reader card = engaged %v views %d, want engaged with 3 views", item.Engaged, item.ContentViews)
		}
	}
	if items[0].Progress == nil || items[0].Progress.Percent != 100 || items[0].Progress.Plays != 0 {
		t.Fatalf("capped progress = %+v, want 100%% and no plays", items[0].Progress)
	}
}

func TestVisitsExcludeSelfAndRequireView(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	visitPV(m, "pv-self", "one", "u:100", "session-self", "content1", "", now.Add(-time.Hour), 1000, "self")
	visitPV(m, "pv-preview", "one", "u:100", "session-preview", "content1", "", now.Add(-time.Hour), 1000, "preview")
	visitPV(m, "pv-real", "one", "u:1", "session1", "content1", "", now.Add(-time.Hour), 1000)
	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	if items := visitItems(t, list); len(items) != 1 || items[0].Visitor.Key != "u:1" {
		t.Fatalf("visits = %+v, want only the real reader", items)
	}
	scope.View = false
	if _, e := s.Visits(context.Background(), scope, Filter{Owner: "one"}); e == nil {
		t.Fatal("visits readable without view permission")
	}
}

func TestVisitsIntentMatchesVisitorList(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	visitPV(m, "pv-1", "one", "u:1", "session1", "content1", "", now.Add(-2*time.Hour), 1000)
	visitPV(m, "pv-2", "one", "a:anon", "session2", "content1", "", now.Add(-time.Hour), 1000)
	visitors, e := s.Visitors(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	for _, item := range visitItems(t, list) {
		want := findVisitorMetric(t, visitors, item.Visitor.Key)
		if item.Visitor.Intent.Level != want.Intent.Level || item.Visitor.Views != want.Views || item.Visitor.Sessions != want.Sessions {
			t.Fatalf("visit visitor %s = %s/%d/%d, want list %s/%d/%d", item.Visitor.Key, item.Visitor.Intent.Level, item.Visitor.Views, item.Visitor.Sessions, want.Intent.Level, want.Views, want.Sessions)
		}
	}
	anonymous, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Identity: "anonymous"})
	if e != nil {
		t.Fatal(e)
	}
	if got := visitItems(t, anonymous); len(got) != 1 || got[0].Visitor.Key != "a:anon" {
		t.Fatalf("identity filter = %+v, want anonymous reader only", got)
	}
	searched, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Search: "灿坤"})
	if e != nil {
		t.Fatal(e)
	}
	if got := visitItems(t, searched); len(got) != 1 || got[0].Visitor.Key != "u:1" {
		t.Fatalf("search = %+v, want 灿坤 only", got)
	}
}

func TestVisitsPagination(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	for i, session := range []string{"s1", "s2", "s3"} {
		visitPV(m, "pv-"+session, "one", "u:1", session, "content1", "", now.Add(-time.Duration(i+1)*time.Hour), 1000)
	}
	first, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Limit: 2})
	if e != nil {
		t.Fatal(e)
	}
	if len(visitItems(t, first)) != 2 || first.Cursor == "" {
		t.Fatalf("first page = %d items cursor %q, want 2 and a cursor", len(visitItems(t, first)), first.Cursor)
	}
	second, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Limit: 2, AsOf: first.AsOf, Cursor: first.Cursor})
	if e != nil {
		t.Fatal(e)
	}
	got := visitItems(t, second)
	if len(got) != 1 || second.Cursor != "" || !got[0].Started.Equal(now.Add(-3*time.Hour)) {
		t.Fatalf("second page = %+v cursor %q, want the oldest visit and no cursor", got, second.Cursor)
	}
	if _, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Limit: 2, AsOf: first.AsOf, Cursor: first.Cursor, Channel: "timeline"}); e == nil {
		t.Fatal("cursor reused under a different channel filter")
	}
}

func TestShareOriginMarksConsoleAndMiniProgramShares(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	en := enter(t, s, 42)
	read := func(token string) Share {
		t.Helper()
		var sh Share
		if e := s.transaction(ctx, func(r Repository) error {
			var e error
			sh, e = decode[Share](r, "share", hash(token))
			return e
		}); e != nil {
			t.Fatal(e)
		}
		return sh
	}
	mini, e := s.CreateShare(ctx, ShareInput{Route: en.Route, Key: "share-origin-mini"}, en.Token, 42)
	if e != nil {
		t.Fatal(e)
	}
	if got := read(mini["share_token"].(string)); got.Origin != "miniprogram" || got.Session != en.Session {
		t.Fatalf("logged-in share = %+v, want miniprogram origin and signed session", got)
	}
	console, e := s.CreateConsoleShare(ctx, ShareInput{Route: en.Route, Key: "share-origin-console"}, 7)
	if e != nil {
		t.Fatal(e)
	}
	if got := read(console["share_token"].(string)); got.Origin != "console" {
		t.Fatalf("console share = %+v, want console origin", got)
	}
}

func seedOriginShare(m reviewStore, id, owner, sharer, session, content, origin string, at time.Time) {
	sh := Share{ID: "sid-" + id, Route: publishedReaderRoute, Content: content, Version: 1, Owner: owner, Sharer: sharer, Session: session, Origin: origin, Expires: at.Add(30 * 24 * time.Hour)}
	rec := record("share", "tokhash-"+id, owner, at, sh)
	rec.Share, rec.Visitor, rec.Session = sh.ID, sh.Sharer, sh.Session
	_ = m.Put(rec)
}

func TestVisitsSessionlessMiniProgramShareIsAForward(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-3 * time.Hour)
	seedOriginShare(m, "mini", "one", "u:3", "", "content1", "miniprogram", at)
	visitPV(m, "pv-mini", "one", "u:2", "session-2", "content1", "sid-mini", at.Add(time.Minute), 1000)
	seedOriginShare(m, "console", "one", "u:7", "", "content2", "console", at)
	visitPV(m, "pv-console", "one", "u:1", "session-1", "content2", "sid-console", at.Add(2*time.Minute), 1000)
	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	items := visitItems(t, list)
	mini := findVisit(t, items, "u:2", "content1")
	if mini.Source.Kind != "share" || mini.Source.Channel != "" || mini.Source.Forwarder == nil || mini.Source.Forwarder.Nickname != "心随我动" {
		t.Fatalf("sessionless mini share = %+v, want an unreported-channel forward by 心随我动", mini.Source)
	}
	if console := findVisit(t, items, "u:1", "content2"); console.Source.Kind != "code_link" || console.Source.Forwarder != nil {
		t.Fatalf("console share = %+v, want code_link", console.Source)
	}
}

func TestVisitsForwarderIdentityAndDeletion(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-4 * time.Hour)
	// An anonymous reader shared and then logged in inside the same session.
	seedShareMetric(m, "anon", "one", "a:reader", "session-a", "content1", 1, at)
	link := record("identity", "session-a", "one", at.Add(time.Minute), map[string]string{"original_visitor_key": "a:reader", "visitor_key": "u:3"})
	link.Session = "session-a"
	_ = m.Put(link)
	visitPV(m, "pv-1", "one", "u:2", "session-2", "content1", "sid-anon", at.Add(2*time.Minute), 1000)
	// The salesperson shared anonymously before logging in: still not a forward.
	seedShareMetric(m, "sales", "one", "a:sales", "session-s", "content2", 1, at)
	salesLink := record("identity", "session-s", "one", at.Add(time.Minute), map[string]string{"original_visitor_key": "a:sales", "visitor_key": "u:100"})
	salesLink.Session = "session-s"
	_ = m.Put(salesLink)
	visitPV(m, "pv-2", "one", "u:2", "session-2b", "content2", "sid-sales", at.Add(3*time.Minute), 1000)
	// Deleted sharers never reappear as forwarders, including mid staged deletion.
	seedShareMetric(m, "gone", "one", "u:1", "session-g", "content1", 1, at)
	_ = m.Put(record("deletion", "u:1", "one", at, map[string]string{"reason": "客户要求删除"}))
	visitPV(m, "pv-3", "one", "u:3", "session-3", "content1", "sid-gone", at.Add(4*time.Minute), 1000)
	seedShareMetric(m, "staged", "one", "a:staged", "session-x", "content2", 1, at)
	_ = m.Put(record("deletion_session", "session-x", "", at, map[string]any{"deleted_at": at}))
	visitPV(m, "pv-4", "one", "u:3", "session-3b", "content2", "sid-staged", at.Add(5*time.Minute), 1000)

	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	items := visitItems(t, list)
	if got := findVisit(t, items, "u:2", "content1").Source.Forwarder; got == nil || got.Key != "u:3" || got.Nickname != "心随我动" {
		t.Fatalf("logged-in forwarder = %+v, want resolved u:3 心随我动", got)
	}
	if got := findVisit(t, items, "u:2", "content2").Source.Forwarder; got != nil {
		t.Fatalf("salesperson forwarder = %+v, want none after identity resolution", got)
	}
	if got := findVisit(t, items, "u:3", "content1").Source.Forwarder; got != nil {
		t.Fatalf("deleted forwarder = %+v, want none", got)
	}
	if got := findVisit(t, items, "u:3", "content2").Source.Forwarder; got != nil {
		t.Fatalf("staged-deletion forwarder = %+v, want none", got)
	}
	requireVisitSharer(t, findVisit(t, items, "u:2", "content1").Source, &VisitForwarder{Key: "u:3", Nickname: "心随我动", State: "identified"})
	requireVisitSharer(t, findVisit(t, items, "u:2", "content2").Source, &VisitForwarder{Key: "u:100", Nickname: "销售小王", State: "identified"})
	requireVisitSharer(t, findVisit(t, items, "u:3", "content1").Source, nil)
	requireVisitSharer(t, findVisit(t, items, "u:3", "content2").Source, nil)
}

func TestVisitsNeverReadAnotherOwnersShare(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-2 * time.Hour)
	seedShareMetric(m, "foreign", "two", "u:3", "session-f", "content1", 1, at)
	seedShareIntent(m, "two", "u:3", "session-f", "sid-foreign", "timeline", at)
	visitPV(m, "pv-own", "one", "u:2", "session-2", "content1", "sid-foreign", at.Add(time.Minute), 1000)
	visitPV(m, "pv-other", "two", "u:1", "session-1", "content1", "sid-foreign", at.Add(time.Minute), 1000)
	list, e := s.Visits(context.Background(), scope, Filter{})
	if e != nil {
		t.Fatal(e)
	}
	items := visitItems(t, list)
	if len(items) != 1 {
		t.Fatalf("visits = %+v, want only owner one's visit", items)
	}
	if src := items[0].Source; src.Kind != "share" || src.Channel != "" || src.Forwarder != nil {
		t.Fatalf("source = %+v, want no channel or forwarder from another owner", src)
	}
	requireVisitSharer(t, items[0].Source, nil)
}

func TestVisitsGroupedSharerUsesFirstEntry(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-2 * time.Hour)
	seedShareMetric(m, "first", "one", "u:100", "designer-session", "content1", 1, at)
	seedShareMetric(m, "next", "one", "u:3", "second-sender", "content2", 1, at)
	visitPV(m, "first-read", "one", "u:1", "first-session", "content1", "sid-first", at.Add(time.Minute), 1000)
	visitPV(m, "second-read", "one", "u:1", "second-session", "content2", "sid-next", at.Add(2*time.Minute), 5000)
	visitPV(m, "direct-read", "one", "u:2", "direct-session", "content1", "", at.Add(time.Minute), 1000)
	visitPV(m, "same-session-later", "one", "u:2", "direct-session", "content1", "sid-first", at.Add(90*time.Second), 1000)
	visitPV(m, "later-read", "one", "u:2", "later-session", "content2", "sid-next", at.Add(2*time.Minute), 5000)
	for _, group := range []string{"batch", "day"} {
		t.Run(group, func(t *testing.T) {
			list, err := s.Visits(context.Background(), scope, Filter{Group: group})
			if err != nil {
				t.Fatal(err)
			}
			items := visitItems(t, list)
			if len(items) != 2 {
				t.Fatalf("got %d groups, want 2", len(items))
			}
			requireVisitSharer(t, findVisit(t, items, "u:1", "content2").Source, &VisitForwarder{Key: "u:100", Nickname: "销售小王", State: "identified"})
			requireVisitSharer(t, findVisit(t, items, "u:2", "content2").Source, nil)
		})
	}
}

func TestVisitsSharerRespectsOwnerSessionAndCurrentDeletion(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	scope.Owners = append(scope.Owners, "two")
	at := now.Add(-4 * time.Hour)
	cutoff := at.Add(30 * time.Minute)
	// A shared device links only the issuing session to an account in that scope.
	seedShareMetric(m, "old-device", "one", "a:shared-device", "old-session", "content1", 1, at)
	seedShareMetric(m, "new-device", "one", "a:shared-device", "new-session", "content2", 1, at)
	visitPV(m, "old-device-read", "one", "u:1", "reader-a", "content1", "sid-old-device", at.Add(time.Minute), 1000)
	visitPV(m, "new-device-read", "one", "u:1", "reader-b", "content2", "sid-new-device", at.Add(time.Minute), 1000)
	_ = m.Put(record("identity", "new-session", "one", at.Add(2*time.Minute), map[string]string{"original_visitor_key": "a:shared-device", "visitor_key": "u:3"}))
	_ = m.Put(record("identity", "old-session", "two", at.Add(2*time.Minute), map[string]string{"original_visitor_key": "a:shared-device", "visitor_key": "u:100"}))
	// A legacy visit cannot borrow a share from another accessible owner.
	visitPV(m, "cross-owner-read", "two", "u:2", "reader-c", "content1", "sid-new-device", at.Add(time.Minute), 1000)
	// Privacy deletion is current even when the requested snapshot predates login.
	seedShareMetric(m, "later-login", "one", "a:linked-later", "late-session", "content2", 1, at)
	visitPV(m, "later-login-read", "one", "u:2", "reader-d", "content2", "sid-later-login", at.Add(time.Minute), 1000)
	_ = m.Put(record("identity", "late-session", "one", cutoff.Add(time.Minute), map[string]string{"original_visitor_key": "a:linked-later", "visitor_key": "u:77"}))
	_ = m.Put(record("deletion", "u:77", "", cutoff.Add(2*time.Minute), map[string]bool{"in_progress": true}))
	list, err := s.Visits(context.Background(), scope, Filter{AsOf: cutoff})
	if err != nil {
		t.Fatal(err)
	}
	items := visitItems(t, list)
	anonymous := visitorPresentation("a:shared-device")
	requireVisitSharer(t, findVisit(t, items, "u:1", "content1").Source, &VisitForwarder{Key: anonymous.Key, State: "anonymous", Nickname: anonymous.Nickname})
	requireVisitSharer(t, findVisit(t, items, "u:1", "content2").Source, &VisitForwarder{Key: "u:3", State: "identified", Nickname: "心随我动"})
	requireVisitSharer(t, findVisit(t, items, "u:2", "content1").Source, nil)
	requireVisitSharer(t, findVisit(t, items, "u:2", "content2").Source, nil)
}

func TestVisitsContentViewsMatchVisitorMaterialCard(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	for i, session := range []string{"s1", "s2"} {
		visitPV(m, "pv-c1-"+session, "one", "u:1", session, "content1", "", now.Add(-time.Duration(i+1)*time.Hour), 2000)
	}
	visitPV(m, "pv-c1-s1b", "one", "u:1", "s1", "content1", "", now.Add(-time.Hour+time.Minute), 2000)
	visitPV(m, "pv-c2", "one", "u:1", "s3", "content2", "", now.Add(-3*time.Hour), 2000)
	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	cards, e := s.VisitorContents(context.Background(), scope, "u:1", Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	views := map[string]int{}
	for _, c := range cards.Items.([]VisitorContent) {
		views[c.ID] = c.PageViews
	}
	for _, item := range visitItems(t, list) {
		if item.ContentViews != views[item.Content.ID] {
			t.Fatalf("%s content_page_views = %d, material card = %d", item.Content.ID, item.ContentViews, views[item.Content.ID])
		}
	}
}

func TestVisitsPageSizeAndPageOnlyForwarders(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	calls := 0
	s.IsContentOperator = func(context.Context, int64, string) (bool, error) { calls++; return false, nil }
	for i := 0; i < 60; i++ {
		id := "f" + time.Duration(i).String()
		sharer := "u:" + time.Duration(1000+i).String()
		seedShareMetric(m, id, "one", sharer, "share-session-"+id, "content1", 1, now.Add(-48*time.Hour))
		visitPV(m, "pv-"+id, "one", "u:1", "session-"+id, "content1", "sid-"+id, now.Add(-time.Duration(i+1)*time.Minute), 1000)
	}
	page, e := s.Visits(context.Background(), scope, Filter{Owner: "one"})
	if e != nil {
		t.Fatal(e)
	}
	if got := len(visitItems(t, page)); got != 20 {
		t.Fatalf("default page = %d, want 20", got)
	}
	if calls > 20 {
		t.Fatalf("operator checks = %d, want at most one per served card", calls)
	}
	wide, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Limit: 100})
	if e != nil {
		t.Fatal(e)
	}
	if got := len(visitItems(t, wide)); got != 50 {
		t.Fatalf("capped page = %d, want 50", got)
	}
}

func seedTimedShareIntent(m reviewStore, owner, sharer, session, shareID, channel string, occurred, received time.Time) {
	ev := Event{ID: "intent-" + shareID, Type: "share_intent", Session: session, Route: publishedReaderRoute, Share: shareID, SourceChannel: channel, Occurred: occurred, Received: received}
	rec := record("event", ev.ID, owner, occurred, ev)
	rec.Visitor, rec.Session = sharer, session
	_ = m.Put(rec)
}

func TestVisitsChannelToleratesSharerClockBehind(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-3 * time.Hour)
	seedShareMetric(m, "skew", "one", "u:3", "session-3", "content1", 1, at)
	// The sharer's device runs 30 minutes slow: the accepted intent predates the share row.
	seedTimedShareIntent(m, "one", "u:3", "session-3", "sid-skew", "timeline", at.Add(-30*time.Minute), at)
	visitPV(m, "pv-skew", "one", "u:2", "session-2", "content1", "sid-skew", at.Add(time.Minute), 1000)
	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Channel: "timeline"})
	if e != nil {
		t.Fatal(e)
	}
	if got := visitItems(t, list); len(got) != 1 || got[0].Source.Channel != "timeline" {
		t.Fatalf("skewed intent = %+v, want the timeline visit", got)
	}
}

func TestVisitsChannelIgnoresIntentReceivedAfterSnapshot(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-3 * time.Hour)
	asOf := now.Add(-20 * time.Minute)
	seedShareMetric(m, "late", "one", "u:3", "session-3", "content1", 1, at)
	// Queued offline: occurred before the snapshot but uploaded after it.
	seedTimedShareIntent(m, "one", "u:3", "session-3", "sid-late", "timeline", at, now.Add(-10*time.Minute))
	visitPV(m, "pv-late", "one", "u:2", "session-2", "content1", "sid-late", at.Add(time.Minute), 1000)
	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one", AsOf: asOf})
	if e != nil {
		t.Fatal(e)
	}
	if got := visitItems(t, list); len(got) != 1 || got[0].Source.Channel != "" {
		t.Fatalf("snapshot source = %+v, want no channel before the intent was received", got)
	}
	filtered, e := s.Visits(context.Background(), scope, Filter{Owner: "one", AsOf: asOf, Channel: "timeline"})
	if e != nil {
		t.Fatal(e)
	}
	if got := visitItems(t, filtered); len(got) != 0 {
		t.Fatalf("timeline filter at snapshot = %+v, want none", got)
	}
}

// 客户查看默认按 30 分钟窗口合并：同一访客连续打开不同分享入口、看不同素材
// 时，也应是一张卡；间隔超过 30 分钟才拆成新的一张。
func TestVisitsBatchMergesAcrossSessionsAndMaterials(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-5 * time.Hour)
	visitPV(m, "pv-b1", "one", "u:1", "sess1", "content1", "", at, 30000)
	visitPV(m, "pv-b2", "one", "u:1", "sess1", "content1", "", at.Add(time.Minute), 20000)
	visitPV(m, "pv-b3", "one", "u:1", "sess2", "content1", "", at.Add(10*time.Minute), 10000)
	visitPV(m, "pv-b4", "one", "u:1", "sess3", "content2", "", at.Add(15*time.Minute), 15000)
	// Two hours later: outside the 30 minute window, a new card.
	visitPV(m, "pv-b5", "one", "u:1", "sess4", "content1", "", now.Add(-3*time.Hour), 5000)

	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Group: "batch"})
	if e != nil {
		t.Fatal(e)
	}
	items := visitItems(t, list)
	if len(items) != 2 {
		t.Fatalf("batch cards = %d, want 2: %+v", len(items), items)
	}
	newest, older := items[0], items[1]
	if newest.Group != "batch" || newest.VisitCount != 1 || newest.Content.ID != "content1" {
		t.Fatalf("newest batch = %+v, want one content1 visit", newest)
	}
	if older.Group != "batch" || older.VisitCount != 3 {
		t.Fatalf("older batch visit_count = %d, want 3 sessions", older.VisitCount)
	}
	if older.Visible != 75000 {
		t.Fatalf("older batch visible = %d, want 75000", older.Visible)
	}
	if older.Content.ID != "content1" || older.ContentViews != 5 {
		t.Fatalf("older batch primary = %s/%d, want content1 with 5 cumulative views", older.Content.ID, older.ContentViews)
	}
	if len(older.Materials) != 2 || older.Materials[0].Content.ID != "content1" || older.Materials[1].Content.ID != "content2" {
		t.Fatalf("older batch materials = %+v, want content1 then content2", older.Materials)
	}
	if older.Materials[0].Visible != 60000 || older.Materials[1].Visible != 15000 {
		t.Fatalf("material visible = %d/%d, want 60000/15000", older.Materials[0].Visible, older.Materials[1].Visible)
	}
	if older.Ended == nil || !older.Ended.Equal(at.Add(15*time.Minute+15*time.Second)) {
		t.Fatalf("older batch ended = %v, want last visible end", older.Ended)
	}
	if older.Source.Kind != "direct" {
		t.Fatalf("older batch source = %q, want direct", older.Source.Kind)
	}
}

func TestVisitsBatchUsesLastActivityAndPageEndForGapBoundary(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	at := now.Add(-6 * time.Hour)
	visitPV(m, "pv-gap-1", "one", "u:1", "gap-1", "content1", "", at, 1000)
	visitEvent(m, "segment-gap-1", "one", "u:1", "gap-1", "pv-gap-1", "content1", at.Add(20*time.Minute), Event{Type: "visible_segment", Delta: 1000})
	// The page_end arrives after its occurrence time but before as_of; the
	// reducer accepts it and the grouping must use that bounded fact.Ended.
	ended := Event{ID: "end-gap-1", Type: "page_end", View: "pv-gap-1", Session: "gap-1", Route: publishedReaderRoute, Content: "content1", Version: 1, Occurred: at.Add(25 * time.Minute), Received: at.Add(26 * time.Minute)}
	endedRecord := record("event", ended.ID, "one", ended.Occurred, ended)
	endedRecord.Visitor, endedRecord.Session, endedRecord.Content = "u:1", "gap-1", "content1"
	_ = m.Put(endedRecord)
	// Exactly 30 minutes after the real page end: still the same batch.
	visitPV(m, "pv-gap-2", "one", "u:1", "gap-2", "content2", "", at.Add(55*time.Minute), 1000)
	// More than 30 minutes after the second visit's last activity: a new batch.
	visitPV(m, "pv-gap-3", "one", "u:1", "gap-3", "content1", "", at.Add(85*time.Minute+2*time.Second), 1000)

	list, err := s.Visits(context.Background(), scope, Filter{Owner: "one", Group: "batch"})
	if err != nil {
		t.Fatal(err)
	}
	items := visitItems(t, list)
	if len(items) != 2 {
		t.Fatalf("batch cards = %d, want 2: %+v", len(items), items)
	}
	older := items[1]
	if older.VisitCount != 2 || older.Ended == nil || !older.Ended.Equal(at.Add(55*time.Minute+time.Second)) {
		t.Fatalf("last-activity batch = %+v", older)
	}
}

func TestVisitsBatchDoesNotCrossBeijingCalendarDay(t *testing.T) {
	s, m, scope, _ := visitsFixture(t)
	beforeMidnight := time.Date(2026, 10, 10, 15, 55, 0, 0, time.UTC)
	visitPV(m, "pv-day-boundary-1", "one", "u:1", "day-boundary-1", "content1", "", beforeMidnight, 1000)
	visitPV(m, "pv-day-boundary-2", "one", "u:1", "day-boundary-2", "content2", "", beforeMidnight.Add(10*time.Minute), 1000)

	list, err := s.Visits(context.Background(), scope, Filter{Owner: "one", Group: "batch", Start: beforeMidnight.Add(-time.Hour), End: beforeMidnight.Add(time.Hour), AsOf: beforeMidnight.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	items := visitItems(t, list)
	if len(items) != 2 {
		t.Fatalf("batch crossed Beijing midnight: %+v", items)
	}
}

func TestVisitsGroupsSplitSameSessionAndMaterialAtBeijingMidnight(t *testing.T) {
	for _, group := range []string{"batch", "day"} {
		t.Run(group, func(t *testing.T) {
			s, m, scope, _ := visitsFixture(t)
			beforeMidnight := time.Date(2026, 10, 10, 15, 55, 0, 0, time.UTC)
			const session = "session-across-midnight"
			visitPV(m, "pv-before-midnight", "one", "u:1", session, "content1", "", beforeMidnight, 1000)
			visitEvent(m, "progress-before-midnight", "one", "u:1", session, "pv-before-midnight", "content1", beforeMidnight.Add(2*time.Second), Event{Type: "video_progress", Media: "media1", Duration: 60000, Unique: 12000})
			visitPV(m, "pv-after-midnight", "one", "u:1", session, "content1", "", beforeMidnight.Add(10*time.Minute), 3000)
			visitEvent(m, "progress-after-midnight", "one", "u:1", session, "pv-after-midnight", "content1", beforeMidnight.Add(10*time.Minute+5*time.Second), Event{Type: "video_progress", Media: "media1", Duration: 60000, Unique: 48000})

			list, err := s.Visits(context.Background(), scope, Filter{Owner: "one", Group: group, Start: beforeMidnight.Add(-time.Hour), End: beforeMidnight.Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			items := visitItems(t, list)
			if len(items) != 2 {
				t.Fatalf("same-session %s visits across Beijing midnight = %+v, want two cards", group, items)
			}
			newer, older := items[0], items[1]
			if newer.Group != group || older.Group != group {
				t.Fatalf("cross-day groups = %q/%q, want %q", newer.Group, older.Group, group)
			}
			if newer.Started.In(visitZone).Format("2006-01-02") != "2026-10-11" || older.Started.In(visitZone).Format("2006-01-02") != "2026-10-10" {
				t.Fatalf("cross-day visit dates = %s/%s", newer.Started.In(visitZone), older.Started.In(visitZone))
			}
			if group == "day" && (newer.Date != "2026-10-11" || older.Date != "2026-10-10") {
				t.Fatalf("day response dates = %q/%q", newer.Date, older.Date)
			}
			if newer.Visible != 3000 || older.Visible != 1000 {
				t.Fatalf("cross-day visible time = %d/%d, want 3000/1000", newer.Visible, older.Visible)
			}
			if newer.Progress == nil || newer.Progress.Percent != 80 || older.Progress == nil || older.Progress.Percent != 20 {
				t.Fatalf("cross-day progress = %+v/%+v, want 80%%/20%%", newer.Progress, older.Progress)
			}
			if len(newer.Materials) != 1 || len(older.Materials) != 1 || newer.Materials[0].Content.ID != "content1" || older.Materials[0].Content.ID != "content1" {
				t.Fatalf("cross-day materials = %+v/%+v, want one content1 row per day", newer.Materials, older.Materials)
			}
			if newer.Materials[0].Visible != 3000 || older.Materials[0].Visible != 1000 || newer.Materials[0].Progress == nil || newer.Materials[0].Progress.Percent != 80 || older.Materials[0].Progress == nil || older.Materials[0].Progress.Percent != 20 {
				t.Fatalf("cross-day material metrics = %+v/%+v", newer.Materials[0], older.Materials[0])
			}
		})
	}
}

// 按天视图：同一访客同一天内的访问即使间隔超过 30 分钟也合并，跨自然日拆开。
func TestVisitsDayMergesByBeijingDate(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	// now = 2026-10-11 20:00 Beijing; -22h/-21h are 10-10 22:00/23:00 Beijing.
	visitPV(m, "pv-d1", "one", "u:1", "day1-a", "content1", "", now.Add(-22*time.Hour), 10000)
	visitPV(m, "pv-d2", "one", "u:1", "day1-b", "content2", "", now.Add(-21*time.Hour), 20000)
	// Current Beijing day, one hour apart: still one day card.
	visitPV(m, "pv-d3", "one", "u:1", "day2-a", "content1", "", now.Add(-2*time.Hour), 30000)
	visitPV(m, "pv-d4", "one", "u:1", "day2-b", "content2", "", now.Add(-time.Hour), 40000)

	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Group: "day"})
	if e != nil {
		t.Fatal(e)
	}
	items := visitItems(t, list)
	if len(items) != 2 {
		t.Fatalf("day cards = %d, want 2: %+v", len(items), items)
	}
	current, previous := items[0], items[1]
	if current.Group != "day" || current.Date != "2026-10-11" || current.VisitCount != 2 {
		t.Fatalf("current day card = %+v, want 2026-10-11 with 2 visits", current)
	}
	if previous.Group != "day" || previous.Date != "2026-10-10" || previous.VisitCount != 2 {
		t.Fatalf("previous day card = %+v, want 2026-10-10 with 2 visits", previous)
	}
	if len(current.Materials) != 2 || len(previous.Materials) != 2 {
		t.Fatalf("day materials = %d/%d, want 2/2", len(current.Materials), len(previous.Materials))
	}
	if current.Visible != 70000 || previous.Visible != 30000 {
		t.Fatalf("day visible = %d/%d, want 70000/30000", current.Visible, previous.Visible)
	}
}

func TestVisitsRejectsUnknownGroup(t *testing.T) {
	s, _, scope, _ := visitsFixture(t)
	if _, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Group: "hour"}); e == nil {
		t.Fatal("unknown group should be rejected")
	}
}

// 同一素材被重复发布成不同 content_id 时，同一批次只保留一行；标题相同但封面不同
// 视为不同素材，不能合并。
func TestVisitsBatchMergesSameTitleAndCover(t *testing.T) {
	s, m, scope, now := visitsFixture(t)
	seed := func(id, cover string) {
		c := Content{ID: id, Title: "建筑外立面改造", Owner: "one", Version: 1, Status: "published", Type: "image", Cover: &Asset{ID: cover, Kind: "image", URL: "/api/v1/miniprogram/tracking/media/" + cover}}
		_ = m.Put(record("content", id, "one", now.Add(-48*time.Hour), c))
		_ = m.Put(record("version", contentKey(id, 1), "one", now.Add(-48*time.Hour), c))
		_ = m.Put(record("media", cover, "one", now.Add(-48*time.Hour), nil))
	}
	seed("dup-a", "cover-x")
	seed("dup-b", "cover-x")
	seed("dup-c", "cover-y")
	at := now.Add(-4 * time.Hour)
	visitPV(m, "pv-dup1", "one", "u:1", "dup-s1", "dup-a", "", at, 10000)
	visitPV(m, "pv-dup2", "one", "u:1", "dup-s2", "dup-b", "", at.Add(2*time.Minute), 20000)
	visitPV(m, "pv-dup3", "one", "u:1", "dup-s3", "dup-c", "", at.Add(4*time.Minute), 5000)

	list, e := s.Visits(context.Background(), scope, Filter{Owner: "one", Group: "batch"})
	if e != nil {
		t.Fatal(e)
	}
	items := visitItems(t, list)
	if len(items) != 1 {
		t.Fatalf("cards = %d, want 1: %+v", len(items), items)
	}
	materials := items[0].Materials
	if len(materials) != 2 {
		t.Fatalf("materials = %d, want 2 (same title+cover merged, different cover kept): %+v", len(materials), materials)
	}
	if materials[0].Content.ID != "dup-b" || materials[0].Visible != 30000 || materials[0].PageViews != 1 {
		t.Fatalf("merged material = %+v, want dup-b with 30s and max 1 view", materials[0])
	}
	if materials[1].Content.ID != "dup-c" || materials[1].Visible != 5000 {
		t.Fatalf("different-cover material = %+v, want dup-c with 5s", materials[1])
	}
	if items[0].Visible != 35000 || items[0].ContentViews != 2 {
		t.Fatalf("card totals = %d/%d, want 35000/2", items[0].Visible, items[0].ContentViews)
	}
}
