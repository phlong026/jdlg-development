package route

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"testing"
)

func sessionPrepares(t *testing.T, db *sql.DB) int {
	t.Helper()
	// MySQL counts an implicit type reprepare in both Com_stmt_prepare
	// and Com_stmt_reprepare. Only the difference represents wire prepares.
	rows, err := db.Query("SHOW SESSION STATUS LIKE 'Com_stmt_%'")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			t.Fatal(err)
		}
		counts[name] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Com_stmt_prepare", "Com_stmt_reprepare"} {
		if _, ok := counts[key]; !ok {
			t.Fatalf("missing session status %s", key)
		}
	}
	return counts["Com_stmt_prepare"] - counts["Com_stmt_reprepare"]
}

// The original fixtures pin each pool to one connection. Measure protocol work,
// not a time limit that could depend on what the host is doing.
func TestFavoriteAndSearchPlanReuseMySQL(t *testing.T) {
	t.Run("favorites", func(t *testing.T) {
		db, get := favoritePageFixture(t)
		const page = "?page_size=20"
		original := get(page)
		before, n := sessionPrepares(t, db), templatePageSelects(t, db)
		if !bytes.Equal(original, get(page)) {
			t.Fatal("favorite page drift")
		}
		if selects, preps := templatePageSelects(t, db)-n, sessionPrepares(t, db)-before; selects != 5 || preps > 2 {
			t.Errorf("favorite: %d reads and %d prepares, want 5 and at most 2", selects, preps)
		}
		if _, err := db.Exec("DELETE FROM user_favorites WHERE user_id=3 AND target_id=99"); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Data struct {
				Total int
				List  []struct{ ID int }
			}
		}
		if err := json.Unmarshal(get(page), &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Data.Total != 103 || len(reply.Data.List) != 20 || reply.Data.List[1].ID != 98 {
			t.Fatalf("removed favorite is stale: %+v", reply.Data)
		}
	})
	t.Run("search", func(t *testing.T) {
		db, r, _ := templatePageFixture(t)
		const page = "/search?keyword=villa&page_size=500"
		original := templatePageRequest(t, r, page)
		checkTemplatePage(t, original, 500, 1)
		before, n := sessionPrepares(t, db), templatePageSelects(t, db)
		if !bytes.Equal(original, templatePageRequest(t, r, page)) {
			t.Fatal("search drift")
		}
		if selects, preps := templatePageSelects(t, db)-n, sessionPrepares(t, db)-before; selects != 3 || preps != 0 {
			t.Errorf("search: %d reads and %d prepares, want 3 and 0", selects, preps)
		}
		if _, err := db.Exec("UPDATE templates SET status='draft' WHERE id=500"); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			query              string
			total, size, first int
		}{
			{page, 499, 499, 499}, {page + "&page=2", 499, 0, 0}, {"/search?keyword=villa498", 1, 1, 498}, {"/search?keyword=never-matched", 0, 0, 0},
			{"/search?keyword=%E8%AF%B4%E6%98%8E&page_size=10", 499, 10, 499},
		} {
			var resp struct {
				Data struct {
					Total int
					List  []struct{ ID int }
				}
			}
			if err := json.Unmarshal(templatePageRequest(t, r, tc.query), &resp); err != nil {
				t.Fatal(err)
			}
			d := resp.Data
			if d.Total != tc.total || d.List == nil || len(d.List) != tc.size || (tc.size > 0 && d.List[0].ID != tc.first) {
				t.Fatalf("%s: total=%d size=%d", tc.query, d.Total, len(d.List))
			}
		}
	})
}
