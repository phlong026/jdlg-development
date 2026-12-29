package tracking

import (
	"context"
	"time"
)

type MyListReader func(*Service, context.Context, Scope, int64, Filter) (List, error)

// A dashboard read has multiple bounded stages. Use one read-only snapshot
// per list instead of opening a transaction for every metadata batch. Keep
// each stage's row and byte budget, and never allow writes through this store.
type dashboardSnapshot struct{ source *sqlRepo }

func (snapshot dashboardSnapshot) Transaction(context.Context, string, func(Repository) error) error {
	return ErrUnavailable
}

func (snapshot dashboardSnapshot) ReadTransaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	if tenant != snapshot.source.tenant || !snapshot.source.readOnly {
		return ErrUnavailable
	}
	repo := *snapshot.source
	repo.ctx = ctx
	if err := fn(&repo); err != nil {
		return err
	}
	return repo.budget.err
}

func (s *Service) readMyList(ctx context.Context, scope Scope, f Filter, load MyListReader) (List, error) {
	if _, ok := s.Store.(*SQLStore); !ok {
		return load(s, ctx, scope, scope.Actor, f)
	}
	var out List
	err := s.readTransaction(ctx, func(r Repository) error {
		copy := *s
		copy.Store = dashboardSnapshot{r.(*sqlRepo)}
		var err error
		out, err = load(&copy, sourceReadContext(ctx, r), scope, scope.Actor, f)
		return err
	})
	return out, err
}

// An optional summary must not tie up the pool on a large account. Overflow,
// contention and long scans retain the independent, fully authorized request.
var initialSummarySlots = make(chan struct{}, 2)

func (s *Service) ReadMyDashboard(ctx context.Context, scope Scope, f Filter, load MyListReader) (List, *List, error) {
	if !f.ReadPage || !f.RecentOnly || f.ReadSummary || f.Cursor != "" {
		out, err := s.readMyList(ctx, scope, f, load)
		return out, nil, err
	}
	select {
	case initialSummarySlots <- struct{}{}:
	default:
		out, err := s.readMyList(ctx, scope, f, load)
		return out, nil, err
	}
	if f.AsOf.IsZero() {
		f.AsOf = s.Now()
	}
	summaryCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ready := make(chan *List, 1)
	go func() {
		defer func() { <-initialSummarySlots }()
		bounded := *s
		bounded.Config.VisitFeedEventCap = min(s.visitFeedEventCap(), 512)
		query := f
		query.RecentOnly, query.ReadPage, query.ReadSummary = false, false, true
		result, err := bounded.readMyList(summaryCtx, scope, query, load)
		if err != nil || result.EventsTruncated || result.IntentTruncated || result.ProjectActivitiesTruncated {
			ready <- nil
			return
		}
		ready <- &result
	}()
	page, err := s.readMyList(ctx, scope, f, load)
	if err != nil {
		return page, nil, err
	}
	select {
	case summary := <-ready:
		return page, summary, nil
	case <-ctx.Done():
		return List{}, nil, ctx.Err()
	case <-time.After(6 * time.Millisecond):
		return page, nil, nil
	}
}
