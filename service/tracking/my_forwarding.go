package tracking

import (
	"encoding/json"
	"sort"
	"time"
)

// CustomerForwarding concerns cards issued BY the selected customer. The
// existing share_count describes the cards they came IN through. Do not add
// downstream traffic to the customer's own views, duration or intent.
type CustomerForwarding struct {
	Initiated      int             `json:"initiated"`
	Identified     int             `json:"identified_count"`
	Anonymous      int             `json:"anonymous_count"`
	Views          int             `json:"view_count"`
	SameCardOthers int             `json:"same_card_others,omitempty"`
	FirstAccounts  int             `json:"first_accounts"`
	Partial        bool            `json:"partial,omitempty"`
	Recent         []ForwardedCard `json:"recent"`
	CardCount      int             `json:"card_count"`
}

type ForwardedCard struct {
	Title       string     `json:"title"`
	Channel     string     `json:"channel,omitempty"`
	Version     int        `json:"version"`
	InitiatedAt *time.Time `json:"initiated_at,omitempty"`
	LastView    *time.Time `json:"last_view,omitempty"`
	Visitors    int        `json:"visitor_count"`
	Views       int        `json:"view_count"`
	card        Share
}

// DailyForwarding is a workbench-only prompt, never a message to the customer.
// Only the already visible issuer can be opened. No downstream profiles leave
// the service, even if two different customers used the same card.
type DailyForwarding struct {
	Visitor    string    `json:"visitor_key"`
	Nickname   string    `json:"nickname,omitempty"`
	Identified int       `json:"identified_count"`
	Anonymous  int       `json:"anonymous_count"`
	Views      int       `json:"view_count"`
	Latest     time.Time `json:"last_view"`
}

// A card must come from the same visitor's visible reading session and
// edition. A copied WeChat message retains the old share ID, so cannot meet
// this match for the person who copied it. An upstream share alone does not
// convey permission to see what happened on the customer's new card.
type forwardOrigin struct {
	account, owner, session, parent, route, content string
	version                                         int
}
type forwardOrigins map[forwardOrigin]bool

func customerForwardOrigins(allowed map[string]bool, visitor string, a *myVisitorAccumulator) forwardOrigins {
	if _, ok := visitorAccount(visitor); !ok || a == nil {
		return nil
	}
	var out forwardOrigins
	for _, v := range a.entries {
		if !allowed[v.owner] || v.Session == "" || v.Content == "" || v.Version <= 0 ||
			(v.Route != publishedReaderRoute && v.Route != projectCollectionReaderRoute) {
			continue
		}
		if out == nil {
			out = forwardOrigins{}
		}
		out[forwardOrigin{visitor, v.owner, v.Session, v.ShareID, v.Route, v.Content, v.Version}] = true
	}
	return out
}

func (o forwardOrigins) matches(sh Share) bool {
	return sh.ID != "" && sh.Origin == "miniprogram" && !sh.Revoked && sh.ID != sh.Parent &&
		o[forwardOrigin{sh.Sharer, sh.Owner, sh.Session, sh.Parent, sh.Route, sh.Content, sh.Version}]
}

func forwardingOwners(scope Scope, f Filter) map[string]bool {
	out := map[string]bool{}
	for _, owner := range contentOwners(scope, f.Owner) {
		out[owner] = true
	}
	return out
}

// Both sides of a same-card comparison require the same proof as a
// downstream open. Neither a shared ID alone nor a page reached later in
// the session is enough.
func verifiedCardOpen(item *myShareScanEvent, sh Share) bool {
	ev := &item.ev
	return ev.Type == "page_view" && ev.View != "" && ev.Attribution == "share" &&
		sh.ID != "" && sh.ID == ev.Share && sh.ID == item.row.Share && sh.Origin == "miniprogram" && !sh.Revoked &&
		sh.Sharer != "" && sh.Sharer != item.visitor && item.visitor != "" && sh.Owner == item.row.Owner &&
		ev.Session != "" && item.row.Session == ev.Session && sh.Session != "" && sh.Session != ev.Session &&
		sh.Route == ev.Route && sh.Content == ev.Content && sh.Version == ev.Version &&
		!sh.issuedAt.IsZero() && !ev.Occurred.Before(sh.issuedAt) && !ev.Received.Before(sh.issuedAt) && ev.Occurred.Before(sh.Expires)
}

