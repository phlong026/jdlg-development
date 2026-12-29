package route

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/config"
	"service/internal/testmysql"
	"service/model"
)

// One connection makes SHOW SESSION STATUS measure exactly the request under test.
func designerPageFixture(t *testing.T) (*sql.DB, *gin.Engine) {
	t.Helper()
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	users, profiles, certs := model.NewUserModel(db), model.NewUserProfileModel(db), model.NewCertificationApplicationModel(db)
	works, orders, stones, reviews := model.NewTemplateModel(db), model.NewUserOrderModel(db), model.NewStoneRecordModel(db), model.NewDesignerReviewModel(db)
	for _, init := range []func() error{users.InitTable, profiles.InitTable, certs.InitTable, works.InitTable, orders.InitTable, stones.InitTable, reviews.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	// The homepage fixture uses the later order timestamp. Keep its original
	// rows and assertions without migrating the live order schema here.
	var hasUpdatedAt bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'user_orders' AND column_name = 'updated_at')").Scan(&hasUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if !hasUpdatedAt {
		if _, err := db.Exec("ALTER TABLE user_orders ADD COLUMN updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP"); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		"CREATE TEMPORARY TABLE seq AS WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM s WHERE n<600) SELECT n FROM s",
		"INSERT INTO users (id,username,password,user_type,created_at,updated_at) SELECT n, IF(n=63,'wx_internal',CONCAT(' designer',n,' ')), '',IF(n=62,'management','miniprogram'),'2026-01-05','2026-01-06' FROM seq WHERE n<=63",
		"INSERT INTO user_profiles (user_id,nickname,avatar,service_title,phone,designer_region,specialty_styles,designer_visible) SELECT n,IF(MOD(n,5)=0,'',CONCAT(' 甲第',n,' ')),'https://example.org/a.jpg',IF(MOD(n,2)=0,' 主创 ',''),'never-public','江苏 南京',IF(MOD(n,2)=0,'庭院、别墅','室内'),n<>61 FROM seq WHERE n<=62 AND n<>57",
		"INSERT INTO certification_applications(user_id,type,identity_type,status,real_name,aliyun_passed) SELECT n,'designer','建筑师','approved','never-public',1 FROM seq WHERE n<=60 AND MOD(n,3)=0",
		"INSERT INTO certification_applications(user_id,type,identity_type,status) VALUES(60,'designer','普通','pending_review')",
		"INSERT INTO templates (id,name,category,main_tab,description,thumbnail,preview_url,images,price,is_free,download_count,like_count,status,publish_scope,creator,creator_user_id,created_at,updated_at) " +
			"SELECT n,CONCAT('villa',n),'villa',IF(n<=60,'material','template'),CONCAT('说明',CHAR(10),CHAR(10),'提示词: never-public'),'https://example.org/a.jpg','https://example.org/b.jpg','[]',88,0,n,601-n,IF(n<=480 AND MOD(n,60)=59,'draft','published'),IF(n<=60,'homepage_only','square'),'author',IF(n<=480,1+MOD(n-1,60),1),DATE_ADD('2026-01-01',INTERVAL n SECOND),DATE_ADD('2026-01-01',INTERVAL n SECOND) FROM seq",
		"INSERT INTO templates (creator,name,category,creator_user_id,status,description,thumbnail,preview_url,images) SELECT 'author','never-public','villa',n,'published','','','','[]' FROM seq WHERE n BETWEEN 61 AND 63",
		"INSERT INTO designer_reviews(order_id,designer_user_id,reviewer_name,content,created_at) SELECT n,n,'会员','好评','2026-01-02' FROM seq WHERE n<=60",
		"INSERT INTO user_orders(id,user_id,designer_user_id,order_no,type,title,created_at,updated_at) SELECT n,99,n,CONCAT('never-public',n),'service','never-public','2026-01-02','2026-01-02' FROM seq WHERE n<=60",
		"INSERT INTO stone_records(user_id,type,amount,scene_desc) SELECT n,'task',400,'模板付费' FROM seq WHERE n<=60",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	router := gin.New()
	RegisterUserDataRoutes(router.Group("/api/v1/miniprogram"), nil, nil, nil, nil, nil, stones, orders, nil, users, works, profiles, nil, certs, reviews, nil, nil, &config.Config{})
	return db, router
}

