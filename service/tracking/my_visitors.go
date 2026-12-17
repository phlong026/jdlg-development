package tracking

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 我的客户视图（按访客聚合的分享链路数据）。数据源与分享记录同表
// （tracking_records），差别只在透镜：从"分享日志"换成"谁最热、看了多久"。
// 严格限定在登录账号自己创建的分享集合内；同事与全租户数据永不出现在这里。
//
// 意向口径：链路内自包含计算——事实只来自本人分享的访问与业务动作，规则
// 阈值/人工修正语义与管理端一致（同一 activeRule + loadIntentOverrides），
// 但事实集合限定本人 session，因此同事链路的 session/view 证据不会混入。
// 链路推导标签不写入管理端意向审计（recordIntentEvaluations 是 owner 级
// 全量评估的回放凭证，链路推导标签写入会造成两个口径互相污染）。

const (
	// myVisitorShareCap bounds one aggregation to the newest 400 shares of the
	// actor. 超出部分本期不参与榜单，避免单请求扫描失去预算上限。
	myVisitorShareCap = 400
	// myVisitorSharePage is one actorShares page while collecting the share set.
	myVisitorSharePage = 50
)

// MyVisitEntry is one counted page view of one visitor: 时间、来源、时长与
// 视频进度。它是逐次明细的最小单位（仿真稿④的时间线）。
type MyVisitEntry struct {
	View              string    `json:"view_id"`
	Session           string    `json:"session_id"`
	Occurred          time.Time `json:"occurred_at"`
	Route             string    `json:"route_key"`
	Content           string    `json:"content_id,omitempty"`
	Version           int       `json:"content_version,omitempty"`
	Title             string    `json:"title,omitempty"`
	Status            string    `json:"status,omitempty"`
	Cover             *Asset    `json:"cover,omitempty"`
	ShareID           string    `json:"share_id,omitempty"`
	Visible           int64     `json:"visible_ms"`
	VideoWatch        int64     `json:"video_watch_ms"`
	Progress          int       `json:"progress_pct"`
	gallerySeen       map[string]bool
	videoPeaks        map[string][2]int64
	coverageProgress  int
	coverageAvailable bool
}

// MyVisitor is one customer aggregated across every share of the actor.
// Visitor 裸嵌入：字段提升到顶层（visitor_key/nickname/page_views/visible_ms/
// session_count/last_visit/intent），小程序按顶层字段消费。
type MyVisitor struct {
	ProjectActivityCount int `json:"project_activity_count"`
	Visitor
	First        time.Time `json:"first_visit"`
	ContentCount int       `json:"content_count"`
	VideoWatch   int64     `json:"video_watch_ms"`
	Progress     int       `json:"progress_pct"`
}

// MyContentStat is one material aggregated across the actor's shares:
// 仿真稿的素材热度榜（按访客去重）。
type MyContentStat struct {
	ContentID      string     `json:"content_id"`
	Version        int        `json:"content_version"`
	Route          string     `json:"route_key"`
	Title          string     `json:"title"`
	Type           string     `json:"type,omitempty"`
	Status         string     `json:"status,omitempty"`
	Cover          *Asset     `json:"cover,omitempty"`
	Visitors       int        `json:"visitor_count"`
	Views          int        `json:"page_views"`
	DirectoryViews int        `json:"directory_views,omitempty"`
	ContentViews   int        `json:"content_views,omitempty"`
	Forwards       int        `json:"forward_count"`
	Last           *time.Time `json:"last_visit,omitempty"`
}

// MyVisitorDetail is the drill-down payload of one visitor: 页头（身份+意向+累计）
// 与逐次明细一次返回，小程序访问详情页一次拉取即可渲染。
type MyVisitorDetail struct {
	EventsTruncated            bool                        `json:"events_truncated,omitempty"`
	ProjectActivities          []MyProjectCustomerActivity `json:"project_activities"`
	ProjectActivitiesTruncated bool                        `json:"project_activities_truncated,omitempty"`
	ShareWindow                *MyShareWindow              `json:"share_window,omitempty"`
	Visitor
	CanConvertLead bool           `json:"can_convert_lead"`
	Intent         Intent         `json:"intent"`
	First          time.Time      `json:"first_visit"`
	Last           time.Time      `json:"last_visit"`
	Views          int            `json:"page_views"`
	Visible        int64          `json:"visible_ms"`
	Sessions       int            `json:"session_count"`
	ShareCount     int            `json:"share_count"`
	ContentCount   int            `json:"content_count"`
	VideoWatch     int64          `json:"video_watch_ms"`
	Progress       int            `json:"progress_pct"`
	Items          []MyVisitEntry `json:"items"`
	Cursor         string         `json:"next_cursor,omitempty"`
	FirstCursor    string         `json:"first_cursor,omitempty"`
	Snapshot
}

type myVisitorAccumulator struct {
	first, last  time.Time
	views        int
	sessions     map[string]bool
	shares       map[string]bool
	contents     map[string]bool
	visible      int64
	watch        int64
	progress     int
	entries      map[string]*MyVisitEntry
	entryCovered map[string][]interval
}

func (a *myVisitorAccumulator) entry(view string) *MyVisitEntry {
	item := a.entries[view]
	if item == nil {
		item = &MyVisitEntry{View: view}
		a.entries[view] = item
	}
	return item
}

// myActorShares collects the actor's newest shares up to the aggregation cap.
type MyShareWindow struct {
	Limit         int    `json:"limit"`
	Truncated     bool   `json:"truncated"`
	CurrentCursor string `json:"current_cursor,omitempty"`
	NextCursor    string `json:"next_cursor,omitempty"`
}

type myShareWindowCursor struct {
	At        time.Time `json:"at"`
	ID        string    `json:"id"`
	Signature string    `json:"signature"`
}

func myShareWindowSignature(scope Scope, actor int64, f Filter) string {
	signatureFilter := Filter{AsOf: f.AsOf, Owner: f.Owner, Route: f.Route, Content: f.Content, ContentVersion: f.ContentVersion}
	if f.CreatedWindow {
		signatureFilter.CreatedWindow = true
		signatureFilter.Start = f.Start
		signatureFilter.End = f.End
	}
	return detailSignature(signatureFilter, "my-share-window-v1", actorVisitorKey(actor), scope)
}

