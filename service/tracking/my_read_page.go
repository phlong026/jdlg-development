package tracking

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"runtime"
	"slices"
	"sort"
	"time"
)

// Seek on immutable record keys, never on an offset into a capped aggregate.
// When both streams have the same timestamp and ID, the public row comes first.
type readPosition struct {
	At      time.Time
	ID      string
	Project bool
}

func (p readPosition) before(other readPosition) bool {
	if !p.At.Equal(other.At) {
		return p.At.After(other.At)
	}
	if p.ID != other.ID {
		return p.ID > other.ID
	}
	return !p.Project && other.Project
}

type readPageCursor struct {
	Position  readPosition
	Signature string
	Hidden    bool
}

func (s *Service) readCursor(ctx context.Context, f Filter, scope Scope, actor int64, queries []RecordQuery) (readPosition, string, error) {
	sig := detailSignature(f, "my-read-page-v1", actorVisitorKey(actor), scope)
	if f.Cursor == "" {
		return readPosition{}, sig, nil
	}
	var c readPageCursor
	raw, err := base64.RawURLEncoding.DecodeString(f.Cursor)
	if err != nil || json.Unmarshal(raw, &c) != nil || c.Signature != sig || c.Position.At.IsZero() || c.Position.ID == "" || len(c.Position.ID) > 128 {
		return readPosition{}, "", fail(400, "游标与查看范围不一致，请刷新")
	}
	if c.Hidden {
		// A page may end on a revoked or deleted record. Its ID must not
		// be recoverable by decoding the cursor. Resolve only the exact
		// timestamp within the current grant, then check each new row as usual.
		var id string
		kind := "event"
		if c.Position.Project {
			kind = projectNoteViewKind
			queries = []RecordQuery{projectActivityQuery(scope, actor, f, 1)}
		}
		err := s.readQueryTransaction(ctx, func(r Repository) error {
			for _, q := range queries {
				q.AtFrom, q.AtThrough = c.Position.At, c.Position.At
				q.RecordIDDigest, q.Limit = c.Position.ID, 1
				rows, err := scopedRecords(r, kind, q)
				if err != nil {
					return err
				}
				if len(rows) == 1 {
					id = rows[0].ID
					return nil
				}
			}
			return fail(409, "查看范围已变化，请刷新")
		})
		if err != nil {
			return readPosition{}, "", err
		}
		c.Position.ID = id
	}
	return c.Position, sig, nil
}

type readCandidate struct {
	key     readPosition
	visitor string
	item    MyVisitFeedItem
}

const readBatchSize = 64

// Use the existing owner/time index per owner for small scopes. Do not
// multiply the number of database round trips for large management grants.
func readPageQueries(queries []RecordQuery) []RecordQuery {
	var out []RecordQuery
	for _, q := range queries {
		if len(q.Owners) <= 1 || len(q.Owners) > 8 {
			out = append(out, q)
			continue
		}
		for _, owner := range q.Owners {
			q.Owners = []string{owner}
			out = append(out, q)
		}
	}
	return out
}

