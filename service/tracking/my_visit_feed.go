package tracking

import (
	"context"
	"sort"
	"strings"
)

// MyVisitFeedItem is one real public page view or named private project view
// visible to the current designer. Heartbeats never create another card.
type MyVisitFeedItem struct {
	MyVisitEntry
	Visitor Visitor     `json:"visitor"`
	Type    string      `json:"type,omitempty"`
	Source  VisitSource `json:"source"`
	// False alone proves no relationship. Only a verified same organization
	// permits the colleague label. No issuer ID or profile is exposed here.
	ShareRelation    string `json:"share_relation,omitempty"`
	SharedByMe       bool   `json:"shared_by_me"`
	ContentPageViews int    `json:"content_page_views"`

	ViewSource  string `json:"view_source,omitempty"`
	Kind        string `json:"kind,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	VersionID   string `json:"version_id,omitempty"`
	Revision    int    `json:"revision,omitempty"`
}

func myVisitFeedContentKey(entry *MyVisitEntry, shares map[string]Share) string {
	if key, ok := myEventContentKey(Event{Route: entry.Route, Content: entry.Content, Version: entry.Version, Share: entry.ShareID}, shares); ok {
		return key
	}
	return entry.Route + "\x00" + contentKey(entry.Content, entry.Version)
}

// coveringFilter spans two time windows so one scan can serve both.
func coveringFilter(a, b Filter) Filter {
	if b.Start.Before(a.Start) {
		a.Start = b.Start
	}
	if b.End.After(a.End) {
		a.End = b.End
	}
	return a
}

// myVisitMaterialRows also loads templates opened after a visitor followed a share.
func myVisitMaterialRows(shares []Share, events []myShareScanEvent, f Filter) []actorShareRow {
	rows := make([]actorShareRow, 0, len(shares))
	seen := map[struct {
		owner, route, content string
		version               int
	}]bool{}
	add := func(share Share) {
		key := struct {
			owner, route, content string
			version               int
		}{share.Owner, share.Route, share.Content, share.Version}
		if seen[key] {
			return
		}
		seen[key] = true
		rows = append(rows, actorShareRow{share: share})
	}
	for _, share := range shares {
		add(share)
	}
	for _, item := range events {
		ev := item.ev
		if ev.Route != templateTrackingRoute || ev.Type != "page_view" ||
			!within(ev.Occurred, f) || f.Visitor != "" && item.visitor != f.Visitor {
			continue
		}
		add(Share{Route: ev.Route, Content: ev.Content, Version: ev.Version, Owner: item.row.Owner})
	}
	return rows
}

// MyVisitFeed returns the "客户查看" stream. It deliberately starts from the
// same scan as MyVisitors so the content boundary, identity resolution and
// deletion tombstones stay identical to the customer list.
func (s *Service) MyVisitFeed(ctx context.Context, scope Scope, actor int64, f Filter) (List, error) {
	out := List{Items: []MyVisitFeedItem{}}
	if err := s.authorizeMyShares(scope, actor); err != nil {
		return out, err
	}
	var err error
	f, err = s.Normalize(f)
	if err != nil {
		return out, err
	}
	// This endpoint's time window always applies to visits, never share creation.
	f.CreatedWindow = false
	if f.Channel != "" && f.Channel != "all" && !visitChannels[f.Channel] {
		return out, fail(400, "访问来源筛选无效")
	}
	out.Snapshot = Snapshot{AsOf: f.AsOf, Metric: MetricVersion}
	effective := ownerScope(scope, f.Owner)
	// 规则先行（有界单读），扫描窗口由它放大；事件扫描跨事务分页（自带预算），
	// 不进入下面的主只读事务——内存实现的互斥锁不可重入。
	var rule RuleConfig
	if e := s.readTransaction(ctx, func(r Repository) error {
		var e error
		rule, _, e = activeRule(r, effective, f.AsOf)
		return e
	}); e != nil {
		return out, e
	}
	ruleFilter := Filter{Start: f.AsOf.AddDate(0, 0, -rule.WindowDays), End: f.AsOf.Add(1), AsOf: f.AsOf, Owner: f.Owner}
	events, shares, feedTruncated, err := s.myWorkbenchEventScan(ctx, scope, actor, coveringFilter(f, ruleFilter))
	if err != nil {
		return out, err
	}
	out.EventsTruncated = feedTruncated
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		display := foldMyVisitorAggregates(events, shares, f)
		rules := foldMyVisitorAggregates(events, shares, ruleFilter)
		projectActivities, truncated, err := s.projectReadActivities(ctx, r, scope, actor, f, false)
		if err != nil {
			return err
		}
		out.ProjectActivitiesTruncated = truncated
		facts := make([]factView, 0, len(display.visitors)+len(projectActivities))
		for key := range display.visitors {
			facts = append(facts, factView{PageView: PageView{ID: "my-visit-feed-" + key}, Visitor: key})
		}
		for key := range projectActivities {
			if display.visitors[key] == nil {
				facts = append(facts, factView{PageView: PageView{ID: "my-visit-feed-project-" + key}, Visitor: key})
			}
		}
		profiles, revision, err := s.queryProfiles(ctx, r, facts)
		if err != nil {
			return err
		}
		out.ProfileRevision = revision
		intentFacts, err := s.myIntentFacts(ctx, r, scope, ruleFilter, rules.visitors, f.AsOf)
		if err != nil {
			return err
		}
		shareIndex := sharesByID(shares)
		counts := map[string]int{}
		for visitor, aggregate := range display.visitors {
			for _, entry := range aggregate.entries {
				counts[visitor+"\x00"+myVisitFeedContentKey(entry, shareIndex)]++
			}
		}
		items := make([]MyVisitFeedItem, 0)
		visitorFor := func(key string) Visitor {
			visitor := profiles[key]
			if aggregate := display.visitors[key]; aggregate != nil {
				visitor.Last, visitor.Views, visitor.Visible = aggregate.last, aggregate.views, aggregate.visible
				visitor.Sessions, visitor.Shares = len(aggregate.sessions), len(aggregate.shares)
			}
			ruleAggregate := rules.visitors[key]
			if ruleAggregate == nil {
				ruleAggregate = emptyMyCustomerAccumulator()
			}
			visitor.Intent = s.myIntent(effective, key, ruleAggregate, intentFacts, f.AsOf)
			applyBSideDowngrade(profiles, key, &visitor.Intent)
			return visitor
		}
		for key, aggregate := range display.visitors {
			if f.Visitor != "" && key != f.Visitor {
				continue
			}
			visitor := visitorFor(key)
			if !visitorListed(visitor, f) {
				continue
			}
			for _, raw := range aggregate.entries {
				entry := *raw
				item := MyVisitFeedItem{MyVisitEntry: entry, Visitor: visitor, Source: entry.source}
				if item.Source.Kind == "share" {
					sharer := shareIndex[entry.ShareID].Sharer
					switch {
					case sharer == "":
						item.Source.Reason = "share_unresolved"
					case sharer == actorVisitorKey(actor):
						item.SharedByMe = true
						item.ShareRelation = "self"
					default:
						item.ShareRelation = "other"
					}
				}
				item.ContentPageViews = counts[key+"\x00"+myVisitFeedContentKey(raw, shareIndex)]
				items = append(items, item)
			}
		}
		for key, activities := range projectActivities {
			visitor := visitorFor(key)
			if !visitorListed(visitor, f) {
				continue
			}
			for _, activity := range activities {
				items = append(items, MyVisitFeedItem{
					MyVisitEntry: MyVisitEntry{View: activity.ID, Occurred: activity.At, Title: activity.Title},
					Visitor:      visitor,
					Kind:         activity.Kind,
					ViewSource:   activity.Source,
					ProjectID:    activity.ProjectID,
					ProjectName:  activity.ProjectName,
					VersionID:    activity.VersionID,
					Revision:     activity.Revision,
				})
			}
		}
		sort.Slice(items, func(i, j int) bool {
			if !items[i].Occurred.Equal(items[j].Occurred) {
				return items[i].Occurred.After(items[j].Occurred)
			}
			return items[i].View < items[j].View
		})
		start, end, cursor, first, err := paginateDetail(f, len(items), "my-visit-feed-v1", actorVisitorKey(actor), scope)
		if err != nil {
			return err
		}
		// Count people across the filtered snapshot before pagination. A
		// public and a project view by the same account still count once.
		visible := map[string]string{}
		for i := range items {
			v := items[i].Visitor
			if _, exists := visible[v.Key]; !exists {
				visible[v.Key] = v.Nickname
				if v.State == "identified" {
					out.Identified++
					if display.visitors[v.Key] == nil {
						out.ProjectOnlyCount++
					}
				} else {
					out.Anonymous++
				}
			}
		}
		if businessDay(s.Now()).Equal(businessDay(f.AsOf)) {
			out.dailyForwarding(scope, f, events, shareIndex, display, visible)
		}
		out.ViewCount = len(items)
		page := items[start:end]
		if err := s.enrichVisitPage(ctx, r, effective, actor, page, shareIndex); err != nil {
			return err
		}
		out.Items, out.Cursor, out.FirstCursor = page, cursor, first
		return nil
	})
	if err != nil {
		return out, err
	}
	return out, nil
}

func visitMaterialTargets(targets []Share, entry *MyVisitEntry, index map[string]Share) []Share {
	if sh, ok := index[entry.ShareID]; ok {
		targets = append(targets, sh)
	}
	if entry.Content != "" && (entry.Route == templateTrackingRoute || entry.Route == publishedReaderRoute) {
		targets = append(targets, Share{Route: entry.Route, Content: entry.Content, Version: entry.Version, Owner: entry.owner})
	}
	return targets
}

// Hydrate only the requested page. Filters, ordering and counts never depend
// on the title/cover, so unrelated versions do not need a database lookup.
func (s *Service) enrichVisitPage(ctx context.Context, r Repository, scope Scope, actor int64, page []MyVisitFeedItem, index map[string]Share) error {
	targets := make([]Share, 0, len(page))
	issuers := map[int64]bool{}
	ids := []int64{}
	for i := range page {
		it := &page[i]
		if it.ProjectID != "" {
			continue
		}
		targets = visitMaterialTargets(targets, &it.MyVisitEntry, index)
		if id, ok := visitorAccount(index[it.ShareID].Sharer); ok && it.ShareRelation == "other" && !issuers[id] {
			issuers[id] = true
			ids = append(ids, id)
		}
	}
	materials, err := s.myShareMaterials(ctx, r, scope, myVisitMaterialRows(targets, nil, Filter{}))
	if err != nil {
		return err
	}
	var colleagues map[int64]bool
	if len(ids) > 0 && s.ResolveColleagues != nil {
		// An unavailable membership check may not create a colleague label.
		if verified, e := s.ResolveColleagues(sourceReadContext(ctx, r), actor, ids); e == nil {
			colleagues = verified
		}
	}
	for i := range page {
		it := &page[i]
		if it.ProjectID != "" {
			continue
		}
		if id, ok := visitorAccount(index[it.ShareID].Sharer); ok && it.ShareRelation == "other" && colleagues[id] {
			it.ShareRelation = "colleague"
		}
		if material, ok := materials[myVisitFeedContentKey(&it.MyVisitEntry, index)]; ok {
			it.Title, it.Cover, it.Type, it.Status = material.Title, material.Cover, material.Type, material.Status
		}
		if strings.TrimSpace(it.Title) == "" || it.Title == it.Route || strings.HasPrefix(it.Title, "pages/") {
			it.Title = s.myRouteTitle(it.Route)
		}
	}
	return nil
}
