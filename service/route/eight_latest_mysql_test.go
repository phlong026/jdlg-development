package route

import (
	"bytes"
	"fmt"
	"os"
	"testing"
)

// Rebuilding the rank key can invalidate the optimizer's plan for the
// unfiltered latest list. Check the real page before and after statistics
// refresh, with many newer private items, and again on the old layout.
func TestEightLatestAfterRankMigrationMySQL(t *testing.T) {
	db, r, m := templatePageFixture(t)
	pages := map[int][]byte{}
	for _, size := range []int{20, 100, 500} {
		q := fmt.Sprintf("?page_size=%d", size)
		pages[size] = templatePageRequest(t, r, q)
		checkTemplatePage(t, pages[size], size, 1)
	}
	apply := func(dir string) {
		t.Helper()
		q, err := os.ReadFile("../sql/template_rank_pages_" + dir + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(q)); err != nil {
			t.Fatal(err)
		}
	}
	scan := func() int {
		t.Helper()
		var n int
		for _, k := range []string{"Handler_read_prev", "Handler_read_next", "Handler_read_rnd_next"} {
			var name string
			var v int
			if err := db.QueryRow("SHOW SESSION STATUS LIKE '"+k+"'").Scan(&name, &v); err != nil || name != k {
				t.Fatal(k, err)
			}
			n += v
		}
		return n
	}
	check := func(stage string, optimized bool) {
		t.Helper()
		for _, size := range []int{20, 100, 500} {
			start, sorted := scan(), sixSortedRows(t, db)
			page, total, err := m.PublishedCategoryPage(t.Context(), "latest", size, 0)
			steps, sorts := scan()-start, sixSortedRows(t, db)-sorted
			if err != nil || len(page) != size || total != 500 {
				t.Fatalf("%s size=%d total=%d err=%v", stage, len(page), total, err)
			}
			for i, row := range page {
				if row.ID != int64(500-i) || row.Status != "published" || row.PublishScope != "square" {
					t.Fatalf("%s %d/%d unexpected ID %d", stage, size, i, row.ID)
				}
			}
			t.Logf("%s size=%d steps=%d sorted=%d", stage, size, steps, sorts)
			if optimized && (sorts != 0 || steps > 500+size) {
				t.Errorf("%s size=%d over-read or sorted: steps=%d sorted=%d", stage, size, steps, sorts)
			}
			if !bytes.Equal(pages[size], templatePageRequest(t, r, fmt.Sprintf("?page_size=%d", size))) {
				t.Fatal("raw page changed", stage, size)
			}
		}
		page, total, err := m.PublishedCategoryPage(t.Context(), "", 20, 500)
		if err != nil || len(page) != 0 || total != 500 {
			t.Fatal("empty page total", stage, total, err)
		}
	}
	analyze := func() {
		t.Helper()
		var table, action, level, result string
		if err := db.QueryRow("ANALYZE TABLE templates").Scan(&table, &action, &level, &result); err != nil || level != "status" || result != "OK" {
			t.Fatal(err, level, result)
		}
	}
	apply("up")
	check("rebuild", true)
	analyze()
	check("analyzed", true)
	for i := 1; i <= 8; i++ {
		_, err := db.Exec(`INSERT INTO templates (id,name,category,main_tab,like_count,download_count,status,publish_scope,creator,created_at)
    SELECT id+?,name,category,main_tab,like_count,download_count,'published','homepage_only',creator,DATE_ADD(created_at,INTERVAL ? DAY)
    FROM templates WHERE id<=500`, 1000*i, i)
		if err != nil {
			t.Fatal(err)
		}
	}
	analyze()
	check("private", true)
	apply("down")
	check("rollback", false)
}
