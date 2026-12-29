package route

import (
	"bytes"
	"testing"
)

// A primary tab should not walk other tabs or private works to compute the
// exact count. Database session counters include the page and its count.
func TestEightTabCountUsesVisibleRangeMySQL(t *testing.T) {
	db, _, m := templatePageFixture(t)
	for _, q := range []string{
		"UPDATE templates SET main_tab='elsewhere' WHERE id BETWEEN 1 AND 200",
		"UPDATE templates SET publish_scope='homepage_only' WHERE id BETWEEN 201 AND 400",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	next := func() int {
		var key string
		var n int
		if err := db.QueryRow("SHOW SESSION STATUS LIKE 'Handler_read_next'").Scan(&key, &n); err != nil || key != "Handler_read_next" {
			t.Fatal(err)
		}
		return n
	}
	read := func() []byte {
		t.Helper()
		var ids []byte
		for _, offset := range []int{0, 96, 102} {
			start := next()
			page, total, err := m.PublishedTabPage(t.Context(), "home", "", "", 12, offset)
			steps := next() - start
			if err != nil || total != 100 || len(page) != min(12, max(0, 100-offset)) {
				t.Fatalf("offset=%d %d/%d: %v", offset, len(page), total, err)
			}
			for i, row := range page {
				if row.ID != int64(500-offset-i) || row.PublishScope != "square" || row.Status != "published" {
					t.Fatalf("unexpected row %d at %d/%d", row.ID, offset, i)
				}
				ids = append(ids, byte(row.ID-400))
			}
			if offset == 0 {
				t.Logf("primary tab index advances: %d", steps)
				if steps > 112 {
					t.Errorf("read beyond the requested tab and count: %d", steps)
				}
			}
		}
		return ids
	}
	first := read()
	if !bytes.Equal(first, read()) {
		t.Fatal("prepared tab drift")
	}
}