func (s *Service) myActorShares(r Repository, scope Scope, actor int64, f Filter) ([]Share, *MyShareWindow, error) {
	out := []Share{}
	window := &MyShareWindow{Limit: myVisitorShareCap}
	beforeAt, beforeID := time.Time{}, ""
	if f.ShareCursor != "" {
		var cursor myShareWindowCursor
		raw, err := base64.RawURLEncoding.DecodeString(f.ShareCursor)
		expected := myShareWindowSignature(scope, actor, f)
		parent := myShareWindowSignature(scope, actor, Filter{AsOf: f.AsOf, Owner: f.Owner, CreatedWindow: f.CreatedWindow, Start: f.Start, End: f.End})
		materialScoped := f.Route != "" || f.Content != "" || f.ContentVersion > 0
		if len(f.ShareCursor) > 4096 || err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.At.IsZero() || cursor.ID == "" || cursor.Signature != expected && !(materialScoped && cursor.Signature == parent) {
			return nil, nil, fail(400, "分享统计窗口已变化，请返回最新分享")
		}
		beforeAt, beforeID = cursor.At, cursor.ID
		window.CurrentCursor = base64.RawURLEncoding.EncodeToString(marshal(myShareWindowCursor{cursor.At, cursor.ID, expected}))
	}
	var last actorShareRow
	for len(out) <= myVisitorShareCap {
		limit := myVisitorSharePage
		if remaining := myVisitorShareCap + 1 - len(out); remaining < limit {
			limit = remaining
		}
		rows, err := s.actorShares(r, scope, actor, f, "", beforeAt, beforeID, limit, false)
		if err != nil {
			return nil, nil, err
		}
		for _, row := range rows {
			if len(out) == myVisitorShareCap {
				window.Truncated = true
				window.NextCursor = base64.RawURLEncoding.EncodeToString(marshal(myShareWindowCursor{last.at, last.id, myShareWindowSignature(scope, actor, f)}))
				return out, window, nil
			}
			out = append(out, row.share)
			last = row
		}
		if len(rows) < limit {
			break
		}
		beforeAt, beforeID = last.at, last.id
	}
	return out, window, nil
}

type myShareScanEvent struct {
	row     Record
	ev      Event
	visitor string
}

// visitFeedEventCap caps how many share events one 客户查看 scan may collect.
func (s *Service) visitFeedEventCap() int {
	if s.Config.VisitFeedEventCap > 0 {
		return s.Config.VisitFeedEventCap
	}
	return 60000
}

// myShareEventScan gathers the accepted events of the actor's shares with the
// visitor already resolved (identity links + deletion tombstones applied).
// 事件按「新者优先」扫描并有硬上限（visitFeedEventCap）：超限时保留最近的访问并置
// truncated，客户查看在大账号的大窗口下也能返回，而不是撞单事务读取预算直接 422。
// 读取按键集分页跨多个只读事务进行，每个事务的读取量独立受限。
func (s *Service) myShareEventScan(ctx context.Context, scope Scope, actor int64, f Filter) ([]myShareScanEvent, []Share, *MyShareWindow, bool, error) {
	return s.myShareEventScanForWindow(ctx, scope, actor, f, f)
}

// myShareEventScanForWindow keeps the event/rule time window independent from
// the share-creation window carried by a signed share cursor.
func (s *Service) myShareEventScanForWindow(ctx context.Context, scope Scope, actor int64, f, shareFilter Filter) ([]myShareScanEvent, []Share, *MyShareWindow, bool, error) {
	actorKey := actorVisitorKey(actor)
	var shares []Share
	var window *MyShareWindow
	if e := s.readTransaction(ctx, func(r Repository) error {
		var e error
		shares, window, e = s.myActorShares(r, scope, actor, shareFilter)
		return e
	}); e != nil {
		return nil, nil, nil, false, e
	}
	if f.MaterialKind == "collection" {
		kept := shares[:0]
		for _, share := range shares {
			if share.Route == projectCollectionReaderRoute && (f.Content == "" || share.Content == f.Content) {
				kept = append(kept, share)
			}
		}
		shares = kept
	}
	if len(shares) == 0 {
		return nil, shares, window, false, nil
	}
	shareIDs := make([]string, 0, len(shares))
	byID := make(map[string]Share, len(shares))
	for _, share := range shares {
		if f.MaterialKind == "collection" && f.ContentVersion > 0 && share.Version != f.ContentVersion {
			continue
		}
		shareIDs = append(shareIDs, share.ID)
		byID[share.ID] = share
	}
	if len(shareIDs) == 0 {
		return nil, shares, window, false, nil
	}
	// 事件按发生时间降序键集分页：每轮独立只读事务（预算各算各的），
	// 先到先收，收满上限即止并标记 truncated；窗口读完则完整。
	cap := s.visitFeedEventCap()
	accepted := make([]myShareScanEvent, 0, 1024)
	truncated := false
	cursorAt, cursorID := f.End.Add(15*time.Second), ""
	for len(accepted) < cap {
		var page []Record
		e := s.readTransaction(ctx, func(r Repository) error {
			var err error
			page, err = pageRecords(r, "event", RecordQuery{Owners: permittedOwners(scope, f.Owner), Shares: shareIDs,
				AtFrom: f.Start, BeforeAt: cursorAt, BeforeID: cursorID, AtThrough: f.AsOf,
				Descending: true, Limit: 5000,
				Types: visitFeedEventTypes(f),
			})
			return err
		})
		if e != nil {
			return nil, nil, nil, false, e
		}
		if len(page) == 0 {
			break
		}
		stop := false
		for _, row := range page {
			var ev Event
			if json.Unmarshal(row.Payload, &ev) != nil {
				return nil, nil, nil, false, ErrUnavailable
			}
			if _, known := byID[row.Share]; !known {
				continue
			}
			if ev.Share != "" && ev.Share != row.Share {
				continue
			}
			if ev.Received.After(f.AsOf) || ev.Occurred.After(f.AsOf) || row.Visitor == actorKey || excludedMyShareEvent(ev) {
				continue
			}
			accepted = append(accepted, myShareScanEvent{row: row, ev: ev})
			if len(accepted) >= cap {
				stop = true
				truncated = true
				break
			}
		}
		if stop || len(page) < 5000 {
			break
		}
		oldest := page[len(page)-1]
		cursorAt, cursorID = oldest.At, oldest.ID
	}
	sessions := make([]string, 0, len(accepted))
	for i := range accepted {
		sessions = append(sessions, accepted[i].row.Session)
	}
	// 会话元数据与删除标记分块读取：每块独立只读事务，避免总量撞预算。
	meta := sessionMeta{identity: map[string]Record{}, deleted: map[string]bool{}, state: map[string]summaryState{}}
	for len(sessions) > 0 {
		n := sessionMetaChunk * 4
		if n > len(sessions) {
			n = len(sessions)
		}
		chunk := sessions[:n]
		sessions = sessions[n:]
		if e := s.readTransaction(ctx, func(r Repository) error {
			part, e := loadSessionMeta(r, chunk, true, true, false)
			if e != nil {
				return e
			}
			for k, v := range part.identity {
				meta.identity[k] = v
			}
			for k := range part.deleted {
				meta.deleted[k] = true
			}
			for k, v := range part.state {
				meta.state[k] = v
			}
			return nil
		}); e != nil {
			return nil, nil, nil, false, e
		}
	}
	resolve := func(row Record) string { return resolvedMyShareVisitor(meta, row, f.AsOf) }
	keys := make([]string, 0, len(accepted))
	for i := range accepted {
		accepted[i].visitor = resolve(accepted[i].row)
		keys = append(keys, accepted[i].visitor)
	}
	deleted := map[string]bool{}
	for len(keys) > 0 {
		n := sessionMetaChunk
		if n > len(keys) {
			n = len(keys)
		}
		var tombstones []Record
		if e := s.readTransaction(ctx, func(r Repository) error {
			var e error
			tombstones, e = scopedRecords(r, "deletion", RecordQuery{IDs: keys[:n]})
			return e
		}); e != nil {
			return nil, nil, nil, false, e
		}
		for _, row := range tombstones {
			deleted[row.ID] = true
		}
		keys = keys[n:]
	}
	kept := accepted[:0]
	for i := range accepted {
		if meta.deleted[accepted[i].row.Session] || accepted[i].visitor == actorKey || deleted[accepted[i].visitor] {
			continue
		}
		kept = append(kept, accepted[i])
	}
	// 折叠与统计按时间正序的语义保持不变：截断收集的是新者优先，返回前恢复正序。
	sort.SliceStable(kept, func(i, j int) bool {
		if !kept[i].row.At.Equal(kept[j].row.At) {
			return kept[i].row.At.Before(kept[j].row.At)
		}
		return kept[i].row.ID < kept[j].row.ID
	})
	return kept, shares, window, truncated, nil
}

