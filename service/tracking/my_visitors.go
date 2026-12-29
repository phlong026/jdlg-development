package tracking

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 我的客户视图（按访客聚合的客户访问数据）。数据源与分享记录同表
// （tracking_records），差别只在透镜：从"分享日志"换成"谁最热、看了多久"。
// 范围是登录账号的内容：只要是我的内容，客户经我的分享、同事的分享、直接打开
// 进来都算；我分享出去的链接带来谁的访问也算（机构设计师分享的是机构内容）。
// 仅被我转发过的内容不属于我，只保留经我分享的那部分；全租户其余数据不出现。
//
// 意向口径：链路内自包含计算——事实只来自上述范围内的访问与业务动作，规则
// 阈值/人工修正语义与管理端一致（同一 activeRule + loadIntentOverrides），
// 但事实集合限定本人可见的 session。链路推导标签不写入管理端意向审计
// （recordIntentEvaluations 是 owner 级全量评估的回放凭证，链路推导标签写入
// 会造成两个口径互相污染）。

const (
	// myVisitorSharePage is one actorShares page while collecting the share set.
	myVisitorSharePage = 50
	// shareTokenLifetime is how long a shared card keeps attributing visits.
	shareTokenLifetime = 30 * 24 * time.Hour
	// sessionTail is how long a session may keep reporting after entry (the
	// entry expiry in service.go). A share created just before its own expiry
	// can therefore date visits up to one lifetime plus this tail.
	sessionTail = 72 * time.Hour
)

// MyVisitEntry is one counted page view of one visitor: 时间、来源、时长与
// 视频进度。它是逐次明细的最小单位（仿真稿④的时间线）。
type MyVisitEntry struct {
	openRecord        string
	owner             string
	source            VisitSource
	ProgressAvailable bool      `json:"progress_available"`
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
	ProjectViews         int `json:"project_views"`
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
	Forwarding                 *CustomerForwarding         `json:"forwarding,omitempty"`
	ProjectViews               int                         `json:"project_views"`
	ProjectActivities          []MyProjectCustomerActivity `json:"project_activities"`
	ProjectActivitiesTruncated bool                        `json:"project_activities_truncated,omitempty"`
	// EventsTruncated mirrors List.EventsTruncated: the event scan behind this
	// detail hit its cap and kept only the newest visits.
	EventsTruncated  bool `json:"events_truncated,omitempty"`
	IntentTruncated  bool `json:"intent_truncated,omitempty"`
	IntentWindowDays int  `json:"intent_window_days,omitempty"`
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
	projectViews int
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

type myShareScanEvent struct {
	source  VisitSource
	row     Record
	ev      Event
	visitor string
}

// visitFeedEventCap caps how many events one workbench scan may collect.
func (s *Service) visitFeedEventCap() int {
	if s.Config.VisitFeedEventCap > 0 {
		return s.Config.VisitFeedEventCap
	}
	return 60000
}

// contentOwners is the owner boundary for visits read by content. It can only
// narrow the permitted owners: Owners may also hold materials the actor only
// distributed, and those never widen it. Nil means Owners is the boundary.
func contentOwners(scope Scope, owner string) []string {
	permitted := permittedOwners(scope, owner)
	if scope.ContentOwners == nil {
		return permitted
	}
	out := []string{}
	for _, o := range permitted {
		if includes(scope.ContentOwners, o) {
			out = append(out, o)
		}
	}
	return out
}

// borrowedOwners are the permitted owners that are not the actor's content:
// the actor only distributed their materials. Visits there stay limited to the
// actor's own shares.
func borrowedOwners(scope Scope, owner string) []string {
	content := contentOwners(scope, owner)
	out := []string{}
	for _, o := range permittedOwners(scope, owner) {
		if !includes(content, o) {
			out = append(out, o)
		}
	}
	return out
}

// A card can predate the visit by its lifetime plus the reporting tail of
// a session that started just before expiry.
func actorShareWindow(scope Scope, actor int64, f Filter) RecordQuery {
	return RecordQuery{Owners: permittedOwners(scope, f.Owner), VisitorKeys: []string{actorVisitorKey(actor)}, ShareScope: &scope,
		ExactVisitors: true, AtFrom: f.Start.Add(-shareTokenLifetime - sessionTail), AtThrough: f.AsOf}
}

// Non-prepared cards, including console links without a session, are
// distribution records in their own right.
func myPlainSharedIDs(r Repository, scope Scope, actor int64, f Filter) ([]string, error) {
	q := actorShareWindow(scope, actor, f)
	q.ExcludePreparedShares = true
	rows, err := scopedRecords(r, "share", q)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		sh, owned, err := decodeActorShare(row, scope, actor)
		if err != nil {
			return nil, err
		}
		if owned && !sh.Revoked && !sh.Prepared {
			ids = append(ids, sh.ID)
		}
	}
	return ids, nil
}

