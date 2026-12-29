package route

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/internal/testmysql"
	"service/model"
)

func templateCardsFixture(t *testing.T) (*gin.Engine, *sql.DB) {
	t.Helper()
	db := testmysql.Open(t, "JDLG_TEMPLATE_TEST_MYSQL_DSN")
	templates, profiles, users := model.NewTemplateModel(db), model.NewUserProfileModel(db), model.NewUserModel(db)
	for _, init := range []func() error{templates.InitTable, templates.InitBudgetTable, profiles.InitTable, users.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(id,username,password) VALUES (1,'作者一',''),(2,'备用作者','')")
	exec("INSERT INTO user_profiles(user_id,nickname,service_title,avatar) VALUES(1,'徽派设计师','主创','https://static.jiadilingguang.com/a.jpg')")
	var rows []string
	for i := 1; i <= 520; i++ {
		rows = append(rows, fmt.Sprintf("(%d,'案例外观','villa','scene','villa','modern','published','square','真实描述','https://static.jiadilingguang.com/%d.jpg','https://static.jiadilingguang.com/preview.jpg','[]','作品作者',%d,0,0,'2025-01-01 10:00:00')", i, i, 1+i%2))
	}
	exec("INSERT INTO templates(id,name,category,main_tab,sub_tab,third_tab,status,publish_scope,description,thumbnail,preview_url,images,creator,creator_user_id,like_count,download_count,created_at) VALUES " + strings.Join(rows, ","))
	router := gin.New()
	RegisterTemplateRoutes(router.Group(""), templates, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, profiles, nil, users, nil, nil, nil)
	return router, db
}

func TestTemplateCardsExactPagesAndLegacyAuthorsMySQL(t *testing.T) {
	router, db := templateCardsFixture(t)
	if _, err := db.Exec(`INSERT INTO templates (name,category,main_tab,sub_tab,third_tab,status,publish_scope,creator) VALUES
 ('历史外观','villa','scene',NULL,NULL,'published','square','甲'),
 ('私有外观','villa','scene','villa','modern','published','homepage_only','甲'),
 ('草稿外观','villa','scene','villa','modern','draft','square','甲'),
 ('跨类外观','villa','scene','villa','other','published','square','甲'),
 ('跨组外观','villa','scene','other','modern','published','square','甲'),
 ('跨栏外观','villa','style','villa','modern','published','square','甲')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE templates SET like_count = id = 1, download_count = id = 2 WHERE id IN (1,2)"); err != nil {
		t.Fatal(err)
	}
	request := func(path string) ([]map[string]any, int) {
		t.Helper()
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		var body struct {
			Data struct {
				List  []map[string]any
				Total int
			}
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != 200 {
			t.Fatalf("%s status=%d err=%v body=%.180s", path, response.Code, err, response.Body.String())
		}
		return body.Data.List, body.Data.Total
	}
	for _, source := range []struct {
		endpoint string
		first    int
	}{{"/templates?", 1}, {"/templates/search?keyword=外观&", 2}} {
		seen := map[int]bool{}
		for page := 1; page <= 44; page++ {
			list, total := request(source.endpoint + fmt.Sprintf("view=cards&main_tab=scene&sub_tab=villa&third_tab=modern&page=%d&page_size=12", page))
			if total != 520 || len(list) != min(12, 520-(page-1)*12) {
				t.Fatalf("%s page %d: total=%d length=%d", source.endpoint, page, total, len(list))
			}
			if page == 1 && int(list[0]["id"].(float64)) != source.first {
				t.Fatalf("wrong sort: %v", list[0])
			}
			for _, card := range list {
				id := int(card["id"].(float64))
				if seen[id] || id > 520 || card["sub_tab"] != "villa" || card["third_tab"] != "modern" {
					t.Fatalf("duplicate or wrong card: %v", card)
				}
				seen[id] = true
				for _, field := range []string{"images", "preview_url", "internal_prompt", "description", "creator_info", "creator_user_id", "price"} {
					if _, ok := card[field]; ok {
						t.Fatalf("card included %s", field)
					}
				}
				if !strings.HasSuffix(card["thumbnail"].(string), "?imageView2/2/w/480/format/jpg/q/74") {
					t.Fatal("unbounded preview", card)
				}
			}
		}
		if len(seen) != 520 {
			t.Fatal("missing cards", len(seen))
		}
	}
	all, total := request("/templates?view=cards&main_tab=scene&page_size=12")
	if total != 523 || all[1]["sub_tab"] != "" && all[2]["sub_tab"] != "" && all[3]["sub_tab"] != "" {
		t.Fatalf("lost untagged: %d %v", total, all[:4])
	}
	if list, total := request("/templates/search?view=cards&main_tab=scene&keyword=未匹配"); len(list) != 0 || total != 0 {
		t.Fatal(list, total)
	}
	legacy, total := request("/templates?main_tab=scene&sub_tab=villa&third_tab=modern&page_size=12")
	if total != 521 {
		t.Fatal("old public endpoint must retain untagged rows", total)
	}
	authors := map[string]bool{}
	for _, item := range legacy {
		if author, ok := item["creator_info"].(map[string]any); ok {
			authors[author["name"].(string)] = true
		}
	}
	if !authors["徽派设计师"] || !authors["备用作者"] {
		t.Fatal("legacy creator fallbacks", authors)
	}
	if _, err := db.Exec("UPDATE templates SET is_free=0, price=100, thumbnail='https://static.jiadilingguang.com/original.jpg' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	paid, _ := request("/templates?view=cards&main_tab=scene&page_size=1")
	if paid[0]["thumbnail"] != "" {
		t.Fatal("locked original exposed", paid)
	}
}

func TestCompactSquareCardsRecheckVisibilityMySQL(t *testing.T) {
	// Some old schemas compare strings case-insensitively in SQL.
	items := []*model.Template{{ID: 1, Status: "PUBLISHED", PublishScope: "square"}, {ID: 2, Status: "published", PublishScope: "homepage_only"}}
	_, _, tm := templatePageFixture(t)
	c := &gin.Context{Request: httptest.NewRequest("GET", "/templates", nil)}
	if got := compactSquareCards(c, tm, items); len(got) != 0 {
		t.Fatal("nonpublic template in compact projection", got)
	}
}

func TestCompactSquareExactSnapshotMySQL(t *testing.T) {
	db, router, tm := templatePageFixture(t)
	withSquareSnapshots(t, tm)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE templates SET sub_tab='villa', third_tab='modern' WHERE MOD(id,5)=0")
	exec("UPDATE templates SET thumbnail='',preview_url='https://static.jiadilingguang.com/old.jpg' WHERE id=495")
	exec("UPDATE templates SET thumbnail='',preview_url='https://example.org/cover.jpg?version=2' WHERE id=499")
	for _, test := range []struct {
		q    string
		step int
	}{
		{"?main_tab=home", 1}, {"/search?keyword=villa&main_tab=home&sub_tab=villa&third_tab=modern", 5},
	} {
		path := test.q + "&square_exact=1&view=cards&page_size=12"
		var body struct {
			Data struct {
				View     string
				List     []map[string]any
				Total    int
				Snapshot string `json:"snapshot_id"`
				More     bool   `json:"has_more"`
			}
		}
		read := func(q string) {
			t.Helper()
			if err := json.Unmarshal(templatePageRequest(t, router, q), &body); err != nil {
				t.Fatal(err)
			}
		}
		read(path)
		snap := body.Data.Snapshot
		if body.Data.View != "cards" || snap == "" || snap == "0" || !body.Data.More || body.Data.Total != 500/test.step || len(body.Data.List) != 12 {
			t.Fatalf("invalid first page %+v", body.Data)
		}
		for i, card := range body.Data.List {
			id := 500 - i*test.step
			if card["id"] != float64(id) || (card["budget_reference"] != nil) != (id == 500) {
				t.Fatal("order/budget", card)
			}
			if card["creator_info"] != nil || card["description"] != nil || card["images"] != nil || card["preview_url"] != nil {
				t.Fatal("detail leaked", card)
			}
			if id%2 == 0 && card["thumbnail"] != "" {
				t.Fatal("locked original leaked", card)
			}
			if id == 499 && card["thumbnail"] != "https://example.org/cover.jpg?version=2" {
				t.Fatal("public external fallback lost or mutated", card)
			}
			if id == 495 && !strings.HasSuffix(card["thumbnail"].(string), "?imageView2/2/w/480/format/jpg/q/74") {
				t.Fatal("missing bounded legacy preview", card)
			}
		}
		removed, promoted := 500-12*test.step, 500-13*test.step
		exec(fmt.Sprintf("UPDATE templates SET status='draft' WHERE id=%d", removed))
		exec(fmt.Sprintf("UPDATE templates SET like_count=999,download_count=999 WHERE id=%d", promoted))
		read(path + "&page=2&snapshot_id=" + snap)
		if body.Data.Snapshot != snap || len(body.Data.List) != 11 || body.Data.Total != 500/test.step-1 || body.Data.List[0]["id"] != float64(promoted) {
			t.Fatal("rank changed or withdrawn item visible", body.Data)
		}
		exec(fmt.Sprintf("UPDATE templates SET status='published',download_count=id,like_count=id WHERE id IN (%d,%d)", removed, promoted))
	}
}

// A case-insensitive legacy collation must not reserve ranks or count cards
// whose status or scope the public detail handler would reject.
func TestCompactSquareRejectsMixedCaseBeforePagingMySQL(t *testing.T) {
	db, r, tm := templatePageFixture(t)
	withSquareSnapshots(t, tm)
	for _, q := range []string{
		"ALTER TABLE templates MODIFY status VARCHAR(32) COLLATE utf8mb4_general_ci NOT NULL, MODIFY publish_scope VARCHAR(32) COLLATE utf8mb4_general_ci NOT NULL",
		"UPDATE templates SET status='PUBLISHED' WHERE id IN (500,497)",
		"UPDATE templates SET publish_scope='Square' WHERE id IN (499,495)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, prefix := range []string{"?main_tab=home", "/search?keyword=villa&main_tab=home"} {
		for _, mode := range []string{"&view=cards", "&view=cards&square_exact=1", "&square_exact=1"} {
			snap := ""
			for page, want := range [][]int{{498, 496}, {494, 493}} {
				q := fmt.Sprintf("%s%s&page_size=2&page=%d%s", prefix, mode, page+1, snap)
				var body struct {
					Data struct {
						Total    int
						List     []struct{ ID int }
						More     bool   `json:"has_more"`
						Snapshot string `json:"snapshot_id"`
					}
				}
				if err := json.Unmarshal(templatePageRequest(t, r, q), &body); err != nil {
					t.Fatal(err)
				}
				d := body.Data
				if d.Total != 496 || len(d.List) != 2 || d.List[0].ID != want[0] || d.List[1].ID != want[1] {
					t.Errorf("%s total=%d ids=%v want 496 %v", q, d.Total, d.List, want)
				}
				if strings.Contains(mode, "square_exact") {
					if !d.More || d.Snapshot == "" {
						t.Fatal("missing snapshot or continuation", q)
					}
					snap = "&snapshot_id=" + d.Snapshot
				}
			}
		}
	}

	t.Run("legacy_tag_whitespace", func(t *testing.T) {
		// The same three visible rows must qualify with or without the optional
		// generated columns. Include private, case-mismatched and untagged rows.
		for _, query := range []string{
			"UPDATE templates SET sub_tab='villa', third_tab='garden' WHERE id IN (500,499,498,496,494,492)",
			"UPDATE templates SET main_tab=' home ' WHERE id IN (1,498)",
			"UPDATE templates SET main_tab='\ufeffhome' WHERE id=493",
			"UPDATE templates SET sub_tab=' villa　' WHERE id=496",
			"UPDATE templates SET third_tab=CONCAT(CHAR(9),'garden'), download_count=1000 WHERE id=494",
			"UPDATE templates SET sub_tab='Villa' WHERE id=492",
		} {
			if _, err := db.Exec(query); err != nil {
				t.Fatal(err)
			}
		}
		for i, tag := range []any{nil, "闽 A", "闽 a_%", "A 闽_%", "闽A_%", "闽 Axx", "闽　A_%", "闽  A_%", "闽 A_%", "\ufeff闽 A_%\u2009\u00a0"} {
			if _, err := db.Exec("UPDATE templates SET name='云甲', sub_tab=? WHERE id=?", tag, 10+i); err != nil {
				t.Fatal(err)
			}
		}
		for _, schema := range []string{"legacy", "up", "down"} {
			if schema != "legacy" {
				squareSelectionDDL(t, db, schema)
			}
			var snapshot string
			for _, endpoint := range []struct {
				path  string
				total int
				want  []int
			}{
				{"?main_tab=home", 496, []int{498, 496, 494}},
				{"/search?keyword=villa&main_tab=home", 486, []int{494, 498, 496}},
				{"/search?keyword=villa&main_tab=" + url.QueryEscape("\ufeffhome"), 0, nil},
				{"?main_tab=home&page=2", 496, []int{493, 492, 491}},
				{"?main_tab=home&page=166", 496, []int{1}},
				{"?main_tab=home&sub_tab=villa&third_tab=garden", 3, []int{498, 496, 494}},
				{"/search?keyword=villa&main_tab=home&sub_tab=villa&third_tab=garden", 3, []int{494, 498, 496}},
				{"?main_tab=home&sub_tab=" + url.QueryEscape("闽 A_%"), 2, []int{19, 18}},
				{"/search?keyword=" + url.QueryEscape("云_%") + "&main_tab=home&sub_tab=" + url.QueryEscape("闽 A_%"), 2, []int{19, 18}},
				{"?main_tab=home&sub_tab=" + url.QueryEscape("\ufeff闽 A_%"), 0, nil},
			} {
				for _, mode := range []string{"", "&square_exact=1"} {
					q := endpoint.path + "&view=cards&page_size=3" + mode
					if mode != "" && strings.Contains(endpoint.path, "&page=") {
						q += "&snapshot_id=" + snapshot
					}
					var body struct {
						Data struct {
							Total    int
							Snapshot string `json:"snapshot_id"`
							List     []struct{ ID int }
						}
					}
					before := templatePageSelects(t, db)
					if err := json.Unmarshal(templatePageRequest(t, r, q), &body); err != nil {
						t.Fatal(err)
					}
					if reads := templatePageSelects(t, db) - before; reads > 3 {
						t.Errorf("%s %s reads=%d want at most 3", schema, q, reads)
					}
					d := body.Data
					if mode != "" && endpoint.path == "?main_tab=home" {
						snapshot = d.Snapshot
					}
					if d.Total != endpoint.total || len(d.List) != len(endpoint.want) {
						t.Errorf("%s %s total=%d list=%v want %v", schema, q, d.Total, d.List, endpoint.want)
						continue
					}
					for i, id := range endpoint.want {
						if d.List[i].ID != id {
							t.Errorf("%s %s list=%v want %v", schema, q, d.List, endpoint.want)
							break
						}
					}
				}
			}
		}
	})
}