func designerRequest(t *testing.T, router http.Handler, suffix string) []byte {
	t.Helper()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/designers"+suffix, nil))
	if w.Code != 200 {
		t.Fatalf("status %d: %.200s", w.Code, w.Body.Bytes())
	}
	return w.Body.Bytes()
}

func checkDesignerPage(t *testing.T, body []byte, count, total int) {
	t.Helper()
	var response struct {
		Code int
		Data struct {
			Total int
			List  []map[string]any
			Works []map[string]any
			Stats map[string]any
		}
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatal(err)
	}
	d := response.Data
	if response.Code != 0 || bytes.Contains(body, []byte("never-public")) || bytes.Contains(body, []byte("wx_internal")) || bytes.Contains(body, []byte("total_earnings")) {
		t.Fatal("unexpected response or private data")
	}
	if total == 0 {
		if len(d.Works) != count || d.Stats["total_works"] != float64(count) {
			t.Fatalf("works=%d stats=%v", len(d.Works), d.Stats)
		}
		for _, work := range d.Works {
			if work["creator_info"] == nil {
				t.Fatal("creator missing")
			}
		}
		return
	}
	if len(d.List) != count || d.Total != total {
		t.Fatalf("list=%d total=%d", len(d.List), d.Total)
	}
	seen := map[int]bool{}
	for _, item := range d.List {
		id := int(item["designer_user_id"].(float64))
		if id < 1 || id > 60 || seen[id] || item["designer_visible"] != true {
			t.Fatalf("invalid designer %d", id)
		}
		seen[id] = true
		if id%3 == 0 && item["cert_status"] != "approved" {
			t.Fatalf("wrong certification %d", id)
		}
		previews := item["work_previews"].(map[string]any)
		for _, kind := range []string{"popular", "latest"} {
			rows := previews[kind].([]any)
			if id == 59 {
				if len(rows) != 0 {
					t.Fatal("draft leaked")
				}
				continue
			}
			if len(rows) != 2 {
				t.Fatalf("designer %d: %s has %d works", id, kind, len(rows))
			}
			for _, row := range rows {
				work := row.(map[string]any)
				if work["creator_user_id"] != float64(id) || work["creator_info"].(map[string]any)["user_id"] != float64(id) {
					t.Fatalf("wrong creator for %d", id)
				}
			}
		}
	}
}

// Exercise the real page size, filtered second page, maximum size and both
// sparse and busy homepages. Verify complete response bytes outside timing.
func TestDesignerPageMySQLBenchmark(t *testing.T) {
	db, r := designerPageFixture(t)
	for _, tc := range []struct {
		path         string
		count, total int
	}{
		{"?page_size=10", 10, 60},
		{"?page_size=10&page=2&sort=popular&specialty=庭院", 10, 30},
		{"?page_size=50&sort=latest", 50, 60},
		{"/57/homepage", 8, 0},
		{"/1/homepage", 128, 0},
	} {
		ref := designerRequest(t, r, tc.path)
		checkDesignerPage(t, ref, tc.count, tc.total)
		if !bytes.Equal(ref, designerRequest(t, r, tc.path)) {
			t.Fatal("warmup drift")
		}
		n := templatePageSelects(t, db)
		samples := make([]int64, 9)
		for i := range samples {
			start := time.Now()
			body := designerRequest(t, r, tc.path)
			samples[i] = time.Since(start).Microseconds()
			if !bytes.Equal(body, ref) {
				t.Fatal("response drift: " + tc.path)
			}
		}
		reads := templatePageSelects(t, db) - n
		slices.Sort(samples)
		t.Logf("page=%s selects=%d/9 median_us=%d samples_us=%v bytes=%d sha256=%x", tc.path, reads, samples[4], samples, len(ref), sha256.Sum256(ref))
	}
}