// visitFeedEventTypes narrows material-view scans to the two event types that
// count toward material statistics.
func visitFeedEventTypes(f Filter) []string {
	if f.MaterialKind != "" {
		return []string{"page_view", "share_intent"}
	}
	return nil
}

// myEventContentKey preserves the material projection: reader events count
// toward the work being read, independently of its distribution channel.
func myEventContentKey(ev Event, sharesByID map[string]Share) (string, bool) {
	if ev.Route == projectCollectionReaderRoute {
		share, ok := sharesByID[ev.Share]
		if ok && share.Content != "" {
			return projectCollectionReaderRoute + "\x00" + contentKey(share.Content, share.Version), true
		}
		return "", false
	}
	if ev.Content == "" {
		return "", false
	}
	return ev.Route + "\x00" + contentKey(ev.Content, ev.Version), true
}

// Entry validation stamps the share after checking the collection version and
// child membership; the event itself carries the work's version.
func myCollectionEventKey(ev Event, sharesByID map[string]Share) (string, bool) {
	share, ok := sharesByID[ev.Share]
	if !ok || share.Route != projectCollectionReaderRoute || share.Content == "" || share.Version < 1 {
		return "", false
	}
	if ev.Route == projectCollectionReaderRoute {
		if ev.Content != "" && ev.Content != share.Content || ev.Version > 0 && ev.Version != share.Version {
			return "", false
		}
	} else if ev.Route != publishedReaderRoute || ev.Content == "" || ev.Version < 1 {
		return "", false
	}
	return projectCollectionReaderRoute + "\x00" + contentKey(share.Content, share.Version), true
}

// myEventMatchesMaterial applies the same collection-aware identity used by
// MyContentStats. That keeps a material drill-down aligned with the number the
// user tapped, including collection directory and child-item page views.
func myEventMatchesMaterial(ev Event, sharesByID map[string]Share, f Filter) bool {
	if f.Route == "" && f.Content == "" && f.ContentVersion == 0 {
		return true
	}
	var key string
	var ok bool
	if f.Route == projectCollectionReaderRoute {
		key, ok = myCollectionEventKey(ev, sharesByID)
	} else {
		key, ok = myEventContentKey(ev, sharesByID)
	}
	return ok && myMaterialKeyMatches(key, f)
}

func myMaterialKeyMatches(key string, f Filter) bool {
	route, material := key, ""
	if index := strings.Index(key, "\x00"); index >= 0 {
		route, material = key[:index], key[index+1:]
	}
	if f.Route != "" && route != f.Route {
		return false
	}
	if f.Content == "" {
		return true
	}
	if f.ContentVersion == 0 {
		if index := strings.LastIndex(material, ":"); index >= 0 {
			return material[:index] == f.Content
		}
		return material == f.Content
	}
	return material == contentKey(f.Content, f.ContentVersion)
}

func videoProgressPct(ev Event) int {
	if ev.Duration <= 0 || ev.Position <= 0 {
		return 0
	}
	pct := int(ev.Position * 100 / ev.Duration)
	if pct > 100 {
		pct = 100
	}
	return pct
}

func sharesByID(shares []Share) map[string]Share {
	out := make(map[string]Share, len(shares))
	for _, share := range shares {
		out[share.ID] = share
	}
	return out
}

// myVisitorAggregates folds the actor's share events into per-visitor and
// per-view accumulators. within() 门禁在任何状态写入之前：窗口外 page_view
// 不建条目、不计 session/素材/分享，heartbeats 只属于窗口内已建立的访问。
func (s *Service) myVisitorAggregates(ctx context.Context, scope Scope, actor int64, f Filter) (myVisitorAggregates, []Share, error) {
	out := myVisitorAggregates{visitors: map[string]*myVisitorAccumulator{}}
	events, shares, window, truncated, err := s.myShareEventScan(ctx, scope, actor, f)
	if err != nil {
		return out, nil, err
	}
	out = foldMyVisitorAggregates(events, shares, window, f)
	out.eventsTruncated = truncated
	return out, shares, nil
}

