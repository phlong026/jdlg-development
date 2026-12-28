package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"
)

type TemplateBudgetMaster struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	FootprintArea  float64  `json:"footprintArea"`
	BuildingArea   float64  `json:"buildingArea"`
	FloorCount     int      `json:"floorCount"`
	BasementType   string   `json:"basementType"`
	RoofType       string   `json:"roofType"`
	FacadeStyle    string   `json:"facadeStyle"`
	WindowStandard string   `json:"windowStandard"`
	CatalogPrice   *float64 `json:"catalogPrice,omitempty"`
}

type TemplateBudgetConfig struct {
	Masters  []TemplateBudgetMaster `json:"masters"`
	Bindings map[string]string      `json:"bindings"`
	Rates    map[string]float64     `json:"rates"`
}

type TemplateBudgetReference struct {
	Version int64                `json:"version"`
	Master  TemplateBudgetMaster `json:"master"`
	Rates   map[string]float64   `json:"rates"`
}

// 公开端每页只读一次当前的已发布快照，返回值不含草稿、其他模板的关联或其他母版。
func (m *TemplateModel) PublishedTemplateBudgets(ctx context.Context, templateIDs []int64) (map[int64]TemplateBudgetReference, error) {
	if len(templateIDs) == 0 {
		return nil, nil
	}
	// Some installations have no budget module. After a confirmed missing
	// table, check metadata on each read without triggering further errors.
	// The per-model flag selects the probe, never an old budget or result.
	if m.budgetTableAbsent.Load() {
		var exists bool
		if err := m.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='template_budget_revisions')").Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, nil
		}
		m.budgetTableAbsent.Store(false)
	}
	var version int64
	var raw []byte
	err := m.DB.QueryRowContext(ctx, "SELECT version,config FROM template_budget_revisions WHERE version > 0 AND action IN ('publish','rollback') ORDER BY version DESC LIMIT 1").Scan(&version, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		var missing *mysql.MySQLError
		if errors.As(err, &missing) && missing.Number == 1146 && string(missing.SQLState[:]) == "42S02" && strings.Contains(missing.Message, ".template_budget_revisions'") {
			m.budgetTableAbsent.Store(true)
			return nil, nil
		}
		return nil, err
	}
	var cfg TemplateBudgetConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	masters := make(map[string]TemplateBudgetMaster, len(cfg.Masters))
	for _, master := range cfg.Masters {
		if master.ID == "" || strings.TrimSpace(master.Name) == "" {
			return nil, errors.New("invalid published template budget master")
		}
		if _, duplicate := masters[master.ID]; duplicate {
			return nil, errors.New("duplicate published template budget master")
		}
		masters[master.ID] = master
	}
	refs := make(map[int64]TemplateBudgetReference, min(len(templateIDs), len(cfg.Bindings)))
	for _, id := range templateIDs {
		master, ok := masters[cfg.Bindings[strconv.FormatInt(id, 10)]]
		if ok {
			refs[id] = TemplateBudgetReference{Version: version, Master: master, Rates: cfg.Rates}
		}
	}
	return refs, nil
}
