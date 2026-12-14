package tracking

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// Reproduce the public event limit on an opt-in loopback MySQL connection.
// The table is session-local. Setup, page-two and split checks are untimed.
func BenchmarkMyVisitFeedLargeMySQL(b *testing.B) {
	db, setup := mysqlTempRecords(b)
	s, _, scope, now := reviewFixture()
	s.Store, scope.Actor = NewSQLStore(db, 0, 0), 90000
	const opens = 30100
	for i := 0; i < opens; i += 100 {
		rows := reviewStore{}
		for j := i; j < i+100; j++ {
			at := now.Add(-time.Duration(j+1) * (29 * 24 * time.Hour / opens))
			visitPV(rows, fmt.Sprintf("read-%06d", j), "one", fmt.Sprintf("u:%d", 1+j%300),
				fmt.Sprintf("session-%06d", j), fmt.Sprintf("work-%03d", j%40), "", at, 3000)
		}
		var values []string
		var args []any
		for _, r := range rows {
			values = append(values, "(?,?,?,?,?,?,?,?,?,?)")
			args = append(args, scope.Tenant, r.Kind, r.ID, r.Owner, r.Visitor, r.Session, r.Content, r.Share, r.At.UTC().Format("2006-01-02 15:04:05.999999"), string(r.Payload))
		}
		if _, err := db.ExecContext(setup, "INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,visitor_key,session_id,content_id,share_id,occurred_at,payload) VALUES "+strings.Join(values, ","), args...); err != nil {
			b.Fatal(err)
		}
	}
	for _, days := range []int{7, 30} {
		for _, preview := range []bool{true, false} {
			b.Run(fmt.Sprintf("%dd/preview=%t", days, preview), func(b *testing.B) {
				f := Filter{Start: now.AddDate(0, 0, -days), AsOf: now, Limit: 20, RecentOnly: preview}
				times := make([]time.Duration, b.N)
				var page List
				b.ResetTimer()
				for i := range times {
					start := time.Now()
					var err error
					page, err = s.MyVisitFeed(b.Context(), scope, scope.Actor, f)
					times[i] = time.Since(start)
					if err != nil {
						b.Fatal(err)
					}
				}
				b.StopTimer()
				sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
				b.ReportMetric(float64(times[(len(times)*9+9)/10-1])/float64(time.Millisecond), "p90-ms")
				items := page.Items.([]MyVisitFeedItem)
				if len(items) != 20 || page.SummaryPending != preview {
					b.Fatal("incomplete first page")
				}
				if !preview {
					if page.ViewCount != min(30000, days*opens/29) || page.EventsTruncated != (days == 30) || !page.IntentTruncated || page.Cursor == "" {
						b.Fatalf("count=%d events truncated=%t intent truncated=%t", page.ViewCount, page.EventsTruncated, page.IntentTruncated)
					}
					f.Cursor = page.Cursor
					next, err := s.MyVisitFeed(b.Context(), scope, scope.Actor, f)
					if err != nil || len(next.Items.([]MyVisitFeedItem)) != 20 {
						b.Fatalf("page two: %v", err)
					}
					items = append(items, next.Items.([]MyVisitFeedItem)...)
				}
				for j, item := range items {
					if item.View != fmt.Sprintf("read-%06d", j) {
						b.Fatalf("wrong visit at offset %d", j)
					}
				}
			})
		}
	}
	split := now.AddDate(0, 0, -7)
	found := map[string]bool{}
	for _, f := range []Filter{{Start: now.AddDate(0, 0, -30), End: split, AsOf: now}, {Start: split, End: now, AsOf: now}} {
		reads, err := s.readMyVisits(b.Context(), scope, scope.Actor, f)
		if err != nil || reads.truncated || !reads.intentTruncated {
			b.Fatalf("split: %v partial=%t intent=%t", err, reads.truncated, reads.intentTruncated)
		}
		for _, v := range reads.display.visitors {
			for _, entry := range v.entries {
				if found[entry.View] {
					b.Fatal("duplicate visit across windows")
				}
				found[entry.View] = true
			}
		}
	}
	if len(found) != opens {
		b.Fatalf("split count=%d", len(found))
	}
	for j := 0; j < opens; j++ {
		if !found[fmt.Sprintf("read-%06d", j)] {
			b.Fatalf("missing visit %d", j)
		}
	}
}
