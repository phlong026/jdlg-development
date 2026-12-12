package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
)

// Visit is one card of the customer timeline. In the legacy session grouping it
// is one session reading one material; in batch/day grouping it is the same
// visitor's continuous visits inside the window, across materials.
// The nested Visitor is the same projection the customer list serves.
type Visit struct {
	ID      string    `json:"visit_id"`
	Started time.Time `json:"started_at"`
	// Ended is set for batch/day cards; session cards omit it.
	Ended   *time.Time `json:"ended_at,omitempty"`
	Visible int64      `json:"visible_ms"`
	Visitor Visitor    `json:"visitor"`
	// Content is the primary material (longest visible in a batch), kept for
	// older clients. Materials carries every material in the batch.
	Content   VisitContent    `json:"content"`
	Materials []VisitMaterial `json:"materials,omitempty"`
	Source    VisitSource     `json:"source"`
	Progress  *VisitProgress  `json:"progress,omitempty"`
	// ProgressOmitted distinguishes an oversized progress-event read from a
	// visit that genuinely has no video or article progress events.
	ProgressOmitted bool `json:"progress_omitted,omitempty"`
	// ContentViews counts this visitor's page views of the card's materials
	// inside the filter window. For single-material cards it is that material's
	// cumulative count; for batches it is the sum of each material's count.
	ContentViews int `json:"content_page_views"`
	// VisitCount is the number of distinct sessions inside a batch/day card.
	VisitCount int  `json:"visit_count,omitempty"`
	Engaged    bool `json:"engaged"`
	// Group is batch or day; empty on legacy session cards.
	Group string `json:"group,omitempty"`
	// Date is the Beijing calendar day for day cards.
	Date string `json:"date,omitempty"`
}

// VisitMaterial is one material inside a batch/day card.
type VisitMaterial struct {
	Content   VisitContent   `json:"content"`
	Started   time.Time      `json:"started_at"`
	Ended     time.Time      `json:"ended_at"`
	Visible   int64          `json:"visible_ms"`
	PageViews int            `json:"page_views"`
	Progress  *VisitProgress `json:"progress,omitempty"`
	Engaged   bool           `json:"engaged"`
}

// VisitContent is the historical title/cover projection, never a body.
type VisitContent struct {
	ID         string `json:"content_id"`
	Version    int    `json:"content_version"`
	Title      string `json:"title"`
	Type       string `json:"type"`
	Status     string `json:"status"`
	Cover      *Asset `json:"cover,omitempty"`
	Route      string `json:"route_key,omitempty"`
	Accessible bool   `json:"content_accessible"`
}

// VisitSource says how the reader arrived. Kind is share (opened a share made
// inside the mini program), code_link (a backend-minted code or URL Link, which
// has no mini-program session) or direct. Channel is the sharer's reported
// WeChat channel and stays empty when WeChat did not report one. Sharer is the
// issuer recorded for this entry card. Forwarder omits material operators.
type VisitSource struct {
	Kind      string          `json:"kind"`
	Reason    string          `json:"reason,omitempty"`
	Channel   string          `json:"channel,omitempty"`
	Sharer    *VisitForwarder `json:"sharer,omitempty"`
	Forwarder *VisitForwarder `json:"forwarder,omitempty"`
}

type VisitForwarder struct {
	Key      string `json:"visitor_key"`
	Nickname string `json:"nickname"`
	State    string `json:"identity_state"`
}

// VisitProgress is video completion (deduplicated, capped at 100%) plus whole
// replays, or the deepest article scroll. It is omitted without data.
type VisitProgress struct {
	Kind    string `json:"kind"`
	Percent int    `json:"percent"`
	Plays   int    `json:"plays,omitempty"`
}

// "看得认真" is a behaviour hint beside the intent label, not an intent level.
const (
	engagedVisibleMS    = 60_000
	engagedContentViews = 3
	engagedVideoPercent = 80
	// Fewer than two whole plays reads as one viewing, not a replay.
	minReportedPlays = 2
)

