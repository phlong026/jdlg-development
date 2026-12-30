package route

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"service/model"
)

func publishedBudgetFixture(t *testing.T, db *sql.DB) (model.TemplateBudgetConfig, func(int64, any, string, model.TemplateBudgetConfig)) {
	t.Helper()
	cfg := model.TemplateBudgetConfig{
		Masters:  []model.TemplateBudgetMaster{{ID: "master", Name: "已发布", FootprintArea: 142, BuildingArea: 380, FloorCount: 3, BasementType: "全地下室", RoofType: "坡屋顶", FacadeStyle: "真石漆", WindowStandard: "标准型"}},
		Bindings: map[string]string{"987": "master"}, Rates: map[string]float64{"标准型": 680},
	}
	put := func(rev int64, version any, action string, c model.TemplateBudgetConfig) {
		t.Helper()
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(t.Context(), "INSERT INTO template_budget_revisions(revision,version,action,operator_id,config) VALUES (?,?,?,1,?)", rev, version, action, raw); err != nil {
			t.Fatal(err)
		}
	}
	put(1, 1, "publish", cfg)
	return cfg, put
}

func TestTemplateBudgetMySQLPublicationBoundary(t *testing.T) {
	for _, tc := range []string{"save", "uppercase", "trailing", "duplicate", "unbound", "blank-name", "illegal-id"} {
		t.Run(tc, func(t *testing.T) {
			db, r := consultationFixture(t)
			m := model.NewTemplateModel(db)
			cfg, put := publishedBudgetFixture(t, db)
			action := "publish"
			cfg.Masters[0].Name = "未核实单价"
			input := cfg.Masters[0].EstimateInput()
			switch tc {
			case "save":
				action = "save"
			case "uppercase":
				action = "PUBLISH"
			case "trailing":
				action = "publish "
			case "duplicate":
				cfg.Masters = append(cfg.Masters, cfg.Masters[0])
			case "unbound":
				cfg.Masters[0].ID = ""
				delete(cfg.Bindings, "987")
			case "blank-name":
				cfg.Masters[0].Name = "  "
			case "illegal-id":
				cfg.Masters[0].ID = "bad id"
				cfg.Bindings["987"] = "bad id"
			}
			put(2, 2, action, cfg)
			refs, err := m.PublishedTemplateBudgets(t.Context(), []int64{987})
			if action != "publish" {
				if err != nil || refs[987].Version != 1 || refs[987].Master.Name != "已发布" {
					t.Errorf("public read accepted %q as published: %+v %v", action, refs, err)
				}
			} else if err == nil || len(refs) != 0 {
				t.Errorf("invalid snapshot returned %+v %v", refs, err)
			}
			if ref, err := m.TemplateBudgetReference(t.Context(), 987, 2); ref != nil || (!errors.Is(err, sql.ErrNoRows) && !errors.Is(err, model.ErrInvalidTemplateBudget)) {
				t.Errorf("unsafe historical reference: %+v %v", ref, err)
			}
			body := templateConsultationBody("historical")
			quote := body["payload"].(map[string]any)["template_budget"].(map[string]any)
			quote["version"], quote["input"] = 2, input
			budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
			assertConsultationRows(t, db, 0, 0, 0)
			quote["version"] = 1
			budgetConsultationRequest(t, r, budgetConsultationPath, body, 200)
			budgetConsultationRequest(t, r, budgetConsultationPath, body, 200)
			assertConsultationRows(t, db, 1, 1, 1)
		})
	}
}

