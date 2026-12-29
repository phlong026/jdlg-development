package route

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"slices"
	"testing"
)

// The fixture has a single connection. Re-enter the handler after a warmup
// to catch re-preparation, redundant counts and accidental pool re-entry.
func TestSixDesignerListReadBudgetMySQL(t *testing.T) {
	db, r := designerPageFixture(t)
	for _, tc := range []struct {
		q           string
		size, total int
	}{
		{"?page_size=10&page=2&sort=popular&specialty=庭院", 10, 30},
		{"?page_size=50&sort=latest", 50, 60},
		{"?page_size=10", 10, 60},
	} {
		ref := designerRequest(t, r, tc.q)
		checkDesignerPage(t, ref, tc.size, tc.total)
		selects, prepares := templatePageSelects(t, db), sessionPrepares(t, db)
		if !bytes.Equal(ref, designerRequest(t, r, tc.q)) {
			t.Fatal("directory response drift")
		}
		reads, plans := templatePageSelects(t, db)-selects, sessionPrepares(t, db)-prepares
		t.Logf("%s reads=%d prepares=%d", tc.q, reads, plans)
		if reads != 4 || plans != 0 {
			t.Errorf("%s got %d reads and %d prepares, want four reads and no new wire prepares", tc.q, reads, plans)
		}
	}
}

func TestSixDesignerLiveFiltersMySQL(t *testing.T) {
	db, r := designerPageFixture(t)
	check := func(q string, size, total, first int, opts ...string) {
		t.Helper()
		raw := designerRequest(t, r, q)
		var data struct {
			Data struct {
				Total int
				List  []struct {
					ID int `json:"designer_user_id"`
				}
				Options struct{ Specialties []string } `json:"filter_options"`
			}
		}
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatal(err)
		}
		d := data.Data
		if d.Total != total || d.List == nil || len(d.List) != size || (size > 0 && d.List[0].ID != first) || !slices.Equal(d.Options.Specialties, opts) {
			t.Errorf("query=%s, total=%d list=%v options=%v", q, d.Total, d.List, d.Options.Specialties)
		}
	}
	const q = "?page_size=10&sort=popular&specialty=庭院"
	check(q, 10, 30, 2, "别墅", "室内", "庭院")
	if _, err := db.Exec("UPDATE user_profiles SET specialty_styles='陶瓷' WHERE user_id=2"); err != nil {
		t.Fatal(err)
	}
	check(q, 10, 29, 4, "别墅", "室内", "庭院", "陶瓷")
	check("?page_size=10&sort=popular&specialty=陶瓷", 1, 1, 2, "别墅", "室内", "庭院", "陶瓷")
	if _, err := db.Exec("UPDATE user_profiles SET designer_visible=0 WHERE user_id=2"); err != nil {
		t.Fatal(err)
	}
	check("?page_size=10&sort=popular&specialty=陶瓷", 0, 0, 0, "别墅", "室内", "庭院")
	check(q+"&page=4", 0, 29, 0, "别墅", "室内", "庭院")
	if _, err := db.Exec("UPDATE templates SET like_count=50000 WHERE id=60"); err != nil {
		t.Fatal(err)
	}
	check(q, 10, 29, 60, "别墅", "室内", "庭院")
	// A legacy card-only column is not required to establish an empty page.
	// The same broken source must still fail closed as soon as cards are needed.
	if _, err := db.Exec("ALTER TABLE templates RENAME COLUMN image_width TO unavailable"); err != nil {
		t.Fatal(err)
	}
	check("?page_size=17&sort=popular&specialty=陶瓷", 0, 0, 0, "别墅", "室内", "庭院")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/designers?page_size=17&sort=popular&specialty=庭院", nil))
	if w.Code != 500 || bytes.Contains(w.Body.Bytes(), []byte("unavailable")) || bytes.Contains(w.Body.Bytes(), []byte(`"data"`)) {
		t.Errorf("failed work read returned %d or leaked details", w.Code)
	}

}

func TestSixDesignerPageOverflowMySQL(t *testing.T) {
	_, r := designerPageFixture(t)
	// (page - 1) * 4 wraps to zero with int arithmetic.
	page := math.MaxInt/2 + 2
	for _, sort := range []string{"popular", "latest", "comprehensive"} {
		raw := designerRequest(t, r, fmt.Sprintf("?page_size=4&page=%d&sort=%s", page, sort))
		var resp struct {
			Data struct {
				Total, Page int
				List        []json.RawMessage
			}
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Data.Total != 60 || resp.Data.Page != page || resp.Data.List == nil || len(resp.Data.List) != 0 {
			t.Errorf("%s overflow returned %d items, page=%d total=%d", sort, len(resp.Data.List), resp.Data.Page, resp.Data.Total)
		}
	}
}