// foldMyVisitorAggregates lets callers reuse one authorized event scan for
// multiple time windows. It performs no repository reads.
func foldMyVisitorAggregates(events []myShareScanEvent, shares []Share, window *MyShareWindow, f Filter) myVisitorAggregates {
	out := myVisitorAggregates{window: window, visitors: map[string]*myVisitorAccumulator{}}
	byID := sharesByID(shares)
	sort.Slice(events, func(i, j int) bool {
		if events[i].ev.Occurred.Equal(events[j].ev.Occurred) {
			return events[i].ev.ID < events[j].ev.ID
		}
		return events[i].ev.Occurred.Before(events[j].ev.Occurred)
	})
	viewVisitor := map[string]string{}
	for _, item := range events {
		visitor := item.visitor
		ev := item.ev
		if ev.Type == "page_view" {
			if !within(ev.Occurred, f) || !myEventMatchesMaterial(ev, byID, f) {
				continue
			}
			a := out.visitors[visitor]
			if a == nil {
				a = &myVisitorAccumulator{sessions: map[string]bool{}, shares: map[string]bool{}, contents: map[string]bool{}, entries: map[string]*MyVisitEntry{}, entryCovered: map[string][]interval{}}
				out.visitors[visitor] = a
			}
			viewVisitor[ev.View] = visitor
			a.shares[ev.Share] = true
			a.sessions[item.row.Session] = true
			if key, ok := myEventContentKey(ev, byID); ok {
				a.contents[key] = true
			}
			entry := a.entry(ev.View)
			entry.Session = item.row.Session
			entry.Route = ev.Route
			entry.Content = ev.Content
			entry.Version = ev.Version
			entry.ShareID = ev.Share
			if entry.Occurred.IsZero() || ev.Occurred.Before(entry.Occurred) {
				entry.Occurred = ev.Occurred
			}
			a.views++
			if a.first.IsZero() || ev.Occurred.Before(a.first) {
				a.first = ev.Occurred
			}
			if ev.Occurred.After(a.last) {
				a.last = ev.Occurred
			}
			continue
		}
		visitor = viewVisitor[ev.View]
		if visitor == "" {
			continue
		}
		target := out.visitors[visitor]
		if target == nil {
			continue
		}
		entry := target.entry(ev.View)
		switch ev.Type {
		case "visible_segment":
			if ev.Delta <= 0 {
				continue
			}
			lo := ev.Occurred.Add(-time.Duration(ev.Delta) * time.Millisecond)
			hi := ev.Occurred
			if lo.Before(f.Start) {
				lo = f.Start
			}
			if hi.After(f.End) {
				hi = f.End
			}
			var added int64
			target.entryCovered[ev.View], added = addInterval(target.entryCovered[ev.View], interval{lo.UnixMilli(), hi.UnixMilli()})
			entry.Visible += added
			target.visible += added
			if added > 0 && hi.After(target.last) {
				target.last = hi
			}
		case "gallery_view":
			if ev.GalleryTotal <= 0 || ev.Media == "" || !within(ev.Occurred, f) || ev.Session != entry.Session || ev.Content != entry.Content || ev.Version != entry.Version || item.visitor != visitor || ev.Share != entry.ShareID {
				continue
			}
			if entry.gallerySeen == nil {
				entry.gallerySeen = make(map[string]bool)
			}
			entry.gallerySeen[ev.Media] = true
			entry.coverageAvailable = true
			entry.coverageProgress = min(100, len(entry.gallerySeen)*100/ev.GalleryTotal)
		case "video_progress":
			if ev.Watch <= 0 || !within(ev.Occurred, f) {
				continue
			}
			target.watch += ev.Watch
			entry.VideoWatch += ev.Watch
			pct := videoProgressPct(ev)
			if ev.Media != "" && ev.Duration > 0 && (ev.Unique > 0 || len(ev.Ranges) > 0) {
				if entry.videoPeaks == nil {
					entry.videoPeaks = map[string][2]int64{}
				}
				peak := entry.videoPeaks[ev.Media]
				if ev.Unique > peak[0] {
					peak[0] = ev.Unique
				}
				if ev.Duration > peak[1] {
					peak[1] = ev.Duration
				}
				entry.videoPeaks[ev.Media] = peak
				var unique, duration int64
				for _, media := range entry.videoPeaks {
					unique += media[0]
					duration += media[1]
				}
				entry.coverageAvailable = duration > 0
				if duration > 0 {
					entry.coverageProgress = int(unique * 100 / duration)
					if entry.coverageProgress > 100 {
						entry.coverageProgress = 100
					}
				}
			}
			if pct > target.progress {
				target.progress = pct
			}
			if pct > entry.Progress {
				entry.Progress = pct
			}
		}
	}
	return out
}

// myVisitorAggregates 是一次窗口聚合的结果：按访客的累计器 + 本次涉及的分享。
type myVisitorAggregates struct {
	eventsTruncated bool
	window          *MyShareWindow
	visitors        map[string]*myVisitorAccumulator
	shares          []Share
}

// myIntentFacts 是链路内意向计算的输入。规则按 f.Owner 收敛后的归属解析；
// 业务动作事实按规则窗口收集且 session 必须属于本人链路聚合结果。
type myIntentFacts struct {
	rule       RuleConfig
	mixedRules bool
	business   map[string][]Record
	overrides  map[string]Record
}

