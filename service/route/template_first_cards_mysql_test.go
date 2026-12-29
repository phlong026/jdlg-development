package route

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"service/model"
)

func TestTemplateFirstCardsMySQL(t *testing.T) {
	db, _, tm := templatePageFixture(t)
	cfg := model.NewTemplateSquareConfigModel(db)
	if err := cfg.InitTable(); err != nil {
		t.Fatal(err)
	}
	setMain := func(main string) {
		t.Helper()
		if err := cfg.Set(main, `[{"label":"别墅","value":"villa","parent":"home"},{"label":"其他","value":"other","parent":"style"}]`, `[{"label":"现代","value":"modern","parent":"villa"}]`); err != nil {
			t.Fatal(err)
		}
	}
	setMain(`[{"label":"  ","value":"style"},{"label":"空","value":" "},{"label":"首页","value":" home "},{"label":"风格","value":"style"}]`)
	router := gin.New()
	RegisterTemplateRoutes(router.Group("/api/v1/miniprogram"), tm, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	read := func(path string) map[string]any {
		t.Helper()
		var result struct {
			Code int
			Data map[string]any
		}
		if err := json.Unmarshal(templatePageRequest(t, router, path), &result); err != nil || result.Code != 0 {
			t.Fatalf("read %s: %v code=%d", path, err, result.Code)
		}
		return result.Data
	}
	const entry = "/tab-config?first_cards=1"
	tabs := read("/tab-config")
	if len(tabs) != 4 || tabs["square_exact"] != true || len(tabs["sub_tabs"].([]any)) != 2 {
		t.Fatal("incomplete default config", tabs)
	}
	for _, q := range []string{"/tab-config?first_cards=0", entry + "&parent=", entry + "&parent=home"} {
		d := read(q)
		if len(d) != 4 || d["first_cards"] != nil || d["first_cards_error"] != nil || q == entry+"&parent=home" && len(d["sub_tabs"].([]any)) != 1 {
			t.Error("unexpected opt-in or parent config", q, d)
		}
	}
	checkFailure := func(code float64) {
		t.Helper()
		d := read(entry)
		if d["first_cards_error"] != code {
			t.Errorf("missing embedded list error %v, got %v", code, d["first_cards_error"])
		}
		delete(d, "first_cards_error")
		if !reflect.DeepEqual(d, tabs) {
			t.Error("list failure changed tabs")
		}
	}
	checkFailure(500) // snapshot storage unavailable
	cache := withSquareSnapshots(t, tm)
	cache.Set("square:{ranks}:scans", "1200")
	before := templatePageSelects(t, db)
	checkFailure(503)
	if n := templatePageSelects(t, db) - before; n != 1 {
		t.Errorf("exhausted quota: got %d SELECTs, want config only", n)
	}
	cache.Del("square:{ranks}:scans")
	// Caller-supplied filters, size, cursor and page cannot change the default selection.
	data := read(entry + "&main_tab=style&sub_tab=villa&third_tab=modern&page_size=2&page=2&snapshot_id=123&keyword=none")
	first, ok := data["first_cards"].(map[string]any)
	if !ok {
		t.Fatal("missing first_cards")
	}
	delete(data, "first_cards")
	if !reflect.DeepEqual(data, tabs) {
		t.Fatal("embedding changed config")
	}
	const list = "?square_exact=1&view=cards&main_tab=home&page_size=12"
	want := read(list)
	want["main_tab"] = "home"
	if !reflect.DeepEqual(first, want) || first["has_more"] != true || first["total"] != float64(500) {
		t.Fatal("embedded page differs from public cards")
	}
	cards := first["list"].([]any)
	if len(cards) != 12 || cards[0].(map[string]any)["budget_reference"] == nil || cards[0].(map[string]any)["thumbnail"] != "" {
		t.Fatal("wrong page size, missing published budget or exposed paid original")
	}
	if _, err := db.Exec("UPDATE templates SET status='draft' WHERE id=488"); err != nil {
		t.Fatal(err)
	}
	next := read(list + "&page=2&snapshot_id=" + first["snapshot_id"].(string))
	if next["snapshot_id"] != first["snapshot_id"] || next["total"] != float64(499) || len(next["list"].([]any)) != 11 {
		t.Error("frozen pagination or withdrawal handling changed")
	}
	setMain(`[{"label":"风格","value":"style"}]`)
	empty := read(entry)["first_cards"].(map[string]any)
	if empty["main_tab"] != "style" || empty["snapshot_id"] != "0" || empty["has_more"] != false || len(empty["list"].([]any)) != 0 {
		t.Error("empty category must be a valid page", empty)
	}
	setMain(`[{"label":"空","value":" "}]`)
	if d := read(entry); len(d) != 4 {
		t.Error("invalid category triggered a list read", d)
	}
}
