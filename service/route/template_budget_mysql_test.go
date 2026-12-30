package route

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"service/internal/testmysql"
	"service/model"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

func TestTemplateBudgetMySQLHTTP(t *testing.T) {
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	templates := model.NewTemplateModel(db)
	if err := templates.InitTable(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := templates.InitBudgetTable(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO templates (id,name,category,description,thumbnail,preview_url,images,price,status,publish_scope,creator) VALUES
 (987,'新宋式','villa','','','','[]',68,'published','square','admin'),
 (963,'中式','villa','','','','[]',88,'published','square','admin'),
 (188,'图册','villa','','','','[]',77,'published','square','admin'),
 (360,'主页','villa','','','','[]',9,'published','homepage_only','admin'),
 (599,'草稿','villa','','','','[]',1,'draft','square','admin')`); err != nil {
		t.Fatal(err)
	}
	if _, err := templates.GetByID(987); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	router := gin.New()
	router.Use(sessions.Sessions("test", cookie.NewStore([]byte("test-only-cookie-signing-key-32-bytes"))))
	admin := router.Group("/api/v1/management", func(c *gin.Context) {
		sess := sessions.Default(c)
		sess.Set("user_id", int64(10))
		sess.Set("username", "operator")
	}, AuthRequired)
	RegisterTemplateManagementRoutes(admin, templates, nil, nil, nil, nil)
	RegisterTemplateRoutes(router.Group("/api/v1/miniprogram"), templates, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	request := func(url string, body any, want int) map[string]any {
		t.Helper()
		method := http.MethodGet
		if body != nil {
			method = http.MethodPut
		}
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, url, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("%s %s HTTP %d want %d: %s", method, url, out.Code, want, out.Body.String())
		}
		var envelope struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(out.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data
	}
	const config = "/api/v1/management/templates/budget-config"
	const public = "/api/v1/miniprogram/templates"
	initial := request(config, nil, 200)
	if initial["revision"] != float64(0) || initial["published_version"] != float64(0) || initial["draft"] != nil {
		t.Fatalf("initial state: %v", initial)
	}
	m := map[string]any{"id": "J02", "name": "新中式", "floorCount": 3, "footprintArea": 142, "buildingArea": 380, "basementType": "全地下室", "roofType": "坡屋顶", "facadeStyle": "真石漆", "windowStandard": "标准型"}
	rates := map[string]any{"标准型": 680}
	bindings := map[string]string{"987": "J02", "963": "J02"}
	doc := map[string]any{"masters": []any{m}, "bindings": bindings, "rates": rates}
	save := func(revision int, want int) map[string]any {
		t.Helper()
		return request(config, map[string]any{"action": "save", "config": doc, "revision": revision}, want)
	}
	publish := func(revision int, want int) map[string]any {
		t.Helper()
		return request(config, map[string]any{"action": "publish", "revision": revision}, want)
	}
	publish(0, 400)
	request(config, map[string]any{"action": "save", "config": doc}, 400)
	request(config, map[string]any{"action": "publish", "revision": 0, "config": doc}, 400)
	request(config, map[string]any{"action": "rollback", "revision": 0, "version": 1}, 400)
	m["price"] = 10
	save(0, 400)
	delete(m, "price")
	for _, id := range []string{"360", "599", "42", "0987"} {
		bindings[id] = "J02"
		save(0, 400)
		delete(bindings, id)
	}
	if state := save(0, 200); state["revision"] != float64(1) || state["draft"] == nil || state["published_version"] != float64(0) {
		t.Fatalf("draft: %v", state)
	}
	if _, ok := request(public+"/987", nil, 200)["budget_reference"]; ok {
		t.Fatal("unpublished draft leaked")
	}
	save(0, 409)
	if _, err := db.Exec("UPDATE templates SET publish_scope='homepage_only' WHERE id=963"); err != nil {
		t.Fatal(err)
	}
	publish(1, 400)
	if _, err := db.Exec("UPDATE templates SET publish_scope='square' WHERE id=963"); err != nil {
		t.Fatal(err)
	}
	if state := publish(1, 200); state["draft"] != nil || state["published_version"] != float64(1) || state["revision"] != float64(2) {
		t.Fatalf("publish: %v", state)
	}
	// 模拟已有发布版本后的服务重启，迁移不得清空快照或锁死后续写入。
	if err := templates.InitBudgetTable(); err != nil {
		t.Fatal(err)
	}
	if state := request(config, nil, 200); state["revision"] != float64(2) || state["published_version"] != float64(1) {
		t.Fatalf("migration dropped existing budget: %v", state)
	}
	check := func(item map[string]any, version int, rate float64) {
		t.Helper()
		r := item["budget_reference"].(map[string]any)
		if len(r) != 3 || r["version"] != float64(version) || r["master"].(map[string]any)["id"] != "J02" || r["rates"].(map[string]any)["标准型"] != rate {
			t.Fatalf("bad reference: %v", r)
		}
	}
	for _, path := range []string{"", "/search?keyword=式"} {
		list := request(public+path, nil, 200)["list"].([]any)
		matched := 0
		for _, row := range list {
			item := row.(map[string]any)
			if item["id"] == float64(188) {
				if _, ok := item["budget_reference"]; ok {
					t.Fatal("unbound template received a price")
				}
				continue
			}
			check(item, 1, 680)
			matched++
		}
		if matched != 2 {
			t.Fatalf("%s: %d public templates bound", path, matched)
		}
	}
	detail := request(public+"/987", nil, 200)
	check(detail, 1, 680)
	if detail["price"] != float64(68) {
		t.Fatal("stone price changed")
	}
	rates["标准型"] = 710
	delete(bindings, "963")
	save(2, 200)
	check(request(public+"/987", nil, 200), 1, 680)
	publish(3, 200)
	check(request(public+"/987", nil, 200), 2, 710)
	if _, ok := request(public+"/963", nil, 200)["budget_reference"]; ok {
		t.Fatal("unbound template retained its price")
	}
	old, err := templates.TemplateBudgetReference(t.Context(), 963, 1)
	if err != nil || old.Version != 1 || old.Rates["标准型"] != 680 || old.Master.ID != "J02" {
		t.Fatalf("missing original quote: %v %v", old, err)
	}
	for _, idVersion := range [][2]int64{{963, 2}, {963, 3}, {188, 1}, {987, 0}} {
		if _, err := templates.TemplateBudgetReference(t.Context(), idVersion[0], idVersion[1]); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("invalid reference %v: %v", idVersion, err)
		}
	}
	save(4, 200)
	state := request(config, map[string]any{"action": "rollback", "version": 1, "revision": 5}, 200)
	if state["published_version"] != float64(3) || state["revision"] != float64(6) || state["draft"] != nil || len(state["history"].([]any)) != 3 {
		t.Fatalf("rollback: %v", state)
	}
	var operator, source int64
	if err := db.QueryRow("SELECT operator_id,source_version FROM template_budget_revisions WHERE version=3 AND action='rollback'").Scan(&operator, &source); err != nil || operator != 10 || source != 1 {
		t.Fatalf("missing rollback audit: operator=%d source=%d err=%v", operator, source, err)
	}
	check(request(public+"/987", nil, 200), 3, 680)
	check(request(public+"/963", nil, 200), 3, 680)
	if _, err := db.Exec("UPDATE templates SET status='archived' WHERE id=963"); err != nil {
		t.Fatal(err)
	}
	request(public+"/963", nil, 404)
	bindings["963"] = "J02"
	save(6, 200)
	publish(7, 200)
	if _, err := db.Exec("DROP TABLE template_budget_revisions"); err != nil {
		t.Fatal(err)
	}
	if _, ok := request(public+"/987", nil, 200)["budget_reference"]; ok {
		t.Fatal("missing config table must disable prices only")
	}
	request(config, nil, 500)
}
