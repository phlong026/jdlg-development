package route

import (
	"encoding/json"
	"strconv"
	"testing"
)

// The old reverse scan could silently skip a whole leaf during purge. Check the
// actual read direction as well as both pages, even if no purge races this run.
func TestPublicSearchForwardMySQL(t *testing.T) {
	db, router, _ := reactionPageFixture(t) // a single session for the status deltas
	if _, err := db.ExecContext(t.Context(), "UPDATE templates SET download_count=10, created_at='2026-01-01 12:00:00'"); err != nil {
		t.Fatal(err)
	}
	read := func(counter string) int64 {
		t.Helper()
		var name string
		var n int64
		if err := db.QueryRowContext(t.Context(), "SHOW SESSION STATUS WHERE Variable_name=?", counter).Scan(&name, &n); err != nil || name != counter {
			t.Fatalf("%s: %s, %v", counter, name, err)
		}
		return n
	}
	const path = "/search?keyword=villa&page_size=12&page="
	reactionPageRequest(t, router, path+"1")
	previous, next, sorted := read("Handler_read_prev"), read("Handler_read_next"), sixSortedRows(t, db)
	for page := 1; page <= 2; page++ {
		raw := reactionPageRequest(t, router, path+strconv.Itoa(page))
		var reply struct {
			Code int
			Data struct {
				Total, Page int
				List        []struct{ ID int }
			}
		}
		if err := json.Unmarshal(raw, &reply); err != nil || reply.Code != 0 || reply.Data.Page != page || reply.Data.Total != 500 || len(reply.Data.List) != 12 {
			t.Fatalf("invalid page %d: %v", page, err)
		}
		for i, card := range reply.Data.List {
			if want := 500 - 12*(page-1) - i; card.ID != want {
				t.Fatalf("page %d item %d got %d want %d", page, i, card.ID, want)
			}
		}
	}
	back := read("Handler_read_prev") - previous
	forward := read("Handler_read_next") - next
	sort := sixSortedRows(t, db) - sorted
	if back != 0 || forward < 34 || sort != 0 {
		t.Fatalf("backwards=%d forward=%d sorted=%d", back, forward, sort)
	}
}
