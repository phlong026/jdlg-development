package route

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"testing"

	"service/config"
)

// The public list has to return an exact count even on an empty page.
// A repeated read may reuse a plan but must see new prices, status and order.
func TestSixPublicListPlanMySQL(t *testing.T) {
	db, router, _ := templatePageFixture(t)
	for _, q := range []string{"?page_size=20", "?page_size=500", "?category=latest", "?category=hot", "?category=villa"} {
		before := templatePageRequest(t, router, q)
		n, p := templatePageSelects(t, db), sessionPrepares(t, db)
		if !bytes.Equal(before, templatePageRequest(t, router, q)) {
			t.Fatal("list drift", q)
		}
		if reads, prepares := templatePageSelects(t, db)-n, sessionPrepares(t, db)-p; reads != 3 || prepares != 0 {
			t.Errorf("%s reads=%d prepares=%d, want 3 and 0", q, reads, prepares)
		}
	}
	if _, err := db.Exec("UPDATE templates SET status='archived' WHERE id=500"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE templates SET like_count=30000,category='garden' WHERE id=10"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q                  string
		total, size, first int
	}{
		{"?category=hot", 499, 20, 10}, {"?category=latest", 499, 20, 499},
		{"?category=villa", 498, 20, 499}, {"?category=garden", 1, 1, 10},
		{"?category=garden&page=2", 1, 0, 0}, {"?category=absent", 0, 0, 0},
		{"?page=2&page_size=500", 499, 0, 0}, {"?category=hot&page=99", 499, 0, 0},
	} {
		var payload struct {
			Code int
			Data struct {
				List  []struct{ ID int }
				Total int
			}
		}
		body := templatePageRequest(t, router, tc.q)
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		d := payload.Data
		if payload.Code != 0 || d.Total != tc.total || d.List == nil || len(d.List) != tc.size || tc.size > 0 && d.List[0].ID != tc.first || bytes.Contains(body, []byte("never-public")) {
			t.Fatalf("%s wrong visibility/order/count", tc.q)
		}
	}
}

func sixSortedRows(t *testing.T, db *sql.DB) int {
	t.Helper()
	var name string
	var n int
	if err := db.QueryRow("SHOW SESSION STATUS LIKE 'Sort_rows'").Scan(&name, &n); err != nil || name != "Sort_rows" {
		t.Fatalf("sort counter missing: %v", err)
	}
	return n
}

func TestSixPublicTabOrderMySQL(t *testing.T) {
	db, router, _ := templatePageFixture(t)
	for _, size := range []string{"12", "500"} {
		q := "?main_tab=home&page=1&page_size=" + size
		body := templatePageRequest(t, router, q)
		before := sixSortedRows(t, db)
		if !bytes.Equal(body, templatePageRequest(t, router, q)) {
			t.Fatal("unstable tab")
		}
		if diff := sixSortedRows(t, db) - before; diff != 0 {
			t.Errorf("sorted %d rows on warm tab size %s", diff, size)
		}
	}
	if _, err := db.Exec("UPDATE templates SET like_count=5555,created_at='2026-02-01' WHERE id IN (2,3,4)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE templates SET publish_scope='homepage_only' WHERE id=3"); err != nil {
		t.Fatal(err)
	}
	q := "?main_tab=home&page_size=2"
	var payload struct {
		Data struct {
			List  []struct{ ID int }
			Total int
		}
	}
	first := templatePageRequest(t, router, q)
	if err := json.Unmarshal(first, &payload); err != nil {
		t.Fatal(err)
	}
	d := payload.Data
	if d.Total != 499 || len(d.List) != 2 || d.List[0].ID != 4 || d.List[1].ID != 2 || bytes.Contains(first, []byte("never-public")) {
		t.Fatal("tie, withdrawal or privacy drift")
	}
	// Exercise the actual online scripts on existing data and cached statements.
	for _, dir := range []string{"down", "up"} {
		migration, err := os.ReadFile("../sql/template_public_tab_rank_" + dir + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(migration)); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, templatePageRequest(t, router, q)) {
			t.Fatalf("public response changed during %s", dir)
		}
		if dir == "up" {
			n := sixSortedRows(t, db)
			if !bytes.Equal(first, templatePageRequest(t, router, q)) || sixSortedRows(t, db) != n {
				t.Fatal("rank lookup did not recover after adding index")
			}
		}
	}
}

// A policy may reuse the configured origin inside one page, never an approval
// for a particular URL or an old origin after the configuration changes.
func TestSixPublicMediaBoundariesMySQL(t *testing.T) {
	db, router, _ := templatePageFixture(t)
	cfg := config.Get()
	prior := cfg.COS
	t.Cleanup(func() { cfg.COS = prior })
	cfg.COS.Prefix = "client"
	path := "/client/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg"
	const origin = "https://first.example.org"
	cfg.COS.Domain = origin
	for id, src := range map[int]string{500: origin + path, 498: origin + path + "?x=1", 496: "https://" + cosRawHost + path, 494: "https://second.example.org" + path} {
		if _, err := db.Exec("UPDATE templates SET thumbnail=?,preview_url=? WHERE id=?", src, src, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, domain := range []string{origin, "https://second.example.org"} {
		cfg.COS.Domain = domain
		var payload struct {
			Data struct {
				List []struct {
					ID        int
					Thumbnail string
					Preview   string `json:"preview_url"`
					Images    string
				}
			}
		}
		if err := json.Unmarshal(templatePageRequest(t, router, "?main_tab=home&page_size=7"), &payload); err != nil {
			t.Fatal(err)
		}
		if len(payload.Data.List) != 7 {
			t.Fatal("incomplete page")
		}
		for i, row := range payload.Data.List {
			if row.ID != 500-i {
				t.Fatal("wrong order")
			}
			if row.ID%2 != 0 {
				if row.Images != `["https://example.org/full.jpg"]` || row.Preview != "https://example.org/full.jpg" || row.Thumbnail != row.Preview {
					t.Fatal("free original missing")
				}
				continue
			}
			want := ""
			if row.ID == 496 || row.ID == 500 && domain == origin || row.ID == 494 && domain != origin {
				want = domain + path
			}
			if row.Thumbnail != want || row.Preview != "" || row.Images != "[]" {
				t.Fatalf("wrong variant for %d on %s", row.ID, domain)
			}
		}
	}
}
