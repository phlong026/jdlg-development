package tracking

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"slices"
	"testing"
	"time"
)

// Seek to known existing openings from testdata/seed_visit_opens.go. Build a
// valid client cursor once, then run the full feed including validation,
// identity, deletions, dwell calculation and the next cursor on every request.
func deepVisitPage(t *testing.T, samples int) {
	s, scope, now := millionReadFixture(t)
	db := s.Store.(*SQLStore).DB
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	previous := func() int64 {
		var name string
		var n int64
		if err := db.QueryRowContext(t.Context(), "SHOW SESSION STATUS LIKE 'Handler_read_prev'").Scan(&name, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, tc := range []struct{ days, offset int }{{30, 10000}, {90, 40000}} {
		f := Filter{ReadPage: true, Start: now.AddDate(0, 0, -tc.days), AsOf: now, Limit: 20}
		normalized, err := s.normalizeMyVisitFilter(f)
		if err != nil {
			t.Fatal(err)
		}
		normalized.CreatedWindow = false
		normalized.RecentOnly = false
		_, sig, err := s.readCursor(t.Context(), normalized, scope, scope.Actor, nil)
		if err != nil {
			t.Fatal(err)
		}
		index := tc.offset - 1
		position := readPosition{At: now.Add(-120*time.Second - time.Duration(index)*155520*time.Millisecond), ID: fmt.Sprintf("ev-%07d-00", index)}
		f.Cursor = base64.RawURLEncoding.EncodeToString(marshal(readPageCursor{Position: position, Signature: sig}))
		var ref []byte
		var reads int64
		var times []int64
		for i := -2; i < samples; i++ {
			if i == 0 {
				reads = previous()
			}
			start := time.Now()
			p, err := s.MyVisitFeed(t.Context(), scope, scope.Actor, f)
			took := time.Since(start).Microseconds()
			if err != nil {
				t.Fatal(err)
			}
			items := myVisitFeedItems(t, p)
			if len(items) != 20 || p.Cursor == "" || p.Cursor == f.Cursor || !p.ReadPage || !p.AsOf.Equal(now) {
				t.Fatal("incomplete page")
			}
			for j, item := range items {
				if item.View != fmt.Sprintf("read-%06d", tc.offset+j) || item.Visible != 95000 {
					t.Fatalf("wrong visit at %d", tc.offset+j)
				}
			}
			body := marshal(p)
			if ref == nil {
				ref = body
			}
			if !bytes.Equal(ref, body) {
				t.Fatal("unexpected feed drift")
			}
			if i >= 0 {
				times = append(times, took)
			}
		}
		reads = previous() - reads
		slices.Sort(times)
		t.Logf("page=%dd/offset-%d reverse=%d/%d median_us=%d samples_us=%v bytes=%d sha256=%x", tc.days, tc.offset, reads, samples, times[len(times)/2], times, len(ref), sha256.Sum256(ref))
		if samples == 1 && (reads < 1 || reads > 5000) {
			t.Errorf("reverse index reads %d, want 1..5000 for a single page", reads)
		}
	}
}

func TestVisitDeepPageMySQLReadBound(t *testing.T) { deepVisitPage(t, 1) }
func TestVisitDeepPageMySQLBenchmark(t *testing.T) { deepVisitPage(t, 9) }