func (s *Service) myIntentFacts(ctx context.Context, r Repository, scope Scope, f Filter, ruleAgg map[string]*myVisitorAccumulator, now time.Time) (myIntentFacts, error) {
	out := myIntentFacts{business: map[string][]Record{}, overrides: map[string]Record{}}
	effective := ownerScope(scope, f.Owner)
	rule, mixed, err := activeRule(r, effective, now)
	if err != nil {
		return out, err
	}
	out.rule, out.mixedRules = rule, mixed
	if mixed || !s.Config.IntentEnabled {
		// 多归属规则不一致：与管理端一致返回 ScopeRequired 语义，不取事实。
		return out, nil
	}
	keys := make([]string, 0, len(ruleAgg))
	for key := range ruleAgg {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	rows, err := scopedRecords(r, "business", RecordQuery{Owners: permittedOwners(effective, f.Owner), VisitorKeys: keys, AtFrom: now.AddDate(0, 0, -rule.WindowDays), AtThrough: now, IdentityAsOf: now})
	if err != nil {
		return out, err
	}
	verifiedSources := map[string]bool{}
	verifyContext, cancelVerify := context.WithTimeout(sourceReadContext(ctx, r), 2*time.Second)
	defer cancelVerify()
	for _, b := range rows {
		if !effective.Allows(b.Owner) || b.At.Before(now.AddDate(0, 0, -rule.WindowDays)) || b.At.After(now) {
			continue
		}
		visitor := resolvedVisitorAt(r, b, now)
		a := ruleAgg[visitor]
		if a == nil || !a.sessions[b.Session] {
			continue
		}
		if s.VerifyBusiness != nil {
			proof, ok := sourceBusinessProof(b)
			if !ok {
				continue
			}
			cacheKey := string(marshal(proof))
			valid, checked := verifiedSources[cacheKey]
			if !checked {
				var verifyErr error
				valid, verifyErr = s.VerifyBusiness(verifyContext, proof)
				if verifyErr != nil {
					return out, ErrUnavailable
				}
				verifiedSources[cacheKey] = valid
			}
			if !valid {
				continue
			}
		}
		out.business[visitor] = append(out.business[visitor], b)
	}
	if len(effective.Owners) == 1 {
		var limit *int64
		out.overrides, _, err = loadIntentOverrides(r, effective, now, keys, limit)
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// myIntent 与管理端 intent() 同一阈值/人工修正/mixed 语义，事实为本人链路。
// 与管理端的两处差异是设计决定：① 事实集合限定本人分享链路（不泄漏同事
// session/view 证据）；② 链路推导标签不写 recordIntentEvaluations——那批
// 审计记录是管理端 owner 级全量评估的回放凭证，两个口径混写会互相污染。
func (s *Service) myIntent(scope Scope, key string, a *myVisitorAccumulator, facts myIntentFacts, now time.Time) Intent {
	rule := facts.rule
	in := Intent{Level: "unknown", Reasons: []string{"证据不足，待判断"}, Rule: rule.Version, Start: now.AddDate(0, 0, -rule.WindowDays), End: now, Calculated: now, Thresholds: rule.RuleParameters, Exclusions: rule.Exclusions, ParticipatingMetrics: rule.Metrics, Timezone: rule.Timezone, OverrideState: "none", Evidence: []IntentEvidence{}}
	if facts.mixedRules {
		in.ScopeRequired = true
		in.Rule = "mixed"
		in.Reasons = []string{"所选归属使用不同规则，请选择单一归属查看意向参考"}
		return in
	}
	if !s.Config.IntentEnabled {
		return in
	}
	starts := map[string]time.Time{}
	for _, entry := range a.entries {
		if s0, ok := starts[entry.Session]; !ok || entry.Occurred.Before(s0) {
			starts[entry.Session] = entry.Occurred
		}
	}
	evidence := []IntentEvidence{}
	var customerMS, audienceMS int64
	zone := time.FixedZone("Asia/Shanghai", 8*60*60)
	sessionDays := map[string]int{}
	type cappedSession struct {
		session string
		at      time.Time
	}
	capped := []cappedSession{}
	for session, start := range starts {
		at := start
		if at.Before(in.Start) {
			at = in.Start
		}
		day := at.In(zone).Format("2006-01-02")
		if sessionDays[day] >= rule.DailySessionCap {
			continue
		}
		sessionDays[day]++
		in.Metrics.Sessions++
		capped = append(capped, cappedSession{session, at})
	}
	sort.Slice(capped, func(i, j int) bool {
		if capped[i].at.Equal(capped[j].at) {
			return capped[i].session < capped[j].session
		}
		return capped[i].at.Before(capped[j].at)
	})
	for _, item := range capped {
		evidence = append(evidence, IntentEvidence{Kind: "page_view", Session: item.session, At: item.at})
	}
	for _, entry := range a.entries {
		if audience := s.routeAudience(entry.Route); audience != RouteAudienceNeutral {
			audienceMS += entry.Visible
			if audience == RouteAudienceCustomer {
				customerMS += entry.Visible
			}
		}
	}
	business := append([]Record{}, facts.business[key]...)
	sort.Slice(business, func(i, j int) bool {
		if business[i].At.Equal(business[j].At) {
			return business[i].ID < business[j].ID
		}
		return business[i].At.Before(business[j].At)
	})
	actionDays := map[string]int{}
	seenBusiness := map[string]bool{}
	for _, b := range business {
		if !scope.Allows(b.Owner) || b.At.Before(in.Start) || b.At.After(now) || seenBusiness[b.ID] || !a.sessions[b.Session] {
			continue
		}
		seenBusiness[b.ID] = true
		var detail map[string]string
		if json.Unmarshal(b.Payload, &detail) != nil {
			continue
		}
		action := detail["action"]
		if action != "favorite" && action != "consultation" && action != "appointment" && action != "quote" {
			continue
		}
		if detail["quality"] == "abnormal" || detail["quality"] == "test" || detail["quality"] == "preview" || detail["quality"] == "self" {
			continue
		}
		bucket := action + ":" + b.At.In(zone).Format("2006-01-02")
		if actionDays[bucket] >= rule.DailyActionCap {
			continue
		}
		actionDays[bucket]++
		if action == "favorite" {
			in.Metrics.Favorites++
		} else {
			in.Metrics.BusinessResults++
		}
		evidence = append(evidence, IntentEvidence{Kind: "business", ID: b.ID, Session: b.Session, Action: action, At: b.At})
	}
	in.sourceFingerprint = hash(string(marshal(evidence)))
	in.Evidence = evidence
	if audienceMS > 0 {
		in.CustomerShare = float64(customerMS) / float64(audienceMS)
	}
	if len(evidence) > 100 {
		in.Evidence = append([]IntentEvidence{}, evidence[:100]...)
		in.EvidenceTruncated = true
	}
	if len(a.sessions) > 0 && !strings.HasPrefix(key, "a:") {
		in.Level = "low"
		in.Reasons = []string{"当前可观测行为较少；不表示没有需求"}
		if in.Metrics.Sessions > 1 {
			in.Reasons = append(in.Reasons, "窗口内有效独立会话 "+strconv.Itoa(in.Metrics.Sessions)+" 次；复访本身不证明成交意愿")
		}
		if in.Metrics.BusinessResults >= rule.HighBusinessResults {
			in.Level = "high"
			in.Reasons = []string{"近" + strconv.Itoa(rule.WindowDays) + "天内服务端确认业务请求 " + strconv.Itoa(in.Metrics.BusinessResults) + " 次；具体行为见证据，需人工核实"}
		} else if in.Metrics.Sessions >= rule.MediumSessions && in.Metrics.Favorites >= rule.MediumFavorites {
			in.Level = "medium"
			in.Reasons = []string{"近" + strconv.Itoa(rule.WindowDays) + "天跨 " + strconv.Itoa(in.Metrics.Sessions) + " 个有效会话访问，并有 " + strconv.Itoa(in.Metrics.Favorites) + " 次服务端确认收藏；仅供跟进参考"}
		}
	}
	in.OriginalRule = &IntentRule{Level: in.Level, Reasons: append([]string{}, in.Reasons...), Rule: in.Rule, Start: in.Start, End: in.End}
	if len(scope.Owners) == 1 {
		rec, ok := facts.overrides[privateKey(scope.Owners[0], key)]
		if ok && rec.Owner == scope.Owners[0] && !rec.At.After(now) {
			var manual IntentOverride
			if json.Unmarshal(rec.Payload, &manual) == nil {
				if manual.Created.IsZero() {
					manual.Created = rec.At
				}
				if manual.Expires.After(now) && !strings.HasPrefix(key, "a:") {
					in.Override = &manual
					in.Note = manual.Reason
					in.Level = manual.Level
					in.OverrideState = "active"
				} else {
					in.OverrideState = "expired"
				}
			}
		}
	}
	return in
}

// MyVisitors lists the actor's share-reachable visitors aggregated per person.
// 意向按规则窗口独立聚合（ruleFilter），榜单统计按展示窗口（f）——两窗口解耦。
func (s *Service) MyVisitors(ctx context.Context, scope Scope, actor int64, f Filter) (List, error) {
	out := List{Items: []MyVisitor{}}
	if err := s.authorizeMyShares(scope, actor); err != nil {
		return out, err
	}
	var err error
	f, err = s.Normalize(f)
	if err != nil {
		return out, err
	}
	out.Snapshot = Snapshot{f.AsOf, MetricVersion}
	effective := ownerScope(scope, f.Owner)
	// 事件扫描跨事务分页（自带预算），不进入下面的主只读事务——内存实现的
	// 互斥锁不可重入；规则读取与项目活动各自有界，留在主事务里。
	var rule RuleConfig
	if e := s.readTransaction(ctx, func(r Repository) error {
		var e error
		rule, _, e = activeRule(r, effective, f.AsOf)
		return e
	}); e != nil {
		return out, e
	}
	ruleFilter := Filter{Start: f.AsOf.AddDate(0, 0, -rule.WindowDays), End: f.AsOf.Add(time.Nanosecond), AsOf: f.AsOf, Owner: f.Owner, ShareCursor: f.ShareCursor}
	dispAgg, _, err := s.myVisitorAggregates(ctx, scope, actor, f)
	if err != nil {
		return out, err
	}
	// 意向窗口的事件扫描与主事务解耦（分块读取各有独立预算）。
	ruleShareFilter := ruleFilter
	ruleShareFilter.Route, ruleShareFilter.Content, ruleShareFilter.ContentVersion = f.Route, f.Content, f.ContentVersion
	if f.CreatedWindow {
		ruleShareFilter.CreatedWindow = true
		ruleShareFilter.Start, ruleShareFilter.End = f.Start, f.End
	}
	ruleEvents, ruleShares, ruleWindow, ruleTruncated, err := s.myShareEventScanForWindow(ctx, scope, actor, ruleFilter, ruleShareFilter)
	if err != nil {
		return out, err
	}
	ruleAgg := foldMyVisitorAggregates(ruleEvents, ruleShares, ruleWindow, ruleFilter)
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		projectActivities, projectTruncated, err := s.myProjectCustomerActivities(ctx, r, scope, actor, f)
		if err != nil {
			return err
		}
		if f.Route == "" && f.Content == "" && f.ContentVersion == 0 {
			includeProjectCustomers(dispAgg.visitors, projectActivities)
		}
		out.ShareWindow = dispAgg.window
		out.EventsTruncated = dispAgg.eventsTruncated || ruleTruncated
		out.ProjectActivitiesTruncated = projectTruncated
		keys := make([]string, 0, len(dispAgg.visitors))
		facts := make([]factView, 0, len(dispAgg.visitors))
		for key := range dispAgg.visitors {
			keys = append(keys, key)
			facts = append(facts, factView{PageView: PageView{ID: "my-visitor-" + key}, Visitor: key})
		}
		sort.Strings(keys)
		profiles, _, err := s.queryProfiles(ctx, r, facts)
		if err != nil {
			return err
		}
		factsData, err := s.myIntentFacts(ctx, r, scope, ruleFilter, ruleAgg.visitors, f.AsOf)
		if err != nil {
			return err
		}
		items := make([]MyVisitor, 0, len(dispAgg.visitors))
		for key, a := range dispAgg.visitors {
			if f.Visitor != "" && key != f.Visitor {
				continue
			}
			visitor := profiles[key]
			visitor.Last = a.last
			visitor.Views = a.views
			visitor.Visible = a.visible
			visitor.Sessions = len(a.sessions)
			visitor.Shares = len(a.shares)
			// 访客在规则窗口内无本人链路事实时用空聚合：意向=unknown（证据不足）。
			ruleAcc := ruleAgg.visitors[key]
			if ruleAcc == nil {
				ruleAcc = &myVisitorAccumulator{sessions: map[string]bool{}, shares: map[string]bool{}, contents: map[string]bool{}, entries: map[string]*MyVisitEntry{}, entryCovered: map[string][]interval{}}
			}
			visitor.Intent = s.myIntent(effective, key, ruleAcc, factsData, f.AsOf)
			applyBSideDowngrade(profiles, key, &visitor.Intent)
			if !visitorListed(visitor, f) {
				continue
			}
			if visitor.State == "identified" {
				out.Identified++
			} else {
				out.Anonymous++
			}
			items = append(items, MyVisitor{ProjectActivityCount: len(projectActivities[key]), Visitor: visitor, First: a.first, ContentCount: len(a.contents), VideoWatch: a.watch, Progress: a.progress})
		}
		sort.Slice(items, func(i, j int) bool {
			a, b := items[i].Visitor, items[j].Visitor
			cmp := 0
			switch f.Sort {
			case "page_views":
				cmp = a.Views - b.Views
			case "shares":
				cmp = a.Shares - b.Shares
			case "visible_ms":
				if a.Visible < b.Visible {
					cmp = -1
				} else if a.Visible > b.Visible {
					cmp = 1
				}
			default:
				if a.Last.Before(b.Last) {
					cmp = -1
				} else if a.Last.After(b.Last) {
					cmp = 1
				}
			}
			if cmp == 0 {
				return a.Key < b.Key
			}
			if f.Direction == "asc" {
				return cmp < 0
			}
			return cmp > 0
		})
		start, end, cursor, first, err := paginateDetail(f, len(items), "my-visitors-v1", actorVisitorKey(actor), scope)
		if err != nil {
			return err
		}
		out.Items, out.Cursor, out.FirstCursor = items[start:end], cursor, first
		return nil
	})
	if err != nil {
		return out, err
	}
	return out, nil
}

// MyVisitorEntries returns the per-view timeline of one visitor restricted to
// the actor's own shares. 访问详情页的逐次记录数据源。
func (s *Service) MyVisitorEntries(ctx context.Context, scope Scope, actor int64, f Filter) (MyVisitorDetail, error) {
	out := MyVisitorDetail{Items: []MyVisitEntry{}}
	if err := s.authorizeMyShares(scope, actor); err != nil {
		return out, err
	}
	var err error
	f, err = s.Normalize(f)
	if err != nil {
		return out, err
	}
	if f.Visitor == "" {
		return out, fail(400, "请指定访客")
	}
	out.Snapshot = Snapshot{f.AsOf, MetricVersion}
	effective := ownerScope(scope, f.Owner)
	// 规则读取与两次事件扫描（展示窗口 + 意向窗口）都跨事务分页（自带预算），
	// 不进入主只读事务——内存实现的互斥锁不可重入。
	var rule RuleConfig
	if e := s.readTransaction(ctx, func(r Repository) error {
		var e error
		rule, _, e = activeRule(r, effective, f.AsOf)
		return e
	}); e != nil {
		return out, e
	}
	ruleFilter := Filter{Start: f.AsOf.AddDate(0, 0, -rule.WindowDays), End: f.AsOf.Add(time.Nanosecond), AsOf: f.AsOf, Owner: f.Owner, ShareCursor: f.ShareCursor}
	events, shares, window, truncated, err := s.myShareEventScan(ctx, scope, actor, f)
	if err != nil {
		return out, err
	}
	dispAgg := foldMyVisitorAggregates(events, shares, window, f)
	ruleShareFilter := ruleFilter
	ruleShareFilter.Route, ruleShareFilter.Content, ruleShareFilter.ContentVersion = f.Route, f.Content, f.ContentVersion
	if f.CreatedWindow {
		ruleShareFilter.CreatedWindow = true
		ruleShareFilter.Start, ruleShareFilter.End = f.Start, f.End
	}
	ruleEvents, ruleShares, ruleWindow, ruleTruncated, err := s.myShareEventScanForWindow(ctx, scope, actor, ruleFilter, ruleShareFilter)
	if err != nil {
		return out, err
	}
	ruleAgg := foldMyVisitorAggregates(ruleEvents, ruleShares, ruleWindow, ruleFilter)
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		projectActivities, projectTruncated, err := s.myProjectCustomerActivities(ctx, r, scope, actor, f)
		if err != nil {
			return err
		}
		if f.Route == "" && f.Content == "" && f.ContentVersion == 0 {
			includeProjectCustomers(dispAgg.visitors, projectActivities)
		}
		out.ShareWindow = dispAgg.window
		out.EventsTruncated = truncated || ruleTruncated
		out.ProjectActivities = projectActivities[f.Visitor]
		out.ProjectActivitiesTruncated = projectTruncated
		a, ok := dispAgg.visitors[f.Visitor]
		if !ok {
			return fail(404, "访客记录不可访问")
		}
		entries := make([]MyVisitEntry, 0, len(a.entries))
		for _, entry := range a.entries {
			entries = append(entries, *entry)
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].Occurred.Equal(entries[j].Occurred) {
				return entries[i].View < entries[j].View
			}
			return entries[i].Occurred.After(entries[j].Occurred)
		})
		materials, err := s.myShareMaterials(ctx, r, effective, myVisitMaterialRows(shares, events, f))
		if err != nil {
			return err
		}
		shareIndex := sharesByID(shares)
		for i := range entries {
			entry := &entries[i]
			key, ok := myEventContentKey(Event{Route: entry.Route, Content: entry.Content, Version: entry.Version, Share: entry.ShareID}, shareIndex)
			if ok {
				if material, exists := materials[key]; exists {
					entry.Title, entry.Status, entry.Cover = material.Title, material.Status, material.Cover
				}
			}
			if strings.TrimSpace(entry.Title) == "" || entry.Title == entry.Route || strings.HasPrefix(entry.Title, "pages/") {
				entry.Title = s.myRouteTitle(entry.Route)
			}
		}
		profiles, _, err := s.queryProfiles(ctx, r, []factView{{PageView: PageView{ID: "my-visitor-" + f.Visitor}, Visitor: f.Visitor}})
		if err != nil {
			return err
		}
		factsData, err := s.myIntentFacts(ctx, r, scope, ruleFilter, ruleAgg.visitors, f.AsOf)
		if err != nil {
			return err
		}
		visitor := profiles[f.Visitor]
		ruleAcc := ruleAgg.visitors[f.Visitor]
		if ruleAcc == nil {
			ruleAcc = &myVisitorAccumulator{sessions: map[string]bool{}, shares: map[string]bool{}, contents: map[string]bool{}, entries: map[string]*MyVisitEntry{}, entryCovered: map[string][]interval{}}
		}
		visitor.Last = a.last
		visitor.Views = a.views
		visitor.Visible = a.visible
		visitor.Sessions = len(a.sessions)
		visitor.Shares = len(a.shares)
		visitor.Intent = s.myIntent(effective, f.Visitor, ruleAcc, factsData, f.AsOf)
		applyBSideDowngrade(profiles, f.Visitor, &visitor.Intent)
		out.Visitor, out.Intent = visitor, visitor.Intent
		out.First, out.Last, out.Views = a.first, a.last, a.views
		out.Visible, out.Sessions, out.ShareCount = a.visible, len(a.sessions), len(a.shares)
		out.ContentCount, out.VideoWatch, out.Progress = len(a.contents), a.watch, a.progress
		start, end, cursor, first, err := paginateDetail(f, len(entries), "my-visit-entries-v1", f.Visitor, scope)
		if err != nil {
			return err
		}
		out.Items, out.Cursor, out.FirstCursor = entries[start:end], cursor, first
		return nil
	})
	if err != nil {
		return out, err
	}
	return out, nil
}