// Only the collection version picker needs cards with a gesture but no
// opening. Limit its token lookup to this actor's reported share IDs.
func mySharedIDs(r Repository, scope Scope, actor int64, f Filter) ([]string, error) {
	out, err := myPlainSharedIDs(r, scope, actor, f)
	if err != nil {
		return nil, err
	}
	window := actorShareWindow(scope, actor, f)
	query := window
	query.Types = []string{"share_intent"}
	rows, err := scopedRecords(r, "event", query)
	if err != nil {
		return nil, err
	}
	gestures := map[string][]myShareScanEvent{}
	for _, row := range rows {
		var ev Event
		if json.Unmarshal(row.Payload, &ev) != nil {
			return nil, ErrUnavailable
		}
		if ev.Share == "" || ev.Received.After(f.AsOf) {
			continue
		}
		if len(gestures[ev.Share]) == 0 {
			window.Shares = append(window.Shares, ev.Share)
		}
		gestures[ev.Share] = append(gestures[ev.Share], myShareScanEvent{row: row, ev: ev})
	}
	if len(window.Shares) == 0 {
		return out, nil
	}
	tokens, err := scopedRecords(r, "share", window)
	if err != nil {
		return nil, err
	}
	for _, row := range tokens {
		sh, owned, err := decodeActorShare(row, scope, actor)
		if err != nil {
			return nil, err
		}
		if !owned || !sh.Prepared || sh.Revoked || sh.Origin != "miniprogram" || sh.Session == "" || row.Share == "" {
			continue
		}
		for _, g := range gestures[sh.ID] {
			if shareIntentMatches(sh, row.At, g.row, g.ev) && g.ev.Occurred.Before(sh.Expires) {
				out = append(out, sh.ID)
				break
			}
		}
	}
	return out, nil
}

// myWorkbenchEventScan gathers every customer visit the designer may see in
// [f.Start, f.End]: visits to the designer's own content however they arrived
// (own share, a colleague's share, direct), plus visits brought by the
// designer's own shares of other permitted content. The designer's own visits
// are skipped inside SQL.
func (s *Service) myWorkbenchEventScan(ctx context.Context, scope Scope, actor int64, f Filter) ([]myShareScanEvent, []Share, bool, error) {
	events, shares, omitted, err := s.scanWorkbenchEvents(ctx, scope, actor, f)
	return events, shares, !omitted.IsZero(), err
}

func eligibleWorkbenchEvent(row Record, ev Event, asOf time.Time) bool {
	return (ev.Share == "" || ev.Share == row.Share) && !ev.Received.After(asOf) && !ev.Occurred.After(asOf) && !excludedMyShareEvent(ev)
}