// The incoming channel filter applies to the customer's own reading, not
// to the channel they chose when sharing. Only an accepted page view of
// the card's exact target is a downstream open. Never walk parent links.
func eachCardOpen(events []myShareScanEvent, shares map[string]Share, f Filter, visit func(Share, string, *Event)) {
	seen := map[string]bool{}
	for i := range events {
		row := &events[i]
		e := &row.ev
		if e.Type != "page_view" || e.Share == "" || seen[e.View] || !within(e.Occurred, f) {
			continue
		}
		sh, ok := shares[e.Share]
		if !ok || !verifiedCardOpen(row, sh) {
			continue
		}
		seen[e.View] = true
		visit(sh, row.visitor, e)
	}
}

const (
	maxDailyForwarding = 20
	maxRecentCards     = 5
	maxForwardEvents   = 500
)

// This is a projection of the same authorized snapshot used for the
// customer list. No extra database scan or per-visitor request is needed.
func (out *List) dailyForwarding(scope Scope, f Filter, events []myShareScanEvent, shares map[string]Share, display myVisitorAggregates, visible map[string]string) {
	day := businessDay(f.AsOf)
	if out.EventsTruncated || len(visible) == 0 || !f.End.After(day) || len(shares) == 0 {
		return
	}
	owners := forwardingOwners(scope, f)
	cache := map[string]forwardOrigins{}
	origin := func(key string) forwardOrigins {
		if _, ok := visible[key]; !ok {
			return nil
		}
		if o, ok := cache[key]; ok {
			return o
		}
		cache[key] = customerForwardOrigins(owners, key, display.visitors[key])
		return cache[key]
	}
	if f.Start.Before(day) {
		f.Start = day
	}
	byIssuer := map[string]*DailyForwarding{}
	seen := map[[2]string]bool{}
	eachCardOpen(events, shares, f, func(sh Share, reader string, ev *Event) {
		if !origin(sh.Sharer).matches(sh) {
			return
		}
		at := ev.Occurred
		item := byIssuer[sh.Sharer]
		if item == nil {
			item = &DailyForwarding{Visitor: sh.Sharer, Nickname: visible[sh.Sharer]}
			byIssuer[sh.Sharer] = item
		}
		item.Views++
		if item.Latest.Before(at) {
			item.Latest = at
		}
		k := [2]string{sh.Sharer, reader}
		if seen[k] {
			return
		}
		seen[k] = true
		if _, ok := visitorAccount(reader); ok {
			item.Identified++
		} else {
			item.Anonymous++
		}
	})
	for _, item := range byIssuer {
		out.ForwardingToday = append(out.ForwardingToday, *item)
	}
	sort.Slice(out.ForwardingToday, func(i, j int) bool {
		a, b := out.ForwardingToday[i], out.ForwardingToday[j]
		if a.Latest.Equal(b.Latest) {
			return a.Visitor < b.Visitor
		}
		return a.Latest.After(b.Latest)
	})
	out.ForwardingCustomers = len(out.ForwardingToday)
	if len(out.ForwardingToday) > maxDailyForwarding {
		out.ForwardingToday = out.ForwardingToday[:maxDailyForwarding]
	}
}

// The event's indexed share is the incoming card. Its payload names the
// outgoing card, which can have been preheated before the gesture. Read
// only this account's gestures and the corresponding cards, plus
// non-prepared cards. Never query the administrator's full visitor report.
func customerInitiations(r Repository, owners []string, f Filter, origins forwardOrigins, add func(Share, time.Time)) (bool, error) {
	window := RecordQuery{Owners: owners, VisitorKeys: []string{f.Visitor}, ExactVisitors: true,
		AtFrom: f.Start, AtBefore: f.End, AtThrough: f.AsOf, Descending: true, Limit: maxForwardEvents + 1}
	partial := false
	bounded := func(kind string, q RecordQuery) ([]Record, error) {
		rows, err := pageRecords(r, kind, q)
		if len(rows) > maxForwardEvents {
			partial = true
			rows = rows[:maxForwardEvents]
		}
		return rows, err
	}
	query := window
	query.Types = []string{"share_intent"}
	gestures, err := bounded("event", query)
	if err != nil {
		return false, err
	}
	type gesture struct {
		row Record
		ev  Event
	}
	byCard := map[string][]gesture{}
	ids := []string{}
	for _, row := range gestures {
		var ev Event
		if json.Unmarshal(row.Payload, &ev) != nil || ev.Type != "share_intent" || ev.Share == "" || excludedMyShareEvent(ev) ||
			ev.Received.After(f.AsOf) || !within(ev.Occurred, f) {
			continue
		}
		if _, exists := byCard[ev.Share]; !exists {
			ids = append(ids, ev.Share)
		}
		byCard[ev.Share] = append(byCard[ev.Share], gesture{row, ev})
	}
	var prepared []Record
	if len(ids) > 0 {
		query = window
		query.AtFrom = time.Time{}
		query.Shares = ids
		prepared, err = bounded("share", query)
		if err != nil {
			return false, err
		}
	}
	query = window
	query.ExcludePreparedShares = true
	plain, err := bounded("share", query)
	if err != nil {
		return false, err
	}
	for _, row := range append(prepared, plain...) {
		var sh Share
		if json.Unmarshal(row.Payload, &sh) != nil || sh.Sharer != row.Visitor || sh.Owner != row.Owner ||
			sh.ID != row.Share || sh.Session != row.Session || !origins.matches(sh) {
			continue
		}
		if !sh.Prepared {
			if within(row.At, f) {
				add(sh, row.At)
			}
			continue
		}
		for _, g := range byCard[sh.ID] {
			if shareIntentMatches(sh, row.At, g.row, g.ev) && g.row.Share == sh.Parent && g.ev.Occurred.Before(sh.Expires) {
				add(sh, g.ev.Occurred)
			}
		}
	}
	return partial, nil
}

