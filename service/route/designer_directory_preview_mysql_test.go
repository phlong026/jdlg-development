package route

import (
	"bytes"
	"database/sql"
	"reflect"
	"slices"
	"testing"

	"service/model"
)

func designerReadStatus(t *testing.T, db *sql.DB) map[string]int64 {
	t.Helper()
	rows, err := db.Query("SHOW SESSION STATUS WHERE Variable_name IN ('Bytes_sent','Com_select')")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	counters := make(map[string]int64)
	for rows.Next() {
		var key string
		var value int64
		if err := rows.Scan(&key, &value); err != nil {
			t.Fatal(err)
		}
		counters[key] = value
	}
	if err := rows.Err(); err != nil || len(counters) != 2 {
		t.Fatalf("session counters: %v, %v", counters, err)
	}
	return counters
}

func TestDesignerLatestDirectoryReadBudgetMySQL(t *testing.T) {
	db, router := designerPageFixture(t)
	read := func() ([]byte, int64, int64) {
		before := designerReadStatus(t, db)
		body := designerRequest(t, router, "?page_size=50&sort=latest")
		after := designerReadStatus(t, db)
		for name, n := range before {
			after[name] -= n
		}
		t.Logf("50 designer cards: %v, HTTP bytes=%d", after, len(body))
		return body, after["Com_select"], after["Bytes_sent"]
	}
	ids, _, err := queryDesignerIDs(t.Context(), db, publicDesignerFilters{Sort: "latest"}, 50, 0)
	if err != nil || len(ids) != 50 {
		t.Fatalf("fixture selection failed: rows=%d err=%v", len(ids), err)
	}
	full, err := model.NewUserModel(db).DesignerPage(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	var publications, candidates int
	for _, row := range full {
		publications += len(row.Works)
		candidates += len(directoryPreviewCandidates(row.Works, ""))
	}
	if publications != 520 || candidates != 200 {
		t.Fatalf("fixture: %d works, %d candidates", publications, candidates)
	}
	first, queries, sent := read()
	checkDesignerPage(t, first, 50, 60)
	// Works 490..589 are neither the newest nor the most popular for designer 1.
	result, err := db.Exec("UPDATE templates SET description=CONCAT(REPEAT('x',4096),description),updated_at=updated_at WHERE id BETWEEN 490 AND 589")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 100 {
		t.Fatalf("fixture updates=%d err=%v", n, err)
	}
	second, _, larger := read()
	if !bytes.Equal(first, second) {
		t.Fatal("discarded works affected the directory card")
	}
	if queries < 1 || queries > 4 {
		t.Errorf("expected the non-empty latest page to share its count and ID read, got %d SELECTs", queries)
	}
	if larger > sent+4096 {
		t.Errorf("discarded descriptions transferred to application: %d additional bytes", larger-sent)
	}
}

func TestDesignerLatestDirectoryPaginationMySQL(t *testing.T) {
	db, _ := designerPageFixture(t)
	for _, f := range []publicDesignerFilters{
		{Sort: "latest"},
		{Sort: "latest", Specialty: "庭院", Region: "江苏", Keyword: "villa", MainTab: "material"},
		{Sort: "latest", Keyword: "not-in-the-directory"},
	} {
		where, args := buildPublicDesignerWhere(f)
		rows, err := db.Query("SELECT u.id FROM users u LEFT JOIN user_profiles up ON up.user_id=u.id WHERE "+where+" ORDER BY "+publicDesignerOrderBy(f.Sort), args...)
		if err != nil {
			t.Fatal(err)
		}
		var expected []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			expected = append(expected, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		for _, off := range []int{0, 10, 50, 60, 999} {
			ids, total, err := queryDesignerIDs(t.Context(), db, f, 10, off)
			want := expected[min(off, len(expected)):min(off+10, len(expected))]
			if err != nil || total != int64(len(expected)) || !slices.Equal(ids, want) {
				t.Errorf("filter=%+v offset=%d got %v/%d want %v/%d err=%v", f, off, ids, total, want, len(expected), err)
			}
		}
	}
}

func TestDesignerLatestDirectoryLegacyWorksMySQL(t *testing.T) {
	db, _ := designerPageFixture(t)
	// BIGINT UNSIGNED fits the table, but historical values above MaxInt64
	// cannot supply a card. Newest, most-liked, and entire catalogs can be bad.
	for _, q := range []string{
		"UPDATE templates SET price=18446744073709551615 WHERE id IN (600,1,422,2) OR creator_user_id=57",
		"UPDATE templates SET created_at='2026-01-02', like_count=9 WHERE creator_user_id=3",
		"UPDATE templates SET like_count=10000 WHERE status='draft'",
		"UPDATE templates SET like_count=id WHERE creator_user_id=4",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	users := model.NewUserModel(db)
	sources := designerSources(db, users, model.NewTemplateModel(db), model.NewUserProfileModel(db), model.NewCertificationApplicationModel(db))
	ids := []int64{1, 2, 3, 4, 57, 59}
	full, err := sources.ReadPage(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(full[1].Works) != 126 || full[57].Published != 8 || len(full[57].Works) != 0 {
		t.Fatal("legacy row fixture did not reach the existing full scanner")
	}
	for _, tab := range []string{"", "all", "material", "template", "unknown"} {
		cards, err := readDesignerCards(t.Context(), ids, tab, sources)
		if err != nil || len(cards) != len(ids) {
			t.Fatalf("tab=%s cards=%d err=%v", tab, len(cards), err)
		}
		for i, id := range ids {
			row := full[id]
			want := designerCard(id, designerProfileFields(&row.User, row.Profile, row.Certification), designerWorks(&row.User, row.Profile, row.Works), tab)
			if !reflect.DeepEqual(cards[i], want) {
				t.Errorf("different public card for id=%d, tab=%s", id, tab)
			}
		}
	}

	// When all four first choices fail to scan there is no readable window
	// count either. Two valid older works still have to fill each preview.
	if _, err := db.Exec("UPDATE templates SET price=18446744073709551615 WHERE id IN (599,61)"); err != nil {
		t.Fatal(err)
	}
	cards, err := readDesignerCards(t.Context(), []int64{1}, "", sources)
	if err != nil || len(cards) != 1 {
		t.Fatalf("all initial candidates invalid: cards=%d err=%v", len(cards), err)
	}
	row := full[1]
	valid := slices.DeleteFunc(row.Works, func(work *model.Template) bool { return work.ID == 599 || work.ID == 61 })
	want := designerCard(1, designerProfileFields(&row.User, row.Profile, row.Certification), designerWorks(&row.User, row.Profile, valid), "")
	if !reflect.DeepEqual(cards[0], want) {
		t.Fatal("older works lost when every initial candidate was invalid")
	}
}