// Keep one extra eligible event to identify which window actually lost data.
// A full last page by itself does not prove there are more events.
func (s *Service) scanWorkbenchEvents(ctx context.Context, scope Scope, actor int64, f Filter) ([]myShareScanEvent, []Share, time.Time, error) {
	actorKey := actorVisitorKey(actor)
	eventCap, pageSize := s.visitFeedEventCap(), 5000
	if f.RecentOnly {
		eventCap = min(eventCap, 200)
	}
	scan := func(query RecordQuery) ([]myShareScanEvent, error) {
		query.AtFrom, query.AtThrough = f.Start, f.AsOf
		// Keep a bounded page even when only one extra eligible event is
		// needed. A run of excluded receipts must not cause a query per row.
		query.Descending, query.Limit, query.Types = true, min(pageSize-1, eventCap)+1, visitFeedEventTypes(f)
		query.ExcludeVisitorKeys = []string{actorKey}
		out := []myShareScanEvent{}
		cursorAt, cursorID := f.End.Add(15*time.Second), ""
		for len(out) <= eventCap {
			query.BeforeAt, query.BeforeID = cursorAt, cursorID
			var page []Record
			if e := s.readTransaction(ctx, func(r Repository) error {
				var err error
				page, err = pageRecords(r, "event", query)
				return err
			}); e != nil {
				return nil, e
			}
			if len(page) == 0 {
				break
			}
			// Each scan event is large. Grow by whole batches, bounded by
			// actual results and the remaining budget, instead of copying it on
			// each small capacity increase.
			if need := len(out) + len(page); need > cap(out) {
				next := make([]myShareScanEvent, len(out), min(eventCap+1, max(need, 4*cap(out))))
				copy(next, out)
				out = next
			}
			for _, row := range page {
				var ev Event
				if json.Unmarshal(row.Payload, &ev) != nil {
					return nil, ErrUnavailable
				}
				// Share 列是入场分享，payload 是访客转发时产生的新分享：转发不是一次对我的访问。
				if !eligibleWorkbenchEvent(row, ev, f.AsOf) {
					continue
				}
				// The validated event already contains the fields used by reductions.
				row.Payload = nil
				out = append(out, myShareScanEvent{row: row, ev: ev})
				if len(out) > eventCap {
					return out, nil
				}
			}
			if len(page) < query.Limit {
				break
			}
			oldest := page[len(page)-1]
			cursorAt, cursorID = oldest.At, oldest.ID
		}
		return out, nil
	}
	prongs, prepared, sent, err := s.workbenchEventQueries(ctx, scope, actor, f)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	accepted := []myShareScanEvent{}
	seen := map[string]bool{}
	var omitted time.Time
	for _, query := range prongs {
		rows, e := scan(query)
		if e != nil {
			return nil, nil, time.Time{}, e
		}
		if len(prongs) == 1 {
			accepted = rows
			break
		}
		// 同一条访问可以同时经内容和分享两路读到：按记录 ID 去重。
		for _, item := range rows {
			if !seen[item.row.ID] {
				seen[item.row.ID] = true
				accepted = append(accepted, item)
			}
		}
	}
	if len(accepted) > eventCap {
		// 两路各保留各自最新的一段；合并后仍按时间取最新，截断只丢最旧的访问。
		sort.SliceStable(accepted, func(i, j int) bool {
			if !accepted[i].row.At.Equal(accepted[j].row.At) {
				return accepted[i].row.At.After(accepted[j].row.At)
			}
			return accepted[i].row.ID > accepted[j].row.ID
		})
		omitted = accepted[eventCap].row.At
		accepted = accepted[:eventCap]
	}
	events, shares, err := s.resolveWorkbenchEvents(ctx, scope, actor, f, prepared, sent, accepted)
	return events, shares, omitted, err
}

// A workbench read always starts with the same owner and distribution grants.
// Page reads can reuse the grants while advancing across hidden rows.
func (s *Service) workbenchEventQueries(ctx context.Context, scope Scope, actor int64, f Filter) ([]RecordQuery, map[string]actorShareRow, []string, error) {
	var shared, sent []string
	prepared := map[string]actorShareRow{}
	borrowed := borrowedOwners(scope, f.Owner)
	// Own content uses event time directly. Only collection version pickers
	// need tokens that have no visit at all.
	if len(borrowed) > 0 || f.MaterialKind == "collection" {
		if e := s.readQueryTransaction(ctx, func(r Repository) error {
			var err error
			shareScope := scope
			shareScope.Owners = borrowed
			if f.MaterialKind == "collection" {
				sent, err = mySharedIDs(r, scope, actor, f)
				shared = sent
			} else {
				shared, err = myPlainSharedIDs(r, shareScope, actor, f)
			}
			if err != nil || len(borrowed) == 0 {
				return err
			}
			query := actorShareWindow(shareScope, actor, f)
			query.PreparedWithViewSince = f.Start
			rows, err := scopedRecords(r, "share", query)
			if err != nil {
				return err
			}
			known := map[string]bool{}
			for _, id := range shared {
				known[id] = true
			}
			for _, row := range rows {
				sh, owned, e := decodeActorShare(row, scope, actor)
				if e != nil {
					return e
				}
				if !owned || !sh.Prepared || sh.Revoked || sh.Origin != "miniprogram" {
					continue
				}
				prepared[sh.ID] = actorShareRow{share: sh, at: row.At}
				if !known[sh.ID] {
					shared = append(shared, sh.ID)
				}
			}
			return nil
		}); e != nil {
			return nil, nil, nil, e
		}
	}
	prongs := []RecordQuery{{Owners: contentOwners(scope, f.Owner)}}
	// 我自己的内容已由内容这一路按时间全量读到；按分享取数只需查我仅转发过的
	// 归属，否则独立设计师的同一批事件要读两遍。
	if len(shared) > 0 && len(borrowed) > 0 {
		prongs = append(prongs, RecordQuery{Owners: borrowed, Shares: shared})
	}
	return prongs, prepared, sent, nil
}

