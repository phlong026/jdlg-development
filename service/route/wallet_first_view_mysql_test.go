package route

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"service/config"
	"service/function"
	"service/internal/testmysql"
	"service/model"
)

func TestWalletFirstViewMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_WALLET_TEST_MYSQL_DSN")
	execSQL := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	execSQL("CREATE TABLE users (id BIGINT UNSIGNED PRIMARY KEY, stones BIGINT NOT NULL, user_type VARCHAR(24) DEFAULT 'miniprogram', merge_status VARCHAR(24) DEFAULT 'normal', merged_to_user_id BIGINT NULL) ENGINE=InnoDB")
	execSQL("INSERT INTO users (id,stones) VALUES (71,100),(72,777),(73,0)")
	records := model.NewStoneRecordModel(db)
	if err := records.InitTable(); err != nil {
		t.Fatal(err)
	}
	execSQL(`INSERT INTO stone_records (user_id,type,amount,scene_desc,remark,created_at) VALUES
 (71,'checkin',123,'old','',DATE_SUB(NOW(),INTERVAL 31 DAY)),
 (71,'checkin',1,'','',NOW()),(71,'task',2,'','',NOW()),
 (71,'invite',4,'','',NOW()),(71,'invite_reward',8,'','',NOW()),
 (71,'manual_grant',16,'','',NOW()),(71,'recharge',32,'','',NOW()),
 (71,'consume',64,'','',NOW()),(71,'manual_deduct',128,'','',NOW()),
 (71,'withdraw',256,'提现','备注',NOW()),(72,'checkin',99999,'other','',NOW())`)
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { client.Close() })
	sessions := model.NewCodeSessionRedisModel(db, client)
	newToken := func(id string, uid int64, banned bool) string {
		t.Helper()
		raw, err := json.Marshal(model.CodeSession{SessionID: id, DeviceID: "fixture", UserID: uid, IsBanned: banned})
		if err != nil {
			t.Fatal(err)
		}
		if err := client.HSet(context.Background(), "code_session:session:"+id, "data", raw).Err(); err != nil {
			t.Fatal(err)
		}
		token, err := function.GenerateToken(id)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	router := gin.New()
	RegisterUserDataRoutes(router.Group("/api/v1/miniprogram"), sessions, model.NewUserRedisModel(db, client), nil, nil, nil, records, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	get := func(path, token string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/user/stones"+path, nil)
		req.Header.Set("token", token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("status = %d, want %d", w.Code, status)
		}
		var res struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if status != http.StatusOK && res.Data != nil {
			t.Fatal("unauthorized data")
		}
		if path == "?view=wallet" && status == http.StatusOK && !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Error("wallet must not be cached")
		}
		return res.Data
	}
	const view = "?view=wallet"
	token := newToken("wallet-owner", 71, false)
	get(view, "", 401)
	get(view, "invalid", 401)
	get(view, newToken("wallet-banned", 71, true), 403)
	if legacy := get("", token, 200); legacy["stones"] != float64(100) || len(legacy) != 1 {
		t.Fatalf("legacy balance %v", legacy)
	}
	old := get("/summary", token, 200)
	if old["recent_gain"] != float64(63) || old["recent_consume"] != float64(192) || old["checkin_total"] != float64(124) {
		t.Fatalf("legacy summary %v", old)
	}
	data := get(view+"&user_id=72&page_size=100", token, 200)
	if data["stones"] != float64(100) || data["recent_gain"] != old["recent_gain"] || data["recent_consume"] != old["recent_consume"] {
		t.Fatalf("wallet summary %v", data)
	}
	list, ok := data["list"].([]any)
	if !ok || len(list) != 5 {
		t.Fatalf("expected 5 recent rows, got %v", data)
	}
	for i, item := range list {
		row := item.(map[string]any)
		if row["id"] != float64(10-i) || row["user_id"] != nil || row["created_at"] == nil {
			t.Fatalf("wrong order or data: %v", row)
		}
	}
	first := list[0].(map[string]any)
	if first["scene_desc"] != "提现" || first["remark"] != "备注" || first["amount"] != float64(256) || first["type"] != "withdraw" {
		t.Fatalf("first row %v", first)
	}
	empty := get(view, newToken("wallet-empty", 73, false), 200)
	emptyRows, ok := empty["list"].([]any)
	if !ok || len(emptyRows) != 0 || empty["recent_gain"] != float64(0) || empty["recent_consume"] != float64(0) || empty["stones"] != float64(0) {
		t.Fatalf("empty %v", empty)
	}
	execSQL("UPDATE users SET stones=120 WHERE id=71")
	execSQL("INSERT INTO stone_records (user_id,type,amount) VALUES (71,'recharge',20)")
	fresh := get(view, token, 200)
	if fresh["stones"] != float64(120) || fresh["recent_gain"] != float64(83) || fresh["list"].([]any)[0].(map[string]any)["id"] != float64(12) {
		t.Fatalf("stale %v", fresh)
	}
	postDetails := func(t *testing.T, body string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/miniprogram/user/stones/details", strings.NewReader(body))
		req.Header.Set("token", token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		var res struct {
			Code int            `json:"code"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if status == http.StatusOK && (w.Code != status || res.Code != 0) {
			t.Fatalf("details %s status=%d code=%d, want success", body, w.Code, res.Code)
		}
		if status != http.StatusOK && (w.Code != status || res.Code != status || res.Data != nil) {
			t.Errorf("details %s status=%d code=%d hasData=%t, want %d", body, w.Code, res.Code, res.Data != nil, status)
		}
		return res.Data
	}
	fastDetails := postDetails(t, `{"page":1,"page_size":2,"fast":true}`, http.StatusOK)
	if _, hasTotal := fastDetails["total"]; hasTotal {
		t.Fatalf("fast details unexpectedly counted all rows: %v", fastDetails)
	}
	if fastDetails["has_more"] != true || len(fastDetails["list"].([]any)) != 2 {
		t.Fatalf("fast details page: %v", fastDetails)
	}
	legacyDetails := postDetails(t, `{"page":1,"page_size":2}`, http.StatusOK)
	if legacyDetails["total"].(float64) < 3 || len(legacyDetails["list"].([]any)) != 2 {
		t.Fatalf("legacy details total contract changed: %v", legacyDetails)
	}
	t.Run("offset_overflow", func(t *testing.T) {
		for _, fast := range []bool{false, true} {
			body := func(page int) string {
				return fmt.Sprintf(`{"page":%d,"page_size":4,"fast":%t}`, page, fast)
			}
			// The final valid offset is still an empty page. The next two
			// examples would wrap to a negative value and zero, respectively.
			last := postDetails(t, body(math.MaxInt/4+1), http.StatusOK)
			if rows, present := last["list"]; !present || rows != nil && len(rows.([]any)) != 0 {
				t.Fatalf("valid deep page fast=%t yielded nonempty or missing list", fast)
			}
			if fast && last["has_more"] != false || !fast && last["total"] != legacyDetails["total"] {
				t.Fatalf("valid deep page metadata changed for fast=%t", fast)
			}
			postDetails(t, body(math.MaxInt/4+2), http.StatusBadRequest)
			postDetails(t, body(math.MaxInt/2+2), http.StatusBadRequest)
		}
	})
	t.Run("account_page_limits", func(t *testing.T) {
		checkAccountPageLimits(t, sessions, client, token)
	})
	// 用独立连接暂时阻塞流水读取，余额不应跟着统计等待数秒。
	t.Run("slow records", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		locker, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer locker.Close()
		if _, err := locker.ExecContext(ctx, "LOCK TABLES stone_records WRITE"); err != nil {
			t.Fatal(err)
		}
		defer locker.ExecContext(ctx, "UNLOCK TABLES")
		start := time.Now()
		fallback := get(view, token, 200)
		if len(fallback) != 1 || fallback["stones"] != float64(120) || time.Since(start) >= time.Second {
			t.Fatalf("slow records blocked balance for %s: %v", time.Since(start), fallback)
		}
		t.Logf("balance fallback after %s", time.Since(start))
	})
	execSQL("RENAME TABLE stone_records TO unavailable_records")
	if fallback := get(view, token, 200); len(fallback) != 1 || fallback["stones"] != float64(120) {
		t.Fatalf("failed to isolate details error: %v", fallback)
	}
}

func checkAccountPageLimits(t *testing.T, sessions *model.CodeSessionRedisModel, client *redis.Client, token string) {
	t.Helper()
	db, _, templates := templatePageFixture(t)
	income, orders, invites := model.NewStoneRecordModel(db), model.NewUserOrderModel(db), model.NewInviteRelationModel(db)
	for _, init := range []func() error{income.InitTable, orders.InitTable, invites.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	// Three rows for the signed-in owner and a newer row belonging to someone else.
	for _, q := range []string{
		"UPDATE templates SET creator_user_id=NULL WHERE creator_user_id=71 AND id<271",
		"INSERT INTO stone_records (id,user_id,type,amount,scene_desc,remark,created_at) SELECT n,IF(n=4,72,71),'task',n,'模板付费','',DATE_ADD('2026-01-01',INTERVAL n SECOND) FROM seq WHERE n<=4",
		"INSERT INTO user_orders (id,user_id,order_no,type,created_at) SELECT n,IF(n=4,72,71),CONCAT('test',n),'recharge',DATE_ADD('2026-01-01',INTERVAL n SECOND) FROM seq WHERE n<=4",
		"INSERT INTO invite_relations (id,inviter_user_id,invitee_user_id,invited_at) SELECT n,IF(n=4,72,71),n,DATE_ADD('2026-01-01',INTERVAL n SECOND) FROM seq WHERE n<=4",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	r := gin.New()
	RegisterUserDataRoutes(r.Group("/api/v1/miniprogram"), sessions, model.NewUserRedisModel(db, client), nil, nil, nil, income, orders, invites, model.NewUserModel(db), templates, nil, nil, nil, nil, nil, nil, &config.Config{})
	for _, route := range []struct {
		path string
		cap  int
		ids  []int
	}{{"templates", 50, []int{471, 371, 271}}, {"templates/income", 50, []int{3, 2, 1}}, {"orders", 100, []int{3, 2, 1}}, {"invite/records", 100, []int{3, 2, 1}}} {
		check := func(auth, page string, size, status, expectedSize int, ids ...int) {
			t.Helper()
			path := "/api/v1/miniprogram/user/" + route.path
			get := route.path == "invite/records"
			var req *http.Request
			switch {
			case get:
				if page != "" {
					path += fmt.Sprintf("?page=%s&page_size=%d", page, size)
				}
				req = httptest.NewRequest(http.MethodGet, path, nil)
			default:
				body := "{}"
				if page != "" {
					body = fmt.Sprintf(`{"page":%s,"page_size":%d}`, page, size)
				}
				req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
			}
			req.Header.Set("token", auth)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			var result struct {
				Code int
				Data *struct {
					Total int
					List  []struct{ ID int }
					Size  int `json:"page_size"`
					Page  int
				}
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			d := result.Data
			if w.Code != status || status != http.StatusOK && (d != nil || result.Code != status) {
				t.Errorf("%s page=%q size=%d status=%d code=%d hasData=%t want %d", route.path, page, size, w.Code, result.Code, d != nil, status)
				return
			}
			if status != http.StatusOK {
				return
			}
			wantedPage, _ := strconv.Atoi(page)
			if result.Code != 0 || d == nil || d.Total != 3 || len(d.List) != len(ids) || !get && (d.Size != expectedSize || d.Page != max(1, wantedPage)) {
				t.Fatalf("%s page=%q size=%d got %+v want %v", route.path, page, size, d, ids)
			}
			for i, id := range ids {
				if d.List[i].ID != id {
					t.Fatalf("%s page=%q ids=%v want %v", route.path, page, d.List, ids)
				}
			}
		}
		check("", "1", 2, 401, 0)
		check(token, "", 0, 200, 20, route.ids...)
		check(token, "0", 0, 200, 20, route.ids...)
		check(token, "1", route.cap, 200, route.cap, route.ids...)
		check(token, "1", route.cap+1, 200, 20, route.ids...)
		check(token, "1", 2, 200, 2, route.ids[:2]...)
		check(token, "2", 2, 200, 2, route.ids[2])
		check(token, strconv.Itoa(math.MaxInt/4+1), 4, 200, 4)
		check(token, strconv.Itoa(math.MaxInt/4+2), 4, 400, 0)
		check(token, strconv.Itoa(math.MaxInt/2+2), 4, 400, 0)
		check(token, strconv.Itoa(math.MaxInt)+"0", 1, 400, 0)
	}
}
