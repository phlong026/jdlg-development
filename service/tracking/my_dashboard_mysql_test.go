package tracking

import (
	"fmt"
	"testing"
	"time"
)

// Uses the existing loopback-only million-event fixture. This check performs
// no writes and never needs to fetch the separate 60,000-event summary.
func TestDashboardAboveCapMySQL(t *testing.T) {
	s, scope, now := millionReadFixture(t)
	s.Config.Tenant, scope.Tenant = "over-limit", "over-limit"
	for _, days := range []int{7, 30} {
		f := Filter{RecentOnly: true, ReadPage: true, Start: now.AddDate(0, 0, -days), AsOf: now, Limit: 20}
		for n := 0; n < 30; n++ {
			started := time.Now()
			first, inline, err := s.ReadMyDashboard(t.Context(), scope, f, (*Service).MyVisitFeed)
			elapsed := time.Since(started)
			if err != nil || inline != nil || !first.SummaryPending || first.Cursor == "" || !first.AsOf.Equal(now) {
				t.Fatalf("days=%d err=%v inline=%v need independent summary and a continuation", days, err, inline != nil)
			}
			rows := myVisitFeedItems(t, first)
			if len(rows) != 20 {
				t.Fatalf("days=%d got %d rows", days, len(rows))
			}
			for i, row := range rows {
				offset := i
				if i >= 3 {
					offset++
				} // The fixture tombstones open 3.
				if row.View != fmt.Sprintf("read-%06d", offset) || row.Visitor.Key != fmt.Sprintf("u:%d", 1+offset%300) {
					t.Fatalf("days=%d row=%d unexpected view or account", days, i)
				}
			}
			t.Logf("days=%d trial=%d rows=20 independent_summary=true first_us=%d", days, n, elapsed.Microseconds())
		}
	}
}