// Check the signed share, identity at the requested snapshot and current
// tombstones before either a full reduction or a single page can expose a row.
func (s *Service) resolveWorkbenchEvents(ctx context.Context, scope Scope, actor int64, f Filter, prepared map[string]actorShareRow, sent []string, accepted []myShareScanEvent) ([]myShareScanEvent, []Share, error) {
	actorKey := actorVisitorKey(actor)
	if len(prepared) > 0 {
		var err error
		accepted, err = s.verifyPreparedViews(ctx, borrowedOwners(scope, f.Owner), f, prepared, accepted)
		if err != nil {
			return nil, nil, err
		}
	}
	sessions := make([]string, 0, len(accepted))
	sessionSeen := map[string]bool{}
	for i := range accepted {
		id := accepted[i].row.Session
		if !sessionSeen[id] {
			sessions = append(sessions, id)
			sessionSeen[id] = true
		}
	}
	// Share a snapshot with the deletion lookup only when the session reads
	// consumed zero rows/bytes. Otherwise keep independent per-batch budgets.
	meta := sessionMeta{identity: map[string]Record{}, deleted: map[string]bool{}}
	deleted := map[string]bool{}
	visitorKeys := func() []string {
		keys := make([]string, 0, min(len(accepted), len(sessionSeen)))
		seen := map[string]bool{}
		for i := range accepted {
			key := resolvedMyShareVisitor(meta, accepted[i].row, f.AsOf)
			accepted[i].visitor = key
			if !seen[key] {
				keys = append(keys, key)
				seen[key] = true
			}
		}
		return keys
	}
	readDeleted := func(r Repository, keys []string) error {
		rows, err := scopedRecords(r, "deletion", RecordQuery{IDs: keys})
		if err != nil {
			return err
		}
		for _, row := range rows {
			deleted[row.ID] = true
		}
		return nil
	}
	var keys []string
	for len(sessions) > 0 {
		n := min(len(sessions), sessionMetaChunk*4)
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
			if len(sessions) == 0 && len(part.identity) == 0 && len(part.deleted) == 0 {
				keys = visitorKeys()
				if len(keys) <= sessionMetaChunk {
					err := readDeleted(r, keys)
					keys = keys[:0]
					return err
				}
			}
			return nil
		}); e != nil {
			return nil, nil, e
		}
	}
	if keys == nil {
		keys = visitorKeys()
	}
	for len(keys) > 0 {
		n := min(len(keys), sessionMetaChunk)
		if e := s.readTransaction(ctx, func(r Repository) error { return readDeleted(r, keys[:n]) }); e != nil {
			return nil, nil, e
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
	less := func(i, j int) bool {
		if !kept[i].ev.Occurred.Equal(kept[j].ev.Occurred) {
			return kept[i].ev.Occurred.Before(kept[j].ev.Occurred)
		}
		if (kept[i].ev.Type == "page_view") != (kept[j].ev.Type == "page_view") {
			return kept[i].ev.Type == "page_view"
		}
		return kept[i].row.ID < kept[j].row.ID
	}
	// The normal scan is newest first. Only reverse a strictly descending
	// sequence. Ties, delayed events and merged sources retain stable sorting.
	descending := true
	for i := 1; i < len(kept); i++ {
		if !less(i, i-1) {
			descending = false
			break
		}
	}
	if descending {
		slices.Reverse(kept)
	} else {
		sort.SliceStable(kept, less)
	}
	// 入场分享决定访问来源与合集版本。我真正发出去的分享也要带回：分享过但
	// 还没人看的版本仍要出现在版本选择里。
	ids := []string{}
	unique := map[string]bool{}
	if f.MaterialKind == "collection" {
		for _, id := range sent {
			ids = append(ids, id)
			unique[id] = true
		}
	}
	for _, item := range kept {
		id := item.row.Share
		if id != "" && !unique[id] {
			ids = append(ids, id)
			unique[id] = true
		}
	}
	shares, err := s.mySharesByIDs(ctx, scope, actor, f, ids)
	if err != nil {
		return nil, nil, err
	}
	// Resolve the channel once for all views, including the customer list and drill-down.
	resolved := make(map[string]entryShare, len(shares))
	legacy := []*visitGroup{}
	for _, sh := range shares {
		if !validShareChannel(sh.Channel) && sh.Session != "" {
			legacy = append(legacy, &visitGroup{share: sh.ID})
			continue
		}
		resolved[sh.ID] = entryShare{share: sh, channel: sh.Channel}
	}
	if len(legacy) > 0 {
		if err := s.readQueryTransaction(ctx, func(r Repository) error {
			older, e := s.entryShares(r, scope, f, legacy)
			if e != nil {
				return e
			}
			for id, v := range older {
				resolved[id] = v
			}
			return nil
		}); err != nil {
			return nil, nil, err
		}
	}
	for i := range kept {
		ev := kept[i].ev
		if ev.Type == "page_view" {
			kept[i].source = sourceOf(ev.Share, resolved, ev.Attribution)
		}
	}
	return kept, shares, nil
}

// A delayed share gesture may establish a send, but must never broaden the
// set of visitors a distributor can see. Verify the same evidence either way.
func (s *Service) verifyPreparedViews(ctx context.Context, borrowed []string, f Filter, prepared map[string]actorShareRow, accepted []myShareScanEvent) ([]myShareScanEvent, error) {
	type viewKey struct{ owner, share, session, view, visitor string }
	key := func(i myShareScanEvent) viewKey {
		return viewKey{i.row.Owner, i.row.Share, i.row.Session, i.ev.View, i.row.Visitor}
	}
	valid := map[viewKey]bool{}
	children := map[string][]myShareScanEvent{}
	for _, item := range accepted {
		ev := item.ev
		token, ok := prepared[item.row.Share]
		sh := token.share
		if !ok || sh.Owner != item.row.Owner || ev.Share != sh.ID || ev.Type != "page_view" || ev.View == "" || ev.Session == "" || ev.Session != item.row.Session ||
			sh.Session == "" || sh.Session == ev.Session || item.row.Visitor == "" || ev.Received.Before(token.at) ||
			(ev.Attribution != "share" && ev.Attribution != "") || ev.Occurred.Before(token.at) || !ev.Occurred.Before(sh.Expires) {
			continue
		}
		if sh.Route == ev.Route && sh.Content == ev.Content && sh.Version == ev.Version {
			valid[key(item)] = true
		}
		// A collection's child route has a different content ID. The
		// server's original entry must pin this exact collection version.
		if ev.Attribution == "share" && sh.Route == projectCollectionReaderRoute && ev.Route == publishedReaderRoute {
			if ev.CollectionID == "" && ev.CollectionVersion == 0 {
				// Older events can only be verified while the original
				// collection entry is still available in this session.
				children[ev.Session] = append(children[ev.Session], item)
			} else if ev.CollectionID == sh.Content && ev.CollectionVersion == sh.Version {
				valid[key(item)] = true
			}
		}
	}
	if len(children) > 0 {
		sessions := make([]string, 0, len(children))
		for session := range children {
			sessions = append(sessions, session)
		}
		for len(sessions) > 0 {
			n := min(len(sessions), sessionMetaChunk)
			if err := s.readTransaction(ctx, func(r Repository) error {
				rows, err := scopedRecords(r, "session", RecordQuery{IDs: sessions[:n], Owners: borrowed, AtThrough: f.AsOf})
				if err != nil {
					return err
				}
				for _, row := range rows {
					var entry Entry
					if json.Unmarshal(row.Payload, &entry) != nil {
						return ErrUnavailable
					}
					sh := prepared[entry.Share].share
					if entry.Session != row.ID || entry.Owner != sh.Owner || entry.CollectionID != sh.Content || entry.CollectionVersion != sh.Version || entry.Attribution != "share" || entry.Self || entry.Preview {
						continue
					}
					for _, item := range children[row.ID] {
						if item.ev.Share == entry.Share && item.row.Owner == entry.Owner && item.ev.Route == entry.Route &&
							item.ev.Content == entry.Content && item.ev.Version == entry.Version && item.row.Visitor == entry.Visitor {
							valid[key(item)] = true
						}
					}
				}
				return nil
			}); err != nil {
				return nil, err
			}
			sessions = sessions[n:]
		}
	}
	keep := accepted[:0]
	for _, item := range accepted {
		if _, ok := prepared[item.row.Share]; !ok || valid[key(item)] {
			keep = append(keep, item)
		}
	}
	return keep, nil
}

// mySharesByIDs loads authorized share rows by ID.
func (s *Service) mySharesByIDs(ctx context.Context, scope Scope, actor int64, f Filter, ids []string) ([]Share, error) {
	out := make([]Share, 0, min(len(ids), sessionMetaChunk))
	for len(ids) > 0 {
		n := min(len(ids), sessionMetaChunk)
		chunk := ids[:n]
		ids = ids[n:]
		if e := s.readTransaction(ctx, func(r Repository) error {
			rows, err := scopedRecords(r, "share", RecordQuery{Owners: permittedOwners(scope, f.Owner), Shares: chunk, AtThrough: f.AsOf})
			if err != nil {
				return err
			}
			for _, row := range rows {
				share, _, err := decodeActorShare(row, scope, actor)
				if err != nil {
					return err
				}
				out = append(out, share)
			}
			return nil
		}); e != nil {
			return nil, e
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// visitFeedEventTypes narrows material-view scans to the two event types that
// count toward material statistics.
func visitFeedEventTypes(f Filter) []string {
	if f.ReadSummary || f.ReadPage {
		return []string{"page_view"}
	}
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
		if !ok {
			return directCollectionKey(ev)
		}
		if share.Content != "" {
			return projectCollectionReaderRoute + "\x00" + contentKey(share.Content, share.Version), true
		}
		return "", false
	}
	if ev.Content == "" {
		return "", false
	}
	return ev.Route + "\x00" + contentKey(ev.Content, ev.Version), true
}

// directCollectionKey recognizes a collection directory opened without a share:
// the event itself carries the collection and its version. A work inside the
// collection only carries the work, so it cannot be resolved this way.
func directCollectionKey(ev Event) (string, bool) {
	if ev.Share != "" || ev.Route != projectCollectionReaderRoute || ev.Content == "" || ev.Version < 1 {
		return "", false
	}
	return projectCollectionReaderRoute + "\x00" + contentKey(ev.Content, ev.Version), true
}

// Entry validation stamps the share after checking the collection version and
// child membership; the event itself carries the work's version.
func myCollectionEventKey(ev Event, sharesByID map[string]Share) (string, bool) {
	share, ok := sharesByID[ev.Share]
	if !ok {
		return directCollectionKey(ev)
	}
	if share.Route != projectCollectionReaderRoute || share.Content == "" || share.Version < 1 {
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
	if ev.Duration <= 0 || ev.Unique <= 0 {
		return 0
	}
	pct := int(ev.Unique * 100 / ev.Duration)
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

// foldMyVisitorAggregates folds the scanned events into per-visitor and per-view
// accumulators. within() 门禁在任何状态写入之前：窗口外 page_view 不建条目、
// 不计 session/素材/分享，heartbeats 只属于窗口内已建立的访问。
// It lets callers reuse one authorized event scan for multiple time windows and
// performs no repository reads.
func foldMyVisitorAggregates(events []myShareScanEvent, shares []Share, f Filter) myVisitorAggregates {
	out := myVisitorAggregates{visitors: map[string]*myVisitorAccumulator{}}
	byID := sharesByID(shares)
	viewVisitor := map[string]string{}
	for _, item := range events {
		visitor := item.visitor
		ev := item.ev
		if ev.Type == "page_view" {
			if !within(ev.Occurred, f) || !myEventMatchesMaterial(ev, byID, f) || !visitSourceMatches(item.source, f.Channel) || viewVisitor[ev.View] != "" {
				continue
			}
			a := out.visitors[visitor]
			if a == nil {
				a = &myVisitorAccumulator{sessions: map[string]bool{}, shares: map[string]bool{}, contents: map[string]bool{}, entries: map[string]*MyVisitEntry{}, entryCovered: map[string][]interval{}}
				out.visitors[visitor] = a
			}
			viewVisitor[ev.View] = visitor
			// 直接打开没有入场分享，不能被计成一次分享。
			if ev.Share != "" {
				a.shares[ev.Share] = true
			}
			a.sessions[item.row.Session] = true
			if key, ok := myEventContentKey(ev, byID); ok {
				a.contents[key] = true
			}
			entry := a.entry(ev.View)
			entry.openRecord = item.row.ID
			entry.Session = item.row.Session
			entry.Route = ev.Route
			entry.Content = ev.Content
			entry.Version = ev.Version
			entry.ShareID = ev.Share
			entry.source = item.source
			entry.owner = item.row.Owner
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
		if item.visitor != visitor || ev.Session != entry.Session || item.row.Owner != entry.owner {
			continue
		}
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
			if ev.GalleryTotal <= 0 || ev.Media == "" || !within(ev.Occurred, f) || ev.Content != entry.Content || ev.Version != entry.Version || ev.Share != entry.ShareID {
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
			if ev.Share != entry.ShareID || ev.Content != entry.Content || ev.Version != entry.Version {
				continue
			}
			target.watch += ev.Watch
			entry.VideoWatch += ev.Watch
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

		}
	}
	for _, a := range out.visitors {
		for _, entry := range a.entries {
			if entry.coverageAvailable {
				entry.ProgressAvailable = true
				entry.Progress = entry.coverageProgress
				a.progress = max(a.progress, entry.Progress)
			}
		}
	}
	return out
}

// myVisitorAggregates 是一次窗口聚合的结果：按访客的累计器 + 本次涉及的分享。
type myVisitorAggregates struct {
	visitors map[string]*myVisitorAccumulator
	shares   []Share
}

// myIntentFacts 是链路内意向计算的输入。规则按 f.Owner 收敛后的归属解析；
// 业务动作事实按规则窗口收集且 session 必须属于本人链路聚合结果。
type myIntentFacts struct {
	incomplete bool
	rule       RuleConfig
	mixedRules bool
	business   map[string][]Record
	overrides  map[string]Record
}

func (s *Service) myIntentFacts(ctx context.Context, r Repository, scope Scope, reads myVisitReads) (myIntentFacts, error) {
	f, ruleAgg, now := reads.ruleFilter, reads.rules.visitors, reads.ruleFilter.AsOf
	out := myIntentFacts{business: map[string][]Record{}, overrides: map[string]Record{}}
	effective := ownerScope(scope, f.Owner)
	rule := reads.rule
	out.rule, out.mixedRules, out.incomplete = rule, reads.mixed, reads.intentTruncated
	if reads.mixed || !s.Config.IntentEnabled || len(ruleAgg) == 0 {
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
	if facts.incomplete {
		in.Reasons = []string{"意向依据不全，暂不判断"}
		return in
	}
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

// MyVisitors lists the customers of the actor's content aggregated per person.
// 意向按规则窗口独立聚合（ruleFilter），榜单统计按展示窗口（f）——两窗口解耦。
func (s *Service) MyVisitors(ctx context.Context, scope Scope, actor int64, f Filter) (List, error) {
	out := List{Items: []MyVisitor{}}
	if err := s.authorizeMyShares(scope, actor); err != nil {
		return out, err
	}
	var err error
	f.RecentOnly = false
	f, err = s.normalizeMyVisitFilter(f)
	if err != nil {
		return out, err
	}
	out.Snapshot = Snapshot{f.AsOf, MetricVersion}
	effective := ownerScope(scope, f.Owner)
	reads, err := s.readMyVisits(ctx, scope, actor, f)
	if err != nil {
		return out, err
	}
	out.EventsTruncated, out.IntentTruncated, out.IntentWindowDays = reads.truncated, reads.intentTruncated, reads.rule.WindowDays
	events, shares, dispAgg, ruleAgg := reads.events, reads.shares, reads.display, reads.rules
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		projectActivities, projectTruncated, err := s.projectReadActivities(ctx, r, scope, actor, f, false)
		if err != nil {
			return err
		}
		if f.Route == "" && f.Content == "" && f.ContentVersion == 0 {
			includeProjectCustomers(dispAgg.visitors, projectActivities)
		}
		out.ProjectActivitiesTruncated = projectTruncated
		facts := make([]factView, 0, len(dispAgg.visitors))
		for key := range dispAgg.visitors {
			facts = append(facts, factView{Visitor: key})
		}
		profiles, _, err := s.queryProfiles(ctx, r, facts)
		if err != nil {
			return err
		}
		factsData, err := s.myIntentFacts(ctx, r, scope, reads)
		if err != nil {
			return err
		}
		items := make([]MyVisitor, 0, len(dispAgg.visitors))
		visible := map[string]string{}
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
			if a.views == 0 && a.projectViews > 0 && visitor.State == "identified" {
				out.ProjectOnlyCount++
			}
			visible[key] = visitor.Nickname
			out.ViewCount += a.views + a.projectViews
			items = append(items, MyVisitor{ProjectViews: a.projectViews, ProjectActivityCount: len(projectActivities[key]), Visitor: visitor, First: a.first, ContentCount: len(a.contents), VideoWatch: a.watch, Progress: a.progress})
		}
		if businessDay(s.Now()).Equal(businessDay(f.AsOf)) {
			out.dailyForwarding(scope, f, events, sharesByID(shares), dispAgg, visible)
		}
		sort.Slice(items, func(i, j int) bool {
			a, b := items[i].Visitor, items[j].Visitor
			cmp := 0
			switch f.Sort {
			case "page_views":
				cmp = (a.Views + items[i].ProjectViews) - (b.Views + items[j].ProjectViews)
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

// MyVisitorEntries returns the per-view timeline of one customer of the actor's
// content. 访问详情页的逐次记录数据源。
func (s *Service) MyVisitorEntries(ctx context.Context, scope Scope, actor int64, f Filter) (MyVisitorDetail, error) {
	out := MyVisitorDetail{Items: []MyVisitEntry{}}
	if err := s.authorizeMyShares(scope, actor); err != nil {
		return out, err
	}
	var err error
	f.RecentOnly = false
	f, err = s.normalizeMyVisitFilter(f)
	if err != nil {
		return out, err
	}
	if f.Visitor == "" {
		return out, fail(400, "请指定访客")
	}
	out.Snapshot = Snapshot{f.AsOf, MetricVersion}
	effective := ownerScope(scope, f.Owner)
	reads, err := s.readMyVisits(ctx, scope, actor, f)
	if err != nil {
		return out, err
	}
	out.EventsTruncated, out.IntentTruncated, out.IntentWindowDays = reads.truncated, reads.intentTruncated, reads.rule.WindowDays
	events, shares, dispAgg, ruleAgg := reads.events, reads.shares, reads.display, reads.rules
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		projectActivities, projectTruncated, err := s.projectReadActivities(ctx, r, scope, actor, f, true)
		if err != nil {
			return err
		}
		if f.Route == "" && f.Content == "" && f.ContentVersion == 0 {
			includeProjectCustomers(dispAgg.visitors, projectActivities)
		}
		out.ProjectActivities = projectActivities[f.Visitor]
		out.ProjectActivitiesTruncated = projectTruncated
		a, ok := dispAgg.visitors[f.Visitor]
		if !ok {
			if out.EventsTruncated || projectTruncated {
				return fail(422, "当前仅加载了部分记录，请缩短日期范围后重试")
			}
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
		start, end, cursor, first, err := paginateDetail(f, len(entries), "my-visit-entries-v1", f.Visitor, scope)
		if err != nil {
			return err
		}
		page := entries[start:end]
		shareIndex := sharesByID(shares)
		out.Forwarding, err = customerForwarding(r, scope, f, a, events, shareIndex, out.EventsTruncated)
		if err != nil {
			return err
		}
		targets := make([]Share, 0, len(page))
		if out.Forwarding != nil {
			for _, c := range out.Forwarding.Recent {
				targets = append(targets, c.card)
			}
		}
		for i := range page {
			targets = visitMaterialTargets(targets, &page[i], shareIndex)
		}
		materials, err := s.myShareMaterials(ctx, r, effective, myVisitMaterialRows(targets, nil, Filter{}))
		if err != nil {
			return err
		}
		if out.Forwarding != nil {
			for i := range out.Forwarding.Recent {
				c := &out.Forwarding.Recent[i]
				sh := c.card
				c.Title = materials[sh.Route+"\x00"+contentKey(sh.Content, sh.Version)].Title
				if strings.TrimSpace(c.Title) == "" {
					c.Title = s.myRouteTitle(sh.Route)
				}
			}
		}
		for i := range page {
			entry := &page[i]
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
		factsData, err := s.myIntentFacts(ctx, r, scope, reads)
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
		out.ProjectViews = a.projectViews
		out.Visitor, out.Intent = visitor, visitor.Intent
		out.First, out.Last, out.Views = a.first, a.last, a.views
		out.Visible, out.Sessions, out.ShareCount = a.visible, len(a.sessions), len(a.shares)
		out.ContentCount, out.VideoWatch, out.Progress = len(a.contents), a.watch, a.progress
		out.Items, out.Cursor, out.FirstCursor = page, cursor, first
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

// MyContentStats aggregates every visit to the actor's content per material:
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
	events, shares, truncated, err := s.myWorkbenchEventScan(ctx, scope, actor, f)
	if err != nil {
		return out, err
	}
	out.EventsTruncated = truncated
	err = s.readQueryTransaction(ctx, func(r Repository) error {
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
					// 入场分享也含其它素材：版本选择只收这个合集的分享。
					if share.Route != projectCollectionReaderRoute || share.Content != f.Content || share.Version < 1 {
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
		seenViews := map[string]bool{}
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
			if isView {
				if seenViews[item.ev.View] || !visitSourceMatches(item.source, f.Channel) {
					continue
				}
				seenViews[item.ev.View] = true
			} else if f.Channel != "" && f.Channel != "all" {
				// A forward alone has no reader entry channel.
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
