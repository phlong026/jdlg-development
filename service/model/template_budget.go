package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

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

type TemplateBudgetChange struct {
	Revision *int64                `json:"revision"`
	Action   string                `json:"action"`
	Config   *TemplateBudgetConfig `json:"config"`
	Version  *int64                `json:"version"`
}

type TemplateBudgetPublication struct {
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"created_at"`
}

type TemplateBudgetState struct {
	Revision         int64                       `json:"revision"`
	PublishedVersion int64                       `json:"published_version"`
	Draft            *TemplateBudgetConfig       `json:"draft"`
	Published        TemplateBudgetConfig        `json:"published"`
	History          []TemplateBudgetPublication `json:"history"`
}

var (
	ErrTemplateBudgetConflict = errors.New("预算已被其他人更新，请刷新后重试")
	ErrInvalidTemplateBudget  = errors.New("预算配置无效")
)

func validBudgetNumber(value, max float64) bool {
	return value > 0 && value <= max && math.Round(value*100)/100 == value
}

func validBudgetMasterID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, ch := range id {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '-') {
			return false
		}
	}
	return true
}

func (cfg *TemplateBudgetConfig) validate() error {
	if cfg.Masters == nil || cfg.Bindings == nil || len(cfg.Masters) > 500 || len(cfg.Bindings) > 10000 {
		return fmt.Errorf("%w：请提供完整的母版及关联，最多 500 个母版、10000 套模板", ErrInvalidTemplateBudget)
	}
	if cfg.Rates == nil {
		cfg.Rates = map[string]float64{}
	}
	for key, rate := range cfg.Rates {
		if templateBudgetOptions[key].group == "" || !validBudgetNumber(rate, 100000) {
			return fmt.Errorf("%w：请检查可调项目及单价，单价须为正数且不超过 100000 元，最多两位小数", ErrInvalidTemplateBudget)
		}
	}
	catalog := make(map[string]bool, len(cfg.Masters))
	for i := range cfg.Masters {
		m := &cfg.Masters[i]
		m.Name = strings.TrimSpace(m.Name)
		if _, exists := catalog[m.ID]; exists || !validBudgetMasterID(m.ID) || m.Name == "" || utf8.RuneCountInString(m.Name) > 80 {
			return fmt.Errorf("%w：第 %d 个母版的编号重复、格式有误或名称无效", ErrInvalidTemplateBudget, i+1)
		}
		if err := m.EstimateInput().Validate(); err != nil {
			return fmt.Errorf("%w：第 %d 个母版的占地、建面、层数或建造选项无效", ErrInvalidTemplateBudget, i+1)
		}
		if m.CatalogPrice != nil && !validBudgetNumber(*m.CatalogPrice, 1e9) {
			return fmt.Errorf("%w：第 %d 个母版的图册价无效", ErrInvalidTemplateBudget, i+1)
		}
		catalog[m.ID] = m.CatalogPrice != nil
	}
	boundCatalog := map[string]bool{}
	for key, masterID := range cfg.Bindings {
		id, err := strconv.ParseInt(key, 10, 64)
		isCatalog, ok := catalog[masterID]
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != key || !ok {
			return fmt.Errorf("%w：关联的模板编号或预算母版无效", ErrInvalidTemplateBudget)
		}
		if isCatalog {
			if boundCatalog[masterID] {
				return fmt.Errorf("%w：图册精装价仅可关联一套模板", ErrInvalidTemplateBudget)
			}
			boundCatalog[masterID] = true
		}
	}
	return nil
}

// 部分历史草稿误占了版本号。只有明确的发布和回退记录能对外报价或作为回退来源。
const publishedBudgetCondition = "version > 0 AND CAST(action AS BINARY) IN ('publish','rollback')"

// 列表和历史咨询采用相同的母版身份校验。不要在读取时用当前的算价规则重写历史单价。
func (cfg *TemplateBudgetConfig) publishedMasters() (map[string]TemplateBudgetMaster, error) {
	masters := make(map[string]TemplateBudgetMaster, len(cfg.Masters))
	for _, master := range cfg.Masters {
		if !validBudgetMasterID(master.ID) || strings.TrimSpace(master.Name) == "" {
			return nil, fmt.Errorf("%w：已发布母版的编号或名称无效", ErrInvalidTemplateBudget)
		}
		if _, duplicate := masters[master.ID]; duplicate {
			return nil, fmt.Errorf("%w：已发布母版编号重复", ErrInvalidTemplateBudget)
		}
		masters[master.ID] = master
	}
	return masters, nil
}

func (cfg *TemplateBudgetConfig) boundMaster(masters map[string]TemplateBudgetMaster, templateID int64) (TemplateBudgetMaster, bool) {
	id, bound := cfg.Bindings[strconv.FormatInt(templateID, 10)]
	if !bound || id == "" || templateID <= 0 {
		return TemplateBudgetMaster{}, false
	}
	master, ok := masters[id]
	return master, ok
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
	err := m.DB.QueryRowContext(ctx, "SELECT version,config FROM template_budget_revisions WHERE "+publishedBudgetCondition+" ORDER BY version DESC LIMIT 1").Scan(&version, &raw)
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
	masters, err := cfg.publishedMasters()
	if err != nil {
		return nil, err
	}
	refs := make(map[int64]TemplateBudgetReference, min(len(templateIDs), len(cfg.Bindings)))
	for _, id := range templateIDs {
		master, ok := cfg.boundMaster(masters, id)
		if ok {
			refs[id] = TemplateBudgetReference{Version: version, Master: master, Rates: cfg.Rates}
		}
	}
	return refs, nil
}

func loadPublishedBudget(ctx context.Context, db SQLRowQueryer, version int64) (*TemplateBudgetConfig, error) {
	var raw []byte
	err := db.QueryRowContext(ctx, "SELECT config FROM template_budget_revisions WHERE version=? AND "+publishedBudgetCondition, version).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var cfg TemplateBudgetConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// TemplateBudgetReference 按客户查看的发布版本核对绑定。调用方另查模板当前的可见性。
func (m *TemplateModel) TemplateBudgetReference(ctx context.Context, templateID, version int64) (*TemplateBudgetReference, error) {
	return readTemplateBudgetReference(ctx, m.DB, templateID, version)
}

func readTemplateBudgetReference(ctx context.Context, db SQLRowQueryer, templateID, version int64) (*TemplateBudgetReference, error) {
	if templateID <= 0 || version <= 0 {
		return nil, sql.ErrNoRows
	}
	cfg, err := loadPublishedBudget(ctx, db, version)
	if err != nil {
		return nil, err
	}
	masters, err := cfg.publishedMasters()
	if err != nil {
		return nil, err
	}
	master, ok := cfg.boundMaster(masters, templateID)
	if !ok {
		return nil, sql.ErrNoRows
	}
	return &TemplateBudgetReference{Version: version, Master: master, Rates: cfg.Rates}, nil
}

// 同一事务内读取发布与草稿，防止将不同时间的版本拼接在一起。
func currentBudget(ctx context.Context, tx *sql.Tx) (*TemplateBudgetState, error) {
	s := &TemplateBudgetState{
		Published: TemplateBudgetConfig{Masters: []TemplateBudgetMaster{}, Bindings: map[string]string{}, Rates: map[string]float64{}},
		History:   []TemplateBudgetPublication{},
	}
	var raw []byte
	err := tx.QueryRowContext(ctx, "SELECT revision,version,config FROM template_budget_revisions WHERE "+publishedBudgetCondition+" ORDER BY version DESC LIMIT 1").Scan(&s.Revision, &s.PublishedVersion, &raw)
	if err == nil {
		if err := json.Unmarshal(raw, &s.Published); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// 异常记录仍占用 revision，不能自动将它作为下次要发布的草稿。
	err = tx.QueryRowContext(ctx, "SELECT revision,CASE WHEN version IS NULL AND CAST(action AS BINARY)='save' THEN config END FROM template_budget_revisions WHERE revision>? ORDER BY revision DESC LIMIT 1", s.Revision).Scan(&s.Revision, &raw)
	if err == nil {
		if raw == nil {
			return s, nil
		}
		if err := json.Unmarshal(raw, &s.Draft); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return s, nil
}

func (s *TemplateBudgetState) loadHistory(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "SELECT version,created_at FROM template_budget_revisions WHERE "+publishedBudgetCondition+" ORDER BY version DESC LIMIT 100")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p TemplateBudgetPublication
		if err := rows.Scan(&p.Version, &p.CreatedAt); err != nil {
			return err
		}
		s.History = append(s.History, p)
	}
	return rows.Err()
}

func (m *TemplateModel) GetTemplateBudget(ctx context.Context) (*TemplateBudgetState, error) {
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	s, err := currentBudget(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := s.loadHistory(ctx, tx); err != nil {
		return nil, err
	}
	return s, tx.Commit()
}

// 新增或改绑只允许已发布的广场模板；既有绑定下架后隐藏，仍可保留或解绑。
// 保存和发布各自核验，避免保存草稿后下架的模板进入首次发布。
func validatePublicBindings(ctx context.Context, tx *sql.Tx, bindings, previous map[string]string) error {
	ids := make([]any, 0, len(bindings))
	for key, master := range bindings {
		if master != previous[key] {
			id, err := strconv.ParseInt(key, 10, 64)
			if err != nil {
				return ErrInvalidTemplateBudget
			}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	placeholders := strings.Repeat("?,", len(ids)-1) + "?"
	rows, err := tx.QueryContext(ctx, "SELECT id FROM templates WHERE CAST(status AS BINARY)='published' AND CAST(publish_scope AS BINARY)='square' AND id IN ("+placeholders+") LOCK IN SHARE MODE", ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != len(ids) {
		return fmt.Errorf("%w：新增或变更的关联中存在未发布、仅主页或已删除的模板", ErrInvalidTemplateBudget)
	}
	return nil
}

func (m *TemplateModel) UpdateTemplateBudget(ctx context.Context, operatorID int64, change TemplateBudgetChange) (*TemplateBudgetState, error) {
	if operatorID <= 0 || change.Revision == nil || *change.Revision < 0 {
		return nil, ErrInvalidTemplateBudget
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	s, err := currentBudget(ctx, tx)
	if err != nil {
		return nil, err
	}
	if *change.Revision != s.Revision {
		return nil, ErrTemplateBudgetConflict
	}

	var cfg *TemplateBudgetConfig
	switch change.Action {
	case "save":
		if change.Config == nil || change.Version != nil {
			return nil, ErrInvalidTemplateBudget
		}
		cfg = change.Config
	case "publish":
		if s.Draft == nil || change.Config != nil || change.Version != nil {
			return nil, fmt.Errorf("%w：发布前请先保存草稿", ErrInvalidTemplateBudget)
		}
		cfg = s.Draft
	case "rollback":
		if change.Config != nil || change.Version == nil || *change.Version < 1 || *change.Version >= s.PublishedVersion {
			return nil, fmt.Errorf("%w：请选择历史版本", ErrInvalidTemplateBudget)
		}
		cfg, err = loadPublishedBudget(ctx, tx, *change.Version)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w：找不到历史版本", ErrInvalidTemplateBudget)
		}
		if err != nil {
			return nil, err
		}
	default:
		return nil, ErrInvalidTemplateBudget
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if err := validatePublicBindings(ctx, tx, cfg.Bindings, s.Published.Bindings); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	s.Revision++
	var version *int64
	if change.Action == "save" {
		s.Draft = cfg
	} else {
		// 保留所有已占用的编号，包括不能用于报价的历史草稿。并发冲突仍由唯一键兜底。
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version),0) FROM template_budget_revisions").Scan(&s.PublishedVersion); err != nil {
			return nil, err
		}
		if s.PublishedVersion == math.MaxInt64 {
			return nil, ErrTemplateBudgetConflict
		}
		s.PublishedVersion++
		version = &s.PublishedVersion
		s.Published = *cfg
		s.Draft = nil
	}
	// 即使首次保存没有可锁的旧行，同一 revision 也只有一次 INSERT 能成功。
	_, err = tx.ExecContext(ctx, `INSERT INTO template_budget_revisions
  (revision,version,action,source_version,operator_id,config) VALUES (?,?,?,?,?,?)`, s.Revision, version, change.Action, change.Version, operatorID, raw)
	if err != nil {
		var sqlErr *mysql.MySQLError
		if errors.As(err, &sqlErr) && sqlErr.Number == 1062 {
			return nil, ErrTemplateBudgetConflict
		}
		return nil, err
	}
	if err := s.loadHistory(ctx, tx); err != nil {
		return nil, err
	}
	return s, tx.Commit()
}
