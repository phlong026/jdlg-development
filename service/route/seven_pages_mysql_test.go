package route

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"service/model"
)

func sevenPageWork(t *testing.T, db *sql.DB, req func() []byte, maxReads, maxPrepares int) {
	t.Helper()
	ref := req()
	n, p := templatePageSelects(t, db), sessionPrepares(t, db)
	if !bytes.Equal(ref, req()) {
		t.Fatal("unstable repeated response")
	}
	reads, prepares := templatePageSelects(t, db)-n, sessionPrepares(t, db)-p
	t.Logf("selects=%d prepares=%d", reads, prepares)
	if reads < 1 || reads > maxReads || prepares > maxPrepares {
		t.Errorf("read or prepare budget exceeded: %d/%d", reads, prepares)
	}
}

func TestSevenHomeReadsCurrentWorksAndReviewsMySQL(t *testing.T) {
	db, r := designerPageFixture(t)
	for _, path := range []string{"/57/homepage", "/1/homepage"} {
		sevenPageWork(t, db, func() []byte { return designerRequest(t, r, path) }, 5, 2)
	}
	for _, query := range []string{
		"UPDATE templates SET status='draft' WHERE creator_user_id=57",
		"UPDATE user_profiles SET service_title='新服务' WHERE user_id=1",
		"UPDATE designer_reviews SET content='新内容', sentiment='negative' WHERE designer_user_id=1",
		"DELETE FROM templates WHERE creator_user_id=1 AND id>480",
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	raw := designerRequest(t, r, "/1/homepage")
	checkDesignerPage(t, raw, 8, 0)
	if !bytes.Contains(raw, []byte("新服务")) || !bytes.Contains(raw, []byte("新内容")) || !bytes.Contains(raw, []byte(`"negative_count":1`)) {
		t.Fatal("stale profile or review")
	}
	if _, err := db.Exec("UPDATE templates SET status='draft' WHERE creator_user_id=1"); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Data struct {
			Stats struct {
				Total int `json:"total_works"`
			}
			Works []json.RawMessage
		}
	}
	if err := json.Unmarshal(designerRequest(t, r, "/1/homepage"), &reply); err != nil || reply.Data.Stats.Total != 0 || reply.Data.Works == nil || len(reply.Data.Works) != 0 {
		t.Fatal("zero works must remain a visible empty page", err)
	}
}

func TestSevenFavoriteReadsCurrentAccountMySQL(t *testing.T) {
	db, get := favoritePageFixture(t)
	if err := model.NewCodeSessionRedisModel(db, nil).InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO code_sessions(code,session_id,user_id) VALUES ('fixture','favorite-page',3)"); err != nil {
		t.Fatal(err)
	}
	checkRebind := func(want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			var id int
			if err := db.QueryRow("SELECT user_id FROM code_sessions WHERE session_id='favorite-page'").Scan(&id); err != nil {
				t.Fatal(err)
			}
			if id == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("session bound to %d, want %d", id, want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	for _, q := range []string{"?page_size=20", "?type=template&page=2&page_size=50", "?page=6&page_size=20"} {
		sevenPageWork(t, db, func() []byte { return get(q) }, 5, 0)
	}
	if _, err := db.Exec("UPDATE users SET user_type='miniprogram',merge_status='merged_source',merged_to_user_id=4 WHERE id=3"); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Data struct {
			Total int
			List  []struct{ ID int }
		}
	}
	if err := json.Unmarshal(get("?page_size=20"), &reply); err != nil || reply.Data.Total != 1 || len(reply.Data.List) != 1 || reply.Data.List[0].ID != 401 {
		t.Fatal("failed to follow current account merge", err)
	}
	checkRebind(4)
	if _, err := db.Exec("UPDATE users SET user_type='miniprogram',merge_status='merged_source',merged_to_user_id=5 WHERE id=4"); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(get("?page_size=20"), &reply); err != nil || reply.Data.Total != 0 || len(reply.Data.List) != 0 {
		t.Fatal("stale merge destination", err)
	}
	checkRebind(5)
}

func sevenTableScans(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	var key string
	if err := db.QueryRow("SHOW SESSION STATUS LIKE 'Handler_read_rnd_next'").Scan(&key, &n); err != nil || key != "Handler_read_rnd_next" {
		t.Fatal(err)
	}
	return n
}
func TestSevenSearchLiveRankMySQL(t *testing.T) {
	db, r, _ := templatePageFixture(t)
	const q = "/search?keyword=villa&page_size=100"
	original := templatePageRequest(t, r, q)
	checkTemplatePage(t, original, 100, 1)
	n := sevenTableScans(t, db)
	beforeSort := sixSortedRows(t, db)
	if !bytes.Equal(original, templatePageRequest(t, r, q)) {
		t.Fatal("search drift")
	}
	t.Logf("sequential reads=%d", sevenTableScans(t, db)-n)
	if n := sixSortedRows(t, db) - beforeSort; n != 0 {
		t.Errorf("sorted %d rows on the hot 100-item search", n)
	}
	if _, err := db.Exec(`INSERT INTO templates
        (name,category,status,publish_scope,description,thumbnail,preview_url,images,download_count,like_count,creator)
        SELECT CONCAT('never-public-villa',n),'villa',IF(MOD(n,2)=1,'draft','published'),
          IF(MOD(n,2)=1,'square','homepage_only'),'villa','x','x','[]',999999,999999,'author' FROM seq`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ANALYZE TABLE templates"); err != nil {
		t.Fatal(err)
	}
	beforeSort = sixSortedRows(t, db)
	if !bytes.Equal(original, templatePageRequest(t, r, q)) {
		t.Fatal("new draft or homepage-only material displaced the public results")
	}
	if sorted := sixSortedRows(t, db) - beforeSort; sorted != 0 {
		t.Fatalf("sorted %d rows after updating index statistics", sorted)
	}
	if _, err := db.Exec("UPDATE templates SET name='renamed',description='not a match' WHERE id BETWEEN 2 AND 500"); err != nil {
		t.Fatal(err)
	}
	body := templatePageRequest(t, r, q)
	if !bytes.Contains(body, []byte(`"total":1`)) || bytes.Contains(body, []byte("renamed")) || !bytes.Contains(body, []byte("villa1\"")) {
		t.Fatal("query reused stale keyword results")
	}
}

// The documented input window is the 1,000 newest saved references plus all
// distinct legacy likes. Missing cards do not move references across pages.
func TestSevenFavoriteReferenceWindowMySQL(t *testing.T) {
	db, get := favoritePageFixture(t)
	if _, err := db.Exec("INSERT INTO user_favorites(user_id,target_type,target_id,created_at) SELECT 3,'template',batch.base+n,'2026-02-01' FROM seq CROSS JOIN (SELECT 1000 AS base UNION ALL SELECT 2000) batch"); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Data struct {
			Total int
			List  []struct{ ID int }
		}
	}
	for _, tc := range []struct {
		page  string
		first int
		size  int
	}{{"50", 0, 0}, {"51", 100, 2}, {"52", 0, 0}} {
		raw := get("?page=" + tc.page + "&page_size=20")
		if err := json.Unmarshal(raw, &reply); err != nil || reply.Data.Total != 1005 || len(reply.Data.List) != tc.size || reply.Data.List == nil || tc.size > 0 && reply.Data.List[0].ID != tc.first {
			t.Fatalf("wrong reference window on page %s, count %d visible %d err=%v", tc.page, reply.Data.Total, len(reply.Data.List), err)
		}
	}
}