// visitChannels are the accepted source filters.
var visitChannels = map[string]bool{"app_message": true, "timeline": true, "code_link": true, "direct": true, "unknown": true}

// The timeline reads raw engagement events for every served card, so its page
// is smaller than the customer list's.
const (
	visitPageSize    = 20
	maxVisitPageSize = 50
)

// visitBatchGap is the inactivity gap that keeps one 客户查看 card together.
// It matches the analytics session timeout used elsewhere, so a burst of
// reopens across share entries becomes one card instead of ten.
const visitBatchGap = 30 * time.Minute

// visitZone is the business day used by the 按天 view. Asia/Shanghai has no DST.
var visitZone = time.FixedZone("Asia/Shanghai", 8*60*60)

type visitGroup struct {
	Visit
	session, owner, share, attribution string
	views                              []string
	// sessions and materials are only filled by batch/day grouping.
	sessions  []string
	end       time.Time
	materials []*visitMaterialGroup
}

// visitMaterialGroup is the pre-resolution material aggregate inside a batch.
type visitMaterialGroup struct {
	content        VisitContent
	started, ended time.Time
	visible        int64
	pageViews      int
	views          []string
}

func (s *Service) Visits(ctx context.Context, scope Scope, f Filter) (List, error) {
	out := List{Items: []Visit{}}
	if e := s.authorizeView(scope); e != nil {
		return out, e
	}
	switch {
	case f.Limit <= 0:
		f.Limit = visitPageSize
	case f.Limit > maxVisitPageSize:
		f.Limit = maxVisitPageSize
	}
	var err error
	f, err = s.Normalize(f)
	if err != nil {
		return out, err
	}
	overrideLimit, err := readOverrideCursor(f)
	if err != nil {
		return out, err
	}
	out.Snapshot = Snapshot{f.AsOf, MetricVersion}
	effective := ownerScope(scope, f.Owner)
	pending := []pendingEvaluation{}
	var page []*visitGroup
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		p, e := s.projectVisitors(ctx, r, scope, f, overrideLimit)
		if e != nil {
			return e
		}
		// Like the customer list, every projected label is audited, not only
		// the served cards: both screens share one evaluation trail.
		out.ProfileRevision, pending = p.profileRevision, p.pending
		groups := s.groupVisits(p.facts, p.visitors, f)
		// Only a share-based source filter needs every entry share resolved;
		// otherwise the served page is enough.
		shares := map[string]entryShare{}
		filterByShare := f.Channel == "app_message" || f.Channel == "timeline" || f.Channel == "code_link" || f.Channel == "unknown"
		if filterByShare {
			if shares, e = s.entryShares(r, scope, f, groups); e != nil {
				return e
			}
		}
		items := make([]*visitGroup, 0, len(groups))
		seen := map[string]bool{}
		for _, g := range groups {
			if filterByShare && !visitSourceMatches(sourceOf(g.share, shares, g.attribution), f.Channel) || f.Channel == "direct" && sourceOf(g.share, shares, g.attribution).Kind != "direct" {
				continue
			}
			if !seen[g.Visitor.Key] {
				seen[g.Visitor.Key] = true
				if g.Visitor.State == "identified" {
					out.Identified++
				} else {
					out.Anonymous++
				}
			}
			items = append(items, g)
		}
		// Batch/day merge happens after the source filter, so a share-channel
		// filter still sees each entry session before cards are combined.
		if f.Group == "batch" || f.Group == "day" {
			items = mergeVisitGroups(items, f.Group)
		}
		sort.Slice(items, func(i, j int) bool {
			ti, tj := items[i].sortTime(), items[j].sortTime()
			if !ti.Equal(tj) {
				return ti.After(tj)
			}
			return items[i].ID < items[j].ID
		})
		start, end, cursor, e := paginateOverrideSnapshot(f, len(items), p.intentData.overrideRevision)
		if e != nil {
			return e
		}
		page = items[start:end]
		if !filterByShare {
			if shares, e = s.entryShares(r, scope, f, page); e != nil {
				return e
			}
		}
		if e = s.attachSources(ctx, r, f, page, shares); e != nil {
			return e
		}
		out.Cursor = withProfileRevision(cursor, p.profileRevision)
		out.FirstCursor = withProfileRevision(overrideSnapshotCursor(f, 0, p.intentData.overrideRevision), p.profileRevision)
		return nil
	})
	if err != nil {
		return out, err
	}
	// Progress needs raw events. Batch/day cards can cover many sessions, so
	// this enrichment gets its own read budget instead of sharing the list
	// query's budget. If even that is too large, serve the cards without
	// progress rather than failing the whole page.
	if len(page) > 0 {
		err = s.readQueryTransaction(ctx, func(r Repository) error {
			return s.fillVisitPage(ctx, r, scope, effective, f, page)
		})
		if errors.Is(err, ErrQueryTooLarge) {
			err = s.readQueryTransaction(ctx, func(r Repository) error {
				return s.fillVisitPageSparse(ctx, r, effective, page)
			})
			if err == nil {
				for _, g := range page {
					g.ProgressOmitted = true
				}
			}
		}
		if err != nil {
			return out, err
		}
		visits := make([]Visit, 0, len(page))
		for _, g := range page {
			visits = append(visits, g.Visit)
		}
		out.Items = visits
	}
	// A served label is never left unaudited: failing to record fails the request.
	if err = s.recordIntentEvaluations(ctx, effective, pending); err != nil {
		return List{Items: []Visit{}}, err
	}
	return out, nil
}

