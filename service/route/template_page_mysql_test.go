package route

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"service/internal/testmysql"
	"service/model"

	"github.com/gin-gonic/gin"
)

// Exercise the actual public handlers, including media restrictions, old prompts,
// creator fallback and budget injection. Data and ordering are fixed across builds.
func templatePageFixture(t *testing.T) (*sql.DB, *gin.Engine, *model.TemplateModel) {
	t.Helper()
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	templates := model.NewTemplateModel(db)
	profiles := model.NewUserProfileModel(db)
	users := model.NewUserModel(db)
	for _, init := range []func() error{users.InitTable, profiles.InitTable, templates.InitTable, templates.InitBudgetTable} {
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
		`INSERT INTO template_budget_revisions(revision,version,action,operator_id,config) VALUES
 (1,1,'publish',1,'{"masters":[{"id":"v","name":"test"}],"bindings":{"500":"v"},"rates":{}}'),
 (2,NULL,'save',1,'{"masters":[],"bindings":{},"rates":{}}')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	router := gin.New()
	RegisterTemplateRoutes(router.Group("/api/v1/miniprogram"), templates, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, profiles, nil, users, nil, nil, nil)
	return db, router, templates
}

func templatePageSelects(t *testing.T, db *sql.DB) int {
	t.Helper()
	var name string
	var n int
	if err := db.QueryRow("SHOW SESSION STATUS LIKE 'Com_select'").Scan(&name, &n); err != nil {
		t.Fatal(err)
	}
	return n
}

func templatePageRequest(t *testing.T, r http.Handler, url string) []byte {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/templates"+url, nil))
	if w.Code != 200 {
		t.Fatalf("status=%d: %.180s", w.Code, w.Body.String())
	}
	return w.Body.Bytes()
}

func checkTemplatePage(t *testing.T, body []byte, size, page int) {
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
		if (row["budget_reference"] != nil) != (id == 500) {
			t.Fatalf("unpublished or missing budget at %d", id)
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

// Two warmups, nine complete HTTP requests. Keep query-count regression separate
// so the same timing harness also runs against the original revision.
func TestTemplatePageMySQLBenchmark(t *testing.T) {
	db, r, _ := templatePageFixture(t)
	// Keep the general 20/100/500 profiles and include real Mini Program
	// request sizes: agent references 8, square initial 12, filtered list 500.
	for _, shape := range []struct {
		prefix string
		sizes  []int
	}{
		{"?", []int{20, 100, 500}},
		{"/search?keyword=villa&", []int{20, 100, 500}},
		{"/search?keyword=villa&page=1&", []int{8}},
		{"?main_tab=home&page=1&", []int{12, 500}},
	} {
		for _, size := range shape.sizes {
			url := shape.prefix + "page_size=" + strconv.Itoa(size)
			ref := templatePageRequest(t, r, url)
			checkTemplatePage(t, ref, size, 1)
			if !bytes.Equal(ref, templatePageRequest(t, r, url)) {
				t.Fatal("warmup drift")
			}
			var samples []int64
			n := templatePageSelects(t, db)
			for range 9 {
				start := time.Now()
				body := templatePageRequest(t, r, url)
				samples = append(samples, time.Since(start).Microseconds())
				if !bytes.Equal(body, ref) {
					t.Fatalf("response changed for %s", url)
				}
			}
			reads := templatePageSelects(t, db) - n
			slices.Sort(samples)
			t.Logf("page=%s selects=%d/9 median_us=%d samples_us=%v bytes=%d sha256=%x", url, reads, samples[4], samples, len(ref), sha256.Sum256(ref))
		}
	}
}

func TestTemplatePageMySQLQueryBound(t *testing.T) {
	db, r, _ := templatePageFixture(t)
	for _, url := range []string{"?page_size=500", "/search?keyword=villa&page_size=500"} {
		n := templatePageSelects(t, db)
		body := templatePageRequest(t, r, url)
		checkTemplatePage(t, body, 500, 1)
		if count := templatePageSelects(t, db) - n; count > 5 || count < 3 {
			t.Errorf("%s got %d SELECTs, expected 3..5", url, count)
		}
	}
}

func TestTemplatePageMySQLVariants(t *testing.T) {
	_, r, m := templatePageFixture(t)
	for _, url := range []string{"?category=hot", "?category=latest", "?main_tab=home&sub_tab=any&third_tab=any", "?page_size=501", "?category=villa"} {
		checkTemplatePage(t, templatePageRequest(t, r, url), 20, 1)
	}
	for _, url := range []string{"?page=2", "/search?keyword=villa&page=2"} {
		checkTemplatePage(t, templatePageRequest(t, r, url), 20, 2)
	}
	check := func(first int64) func([]*model.Template, error) {
		return func(rows []*model.Template, err error) {
			t.Helper()
			if err != nil || len(rows) == 0 || rows[0].ID != first || rows[0].Description != "说明" {
				t.Fatalf("want first=%d got %v err=%v", first, fmt.Sprint(rows), err)
			}
		}
	}
	check(502)(m.List("villa", "", 3, 0))
	check(501)(m.ListByCreatorUserID(1, "villa", 3, 0, nil))
	check(501)(m.ListPublishedByCreatorUserID(1, "villa", 3, 0))
	check(2)(m.ListWithoutImageMetadata(3, 1))
}

func TestTemplatePageMySQLCreatorFallback(t *testing.T) {
	db, r, _ := templatePageFixture(t)
	for _, tc := range []struct{ sql, want string }{
		{"UPDATE user_profiles SET has_password=2 WHERE user_id=99", "user99"},
		{"DROP TABLE user_profiles", "user99"},
		{"DROP TABLE users", "匿名设计师"},
	} {
		if _, err := db.Exec(tc.sql); err != nil {
			t.Fatal(err)
		}
		var result struct {
			Data struct {
				List []struct {
					Creator struct{ Name string } `json:"creator_info"`
				}
			}
		}
		if err := json.Unmarshal(templatePageRequest(t, r, "?page_size=2"), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Data.List) != 2 || result.Data.List[1].Creator.Name != tc.want {
			t.Errorf("fallback %v, want %s", result.Data, tc.want)
		}
	}
}

// The same creator can surface in a grid, search and a direct detail link.
// Internal account identifiers are never alternative display names.
func TestTemplatePageMySQLInternalNames(t *testing.T) {
	db, r, _ := templatePageFixture(t)
	for _, init := range []func() error{model.NewTemplateLikeModel(db).InitTable, model.NewUserFavoriteModel(db).InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	schema, err := os.ReadFile("../sql/template_explicit_likes_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"UPDATE users SET username=CONCAT(' Wx_private_',id,' ') WHERE id IN (97,99)",
		"UPDATE user_profiles SET nickname=' wX_private_nick ' WHERE user_id=99",
		"UPDATE templates SET creator=' WX_private_old ' WHERE id=497",
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	for _, url := range []string{"?page_size=4", "/search?keyword=villa&page_size=4", "/499", "/497"} {
		body := templatePageRequest(t, r, url)
		if bytes.Contains(body, []byte("private_")) || !bytes.Contains(body, []byte("匿名设计师")) {
			t.Errorf("%s: internal identifier or missing anonymous attribution", url)
		}
	}
	// An actual public nickname still wins over an internal account name.
	if _, err := db.Exec("UPDATE user_profiles SET nickname='真实署名' WHERE user_id=99"); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"?page_size=4", "/499"} {
		body := templatePageRequest(t, r, url)
		if !bytes.Contains(body, []byte("真实署名")) || bytes.Contains(body, []byte("private_")) {
			t.Errorf("%s: wrong public name", url)
		}
	}
}

func TestTemplatePageMySQLRankedPagination(t *testing.T) {
	db, r, _ := templatePageFixture(t)
	for _, category := range []string{"hot", "latest"} {
		t.Run(category, func(t *testing.T) {
			checkTemplatePage(t, templatePageRequest(t, r, "?category="+category+"&page=2"), 20, 2)
		})
	}
	// A unique final tie-breaker is necessary even with no intervening writes.
	if _, err := db.Exec("UPDATE templates SET created_at='2026-01-01', updated_at='2026-01-01',download_count=1,like_count=1"); err != nil {
		t.Fatal(err)
	}
	for _, filter := range []string{"?category=hot&", "?category=latest&", "?category=villa&", "?main_tab=home&", "/search?keyword=villa&"} {
		t.Run("tied/"+filter, func(t *testing.T) {
			for page := 1; page <= 2; page++ {
				checkTemplatePage(t, templatePageRequest(t, r, filter+"page="+strconv.Itoa(page)), 20, page)
			}
		})
	}
}
