package route

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestTemplatePageMySQLTabPreparedCreatorContract(t *testing.T) {
	db, router, _ := templatePageFixture(t)
	const page = "?main_tab=home&page=1&page_size=12"
	n := templatePageSelects(t, db)
	body := templatePageRequest(t, router, page)
	if got := templatePageSelects(t, db) - n; got != 3 {
		t.Errorf("page, creators and published budget: %d SELECTs, want 3", got)
	}
	prepares := func() int {
		var key string
		var total int
		if err := db.QueryRow("SHOW SESSION STATUS LIKE 'Com_stmt_prepare'").Scan(&key, &total); err != nil {
			t.Fatal(err)
		}
		return total
	}
	prepared := prepares()
	if !bytes.Equal(body, templatePageRequest(t, router, page)) {
		t.Fatal("unchanged data returned another response")
	}
	if got := prepares() - prepared; got != 0 {
		t.Errorf("same connection prepared %d statements again, want 0", got)
	}
	if _, err := db.Exec("UPDATE template_budget_revisions SET config=JSON_SET(config,'$.bindings',JSON_OBJECT()) WHERE version=1"); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(templatePageRequest(t, router, page), []byte("budget_reference")) {
		t.Fatal("reused an old budget")
	}
	if _, err := db.Exec(`UPDATE template_budget_revisions SET config=JSON_SET(config,'$.bindings',JSON_OBJECT('500','v')) WHERE version=1`); err != nil {
		t.Fatal(err)
	}
	checkTemplatePage(t, body, 12, 1)
	if !bytes.Equal(body, templatePageRequest(t, router, "?page=1&page_size=12")) {
		t.Error("all matching rows must retain identical public fields and order")
	}
	checkTemplatePage(t, templatePageRequest(t, router, "?main_tab=home&sub_tab=other&third_tab=legacy&page=2&page_size=12"), 12, 2)
	var empty struct {
		Data struct {
			List  []any
			Total int
		}
	}
	if err := json.Unmarshal(templatePageRequest(t, router, "?main_tab=home&page=99&page_size=12"), &empty); err != nil || len(empty.Data.List) != 0 || empty.Data.Total != 500 {
		t.Fatalf("empty tab lost total: %v %v", empty, err)
	}
	for _, tc := range []struct{ sql, want string }{
		{"UPDATE user_profiles SET nickname='更新署名' WHERE user_id=99", "更新署名"},
		{"UPDATE user_profiles SET has_password=2 WHERE user_id=99", "user99"},
		{"DROP TABLE user_profiles", "user99"},
		{"DROP TABLE users", "匿名设计师"},
	} {
		if _, err := db.Exec(tc.sql); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Data struct {
				List []struct {
					Info struct{ Name string } `json:"creator_info"`
				}
			}
		}
		body = templatePageRequest(t, router, page)
		if err := json.Unmarshal(body, &got); err != nil || len(got.Data.List) != 12 || got.Data.List[1].Info.Name != tc.want || bytes.Contains(body, []byte("never-public")) {
			t.Fatalf("tab creator mismatch: %s, %v", tc.want, err)
		}
	}
}

func TestTemplatePageMySQLInvalidCreatorViewIsNotAMissingTable(t *testing.T) {
	db, router, _ := templatePageFixture(t)
	for _, q := range []string{
		"RENAME TABLE user_profiles TO original_profiles",
		"CREATE VIEW user_profiles AS SELECT * FROM original_profiles",
		"DROP TABLE original_profiles",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{"?main_tab=home&page_size=12", "?page_size=12"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/templates"+query, nil))
		if w.Code != 500 || bytes.Contains(w.Body.Bytes(), []byte("original_profiles")) {
			t.Errorf("invalid profile view must fail closed without SQL details, got %d", w.Code)
		}
	}
}

func TestTemplatePageMySQLConcurrentPlanBindings(t *testing.T) {
	_, _, m := templatePageFixture(t)
	type pageResult struct {
		index        int
		total, first int64
		err          error
	}
	const parallel = 12
	results := make(chan pageResult, parallel)
	for i := 0; i < parallel; i++ {
		go func(index int) {
			tab := "home"
			if index%3 == 0 {
				tab = "missing"
			}
			items, total, err := m.PublishedTabPage(t.Context(), tab, "", "", 1, index)
			r := pageResult{index: index, total: total, err: err}
			if len(items) == 1 {
				r.first = items[0].ID
			}
			results <- r
		}(i)
	}
	for range parallel {
		r := <-results
		wantTotal, wantFirst := int64(500), int64(500-r.index)
		if r.index%3 == 0 {
			wantTotal, wantFirst = 0, 0
		}
		if r.err != nil || r.total != wantTotal || r.first != wantFirst {
			t.Errorf("cross-bound request: %+v", r)
		}
	}
	if err := m.CloseSquareStatements(); err != nil {
		t.Fatal(err)
	}
}
