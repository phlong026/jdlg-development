package route

import (
	"slices"
	"testing"
)

// Exercise the real directory and compare with the original per-account
// predicates, including ties, zero-publication profiles and expired approval.
func TestEightDirectoryOnePublishedAggregateMySQL(t *testing.T) {
	db, _ := designerPageFixture(t)
	status := func() int64 {
		var key string
		var n int64
		if err := db.QueryRow("SHOW SESSION STATUS LIKE 'Handler_read_key'").Scan(&key, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, q := range []string{
		"UPDATE templates SET like_count=10,created_at='2026-01-01' WHERE status='published'",
		"UPDATE templates SET like_count=18446744073709551615 WHERE id IN (2,62)",
		"UPDATE certification_applications SET refund_review=1 WHERE user_id=60 AND status='approved'",
		"UPDATE templates SET status='archived' WHERE creator_user_id IN (1,2,3,57)",
		"UPDATE user_profiles SET designer_visible=0 WHERE user_id=4",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var first []int64
	for _, sort := range []string{"", "comprehensive", "unknown", "popular", "latest"} {
		f := publicDesignerFilters{Sort: sort}
		where, args := buildPublicDesignerWhere(f)
		rows, err := db.Query("SELECT u.id FROM users u LEFT JOIN user_profiles up ON up.user_id=u.id WHERE "+where+" ORDER BY "+publicDesignerOrderBy(sort), args...)
		if err != nil {
			t.Fatal(err)
		}
		var want []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			want = append(want, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		if len(want) < 50 {
			t.Fatal("missing ranking fixture")
		}
		if sort == "" {
			first = want
		}
		sel := selectDesignerIDs(f, true)
		for _, off := range []int{0, 10, 50, len(want), 999} {
			start := status()
			ids, n, err := sel.read(t.Context(), db, 10, off)
			keys := status() - start
			expected := want[min(off, len(want)):min(off+10, len(want))]
			if err != nil || n != int64(len(want)) || !slices.Equal(expected, ids) {
				t.Fatalf("sort=%q offset=%d got %v/%d want %v/%d err=%v", sort, off, ids, n, expected, len(want), err)
			}
			if off == 0 && sort == "" {
				t.Logf("full directory key lookups: %d", keys)
				if keys > int64(5*len(want)) {
					t.Errorf("repeated per-creator lookups: %d", keys)
				}
			}
		}
	}

	// The optional performance index can be absent on an older installation.
	if _, err := db.Exec("ALTER TABLE templates DROP INDEX idx_creator_user_id"); err != nil {
		t.Fatal(err)
	}
	sel := selectDesignerIDs(publicDesignerFilters{}, true)
	ids, n, err := sel.read(t.Context(), db, 10, 0)
	if err != nil || n != int64(len(first)) || !slices.Equal(ids, first[:10]) {
		t.Fatalf("legacy schema changed page: %v %d %v", ids, n, err)
	}
}
