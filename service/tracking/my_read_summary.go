package tracking

import (
	"context"
	"sort"
)

// The summary only supplies counts, today's forwarding and first-page labels.
// Its query never needs raw heartbeats, all customer profiles or a second list
// of full response cards. Evidence and progress remain in the detail queries.
func (s *Service) myReadSummary(ctx context.Context, scope Scope, actor int64, f Filter, reads myVisitReads) (List, error) {
	out := List{ReadSummary: true, Snapshot: Snapshot{AsOf: f.AsOf, Metric: MetricVersion}, Items: []MyVisitFeedItem{},
		EventsTruncated: reads.truncated, IntentTruncated: reads.intentTruncated, IntentWindowDays: reads.rule.WindowDays}
	visible := make(map[string]string, len(reads.display.visitors))
	for key, a := range reads.display.visitors {
		visible[key] = ""
		out.ViewCount += a.views
	}
	// The reducer keeps the first valid open when an older SDK repeats an ID.
	// Its input is chronological; retain only the newest page of those keys.
	var latest []readCandidate
	for i := len(reads.events) - 1; i >= 0 && len(latest) < f.Limit; i-- {
		e := &reads.events[i]
		a := reads.display.visitors[e.visitor]
		if a == nil {
			continue
		}
		entry := a.entries[e.ev.View]
		if entry == nil || entry.openRecord != e.row.ID {
			continue
		}
		latest = append(latest, readCandidate{key: readRowPosition(e.row), visitor: e.visitor, item: MyVisitFeedItem{MyVisitEntry: MyVisitEntry{View: entry.View}}})
	}
	projectPage, err := s.countProjectReads(ctx, scope, actor, f, &out, visible)
	if err != nil {
		return out, err
	}
	latest = append(latest, projectPage...)
	sort.Slice(latest, func(i, j int) bool { return latest[i].key.before(latest[j].key) })
	latest = latest[:min(f.Limit, len(latest))]
	for key := range visible {
		if visitorPresentation(key).State == "anonymous" {
			out.Anonymous++
		} else {
			out.Identified++
			if reads.display.visitors[key] == nil {
				out.ProjectOnlyCount++
			}
		}
	}
	shareIndex := sharesByID(reads.shares)
	if businessDay(s.Now()).Equal(businessDay(f.AsOf)) {
		out.dailyForwarding(scope, f, reads.events, shareIndex, reads.display, visible)
	}
	if len(latest) == 0 {
		return out, nil
	}
	facts := make([]factView, 0, len(latest)+len(out.ForwardingToday))
	rules := map[string]*myVisitorAccumulator{}
	for _, v := range latest {
		facts = append(facts, factView{Visitor: v.visitor})
		if a := reads.rules.visitors[v.visitor]; a != nil {
			rules[v.visitor] = a
		}
	}
	reads.rules.visitors = rules
	for _, v := range out.ForwardingToday {
		facts = append(facts, factView{Visitor: v.Visitor})
	}
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		profiles, _, err := s.queryProfiles(ctx, r, facts)
		if err != nil {
			return err
		}
		for i, forward := range out.ForwardingToday {
			out.ForwardingToday[i].Nickname = profiles[forward.Visitor].Nickname
		}
		evidence, err := s.myIntentFacts(ctx, r, scope, reads)
		if err != nil {
			return err
		}
		labels := map[string]Intent{}
		totals := map[string]map[string]int{}
		items := make([]MyVisitFeedItem, 0, len(latest))
		for _, row := range latest {
			key := row.visitor
			if _, ok := labels[key]; !ok {
				a := rules[key]
				if a == nil {
					a = emptyMyCustomerAccumulator()
				}
				intent := s.myIntent(ownerScope(scope, f.Owner), key, a, evidence, f.AsOf)
				if !reads.intentTruncated {
					applyBSideDowngrade(profiles, key, &intent)
				}
				labels[key] = Intent{Level: intent.Level}
			}
			item := row.item
			item.Visitor = Visitor{Key: key, Intent: labels[key]}
			if !row.key.Project {
				a := reads.display.visitors[key]
				if totals[key] == nil {
					totals[key] = map[string]int{}
					for _, entry := range a.entries {
						totals[key][myVisitFeedContentKey(entry, shareIndex)]++
					}
				}
				item.ContentPageViews = totals[key][myVisitFeedContentKey(a.entries[item.View], shareIndex)]
			}
			items = append(items, item)
		}
		out.Items = items
		return nil
	})
	return out, err
}

// Keep the legacy activity preview limit independent from the reading total.
// Each batch rechecks project ownership, access and deletion before counting.
func (s *Service) countProjectReads(ctx context.Context, scope Scope, actor int64, f Filter, out *List, visible map[string]string) ([]readCandidate, error) {
	if s.IsContentOperator == nil {
		return nil, nil
	}
	var before readPosition
	var latest []readCandidate
	for remaining := s.visitFeedEventCap(); remaining > 0; {
		var rows []Record
		var more bool
		var visibleProjects map[string][]MyProjectCustomerActivity
		err := s.readQueryTransaction(ctx, func(r Repository) error {
			var err error
			visibleProjects, rows, more, err = s.projectVisitPage(ctx, r, scope, actor, f, before.At, before.ID, min(remaining, 200))
			return err
		})
		if err != nil {
			return nil, err
		}
		first := map[string]string{}
		for key, activities := range visibleProjects {
			visible[key] = ""
			out.ViewCount += len(activities)
			if len(latest) < f.Limit {
				for _, activity := range activities {
					first[activity.ID] = key
				}
			}
		}
		for _, row := range rows {
			if len(latest) == f.Limit {
				break
			}
			if key, ok := first[row.ID]; ok {
				latest = append(latest, readCandidate{key: readRowPosition(row), visitor: key, item: MyVisitFeedItem{Kind: projectNoteViewKind, MyVisitEntry: MyVisitEntry{View: row.ID}}})
			}
		}
		if !more || len(rows) == 0 {
			return latest, nil
		}
		remaining -= len(rows)
		before = readRowPosition(rows[len(rows)-1])
	}
	out.ProjectActivitiesTruncated = true
	return latest, nil
}
