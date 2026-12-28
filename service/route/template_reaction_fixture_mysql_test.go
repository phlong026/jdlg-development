package route

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"service/internal/testmysql"
	"service/model"

	"github.com/gin-gonic/gin"
)

// Seed all 502 rows on the existing main schema, including hidden and paid
// cards. Check the complete public response before and after every round trip.
func reactionPageFixture(t *testing.T) (*sql.DB, *gin.Engine, *model.TemplateModel) {
	t.Helper()
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	templates := model.NewTemplateModel(db)
	t.Cleanup(func() {
		if err := templates.CloseSquareStatements(); err != nil {
			t.Error(err)
		}
	})
	profiles := model.NewUserProfileModel(db)
	users := model.NewUserModel(db)
	for _, init := range []func() error{users.InitTable, profiles.InitTable, templates.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	for _, stmt := range []string{
		`CREATE TEMPORARY TABLE seq AS WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM s WHERE n<502) SELECT n FROM s`,
		`INSERT INTO users (id,username,password) SELECT n,CONCAT(' user',n,' '),IF(MOD(n,10)=0,NULL,'') FROM seq WHERE n<=100`,
		`INSERT INTO user_profiles (user_id,nickname,avatar,service_title,phone)
 SELECT n,CASE MOD(n,5) WHEN 0 THEN ' ' WHEN 1 THEN '匿名设计师' ELSE CONCAT(' 设计师',n,' ') END,
 'https://example.org/avatar.jpg',' 主创 ','never-public' FROM seq WHERE n<=100 AND MOD(n,5)<>2`,
		`INSERT INTO templates (id,name,category,main_tab,description,thumbnail,preview_url,images,price,is_free,download_count,like_count,status,publish_scope,creator,creator_user_id,created_at,updated_at)
 SELECT n,CONCAT('villa',n),'villa','home',CONCAT('说明',CHAR(10),CHAR(10),'提示词: never-public'),
 'https://example.org/full.jpg','https://example.org/full.jpg','["https://example.org/full.jpg"]',IF(MOD(n,2)=0,88,0),MOD(n,2),n,n,
 IF(n=502,'draft','published'),IF(n=501,'homepage_only','square'),'author',IF(MOD(n,17)=0,NULL,1+MOD(n-1,100)),
 DATE_ADD('2026-01-01',INTERVAL n SECOND), DATE_ADD('2026-01-01',INTERVAL n SECOND) FROM seq`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	router := gin.New()
	RegisterTemplateRoutes(router.Group("/api/v1/miniprogram"), templates, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, profiles, nil, users, nil, nil, nil)
	return db, router, templates
}

func reactionPageRequest(t *testing.T, r http.Handler, url string) []byte {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/templates"+url, nil))
	if w.Code != 200 {
		t.Fatalf("status=%d: %.180s", w.Code, w.Body.String())
	}
	return w.Body.Bytes()
}

func checkReactionPage(t *testing.T, body []byte, size, page int) {
	t.Helper()
	var result struct {
		Code int
		Data struct {
			List        []map[string]any
			Total, Page int
			Size        int `json:"page_size"`
		}
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	d := result.Data
	if result.Code != 0 || d.Total != 500 || d.Page != page || d.Size != size || len(d.List) != size || bytes.Contains(body, []byte("never-public")) {
		t.Fatalf("page=%d total=%d size=%d count=%d or exposed private data", d.Page, d.Total, d.Size, len(d.List))
	}
	for i, row := range d.List {
		id := 500 - (page-1)*size - i
		if row["id"] != float64(id) || row["description"] != "说明" || row["publish_scope"] != "square" || row["status"] != "published" {
			t.Fatalf("wrong order or visibility at %d", id)
		}
		if row["like_count"] != float64(id) || row["download_count"] != float64(id) {
			t.Fatalf("wrong template counters at %d", id)
		}
		if id%2 == 0 {
			if row["images"] != "[]" || row["preview_url"] != "" || row["thumbnail"] != "" || row["price"] != float64(88) || row["is_free"] != false {
				t.Fatalf("locked media at %d", id)
			}
		} else if row["images"] != `["https://example.org/full.jpg"]` || row["is_free"] != true {
			t.Fatalf("free image missing at %d", id)
		}
		if id%17 == 0 {
			if row["creator_info"] != nil {
				t.Fatalf("unexpected creator at %d", id)
			}
			continue
		}
		uid := 1 + (id-1)%100
		name, title := "设计师"+strconv.Itoa(uid), "主创"
		if uid%5 <= 2 {
			name = "user" + strconv.Itoa(uid)
		}
		if uid%5 == 2 {
			title = "设计师"
		}
		if uid%10 == 0 {
			name = "匿名设计师"
		} // historical NULL on the fallback user row
		info, ok := row["creator_info"].(map[string]any)
		if !ok || info["user_id"] != float64(uid) || info["title"] != title || info["name"] != name || len(info) != 4 {
			t.Fatalf("creator at %d got %v want %s/%s", id, info, name, title)
		}
	}
}

func reactionReadStatus(t *testing.T, db *sql.DB) map[string]int64 {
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

func reactionPrepares(t *testing.T, db *sql.DB) int {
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

// A legacy table can remain in service until an operator opts in. Neither a
// filesort nor an unrelated access plan may change the boundary between pages.
func TestPublicRankingTiesAcrossPagesMySQL(t *testing.T) {
	db, router, _ := reactionPageFixture(t)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE templates SET like_count=10, download_count=10, created_at='2026-01-01 12:00:00'")
	for _, layout := range []string{"current", "legacy"} {
		if layout == "legacy" {
			exec("ALTER TABLE templates DROP INDEX idx_public_tab_rank, DROP INDEX idx_public_download_rank, ADD INDEX idx_like_count(like_count), ADD INDEX idx_download_count(download_count)")
		}
		for _, query := range []string{"?main_tab=home", "/search?keyword=villa"} {
			for page := 1; page <= 2; page++ {
				raw := reactionPageRequest(t, router, query+"&page_size=12&page="+strconv.Itoa(page))
				var reply struct {
					Code int
					Data struct {
						Total int
						Page  int
						List  []struct{ ID int }
					}
				}
				if err := json.Unmarshal(raw, &reply); err != nil || reply.Code != 0 || reply.Data.Total != 500 || reply.Data.Page != page || len(reply.Data.List) != 12 {
					t.Fatalf("%s %s page %d: invalid response: %v", layout, query, page, err)
				}
				for i, card := range reply.Data.List {
					if want := 500 - 12*(page-1) - i; card.ID != want {
						t.Fatalf("%s %s page %d item %d: got %d want %d", layout, query, page, i, card.ID, want)
					}
				}
			}
		}
	}
}
