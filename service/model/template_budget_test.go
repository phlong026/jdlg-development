package model

import (
	"database/sql"
	"errors"
	"math"
	"testing"

	"service/internal/testmysql"
)

func testBudgetConfig() TemplateBudgetConfig {
	return TemplateBudgetConfig{Masters: []TemplateBudgetMaster{{
		ID: "j02-1_A", Name: " 新中式 ", FootprintArea: 123.45, BuildingArea: 342.68, FloorCount: 3, BasementType: "无地下室", RoofType: "坡屋顶", FacadeStyle: "石材外墙", WindowStandard: "品质型",
	}}, Bindings: map[string]string{"987": "j02-1_A"}, Rates: map[string]float64{"燕尾脊": 202.62}}
}

func TestTemplateBudgetValidation(t *testing.T) {
	cfg := testBudgetConfig()
	if err := cfg.validate(); err != nil || cfg.Masters[0].Name != "新中式" {
		t.Fatalf("valid master: %v %v", cfg, err)
	}
	catalog := 3960000.0
	cfg.Masters[0].CatalogPrice = &catalog
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*TemplateBudgetConfig){
		"missing bindings":  func(c *TemplateBudgetConfig) { c.Bindings = nil },
		"missing masters":   func(c *TemplateBudgetConfig) { c.Masters = nil },
		"missing master ID": func(c *TemplateBudgetConfig) { c.Bindings["985"] = "unknown" },
		"negative template": func(c *TemplateBudgetConfig) { c.Bindings["-1"] = "j02-1_A" },
		"leading zero":      func(c *TemplateBudgetConfig) { c.Bindings["023"] = "j02-1_A" },
		"extra catalog":     func(c *TemplateBudgetConfig) { c.Masters[0].CatalogPrice = &catalog; c.Bindings["12"] = "j02-1_A" },
		"zero price":        func(c *TemplateBudgetConfig) { c.Masters[0].CatalogPrice = new(float64) },
		"invalid key":       func(c *TemplateBudgetConfig) { c.Masters[0].ID = "j.2" },
		"empty name":        func(c *TemplateBudgetConfig) { c.Masters[0].Name = "  " },
		"duplicate master":  func(c *TemplateBudgetConfig) { c.Masters = append(c.Masters, c.Masters[0]) },
		"inverted area":     func(c *TemplateBudgetConfig) { c.Masters[0].BuildingArea = 64 },
		"area precision":    func(c *TemplateBudgetConfig) { c.Masters[0].FootprintArea = 1.0001 },
		"excess floors":     func(c *TemplateBudgetConfig) { c.Masters[0].FloorCount = 21 },
		"unknown basement":  func(c *TemplateBudgetConfig) { c.Masters[0].BasementType = "其他" },
		"invalid roof":      func(c *TemplateBudgetConfig) { c.Masters[0].RoofType = "石材外墙" },
		"invalid wall":      func(c *TemplateBudgetConfig) { c.Masters[0].FacadeStyle = "品质型" },
		"invalid window":    func(c *TemplateBudgetConfig) { c.Masters[0].WindowStandard = "全地下室" },
		"fixed structure":   func(c *TemplateBudgetConfig) { c.Rates["框架结构"] = 1500 },
		"fixed basement":    func(c *TemplateBudgetConfig) { c.Rates["无地下室"] = 1 },
		"zero rate":         func(c *TemplateBudgetConfig) { c.Rates["标准型"] = 0 },
		"large rate":        func(c *TemplateBudgetConfig) { c.Rates["标准型"] = 100001 },
		"bad rate":          func(c *TemplateBudgetConfig) { c.Rates["标准型"] = math.NaN() },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := testBudgetConfig()
			mutate(&cfg)
			if err := cfg.validate(); !errors.Is(err, ErrInvalidTemplateBudget) {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}
}

func TestTemplateBudgetMySQLConcurrentSave(t *testing.T) {
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	m := NewTemplateModel(db)
	if err := m.InitBudgetTable(); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	ctx := t.Context()
	var original int64
	for i := 1; i <= 2; i++ {
		go func() {
			cfg := testBudgetConfig()
			cfg.Bindings = map[string]string{}
			<-start
			_, err := m.UpdateTemplateBudget(ctx, int64(i), TemplateBudgetChange{Revision: &original, Action: "save", Config: &cfg})
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrTemplateBudgetConflict) {
		t.Fatalf("expected one successful write and one conflict, got %v / %v", first, second)
	}
	if _, err := m.TemplateBudgetReference(ctx, 987, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("draft readable by version: %v", err)
	}
}
