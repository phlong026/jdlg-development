package route

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Compare the IDs, the full allowed card payload and query cost on the same
// mixed-tag dataset. This is separate from the original 17 HTTP benchmarks.
func TestSquareExactScaleMySQL(t *testing.T) {
	db, router, tm := templatePageFixture(t)
	withSquareSnapshots(t, tm)
	for _, query := range []string{
		"UPDATE templates SET sub_tab='villa',third_tab='garden',updated_at=created_at WHERE MOD(id,5)=0",
		`INSERT INTO templates (name, category, main_tab,sub_tab,third_tab,description,status,publish_scope,creator,like_count,download_count,created_at)
 SELECT 'villa','test','home','other','other','test','published','square','tester',1000,1000,'2026-01-01' FROM seq a CROSS JOIN (SELECT id AS n FROM templates WHERE id<=500) b WHERE a.n<=40 AND b.n<=500`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	scanCounter := func() int64 {
		var label string
		var total int64
		if err := db.QueryRow("SHOW SESSION STATUS LIKE 'Handler_read_next'").Scan(&label, &total); err != nil {
			t.Fatal(err)
		}
		return total
	}
	identity := map[string]string{}
	measure := func(phase string) {
		t.Helper()
		for _, prefix := range []string{"?", "/search?keyword=villa&"} {
			path := prefix + "main_tab=home&sub_tab=villa&third_tab=garden&square_exact=1&page_size=12"
			var us []int64
			var hash string
			var reads int64
			for i := -2; i < 9; i++ {
				if i == 0 {
					reads = scanCounter()
				}
				start := time.Now()
				raw := templatePageRequest(t, router, path)
				elapsed := time.Since(start).Microseconds()
				var resp struct {
					Data struct {
						List  json.RawMessage
						Total int
					}
				}
				if err := json.Unmarshal(raw, &resp); err != nil || resp.Data.Total != 100 {
					t.Fatal("invalid result", err, resp.Data.Total)
				}
				var cards []struct{ ID int }
				if json.Unmarshal(resp.Data.List, &cards) != nil || len(cards) != 12 {
					t.Fatal("unexpected page")
				}
				for j, v := range cards {
					if v.ID != 500-j*5 {
						t.Fatal("ordering", v.ID)
					}
				}
				value := fmt.Sprintf("%x", sha256.Sum256(resp.Data.List))
				if hash != "" && value != hash {
					t.Fatal("unstable data")
				}
				hash = value
				if i >= 0 {
					us = append(us, elapsed)
				}
			}
			if prior := identity[path]; prior != "" && prior != hash {
				t.Fatal("migration changed public cards")
			}
			identity[path] = hash
			t.Logf("phase=%s square=%s rows=20502 matches=100 sha256=%s handler_read_next=%d/9 samples_us=%v", phase, path, hash, scanCounter()-reads, us)
		}

	}
	measure("before")
	squareSelectionDDL(t, db, "up")
	var explain string
	if err := db.QueryRow("EXPLAIN FORMAT=TREE SELECT id FROM templates WHERE status='published' AND publish_scope='square' AND square_main='home' AND square_sub='villa' AND square_third='garden' ORDER BY like_count DESC,created_at DESC,id DESC").Scan(&explain); err != nil || !strings.Contains(explain, "idx_square_selection") {
		t.Fatalf("selection index unavailable: %v %s", err, explain)
	}
	t.Log(explain)
	for _, extra := range []string{"", " AND square_sub='villa'"} {
		if err := db.QueryRow("EXPLAIN FORMAT=TREE SELECT id FROM templates WHERE status='published' AND publish_scope='square' AND square_main='home'" + extra + " ORDER BY like_count DESC,created_at DESC,id DESC").Scan(&explain); err != nil {
			t.Fatal(err)
		}
		t.Log("partial selection", extra, explain)
	}
	measure("after")
	squareSelectionDDL(t, db, "down")
	measure("rollback")
}

func squareSelectionDDL(t *testing.T, db *sql.DB, op string) {
	t.Helper()
	body, err := os.ReadFile("../sql/template_square_selection_" + op + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range strings.Split(string(body), ";") {
		if strings.TrimSpace(q) != "" {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}
}