func (c ForwardedCard) latest() time.Time {
	if c.LastView != nil {
		return *c.LastView
	}
	return *c.InitiatedAt
}

func customerForwarding(r Repository, scope Scope, f Filter, a *myVisitorAccumulator, events []myShareScanEvent, shares map[string]Share, truncated bool) (*CustomerForwarding, error) {
	owners := forwardingOwners(scope, f)
	origins := customerForwardOrigins(owners, f.Visitor, a)
	if len(origins) == 0 {
		return nil, nil
	}
	out := &CustomerForwarding{Recent: []ForwardedCard{}}
	cards := map[string]*ForwardedCard{}
	cardFor := func(sh Share) *ForwardedCard {
		if cards[sh.ID] == nil {
			c := &ForwardedCard{card: sh, Version: sh.Version}
			if validShareChannel(sh.Channel) {
				c.Channel = sh.Channel
			}
			cards[sh.ID] = c
		}
		return cards[sh.ID]
	}
	partial, err := customerInitiations(r, contentOwners(scope, f.Owner), f, origins, func(sh Share, at time.Time) {
		c := cardFor(sh)
		if c.InitiatedAt == nil {
			out.Initiated++
		}
		if c.InitiatedAt == nil || at.Before(*c.InitiatedAt) {
			c.InitiatedAt = &at
		}
	})
	if err != nil {
		return nil, err
	}
	out.Partial = partial || truncated
	// First means first observed public view in the selected period across
	// authorized works and channels. Never infer a lifetime acquisition.
	first := map[string]string{}
	incoming := map[string]bool{}
	if !out.Partial {
		for i := range events {
			row := &events[i]
			ev := &row.ev
			if ev.Type != "page_view" || ev.View == "" || !owners[row.row.Owner] || !within(ev.Occurred, f) {
				continue
			}
			if row.visitor == f.Visitor && a.entries[ev.View] != nil && verifiedCardOpen(row, shares[ev.Share]) {
				incoming[ev.Share] = true
			}
			if first[row.visitor] == "" {
				first[row.visitor] = ev.View
			}
		}
	}
	readers := map[string]bool{}
	perCard := map[[2]string]bool{}
	// The same original may also have been sent directly to other people.
	// Never treat those opens as evidence of a gesture by this customer.
	others := map[string]bool{}
	eachCardOpen(events, shares, f, func(sh Share, reader string, ev *Event) {
		if incoming[sh.ID] && reader != f.Visitor {
			others[reader] = true
		}
		if !origins.matches(sh) {
			return
		}
		c := cardFor(sh)
		c.Views++
		at := ev.Occurred
		c.LastView = &at
		out.Views++
		k := [2]string{sh.ID, reader}
		if !perCard[k] {
			perCard[k] = true
			c.Visitors++
		}
		if readers[reader] {
			return
		}
		readers[reader] = true
		if _, ok := visitorAccount(reader); ok {
			out.Identified++
			if first[reader] == ev.View {
				out.FirstAccounts++
			}
		} else {
			out.Anonymous++
		}
	})
	out.SameCardOthers = len(others)
	out.CardCount = len(cards)
	for _, c := range cards {
		out.Recent = append(out.Recent, *c)
	}
	sort.Slice(out.Recent, func(i, j int) bool {
		a, b := out.Recent[i], out.Recent[j]
		if a.latest().Equal(b.latest()) {
			return a.card.ID < b.card.ID
		}
		return a.latest().After(b.latest())
	})
	if len(out.Recent) > maxRecentCards {
		out.Recent = out.Recent[:maxRecentCards]
	}
	return out, nil
}
