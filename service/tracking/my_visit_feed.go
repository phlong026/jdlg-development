package tracking

import (
	"context"
	"sort"
	"strings"
	"time"
)

// MyVisitFeedItem is one real public page view or named private project view
// visible to the current designer. Heartbeats never create another card.
type MyVisitFeedItem struct {
	MyVisitEntry
	CheckCode string      `json:"check_code"`
	Visitor   Visitor     `json:"visitor"`
	Type      string      `json:"type,omitempty"`
	Source    VisitSource `json:"source"`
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

// The default customer window and intent window often coincide. In that case
// the same authorized event scan can serve both reductions. Keep this check
// limited to fields consumed by foldMyVisitorAggregates so intent semantics
// stay separate whenever a channel or material filter changes the window.
func sameMyVisitFoldWindow(a, b Filter) bool {
	return a.Start.Equal(b.Start) && a.End.Equal(b.End) && a.AsOf.Equal(b.AsOf) &&
		a.Owner == b.Owner && a.Route == b.Route && a.Content == b.Content &&
		a.ContentVersion == b.ContentVersion && a.Channel == b.Channel
}

// Project-only customers are appended to the display aggregate later in
// MyVisitors. Keep the rule aggregate's accumulator pointers independent so
// those display enrichments never enter intent evidence.
func cloneMyVisitorAggregates(in myVisitorAggregates) myVisitorAggregates {
	out := in
	out.visitors = make(map[string]*myVisitorAccumulator, len(in.visitors))
	for key, value := range in.visitors {
		if value == nil {
			out.visitors[key] = nil
			continue
		}
		copy := *value
		out.visitors[key] = &copy
	}
	return out
}

// The project channel belongs only to personal customer queries. Public
// tracking reports retain their existing source vocabulary.
func (s *Service) normalizeMyVisitFilter(f Filter) (Filter, error) {
	if f.Channel != "project" {
		return s.Normalize(f)
	}
	f.Channel = ""
	normalized, err := s.Normalize(f)
	normalized.Channel = "project"
	return normalized, err
}

type myVisitReads struct {
	previewCutoff                     time.Time
	events                            []myShareScanEvent
	shares                            []Share
	display, rules                    myVisitorAggregates
	ruleFilter                        Filter
	rule                              RuleConfig
	mixed, truncated, intentTruncated bool
}

// Share one scan normally. If newer activity exhausted the budget before a
// historical range, read that range directly, keeping the original snapshot.
func (s *Service) readMyVisits(ctx context.Context, scope Scope, actor int64, f Filter) (myVisitReads, error) {
	var reads myVisitReads
	if f.RecentOnly {
		events, shares, omitted, err := s.scanWorkbenchEvents(ctx, scope, actor, f)
		if err != nil {
			return reads, err
		}
		reads.events, reads.shares, reads.previewCutoff = events, shares, omitted
		reads.display = foldMyVisitorAggregates(events, shares, f)
		return reads, nil
	}
	err := s.readTransaction(ctx, func(r Repository) error {
		var e error
		reads.rule, reads.mixed, e = activeRule(r, ownerScope(scope, f.Owner), f.AsOf)
		return e
	})
	if err != nil {
		return reads, err
	}
	ruleFilter := Filter{Start: f.AsOf.AddDate(0, 0, -reads.rule.WindowDays), End: f.AsOf.Add(time.Nanosecond), AsOf: f.AsOf, Owner: f.Owner, Route: f.Route, Content: f.Content, ContentVersion: f.ContentVersion}
	reads.ruleFilter = ruleFilter
	scan := f
	wantIntent := s.Config.IntentEnabled && !reads.mixed
	sameIntentWindow := wantIntent && f.Channel == "" && sameMyVisitFoldWindow(f, ruleFilter)
	if wantIntent {
		scan = coveringFilter(f, ruleFilter)
	}
	events, shares, omitted, err := s.scanWorkbenchEvents(ctx, scope, actor, scan)
	if err != nil {
		return reads, err
	}
	if wantIntent {
		reads.intentTruncated = !omitted.IsZero() && !omitted.Before(ruleFilter.Start)
		if reads.intentTruncated {
			if f.Intent != "" && f.Intent != "all" {
				return reads, fail(422, "意向依据不全，请取消意向筛选后核对阅读记录")
			}
		} else if !sameIntentWindow {
			reads.rules = foldMyVisitorAggregates(events, shares, ruleFilter)
		}
	}
	if f.Channel == "project" {
		reads.display.visitors = map[string]*myVisitorAccumulator{}
		return reads, nil
	}
	reads.truncated = !omitted.IsZero() && !omitted.Before(f.Start)
	if reads.truncated && f.End.Before(f.AsOf) {
		events, shares, reads.truncated, err = s.myWorkbenchEventScan(ctx, scope, actor, f)
		if err != nil {
			return reads, err
		}
	}
	reads.events, reads.shares = events, shares
	reads.display = foldMyVisitorAggregates(events, shares, f)
	if sameIntentWindow && !reads.intentTruncated {
		reads.rules = cloneMyVisitorAggregates(reads.display)
	}
	return reads, nil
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

func publicVisitItem(entry MyVisitEntry, visitor Visitor, actor int64, share Share) MyVisitFeedItem {
	item := MyVisitFeedItem{MyVisitEntry: entry, Visitor: visitor, Source: entry.source}
	if item.Source.Kind == "share" {
		sharer := share.Sharer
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

	return item
}

func projectVisitItem(activity MyProjectCustomerActivity, visitor Visitor) MyVisitFeedItem {
	return MyVisitFeedItem{
		MyVisitEntry: MyVisitEntry{View: activity.ID, Occurred: activity.At, Title: activity.Title},
		Visitor:      visitor,
		Kind:         activity.Kind,
		ViewSource:   activity.Source,
		ProjectID:    activity.ProjectID,
		ProjectName:  activity.ProjectName,
		VersionID:    activity.VersionID,
		Revision:     activity.Revision,
	}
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
	f, err = s.normalizeMyVisitFilter(f)
	if err != nil {
		return out, err
	}
	// This endpoint's time window always applies to visits, never share creation.
	f.CreatedWindow = false
	if f.ReadPage || f.ReadSummary {
		if f.ReadPage && f.ReadSummary || f.ReadSummary && f.Cursor != "" {
			return out, fail(400, "请重新加载查看记录")
		}
		// A filtered search needs to finish matching the entire range first.
		if f.Search != "" || f.VisitorSearch != "" || f.Identity != "" || f.Visitor != "" || f.Intent != "" || f.Content != "" || f.ContentVersion != 0 || f.Route != "" || f.Channel != "" {
			return out, fail(400, "请使用完整查询进行筛选")
		}
		f.RecentOnly = false
		f.Limit = min(20, f.Limit)
		if f.ReadPage {
			return s.myReadPage(ctx, scope, actor, f)
		}
	}
	// Search and intent may match a reader outside the first page. Complete
	// the whole authorized filter before pagination whenever one is present.
	f.RecentOnly = f.RecentOnly && f.Cursor == "" && f.Search == "" && f.Intent == "" && f.Visitor == "" &&
		f.VisitorSearch == "" && f.Identity == "" && f.Channel == "" && f.Content == "" && f.Route == ""
	if f.RecentOnly {
		f.Limit = min(f.Limit, 20)
	}
	out.Snapshot = Snapshot{AsOf: f.AsOf, Metric: MetricVersion}
	effective := ownerScope(scope, f.Owner)
	reads, err := s.readMyVisits(ctx, scope, actor, f)
	if err != nil {
		return out, err
	}
	if f.ReadSummary {
		return s.myReadSummary(ctx, scope, actor, f, reads)
	}
	out.EventsTruncated, out.IntentTruncated, out.IntentWindowDays = reads.truncated, reads.intentTruncated, reads.rule.WindowDays
	events, shares, display, rules := reads.events, reads.shares, reads.display, reads.rules
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		projectActivities, truncated, err := s.projectReadActivities(ctx, r, scope, actor, f, false)
		if err != nil {
			return err
		}
		out.ProjectActivitiesTruncated = truncated
		facts := make([]factView, 0, len(display.visitors)+len(projectActivities))
		for key := range display.visitors {
			facts = append(facts, factView{Visitor: key})
		}
		for key := range projectActivities {
			if display.visitors[key] == nil {
				facts = append(facts, factView{Visitor: key})
			}
		}
		profiles, revision, err := s.queryProfiles(ctx, r, facts)
		if err != nil {
			return err
		}
		out.ProfileRevision = revision
		intentFacts, err := s.myIntentFacts(ctx, r, scope, reads)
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
			if f.RecentOnly {
				return visitor
			}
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
				item := publicVisitItem(entry, visitor, actor, shareIndex[entry.ShareID])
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
				items = append(items, projectVisitItem(activity, visitor))
			}
		}
		sort.Slice(items, func(i, j int) bool {
			if !items[i].Occurred.Equal(items[j].Occurred) {
				return items[i].Occurred.After(items[j].Occurred)
			}
			return items[i].View < items[j].View
		})
		if f.RecentOnly {
			// Avoid claiming that an older project row (or an identical timestamp
			// straddling the boundary) belongs in the newest 20 until verified.
			end := min(f.Limit, len(items))
			for end > 0 && !items[end-1].Occurred.After(reads.previewCutoff) {
				end--
			}
			page := items[:end]
			for i := range page {
				page[i].ContentPageViews = 0
			}
			out.Items, out.SummaryPending = page, end > 0 || !reads.previewCutoff.IsZero() || truncated
			return s.enrichVisitPage(ctx, r, effective, actor, page, shareIndex)
		}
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
	peerCandidates := make([]int64, len(page))
	ids := []int64{}
	for i := range page {
		it := &page[i]
		// A support reference is only a lookup hint. It never grants access
		// and is computed after authorization for the returned page only.
		if it.ProjectID != "" {
			it.CheckCode = "P-" + hash(scope.Tenant + "|note_view|" + it.View)[:16]
			continue
		}
		it.CheckCode = "V-" + hash(scope.Tenant + "|page_view|" + it.View)[:16]
		targets = visitMaterialTargets(targets, &it.MyVisitEntry, index)
		// A current membership cannot establish the issuer's role on an
		// earlier card. Only recheck peers for cards signed in this institution.
		card := index[it.ShareID]
		if it.ShareRelation != "other" || card.IssuerOrganizationID == nil ||
			scope.OrganizationID <= 0 || *card.IssuerOrganizationID != scope.OrganizationID {
			continue
		}
		if id, ok := visitorAccount(card.Sharer); ok {
			peerCandidates[i] = id
			if !issuers[id] {
				issuers[id] = true
				ids = append(ids, id)
			}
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
		if id := peerCandidates[i]; id > 0 && colleagues[id] {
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