// Read at most one batch of opens across all allowed sources. A batch may
// contain only deleted, late or revoked rows. Advance even when no visible row survives.
func (s *Service) readOpenBatch(ctx context.Context, scope Scope, actor int64, f Filter, queries []RecordQuery, before readPosition, batchSize int) ([]Record, map[string]readCandidate, bool, error) {
	var rows []Record
	projects := map[string]readCandidate{}
	var more bool
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		for _, q := range queries {
			q.AtFrom, q.AtThrough = f.Start, f.AsOf
			if !f.End.After(f.AsOf) {
				q.AtBefore = f.End
			}
			q.Descending, q.Limit, q.Types = true, batchSize+1, []string{"page_view"}
			q.ExcludeVisitorKeys = []string{actorVisitorKey(actor)}
			q.BeforeAt, q.BeforeID = before.At, before.ID
			part, err := pageRecords(r, "event", q)
			if err != nil {
				return err
			}
			rows = append(rows, part...)
		}
		// The binary upper bound ID+"\x00" includes an equal ID only for
		// the private stream when a public record ended the previous page.
		bound := before.ID
		if bound != "" && !before.Project {
			bound += "\x00"
		}
		visible, private, hasMore, err := s.projectVisitPage(ctx, r, scope, actor, f, before.At, bound, batchSize)
		if err != nil {
			return err
		}
		more = hasMore
		rows = append(rows, private...)
		for key, activities := range visible {
			for _, a := range activities {
				projects[a.ID] = readCandidate{key: readPosition{a.At, a.ID, true}, visitor: key, item: projectVisitItem(a, Visitor{})}
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, false, err
	}
	sort.Slice(rows, func(i, j int) bool { return readRowPosition(rows[i]).before(readRowPosition(rows[j])) })
	if len(rows) > batchSize {
		rows = rows[:batchSize]
		more = true
	}
	return rows, projects, more, nil
}

func readRowPosition(row Record) readPosition {
	return readPosition{row.At, row.ID, row.Kind == projectNoteViewKind}
}

// Decode directly into distinct slots of the result buffer. For long sessions
// let one helper decode the second half, joining it even on failure. Filtering,
// identity checks and folding stay serial and in the original record order.
func decodeReadMetrics(ctx context.Context, metrics []myShareScanEvent) error {
	decode := func(batch []myShareScanEvent) error {
		for i := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			if json.Unmarshal(batch[i].row.Payload, &batch[i].ev) != nil {
				return ErrUnavailable
			}
		}
		return nil
	}
	if len(metrics) < 512 || runtime.GOMAXPROCS(0) == 1 {
		return decode(metrics)
	}
	mid := len(metrics) / 2
	done := make(chan error, 1)
	go func() { done <- decode(metrics[mid:]) }()
	first := decode(metrics[:mid])
	second := <-done
	if first != nil {
		return first
	}
	return second
}