// groupVisits merges counted material views of listed visitors per session and
// material version or public route. Views before the window never open a card.
func (s *Service) groupVisits(facts []factView, visitors map[string]*Visitor, f Filter) []*visitGroup {
	ordered := append([]factView{}, facts...)
	sort.Slice(ordered, func(i, j int) bool {
		if !ordered[i].Started.Equal(ordered[j].Started) {
			return ordered[i].Started.Before(ordered[j].Started)
		}
		return ordered[i].ID < ordered[j].ID
	})
	contentViews := map[string]int{}
	by := map[string]*visitGroup{}
	groups := []*visitGroup{}
	for _, fact := range ordered {
		if !fact.Count || fact.Content == "" && s.Config.validateRoute(fact.Route) != nil {
			continue
		}
		material := visitContentKey(VisitContent{ID: fact.Content, Version: fact.Version, Route: fact.Route})
		contentViews[fact.Visitor+"\x00"+material]++
		visitor := visitors[fact.Visitor]
		if visitor == nil || !visitorListed(*visitor, f) {
			continue
		}
		// A session may remain active across Beijing midnight. Split it before
		// material folding so visibility and progress stay on their natural day.
		day := fact.Started.In(visitZone).Format("2006-01-02")
		id := fact.Session + ":" + material + ":" + day
		g := by[id]
		if g == nil {
			g = &visitGroup{
				Visit: Visit{
					ID: id, Started: fact.Started, Visitor: *visitor,
					Content: VisitContent{ID: fact.Content, Version: fact.Version, Route: fact.Route},
				},
				session: fact.Session, owner: fact.Owner, end: fact.Started,
				share: fact.Share, attribution: fact.Attribution,
			}
			by[id] = g
			groups = append(groups, g)
		}
		if fact.Last.After(g.end) {
			g.end = fact.Last
		}
		if fact.Ended != nil && fact.Ended.After(g.end) {
			g.end = *fact.Ended
		}
		g.Visible += fact.Visible
		g.views = append(g.views, fact.ID)
	}
	for _, g := range groups {
		g.ContentViews = contentViews[g.Visitor.Key+"\x00"+visitContentKey(g.Content)]
	}
	return groups
}

func visitContentKey(content VisitContent) string {
	if content.ID == "" {
		return "page:" + content.Route
	}
	return contentKey(content.ID, content.Version)
}

// sortTime is the latest activity a card represents. Legacy session cards sort
// by their start; batch/day cards sort by their last visit so a long tail does
// not sink below a newer short visit.
func (g *visitGroup) sortTime() time.Time {
	if !g.end.IsZero() {
		return g.end
	}
	return g.Started
}

