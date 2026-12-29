package model

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 定价配置（定价配置化 P1）。
//
// 可调边界（安全约束，勿放宽）：
//   - 充值档位：只允许配"金额档位 + 文案 + 推荐标记"。灵石数不入库，由系统按
//     兑换比例实时折算——微信代币模式的实扣金额 = buyQuantity ÷ 微信 mp 后台比例，
//     档位灵石若可手填，"页面标价 ≠ 微信实付"会造成资金纠纷（D1：严格 1 元 = 比例灵石）
//   - 认证道具价格：道具模式 goodsPrice 为纯本地定价，可自由调整
//   - 兑换比例：不在本配置内（env VIRTUAL_PAY_COIN_RATIO，且必须与微信 mp 后台一致）
//
// 确认价跨实例生效，不能依赖单进程定时失效。

const PricingConfigKeyGlobal = "global"

//go:embed pricing_config_versions_up.sql
var pricingConfigVersionsSchema string

// CertProductWhitelist 认证道具白名单（与 route 层 virtualpayCertProducts 保持一致）。
var CertProductWhitelist = []string{"cert_designer", "cert_enterprise"}

// PricingRechargePlan 充值档位配置项。AmountFen 为人民币分；不存灵石数（见上安全约束）。
type PricingRechargePlan struct {
	Type        string `json:"type"`
	Title       string `json:"title"`
	AmountFen   int64  `json:"amount_fen"`
	Recommended bool   `json:"recommended"`
}

// PricingCertPrice 认证道具价格配置项。
type PricingCertPrice struct {
	ProductID string `json:"product_id"`
	PriceFen  int64  `json:"price_fen"`
}

// PricingData 定价配置文档。
type PricingData struct {
	RechargePlans []PricingRechargePlan `json:"recharge_plans"`
	CertPrices    []PricingCertPrice    `json:"cert_prices"`
}

// PricingConfigModel 定价配置数据访问层。
type PricingConfigModel struct{ DB *sql.DB }

// NewPricingConfigModel 创建定价配置模型。
func NewPricingConfigModel(db *sql.DB) *PricingConfigModel {
	return &PricingConfigModel{DB: db}
}

// ValidatePricingData 校验定价配置。纯函数，供保存前与管理端实时校验复用。
func ValidatePricingData(data *PricingData) error {
	if data == nil {
		return errors.New("配置不能为空")
	}
	if len(data.RechargePlans) < 1 || len(data.RechargePlans) > 10 {
		return errors.New("充值档位需为 1~10 个")
	}
	seenAmount := make(map[int64]bool)
	for i, plan := range data.RechargePlans {
		if strings.TrimSpace(plan.Title) == "" {
			return errors.New("第 " + strconv.Itoa(i+1) + " 个档位名称不能为空")
		}
		if len([]rune(plan.Title)) > 16 {
			return errors.New("第 " + strconv.Itoa(i+1) + " 个档位名称过长（≤16 字）")
		}
		if plan.AmountFen < 100 || plan.AmountFen%100 != 0 {
			return errors.New("档位「" + plan.Title + "」金额需为 ≥1 元的整数元")
		}
		if seenAmount[plan.AmountFen] {
			return errors.New("档位金额重复：" + strconv.Itoa(int(plan.AmountFen)/100) + " 元")
		}
		seenAmount[plan.AmountFen] = true
	}
	if len(data.CertPrices) != len(CertProductWhitelist) {
		return errors.New("认证道具价格需覆盖全部白名单道具")
	}
	seenProduct := make(map[string]bool)
	for _, cert := range data.CertPrices {
		allowed := false
		for _, id := range CertProductWhitelist {
			if cert.ProductID == id {
				allowed = true
				break
			}
		}
		if !allowed {
			return errors.New("未知的认证道具：" + cert.ProductID)
		}
		if seenProduct[cert.ProductID] {
			return errors.New("认证道具价格重复：" + cert.ProductID)
		}
		if cert.PriceFen < 100 || cert.PriceFen%100 != 0 {
			return errors.New("认证道具「" + cert.ProductID + "」价格需为 ≥1 元的整数元")
		}
		seenProduct[cert.ProductID] = true
	}
	return nil
}