// Read only sessions represented on this page. A long video or repeated
// heartbeats must not occupy the slots reserved for actual page opens.
func (s *Service) readPageEvents(ctx context.Context, scope Scope, actor int64, f Filter, raw []Record, prepared map[string]actorShareRow) ([]readCandidate, []Share, error) {
	type binding struct{ owner, session, share, view string }
	var sessions []string
	selected := map[binding]bool{}
	keys := map[string]readPosition{}
	events := make([]myShareScanEvent, 0, len(raw))
	for _, row := range raw {
		if row.Kind != "event" {
			continue
		}
		var ev Event
		if json.Unmarshal(row.Payload, &ev) != nil {
			return nil, nil, ErrUnavailable
		}
		if !eligibleWorkbenchEvent(row, ev, f.AsOf) || ev.Type != "page_view" || !within(ev.Occurred, f) {
			continue
		}
		sessions = append(sessions, row.Session)
		selected[binding{row.Owner, row.Session, row.Share, ev.View}] = true
		keys[row.ID] = readRowPosition(row)
		events = append(events, myShareScanEvent{row: row, ev: ev})
	}
	if len(events) == 0 {
		return nil, nil, nil
	}
	// Historical clients could replay an open with a different event ID.
	// Fold the original open of a view even when it lies beyond this batch.
	const metricLimit = 4096
	q := RecordQuery{Owners: permittedOwners(scope, f.Owner), Sessions: uniqueSorted(sessions), AtFrom: f.Start, AtThrough: f.AsOf, AtBefore: f.End.Add(15 * time.Second), Types: []string{"page_view", "visible_segment", "gallery_view", "video_progress"}, Limit: metricLimit + 1}
	var related []Record
	if err := s.readTransaction(ctx, func(r Repository) error {
		var err error
		related, err = pageRecords(r, "event", q)
		return err
	}); err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if len(related) > metricLimit {
		// Do not present partial progress. Check only the original binding
		// when a few long sessions exceed the optional metrics budget.
		related = nil
		if err := s.readTransaction(ctx, func(r Repository) error {
			q.Types = []string{"page_view"}
			for _, open := range events {
				q.Sessions, q.View, q.Limit = []string{open.row.Session}, open.ev.View, 1
				earlier, err := pageRecords(r, "event", q)
				if err != nil {
					return err
				}
				related = append(related, earlier...)
			}
			return nil
		}); err != nil {
			return nil, nil, err
		}
	}
	events = slices.Grow(events, len(related))
	metrics := events[len(events):]
	for _, row := range related {
		if _, ok := keys[row.ID]; !ok {
			metrics = append(metrics, myShareScanEvent{row: row})
		}
	}
	if err := decodeReadMetrics(ctx, metrics); err != nil {
		return nil, nil, err
	}
	// Compact in place. At most one event survives per input, so appending
	// never overwrites a metric that has not yet been checked.
	for i := range metrics {
		m := &metrics[i]
		if selected[binding{m.row.Owner, m.row.Session, m.row.Share, m.ev.View}] && eligibleWorkbenchEvent(m.row, m.ev, f.AsOf) {
			events = append(events, *m)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	kept, shares, err := s.resolveWorkbenchEvents(ctx, scope, actor, f, prepared, nil, events)
	if err != nil {
		return nil, nil, err
	}
	agg := foldMyVisitorAggregates(kept, shares, f)
	index := sharesByID(shares)
	var result []readCandidate
	seen := map[string]bool{}
	for _, e := range kept {
		if e.ev.Type != "page_view" || seen[e.ev.View] || !within(e.ev.Occurred, f) {
			continue
		}
		seen[e.ev.View] = true
		pos, ok := keys[e.row.ID]
		if !ok {
			continue
		}
		a := agg.visitors[e.visitor]
		if a == nil || a.entries[e.ev.View] == nil {
			continue
		}
		entry := *a.entries[e.ev.View]
		result = append(result, readCandidate{key: pos, visitor: e.visitor, item: publicVisitItem(entry, Visitor{}, actor, index[entry.ShareID])})
	}
	return result, shares, nil
}

func (s *Service) myReadPage(ctx context.Context, scope Scope, actor int64, f Filter) (List, error) {
	out := List{Snapshot: Snapshot{AsOf: f.AsOf, Metric: MetricVersion}, ReadPage: true, SummaryPending: true, Items: []MyVisitFeedItem{}}
	queries, prepared, _, err := s.workbenchEventQueries(ctx, scope, actor, f)
	if err != nil {
		return out, err
	}
	queries = readPageQueries(queries)
	before, sig, err := s.readCursor(ctx, f, scope, actor, queries)
	if err != nil {
		return out, err
	}
	var hasMore bool
	var candidates []readCandidate
	index := map[string]Share{}
	// Bound work even for a long run of tombstones. The client can keep
	// paging after a short or empty page with a continuation.
	const maxBatches = 3
	for batch := 1; batch <= maxBatches; batch++ {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		// Avoid loading progress for 64 sessions before showing 20 rows.
		// After a sparse batch, resume the larger scan through hidden rows.
		batchSize := readBatchSize
		if batch == 1 {
			batchSize = max(24, f.Limit)
		}
		rows, projects, more, err := s.readOpenBatch(ctx, scope, actor, f, queries, before, batchSize)
		if err != nil {
			return out, err
		}
		if len(rows) == 0 {
			break
		}
		public, shares, err := s.readPageEvents(ctx, scope, actor, f, rows, prepared)
		if err != nil {
			return out, err
		}
		for _, share := range shares {
			index[share.ID] = share
		}
		candidates = append(candidates, public...)
		for _, row := range rows {
			if row.Kind == projectNoteViewKind {
				if project, ok := projects[row.ID]; ok {
					candidates = append(candidates, project)
				}
			}
		}
		if !more {
			break
		}
		before = readRowPosition(rows[len(rows)-1])
		if len(candidates) >= f.Limit || batch == maxBatches {
			hasMore = true
			break
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].key.before(candidates[j].key) })
	if len(candidates) > f.Limit {
		candidates = candidates[:f.Limit]
		hasMore = true
	}
	if hasMore {
		cursor := readPageCursor{Position: before, Signature: sig}
		if len(candidates) != 0 {
			cursor.Position = candidates[len(candidates)-1].key
		} else {
			cursor.Position.ID = hash(before.ID)
			cursor.Hidden = true
		}
		out.Cursor = base64.RawURLEncoding.EncodeToString(marshal(cursor))
	}
	if len(candidates) == 0 {
		return out, nil
	}
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		facts := make([]factView, 0, len(candidates))
		for _, row := range candidates {
			facts = append(facts, factView{Visitor: row.visitor})
		}
		profiles, revision, err := s.queryProfiles(ctx, r, facts)
		if err != nil {
			return err
		}
		out.ProfileRevision = revision
		items := make([]MyVisitFeedItem, 0, len(candidates))
		for _, row := range candidates {
			row.item.Visitor = profiles[row.visitor]
			items = append(items, row.item)
		}
		out.Items = items
		return s.enrichVisitPage(ctx, r, ownerScope(scope, f.Owner), actor, items, index)
	})
	return out, err
}