// groupEnd is the last moment covered by a legacy session card.
func (g *visitGroup) groupEnd() time.Time {
	if !g.end.IsZero() {
		return g.end
	}
	return g.Started.Add(time.Duration(g.Visible) * time.Millisecond)
}

// mergeVisitGroups folds session×material cards into one card per visitor:
// batch mode merges continuous visits whose inactivity gap is at most
// visitBatchGap, across materials and share entries; day mode merges the same
// visitor's visits inside one Beijing calendar day.
func mergeVisitGroups(groups []*visitGroup, mode string) []*visitGroup {
	ordered := append([]*visitGroup{}, groups...)
	sort.Slice(ordered, func(i, j int) bool {
		if !ordered[i].Started.Equal(ordered[j].Started) {
			return ordered[i].Started.Before(ordered[j].Started)
		}
		return ordered[i].ID < ordered[j].ID
	})
	byKey := map[string]*visitGroup{}
	out := []*visitGroup{}
	for _, src := range ordered {
		day := src.Started.In(visitZone).Format("2006-01-02")
		// A new Beijing natural day always starts a new card, including in the
		// default 30-minute batch view.
		key := src.Visitor.Key + ":" + day
		batch := byKey[key]
		if batch == nil || mode == "batch" && src.Started.Sub(batch.end) > visitBatchGap {
			batch = newVisitBatch(src, mode)
			byKey[key] = batch
			out = append(out, batch)
		}
		batch.addVisit(src)
	}
	for _, batch := range out {
		batch.finalizeBatch()
	}
	return out
}

func newVisitBatch(src *visitGroup, mode string) *visitGroup {
	batch := &visitGroup{
		Visit: Visit{
			ID:      "batch:" + src.Visitor.Key + ":" + src.ID,
			Started: src.Started,
			Visitor: src.Visitor,
			Group:   mode,
		},
		owner:       src.owner,
		share:       src.share,
		attribution: src.attribution,
		end:         src.groupEnd(),
	}
	if mode == "day" {
		day := src.Started.In(visitZone).Format("2006-01-02")
		batch.ID = "day:" + src.Visitor.Key + ":" + day
		batch.Date = day
	}
	return batch
}

func (b *visitGroup) addVisit(src *visitGroup) {
	b.sessions = appendUnique(b.sessions, src.session)
	if src.Started.Before(b.Started) {
		b.Started = src.Started
	}
	if end := src.groupEnd(); end.After(b.end) {
		b.end = end
	}
	var material *visitMaterialGroup
	for _, candidate := range b.materials {
		if visitContentKey(candidate.content) == visitContentKey(src.Content) {
			material = candidate
			break
		}
	}
	if material == nil {
		material = &visitMaterialGroup{content: src.Content, started: src.Started, ended: src.groupEnd()}
		b.materials = append(b.materials, material)
	}
	if src.Started.Before(material.started) {
		material.started = src.Started
	}
	if end := src.groupEnd(); end.After(material.ended) {
		material.ended = end
	}
	material.visible += src.Visible
	// ContentViews is already cumulative for the whole filter window, so the
	// same material must keep the maximum instead of being added again.
	if src.ContentViews > material.pageViews {
		material.pageViews = src.ContentViews
	}
	material.views = append(material.views, src.views...)
}

func (b *visitGroup) finalizeBatch() {
	if len(b.materials) == 0 {
		return
	}
	sort.SliceStable(b.materials, func(i, j int) bool {
		if b.materials[i].visible != b.materials[j].visible {
			return b.materials[i].visible > b.materials[j].visible
		}
		return b.materials[i].started.Before(b.materials[j].started)
	})
	b.Content = b.materials[0].content
	b.Visible = 0
	b.ContentViews = 0
	for _, material := range b.materials {
		b.Visible += material.visible
		b.ContentViews += material.pageViews
		if material.ended.After(b.end) {
			b.end = material.ended
		}
	}
	b.VisitCount = len(b.sessions)
	ended := b.end
	b.Ended = &ended
}

