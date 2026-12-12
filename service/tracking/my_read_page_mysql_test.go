package tracking

import (
	"database/sql"
	"fmt"
	"math"
	"net"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// The million-event fixture is deliberately separate from normal DB tests.
// It contains 50,000 distinct opens, each followed by 19 five-second heartbeats.
func millionReadFixture(b testing.TB) (*Service, Scope, time.Time) {
	b.Helper()
	dsn := os.Getenv("JDLG_OPEN_MYSQL_DSN")
	if dsn == "" {
		b.Skip("requires isolated million-event fixture")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		b.Fatal("invalid MySQL test DSN")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || cfg.Net != "tcp" || (host != "localhost" && host != "127.0.0.1" && host != "::1") {
		b.Fatal("only a local disposable test database is supported")
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		b.Fatal(err)
	}
	db := sql.OpenDB(connector)
	b.Cleanup(func() { db.Close() })
	s, _, scope, now := reviewFixture()
	s.Store, scope.Actor = NewSQLStore(db, 0, 0), 90000
	return s, scope, now
}

// Walk past the old event ceiling and check the original keys, including
// every page boundary. Run separately from the timings on the same fixture.
func TestReadPageMillionMySQL(t *testing.T) {
	s, scope, now := millionReadFixture(t)
	for _, days := range []int{7, 30, 90} {
		f := Filter{ReadPage: true, Start: now.AddDate(0, 0, -days), AsOf: now, Limit: 20}
		count := int(math.Floor((float64(days*86400)-120)/155.52)) + 1
		offset := 0
		for page := 1; ; page++ {
			p, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, f)
			if err != nil {
				t.Fatalf("%dd page %d: %v", days, page, err)
			}
			rows := myVisitFeedItems(t, p)
			if len(rows) != min(20, count-offset) || offset >= count {
				t.Fatalf("%dd page %d offset %d rows %d", days, page, offset, len(rows))
			}
			for _, row := range rows {
				if row.View != fmt.Sprintf("read-%06d", offset) || row.Visible != 95000 {
					t.Fatalf("%dd offset %d view %q visible %d", days, offset, row.View, row.Visible)
				}
				offset++
			}
			if p.Cursor == "" {
				if offset != count {
					t.Fatalf("%dd got %d want %d", days, offset, count)
				}
				t.Logf("%dd: %d pages, %d consecutive opens", days, page, offset)
				break
			}
			f.Cursor = p.Cursor
		}
	}
}

// This tenant has more opens alone than the built-in summary budget.
// Resolve named identities and session deletions before checking the counts.
func TestReadPageAboveCapMySQL(t *testing.T) {
	s, scope, now := millionReadFixture(t)
	s.Config.Tenant, scope.Tenant = "over-limit", "over-limit"
	for _, days := range []int{7, 30} {
		f := Filter{ReadSummary: true, Start: now.AddDate(0, 0, -days), AsOf: now, Limit: 20}
		started := time.Now()
		result, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, f)
		if err != nil || result.ViewCount != 59998 || result.Identified != 300 || result.Anonymous != 0 || !result.EventsTruncated || !result.IntentTruncated {
			t.Fatalf("%dd: opens=%d accounts=%d anonymous=%d partial=%t intent=%t err=%v", days, result.ViewCount, result.Identified, result.Anonymous, result.EventsTruncated, result.IntentTruncated, err)
		}
		t.Logf("%dd: %d partial opens, 300 accounts in %v", days, result.ViewCount, time.Since(started))
		// Both ranges contain the same opens. Walk them once.
		if days != 7 {
			continue
		}
		f.ReadSummary, f.ReadPage = false, true
		offset := 0
		for page := 1; page <= 3001; page++ {
			p, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, f)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range myVisitFeedItems(t, p) {
				if offset == 3 || offset == 59999 {
					offset++
				}
				if row.View != fmt.Sprintf("read-%06d", offset) || row.Visitor.Key != fmt.Sprintf("u:%d", 1+offset%300) {
					t.Fatalf("index=%d view=%q visitor=%q", offset, row.View, row.Visitor.Key)
				}
				offset++
			}
			if p.Cursor == "" {
				if offset != 60021 || page != 3001 {
					t.Fatalf("early end after page %d, offset=%d", page, offset)
				}
				t.Logf("%dd: %d pages and %d visible opens across cutoff", days, page, offset-2)
				break
			}
			if page == 3001 {
				t.Fatal("extra page after the last open")
			}
			f.Cursor = p.Cursor
		}
	}
}

func BenchmarkMyReadPageMillionMySQL(b *testing.B) {
	benchmarkVisitFixture(b, false)
}

func BenchmarkMyReadPageAboveCapMySQL(b *testing.B) {
	benchmarkVisitFixture(b, true)
}

func benchmarkVisitFixture(b *testing.B, overLimit bool) {
	s, scope, now := millionReadFixture(b)
	windows := []int{7, 30, 90}
	if overLimit {
		s.Config.Tenant, scope.Tenant = "over-limit", "over-limit"
		windows = []int{7, 30}
	}
	for _, days := range windows {
		count := int(math.Floor((float64(days*86400)-120)/155.52)) + 1
		if overLimit {
			count = 59998
		}
		for _, mode := range []string{"first", "second", "summary"} {
			b.Run(fmt.Sprintf("%dd/%s", days, mode), func(b *testing.B) {
				f := Filter{ReadPage: mode != "summary", ReadSummary: mode == "summary", Start: now.AddDate(0, 0, -days), AsOf: now, Limit: 20}
				offset := 0
				if mode == "second" {
					first, err := s.MyVisitFeed(b.Context(), scope, scope.Actor, f)
					if err != nil || first.Cursor == "" {
						b.Fatalf("page one: %v", err)
					}
					f.Cursor, offset = first.Cursor, 20
				}
				times := make([]time.Duration, b.N)
				b.ResetTimer()
				for i := range times {
					start := time.Now()
					p, err := s.MyVisitFeed(b.Context(), scope, scope.Actor, f)
					times[i] = time.Since(start)
					if err != nil {
						b.Fatal(err)
					}
					if f.ReadSummary {
						if p.ViewCount != count || p.Identified != 300 || p.EventsTruncated != overLimit || p.IntentTruncated != overLimit || p.Cursor != "" {
							b.Fatalf("opens=%d want=%d people=%d partial=%v intent=%v cursor=%v", p.ViewCount, count, p.Identified, p.EventsTruncated, p.IntentTruncated, p.Cursor != "")
						}
					} else if !p.ReadPage || p.Cursor == "" {
						b.Fatal("missing continuation")
					}
					items := p.Items.([]MyVisitFeedItem)
					if len(items) != 20 {
						b.Fatalf("page size=%d", len(items))
					}
					for j, row := range items {
						seq := offset + j
						if overLimit && seq >= 3 {
							seq++
						} // The fourth opening was removed.
						if row.View != fmt.Sprintf("read-%06d", seq) || f.ReadPage && !overLimit && row.Visible != 95000 {
							b.Fatalf("index=%d view=%q visible=%d", offset+j, row.View, row.Visible)
						}
					}
				}
				b.StopTimer()
				sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
				b.ReportMetric(float64(times[(9*len(times)+9)/10-1])/float64(time.Millisecond), "p90-ms")
			})
		}
	}
}
