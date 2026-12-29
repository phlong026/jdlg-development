package tracking

import (
	"context"
	"testing"
	"time"
)

func TestDashboardSlowSummaryDoesNotBlockFirstPage(t *testing.T) {
	s, _, scope, now := reviewFixture()
	scope.Actor = 11
	cancelled := make(chan struct{})
	reader := func(_ *Service, ctx context.Context, _ Scope, _ int64, f Filter) (List, error) {
		if f.ReadSummary {
			<-ctx.Done()
			close(cancelled)
			return List{}, ctx.Err()
		}
		return List{Snapshot: Snapshot{AsOf: f.AsOf}, ReadPage: true, SummaryPending: true}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	page, summary, err := s.ReadMyDashboard(ctx, scope, Filter{ReadPage: true, RecentOnly: true}, reader)
	if err != nil || !page.AsOf.Equal(now) || summary != nil || !page.SummaryPending {
		t.Fatalf("page not independently usable: %v", err)
	}
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("summary not cancelled")
	}
}
func TestDashboardPrivateRowsAndMetadata(t *testing.T) {
	_, rows, _, now := reviewFixture()
	for _, v := range []Record{
		record("content", "one", "allowed", now, Content{ID: "one", Owner: "allowed"}),
		record("content", "two", "denied", now, Content{ID: "two", Owner: "denied"}),
		record("content_revoked", "two", "denied", now, map[string]any{}),
	} {
		if err := rows.Put(v); err != nil {
			t.Fatal(err)
		}
	}
	got, err := readIDGroups(rows, idGroup{"content", []string{"one", "two"}, []string{"allowed"}}, idGroup{"content_revoked", []string{"one", "two"}, nil}, idGroup{"version", nil, nil})
	if err != nil || len(got[0]) != 1 || got[0][0].ID != "one" || len(got[1]) != 1 || got[1][0].ID != "two" || len(got[2]) != 0 {
		t.Fatalf("incorrect scope: %v %v", got, err)
	}
}