func TestTemplateBudgetMySQLPublicationHistory(t *testing.T) {
	db, _ := consultationFixture(t)
	m := model.NewTemplateModel(db)
	cfg, put := publishedBudgetFixture(t, db)
	cfg.Masters[0].Name = "不应发布或回退到这里"
	put(2, 2, "save", cfg)
	ctx := t.Context()
	s, err := m.GetTemplateBudget(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Revision != 2 || s.PublishedVersion != 1 || s.Draft != nil || len(s.History) != 1 || s.History[0].Version != 1 {
		t.Errorf("anomalous save presented as a release or reusable draft: %+v", s)
	}
	if _, err := m.UpdateTemplateBudget(ctx, 1, model.TemplateBudgetChange{Revision: &s.Revision, Action: "publish"}); !errors.Is(err, model.ErrInvalidTemplateBudget) {
		t.Fatalf("published anomalous save: %v", err)
	}
	cfg.Masters[0].Name = "明确保存的新草稿"
	change := func(action string, v *int64, c *model.TemplateBudgetConfig) *model.TemplateBudgetState {
		t.Helper()
		n, err := m.UpdateTemplateBudget(ctx, 1, model.TemplateBudgetChange{Revision: &s.Revision, Action: action, Version: v, Config: c})
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return n
	}
	s = change("save", nil, &cfg)
	if s.Revision != 3 || s.Draft == nil || s.Draft.Masters[0].Name != "明确保存的新草稿" {
		t.Fatal("lost legitimate draft")
	}
	s = change("publish", nil, nil)
	if s.PublishedVersion != 3 || len(s.History) != 2 || s.History[1].Version != 1 {
		t.Errorf("published into occupied version, or included anomalous save: %+v", s)
	}
	target := int64(2)
	if _, err := m.UpdateTemplateBudget(ctx, 1, model.TemplateBudgetChange{Revision: &s.Revision, Action: "rollback", Version: &target}); !errors.Is(err, model.ErrInvalidTemplateBudget) {
		t.Fatalf("rolled back to anomaly: %v", err)
	}
	target = 1
	s = change("rollback", &target, nil)
	if s.Revision != 5 || s.PublishedVersion != 4 || s.Published.Masters[0].Name != "已发布" || len(s.History) != 3 {
		t.Fatalf("valid rollback: %+v", s)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM template_budget_revisions WHERE revision=2 AND version=2 AND action='save' AND JSON_UNQUOTE(JSON_EXTRACT(config,'$.masters[0].name'))=?", "不应发布或回退到这里").Scan(&n); err != nil || n != 1 {
		t.Fatal("history was rewritten", n, err)
	}
}

// The historical database uses a case-insensitive collation. The management
// write path must agree with the exact visibility checks used by consultations.
func TestTemplateBudgetMySQLBindingVisibility(t *testing.T) {
	db, _ := consultationFixture(t)
	ctx := t.Context()
	m := model.NewTemplateModel(db)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE templates MODIFY status VARCHAR(32) COLLATE utf8mb4_general_ci NOT NULL, MODIFY publish_scope VARCHAR(32) COLLATE utf8mb4_general_ci NOT NULL")
	cfg, put := publishedBudgetFixture(t, db)
	// Previously unbound, so neither save nor publish may bypass visibility.
	empty := cfg
	empty.Bindings = map[string]string{}
	put(2, 2, "publish", empty)
	rev := int64(2)
	save := model.TemplateBudgetChange{Revision: &rev, Action: "save", Config: &cfg}
	publish := model.TemplateBudgetChange{Revision: &rev, Action: "publish"}
	set := func(status, scope string) {
		exec("UPDATE templates SET status=?,publish_scope=? WHERE id=987", status, scope)
	}
	invalid := [][2]string{{"PUBLISHED", "square"}, {"published", "Square"}, {"published ", "square"}, {"published", "square "}}
	reject := func(change model.TemplateBudgetChange) {
		t.Helper()
		for _, tags := range invalid {
			set(tags[0], tags[1])
			if _, err := m.UpdateTemplateBudget(ctx, 1, change); !errors.Is(err, model.ErrInvalidTemplateBudget) {
				t.Errorf("%s accepted inconsistent visibility %q: %v", change.Action, tags, err)
			}
		}
		set("published", "square")
	}
	reject(save)
	if t.Failed() {
		return
	}
	if _, err := m.UpdateTemplateBudget(ctx, 1, save); err != nil {
		t.Fatal(err)
	}
	rev++
	reject(publish)
	s, err := m.UpdateTemplateBudget(ctx, 1, publish)
	if err != nil || s.PublishedVersion != 3 {
		t.Fatalf("failed to publish restored template: %+v %v", s, err)
	}
	// Existing associations remain editable after a template is withdrawn.
	rev++
	set("draft", "square")
	if _, err := m.UpdateTemplateBudget(ctx, 1, save); err != nil {
		t.Fatal("could not retain existing binding", err)
	}
}