// applyBSideDowngrade mirrors the management visitor list: B 端账号只作渠道观察。
func applyBSideDowngrade(profiles map[string]Visitor, key string, intent *Intent) {
	if profile, ok := profiles[key]; ok && profile.State == "identified" && BSideIdentities[profile.IdentityType] {
		intent.Level = "low"
		intent.Exclusions = append(intent.Exclusions, "bside_identity")
		intent.Reasons = append([]string{"B端账号（" + profile.IdentityType + "）仅作渠道观察，不参与客户意向"}, intent.Reasons...)
	}
}

// MyContentStats aggregates the actor's share traffic per material:
// 素材热度榜（查看人数按访客去重；被转发=窗口内客户的分享意图事件）。
func (s *Service) MyContentStats(ctx context.Context, scope Scope, actor int64, f Filter) (List, error) {
	out := List{Items: []MyContentStat{}}
	if err := s.authorizeMyShares(scope, actor); err != nil {
		return out, err
	}
	if f.MaterialKind == "" && f.Route == projectCollectionReaderRoute {
		f.MaterialKind = "collection"
	}
	if f.MaterialKind != "" && f.MaterialKind != "content" && f.MaterialKind != "collection" {
		return out, fail(400, "素材统计分类无效")
	}
	if f.MaterialKind == "collection" && f.Content != "" && !validID(f.Content) {
		return out, fail(400, "合集标识无效")
	}
	contentSort := f.Sort
	if contentSort == "visitor_count" {
		// visitor_count is specific to this projection; keep global Filter
		// normalization unchanged for every other tracking endpoint.
		f.Sort = ""
	}
	var err error
	f, err = s.Normalize(f)
	if err != nil {
		return out, err
	}
	out.Snapshot = Snapshot{f.AsOf, MetricVersion}
	// 事件扫描跨事务分页（自带预算），不进入主只读事务——内存实现的互斥锁不可重入。
	shareFilter := f
	if f.MaterialKind != "" {
		shareFilter.Route, shareFilter.Content, shareFilter.ContentVersion = "", "", 0
	}
	events, shares, window, truncated, err := s.myShareEventScanForWindow(ctx, scope, actor, f, shareFilter)
	if err != nil {
		return out, err
	}
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		out.ShareWindow = window
		out.EventsTruncated = truncated
		byID := sharesByID(shares)
		type contentAcc struct {
			visitors       map[string]bool
			views          int
			directoryViews int
			contentViews   int
			forwards       int
			last           *time.Time
		}
		acc := map[string]*contentAcc{}
		keyForEvent := myEventContentKey
		if f.MaterialKind == "collection" {
			keyForEvent = myCollectionEventKey
			if f.Content != "" {
				versions := map[int]bool{}
				for _, share := range shares {
					if share.Version < 1 {
						continue
					}
					if !versions[share.Version] {
						versions[share.Version] = true
						out.CollectionVersions = append(out.CollectionVersions, share.Version)
					}
					if f.ContentVersion == 0 || f.ContentVersion == share.Version {
						key := projectCollectionReaderRoute + "\x00" + contentKey(share.Content, share.Version)
						acc[key] = &contentAcc{visitors: map[string]bool{}}
					}
				}
				sort.Sort(sort.Reverse(sort.IntSlice(out.CollectionVersions)))
			}
		}
		for _, item := range events {
			key, ok := keyForEvent(item.ev, byID)
			if !ok || !myMaterialKeyMatches(key, f) || (f.MaterialKind == "content" && item.ev.Route == projectCollectionReaderRoute) {
				continue
			}
			// 先校验事件类型与窗口，再创建/更新统计（窗口外转发不计入）。
			isForward := item.ev.Type == "share_intent"
			isView := item.ev.Type == "page_view"
			if !isForward && !isView {
				continue
			}
			if !within(item.ev.Occurred, f) {
				continue
			}
			stat := acc[key]
			if stat == nil {
				stat = &contentAcc{visitors: map[string]bool{}}
				acc[key] = stat
			}
			at := item.ev.Occurred
			if (isView || f.MaterialKind != "collection") && (stat.last == nil || at.After(*stat.last)) {
				stat.last = &at
			}
			if isForward {
				stat.forwards++
				continue
			}
			stat.visitors[item.visitor] = true
			stat.views++
			if f.MaterialKind == "collection" {
				if item.ev.Route == projectCollectionReaderRoute {
					stat.directoryViews++
				} else {
					stat.contentViews++
				}
			}
		}
		if len(acc) == 0 {
			return nil
		}
		materialRows := myVisitMaterialRows(shares, events, f)
		filteredRows := materialRows[:0]
		for _, row := range materialRows {
			share := row.share
			if _, selected := acc[share.Route+"\x00"+contentKey(share.Content, share.Version)]; selected {
				filteredRows = append(filteredRows, row)
			}
		}
		materials, err := s.myShareMaterials(ctx, r, ownerScope(scope, f.Owner), filteredRows)
		if err != nil {
			return err
		}
		items := make([]MyContentStat, 0, len(acc))
		for key, stat := range acc {
			item := MyContentStat{
				Visitors: len(stat.visitors), Views: stat.views, Forwards: stat.forwards, Last: stat.last,
				DirectoryViews: stat.directoryViews, ContentViews: stat.contentViews,
			}
			item.Route = key
			if idx := strings.Index(key, "\x00"); idx >= 0 {
				item.Route = key[:idx]
				ck := key[idx+1:]
				if cidx := strings.LastIndex(ck, ":"); cidx >= 0 {
					item.ContentID = ck[:cidx]
					if v, perr := strconv.Atoi(ck[cidx+1:]); perr == nil {
						item.Version = v
					}
				} else {
					item.ContentID = ck
				}
			}
			if material, ok := materials[key]; ok {
				item.Version, item.Title, item.Type, item.Status, item.Cover = material.Version, material.Title, material.Type, material.Status, material.Cover
			}
			if strings.TrimSpace(item.Title) == "" || item.Title == item.Route || strings.HasPrefix(item.Title, "pages/") {
				item.Title = s.myRouteTitle(item.Route)
			}
			if f.Search != "" && !strings.Contains(strings.ToLower(item.Title), strings.ToLower(f.Search)) {
				continue
			}
			items = append(items, item)
		}
		sort.Slice(items, func(i, j int) bool {
			if contentSort == "visitor_count" && items[i].Visitors != items[j].Visitors {
				if f.Direction == "asc" {
					return items[i].Visitors < items[j].Visitors
				}
				return items[i].Visitors > items[j].Visitors
			}
			if items[i].Views != items[j].Views {
				return items[i].Views > items[j].Views
			}
			if items[i].Visitors != items[j].Visitors {
				return items[i].Visitors > items[j].Visitors
			}
			if items[i].Route == items[j].Route && items[i].ContentID == items[j].ContentID {
				return items[i].Version < items[j].Version
			}
			return items[i].Route+items[i].ContentID < items[j].Route+items[j].ContentID
		})
		start, end, cursor, first, err := paginateDetail(f, len(items), "my-content-stats-v1", actorVisitorKey(actor), scope)
		if err != nil {
			return err
		}
		out.Items, out.Cursor, out.FirstCursor = items[start:end], cursor, first
		return nil
	})
	return out, err
}

// myRouteTitle is used only when the immutable material snapshot has no usable
// title. Route keys are implementation details and must not become UI copy.
func (s *Service) myRouteTitle(route string) string {
	if configured, ok := s.Config.Routes[route]; ok {
		title := strings.TrimSpace(configured.Title)
		if title != "" && title != route && !strings.HasPrefix(title, "pages/") {
			return title
		}
		switch configured.Type {
		case "home":
			return "首页"
		case "list", "catalog":
			return "内容列表"
		case "form":
			return "服务工具"
		case "collection":
			return "项目合集"
		case "owned-content":
			return "内容作品"
		case "landing":
			return "方案介绍"
		case "detail":
			return "内容详情"
		}
	}
	return "内容页面"
}