// InitTable 初始化 pricing_configs 表（纯增量，幂等）。
func (m *PricingConfigModel) InitTable() error {
	schema := `
CREATE TABLE IF NOT EXISTS pricing_configs (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  config_key VARCHAR(32) NOT NULL COMMENT '配置键，当前仅 global',
  config_value MEDIUMTEXT NOT NULL COMMENT '配置 JSON 文档',
  updated_by VARCHAR(64) NOT NULL DEFAULT '' COMMENT '最近修改人',
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_config_key (config_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='定价配置（充值档位/认证道具价格）';
`
	if _, err := m.DB.Exec(schema); err != nil {
		return err
	}
	_, err := m.DB.Exec(pricingConfigVersionsSchema)
	return err
}

func decodePricingData(raw string) (*PricingData, error) {
	data := &PricingData{}
	if err := json.Unmarshal([]byte(raw), data); err != nil {
		return nil, errors.New("定价配置 JSON 损坏，请联系管理员核查 pricing_configs 表: " + err.Error())
	}
	return data, nil
}

// Get 未配置时返回 nil，由调用方使用原有默认配置。实例间直接读取同一生效值。
func (m *PricingConfigModel) Get() (*PricingData, error) {
	var raw string
	err := m.DB.QueryRow(`SELECT config_value FROM pricing_configs WHERE config_key=?`, PricingConfigKeyGlobal).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodePricingData(raw)
}

// ManagementSnapshot 同时读出版本和生效配置。尚无历史的存量配置从版本 0 开始。
func (m *PricingConfigModel) ManagementSnapshot(ctx context.Context) (*PricingData, int64, error) {
	var raw string
	var revision int64
	err := m.DB.QueryRowContext(ctx, `SELECT p.config_value,COALESCE((
		SELECT MAX(v.id) FROM pricing_config_versions v WHERE v.config_key=p.config_key),0)
		FROM pricing_configs p WHERE p.config_key=?`, PricingConfigKeyGlobal).Scan(&raw, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	data, err := decodePricingData(raw)
	return data, revision, err
}

// SaveRevision 保存与历史记录必须一起提交。首次写入由唯一键解决并发创建冲突。
func (m *PricingConfigModel) SaveRevision(ctx context.Context, data *PricingData, expected int64, operator string) (int64, error) {
	if err := ValidatePricingData(data); err != nil {
		return 0, err
	}
	if expected < 0 || strings.TrimSpace(operator) == "" || utf8.RuneCountInString(operator) > 64 {
		return 0, errors.New("定价修订或操作人无效")
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return 0, err
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var old sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT config_value FROM pricing_configs WHERE config_key=? FOR UPDATE`, PricingConfigKeyGlobal).Scan(&old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var current int64
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM pricing_config_versions WHERE config_key=?`, PricingConfigKeyGlobal).Scan(&current); err != nil {
		return 0, err
	}
	if current != expected || (!old.Valid && current != 0) {
		return 0, ErrPricingRevisionConflict
	}
	if old.Valid {
		_, err = tx.ExecContext(ctx, `UPDATE pricing_configs SET config_value=?,updated_by=?,updated_at=NOW() WHERE config_key=?`, string(raw), operator, PricingConfigKeyGlobal)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO pricing_configs(config_key,config_value,updated_by) VALUES (?,?,?)`, PricingConfigKeyGlobal, string(raw), operator)
		if isDuplicateEntry(err) {
			return 0, ErrPricingRevisionConflict
		}
	}
	if err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO pricing_config_versions(config_key,old_value,new_value,operator) VALUES (?,?,?,?)`, PricingConfigKeyGlobal, old, string(raw), operator)
	if err != nil {
		return 0, err
	}
	revision, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return revision, nil
}