func TestDesignerPageMySQLQueryBound(t *testing.T) {
	db, r := designerPageFixture(t)
	for _, tc := range []struct {
		path string
		max  int
	}{{"?page_size=10", 8}, {"?page_size=50", 8}, {"/1/homepage", 16}} {
		n := templatePageSelects(t, db)
		designerRequest(t, r, tc.path)
		if count := templatePageSelects(t, db) - n; count < 1 || count > tc.max {
			t.Errorf("%s: got %d SELECTs, want 1..%d", tc.path, count, tc.max)
		}
	}
}

func TestCertificationDirectoryHistoryMySQL(t *testing.T) {
	db, r := designerPageFixture(t)
	// Independent reference order without any certification bonus.
	rows, err := db.Query(`SELECT u.id FROM users u LEFT JOIN templates t ON t.creator_user_id=u.id AND t.status='published'
 WHERE u.id<=60 GROUP BY u.id ORDER BY COUNT(t.id)>0 DESC,COALESCE(SUM(t.like_count),0) DESC,MAX(t.created_at) DESC,u.id DESC`)
	if err != nil {
		t.Fatal(err)
	}
	var expected []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		expected = append(expected, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	for _, change := range []string{"aliyun_passed=0, refund_review=0", "aliyun_passed=1,refund_review=1"} {
		res, err := db.Exec("UPDATE certification_applications SET " + change + " WHERE status='approved'")
		if err != nil {
			t.Fatal(err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 20 {
			t.Fatalf("history coverage %d %v", n, err)
		}
		var actual []int
		for _, page := range []string{"1", "2"} {
			before := templatePageSelects(t, db)
			body := designerRequest(t, r, "?page_size=50&page="+page)
			reads := templatePageSelects(t, db) - before
			if reads < 1 || reads > 8 {
				t.Errorf("unexpected read count %d", reads)
			}
			var response struct {
				Data struct {
					Total int
					List  []struct {
						ID     int    `json:"designer_user_id"`
						Status string `json:"cert_status"`
					}
				}
			}
			if err := json.Unmarshal(body, &response); err != nil || response.Data.Total != 60 || bytes.Contains(body, []byte("never-public")) {
				t.Fatal("unexpected directory scope")
			}
			for _, item := range response.Data.List {
				if item.Status == "approved" {
					t.Errorf("invalid public badge %d: %s", item.ID, change)
				}
				actual = append(actual, item.ID)
			}
		}
		if len(actual) != 60 || !slices.Equal(actual, expected) {
			t.Errorf("invalid certification ranking %s: %v != %v", change, actual, expected)
		}
	}
}

func TestDesignerCenterReadFailuresKeepSessionMySQL(t *testing.T) {
	db, get := signedPageRequester(t)
	const path = "/user/designer-center"
	get(path, 200)
	for _, tc := range []struct{ breakRead, restore string }{
		{"UPDATE user_profiles SET has_password=2 WHERE user_id=3", "UPDATE user_profiles SET has_password=0 WHERE user_id=3"},
		{"RENAME TABLE templates TO offline_templates", "RENAME TABLE offline_templates TO templates"},
		{"RENAME TABLE certification_applications TO offline_applications", "RENAME TABLE offline_applications TO certification_applications"},
	} {
		if _, err := db.Exec(tc.breakRead); err != nil {
			t.Fatal(err)
		}
		raw := get(path, 500)
		var reply struct {
			Code int
			Msg  string
		}
		if err := json.Unmarshal(raw, &reply); err != nil || reply.Code != 500 || reply.Msg == "" || bytes.Contains(raw, []byte("templates")) || bytes.Contains(raw, []byte("1146")) || bytes.Contains(raw, []byte("never-public")) || bytes.Contains(raw, []byte(`"data"`)) {
			t.Error("private center leaked data or returned invalid error")
		}
		if _, err := db.Exec(tc.restore); err != nil {
			t.Fatal(err)
		}
		get(path, 200)
	}
	if _, err := db.Exec("DELETE FROM users WHERE id=3"); err != nil {
		t.Fatal(err)
	}
	get(path, 401)
}