func visitSourceMatches(source VisitSource, channel string) bool {
	switch channel {
	case "", "all":
		return true
	case "app_message", "timeline":
		return source.Kind == "share" && source.Channel == channel
	case "unknown":
		return source.Kind == "unknown" || source.Kind == "share" && source.Channel == ""
	default:
		return source.Kind == channel
	}
}

// entryShare is an authorized entry share with the channel its sharer reported.
type entryShare struct {
	share   Share
	channel string
}

// sourceOf classifies an entry share. A share record that is gone or belongs
// to an unauthorized owner still reads as a share with no channel.
func sourceOf(id string, shares map[string]entryShare, attribution ...string) VisitSource {
	if id == "" {
		if len(attribution) > 0 && attribution[0] != "" && attribution[0] != "direct" {
			return VisitSource{Kind: "unknown", Reason: attribution[0]}
		}
		return VisitSource{Kind: "direct"}
	}
	es, ok := shares[id]
	if !ok {
		return VisitSource{Kind: "share"}
	}
	if es.share.Origin == "console" || es.share.Origin == "" && es.share.Session == "" {
		return VisitSource{Kind: "code_link"}
	}
	return VisitSource{Kind: "share", Channel: es.channel}
}

// entryShares resolves the given groups' entry shares inside the authorized
// owners. Stored channels need no intent upload; legacy rows may fall back to
// a validated intent in the sharer's session (whose event index is the entry share).
func (s *Service) entryShares(r Repository, scope Scope, f Filter, groups []*visitGroup) (map[string]entryShare, error) {
	out := map[string]entryShare{}
	ids := []string{}
	for _, g := range groups {
		if g.share != "" {
			ids = appendUnique(ids, g.share)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	owners := permittedOwners(scope, f.Owner)
	rows, err := scopedRecords(r, "share", RecordQuery{Owners: owners, Shares: ids, AtThrough: f.AsOf})
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	sessions := []string{}
	for _, row := range rows {
		var sh Share
		if json.Unmarshal(row.Payload, &sh) != nil {
			return nil, ErrUnavailable
		}
		if !wanted[sh.ID] || !scope.Allows(row.Owner) || sh.Owner != row.Owner || sh.Sharer != row.Visitor || sh.ID != row.Share {
			continue
		}
		channel := sh.Channel
		if !validShareChannel(channel) {
			channel = ""
		}
		out[sh.ID] = entryShare{share: sh, channel: channel}
		if channel == "" && sh.Session != "" {
			sessions = appendUnique(sessions, sh.Session)
		}
	}
	if len(sessions) == 0 {
		return out, nil
	}
	// Read the whole sharer session: a slow device clock can date an accepted
	// share_intent well before its share row, so the share time is no bound.
	events, err := scopedRecords(r, "event", RecordQuery{Owners: owners, Sessions: sessions, Types: []string{"share_intent"}, AtThrough: f.AsOf})
	if err != nil {
		return nil, err
	}
	for _, row := range events {
		var ev Event
		if json.Unmarshal(row.Payload, &ev) != nil {
			return nil, ErrUnavailable
		}
		es, ok := out[ev.Share]
		// Same snapshot rule as the fact reduction: an intent uploaded after
		// as_of must not change a pinned page's source or filter membership.
		if !ok || es.channel != "" || ev.Received.After(f.AsOf) || !shareIntentMatches(es.share, time.Time{}, row, ev) {
			continue
		}
		es.channel = ev.SourceChannel
		out[ev.Share] = es
	}
	return out, nil
}

// attachSources resolves only the served page. A source may have a known
// channel even when its issuer can no longer be shown.
func (s *Service) attachSources(ctx context.Context, r Repository, f Filter, page []*visitGroup, shares map[string]entryShare) error {
	cardsByShare := map[string][]*visitGroup{}
	var sessions []string
	for _, g := range page {
		g.Source = sourceOf(g.share, shares, g.attribution)
		es, ok := shares[g.share]
		if !ok || g.Source.Kind != "share" || es.share.Sharer == "" || es.share.Owner != g.owner {
			continue
		}
		// Older verified visits have no attribution flag and older shares have no origin.
		if (g.attribution != "" && g.attribution != "share") || (es.share.Origin != "" && es.share.Origin != "miniprogram") {
			continue
		}
		cardsByShare[g.share] = append(cardsByShare[g.share], g)
		sessions = append(sessions, es.share.Session)
	}
	meta, err := loadSessionMeta(r, sessions, true, true, false)
	if err != nil {
		return err
	}
	type issuer struct {
		key, currentKey string
		share           Share
	}
	var issuers []issuer
	var visitorKeys []string
	for id := range cardsByShare {
		sh := shares[id].share
		if meta.deleted[sh.Session] {
			continue
		}
		key, currentKey := sh.Sharer, sh.Sharer
		if link, ok := meta.identity[sh.Session]; ok && link.Owner == sh.Owner && strings.HasPrefix(key, "a:") {
			// A pinned snapshot can predate login, but a later privacy deletion still applies.
			currentKey = resolvedMyShareVisitor(meta, Record{Visitor: sh.Sharer, Session: sh.Session}, link.At)
			if !link.At.After(f.AsOf) {
				key = currentKey
			}
		}
		if _, identified := visitorAccount(key); !identified && (!strings.HasPrefix(key, "a:") || len(key) <= 2) {
			continue
		}
		issuers = append(issuers, issuer{key: key, currentKey: currentKey, share: sh})
		visitorKeys = append(visitorKeys, sh.Sharer, currentKey)
	}
	if len(issuers) == 0 {
		return nil
	}
	tombstones, err := scopedRecords(r, "deletion", RecordQuery{IDs: uniqueSorted(visitorKeys)})
	if err != nil {
		return err
	}
	dead := map[string]bool{}
	for _, row := range tombstones {
		dead[row.ID] = true
	}
	operators := map[string]bool{}
	people := map[string]*VisitForwarder{}
	var profileFacts []factView
	for _, issuer := range issuers {
		sh, key := issuer.share, issuer.key
		if dead[sh.Sharer] || dead[issuer.currentKey] {
			continue
		}
		operatorKey := key + "\x00" + sh.Owner
		isOperator, checked := operators[operatorKey]
		if account, ok := visitorAccount(key); ok && !checked && s.IsContentOperator != nil {
			isOperator, err = s.IsContentOperator(sourceReadContext(ctx, r), account, sh.Owner)
			if err != nil {
				return err
			}
			operators[operatorKey] = isOperator
		}
		person := people[key]
		if person == nil {
			person = &VisitForwarder{Key: key}
			people[key] = person
			profileFacts = append(profileFacts, factView{Visitor: key})
		}
		for _, card := range cardsByShare[sh.ID] {
			card.Source.Sharer = person
			if !isOperator {
				card.Source.Forwarder = person
			}
		}
	}
	// Issuer names do not filter or order visits; the cursor revision is based on readers.
	profiles, _, err := s.queryProfiles(ctx, r, profileFacts)
	if err != nil {
		return err
	}
	for key, person := range people {
		person.Nickname, person.State = profiles[key].Nickname, profiles[key].State
	}
	return nil
}

// fillVisitPage resolves material and reads raw engagement events only for the
// served page, so progress costs at most one page of sessions.
func (s *Service) fillVisitPage(ctx context.Context, r Repository, scope, effective Scope, f Filter, page []*visitGroup) error {
	if len(page) == 0 {
		return nil
	}
	sessions := []string{}
	for _, g := range page {
		sessions = appendUnique(sessions, g.session)
		for _, session := range g.sessions {
			sessions = appendUnique(sessions, session)
		}
	}
	raw, err := s.factsSelected(r, scope, f, factSelection{Sessions: sessions})
	if err != nil {
		return err
	}
	events := map[string][]Event{}
	for _, fact := range raw {
		events[fact.ID] = fact.events
	}
	cache := map[string]VisitContent{}
	resolve := func(material VisitContent) (VisitContent, error) {
		key := material.Route + "\x00" + contentKey(material.ID, material.Version)
		if hit, ok := cache[key]; ok {
			return hit, nil
		}
		resolved, err := s.visitedContent(ctx, r, effective, material.ID, material.Version, material.Route)
		if err != nil {
			return VisitContent{}, err
		}
		content := VisitContent{ID: resolved.ID, Version: resolved.Version, Title: resolved.Title, Type: resolved.Type, Status: resolved.Status, Cover: resolved.Cover, Route: resolved.Route, Accessible: resolved.Accessible}
		cache[key] = content
		return content, nil
	}
	viewsOf := func(views []string) [][]Event {
		out := make([][]Event, 0, len(views))
		for _, view := range views {
			out = append(out, events[view])
		}
		return out
	}
	for _, g := range page {
		if len(g.materials) == 0 {
			content, err := resolve(g.Content)
			if err != nil {
				return err
			}
			g.Content = content
			g.Progress = visitProgress(viewsOf(g.views))
			g.Engaged = g.Visible >= engagedVisibleMS || g.ContentViews >= engagedContentViews || g.Progress != nil && g.Progress.Kind == "video" && g.Progress.Percent >= engagedVideoPercent
			continue
		}
		materials := make([]VisitMaterial, 0, len(g.materials))
		for _, material := range g.materials {
			content, err := resolve(material.content)
			if err != nil {
				return err
			}
			progress := visitProgress(viewsOf(material.views))
			materials = append(materials, VisitMaterial{
				Content:   content,
				Started:   material.started,
				Ended:     material.ended,
				Visible:   material.visible,
				PageViews: material.pageViews,
				Progress:  progress,
				Engaged:   material.visible >= engagedVisibleMS || material.pageViews >= engagedContentViews || progress != nil && progress.Kind == "video" && progress.Percent >= engagedVideoPercent,
			})
		}
		materials = mergeVisitMaterials(materials)
		g.Materials = materials
		g.Content = materials[0].Content
		g.Progress = materials[0].Progress
		g.Engaged = materials[0].Engaged
		g.Visible, g.ContentViews = visitMaterialTotals(materials)
	}
	return nil
}

// fillVisitPageSparse is the degraded enrichment path: it resolves material
// titles and "看得认真" from aggregate counts, but skips raw video/scroll events.
// The visit grouping stays correct; only the per-card progress is omitted.
func (s *Service) fillVisitPageSparse(ctx context.Context, r Repository, effective Scope, page []*visitGroup) error {
	cache := map[string]VisitContent{}
	resolve := func(material VisitContent) (VisitContent, error) {
		key := material.Route + "\x00" + contentKey(material.ID, material.Version)
		if hit, ok := cache[key]; ok {
			return hit, nil
		}
		resolved, err := s.visitedContent(ctx, r, effective, material.ID, material.Version, material.Route)
		if err != nil {
			return VisitContent{}, err
		}
		content := VisitContent{ID: resolved.ID, Version: resolved.Version, Title: resolved.Title, Type: resolved.Type, Status: resolved.Status, Cover: resolved.Cover, Route: resolved.Route, Accessible: resolved.Accessible}
		cache[key] = content
		return content, nil
	}
	for _, g := range page {
		if len(g.materials) == 0 {
			content, err := resolve(g.Content)
			if err != nil {
				return err
			}
			g.Content = content
			g.Progress = nil
			g.Engaged = g.Visible >= engagedVisibleMS || g.ContentViews >= engagedContentViews
			continue
		}
		materials := make([]VisitMaterial, 0, len(g.materials))
		for _, material := range g.materials {
			content, err := resolve(material.content)
			if err != nil {
				return err
			}
			materials = append(materials, VisitMaterial{
				Content:   content,
				Started:   material.started,
				Ended:     material.ended,
				Visible:   material.visible,
				PageViews: material.pageViews,
				Engaged:   material.visible >= engagedVisibleMS || material.pageViews >= engagedContentViews,
			})
		}
		materials = mergeVisitMaterials(materials)
		g.Materials = materials
		g.Content = materials[0].Content
		g.Progress = nil
		g.Engaged = materials[0].Engaged
		g.Visible, g.ContentViews = visitMaterialTotals(materials)
	}
	return nil
}

// visitMaterialTotals recomputes a batch card's totals after duplicate rows
// were merged. A duplicate's page views are cumulative per content ID, so the
// merged row keeps the maximum instead of double counting.
func visitMaterialTotals(materials []VisitMaterial) (visible int64, views int) {
	for _, material := range materials {
		visible += material.Visible
		views += material.PageViews
	}
	return visible, views
}

// mergeVisitMaterials collapses the same material republished under another
// content ID. Title alone is not enough (generic titles like "新闽派" are
// common), so require the same normalized title and the same cover media/URL.
// Same title with a different cover stays separate.
func mergeVisitMaterials(materials []VisitMaterial) []VisitMaterial {
	if len(materials) < 2 {
		return materials
	}
	out := make([]VisitMaterial, 0, len(materials))
	for _, material := range materials {
		key := visitMaterialDedupeKey(material)
		merged := false
		if key != "" {
			for i := range out {
				if visitMaterialDedupeKey(out[i]) == key {
					out[i] = mergeVisitMaterialRow(out[i], material)
					merged = true
					break
				}
			}
		}
		if !merged {
			out = append(out, material)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Visible != out[j].Visible {
			return out[i].Visible > out[j].Visible
		}
		return out[i].Started.Before(out[j].Started)
	})
	return out
}

func visitMaterialDedupeKey(material VisitMaterial) string {
	title := strings.Join(strings.Fields(strings.ReplaceAll(material.Content.Title, "\u3000", " ")), " ")
	cover := ""
	if material.Content.Cover != nil {
		cover = material.Content.Cover.URL
		if cover == "" {
			cover = material.Content.Cover.ID
		}
	}
	if title == "" || cover == "" {
		return ""
	}
	return title + "\x00" + cover
}

func mergeVisitMaterialRow(a, b VisitMaterial) VisitMaterial {
	if b.Visible > a.Visible {
		a, b = b, a
	}
	if b.Started.Before(a.Started) {
		a.Started = b.Started
	}
	if b.Ended.After(a.Ended) {
		a.Ended = b.Ended
	}
	a.Visible += b.Visible
	if b.PageViews > a.PageViews {
		a.PageViews = b.PageViews
	}
	a.Engaged = a.Engaged || b.Engaged
	if a.Progress == nil || b.Progress != nil && b.Progress.Percent > a.Progress.Percent {
		a.Progress = b.Progress
	}
	return a
}

// visitProgress mirrors the material card's video reduction on one visit:
// per media the peak cumulative unique coverage against its duration, plus
// replays from the accepted watch deltas. Without video it reports the
// deepest scroll.
func visitProgress(views [][]Event) *VisitProgress {
	peak := map[string][2]int64{}
	var watched int64
	var scroll float64
	for _, events := range views {
		for _, ev := range events {
			switch {
			case ev.Type == "scroll_depth" && ev.Scroll > scroll:
				scroll = ev.Scroll
			case (ev.Type == "video_progress" || ev.Type == "video_state") && ev.Media != "" && ev.Duration > 0:
				current := peak[ev.Media]
				if ev.Unique > current[0] {
					current[0] = ev.Unique
				}
				if ev.Duration > current[1] {
					current[1] = ev.Duration
				}
				peak[ev.Media] = current
				watched += ev.Watch
			}
		}
	}
	var unique, duration int64
	for _, p := range peak {
		unique += p[0]
		duration += p[1]
	}
	if duration > 0 {
		out := &VisitProgress{Kind: "video", Percent: int(math.Min(100, math.Round(float64(unique)*100/float64(duration))))}
		if plays := int(watched / duration); plays >= minReportedPlays {
			out.Plays = plays
		}
		return out
	}
	if scroll > 0 {
		return &VisitProgress{Kind: "article", Percent: int(math.Min(100, math.Round(scroll)))}
	}
	return nil
}
