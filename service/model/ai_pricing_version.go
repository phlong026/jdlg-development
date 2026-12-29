package model

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// AIPricingVersion AI 定价版本记录：每次调价留痕，支持回滚（回滚 = 用旧值再调一次，同样留痕）
type AIPricingVersion struct {
	ID        int64     `json:"id"`
	Scene     string    `json:"scene"`
	OldStones int64     `json:"old_stones"`
	NewStones int64     `json:"new_stones"`
	Operator  string    `json:"operator"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"created_at"`
}

// AIPricingVersionModel 定价版本数据访问层
type AIPricingVersionModel struct {
	DB *sql.DB
}

// NewAIPricingVersionModel 创建定价版本模型
func NewAIPricingVersionModel(db *sql.DB) *AIPricingVersionModel {
	return &AIPricingVersionModel{DB: db}
}

// InitTable 初始化定价版本表（只增不改，无回滚风险）
func (m *AIPricingVersionModel) InitTable() error {
	schema := `
CREATE TABLE IF NOT EXISTS ai_pricing_versions (
	id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
	scene VARCHAR(64) NOT NULL,
	old_stones BIGINT UNSIGNED NOT NULL DEFAULT 0,
	new_stones BIGINT UNSIGNED NOT NULL DEFAULT 0,
	operator VARCHAR(64) NOT NULL DEFAULT '',
	note VARCHAR(255) NOT NULL DEFAULT '',
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	INDEX idx_scene (scene),
	INDEX idx_created_at (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
`
	_, err := m.DB.Exec(schema)
	return err
}

// 每条成功的管理端写入产生唯一修订，不能用价格或秒级时间戳判断旧页面是否仍有效。
var ErrPricingRevisionConflict = errors.New("定价已更新，请刷新后重新确认")

// AIPricingSnapshot 仅用于管理端。修订号用十进制字符串，防止浏览器丢失 BIGINT 精度。
type AIPricingSnapshot struct {
	AIPricing
	Revision string            `json:"revision"`
	Latest   *AIPricingVersion `json:"-"`
}

// ManagementSnapshots 在同一条语句中读取现价与对应历史，避免分次查询拼出不同版本。
func (m *AIPricingModel) ManagementSnapshots(ctx context.Context) ([]AIPricingSnapshot, error) {
	rows, err := m.DB.QueryContext(ctx, `SELECT p.id,p.scene,p.stones,p.extra_config,p.created_at,p.updated_at,
		COALESCE(v.id,0),COALESCE(v.old_stones,0),COALESCE(v.new_stones,0),
		COALESCE(v.operator,''),COALESCE(v.note,''),COALESCE(v.created_at,p.created_at)
		FROM ai_pricing p LEFT JOIN ai_pricing_versions v
		ON v.id=(SELECT MAX(h.id) FROM ai_pricing_versions h WHERE h.scene=p.scene)
		ORDER BY p.scene`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AIPricingSnapshot, 0)
	for rows.Next() {
		var p AIPricingSnapshot
		var v AIPricingVersion
		if err := rows.Scan(&p.ID, &p.Scene, &p.Stones, &p.ExtraConfig, &p.CreatedAt, &p.UpdatedAt,
			&v.ID, &v.OldStones, &v.NewStones, &v.Operator, &v.Note, &v.CreatedAt); err != nil {
			return nil, err
		}
		p.Revision = strconv.FormatInt(v.ID, 10)
		if v.ID != 0 {
			v.Scene = p.Scene
			p.Latest = &v
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SaveRevision 用定价行串行化同场景写入。同一事务内读取旧值、核对修订、改价和留痕。
// 默认种子和升级前没有历史的存量价格以版本 0 开始。显式新建不能覆盖已有场景。
func (m *AIPricingModel) SaveRevision(ctx context.Context, p AIPricing, expected int64, create bool, operator, note string) (int64, error) {
	if strings.TrimSpace(p.Scene) == "" || strings.TrimSpace(p.Scene) != p.Scene || utf8.RuneCountInString(p.Scene) > 64 ||
		p.Stones < 0 || expected < 0 || strings.TrimSpace(operator) == "" || utf8.RuneCountInString(operator) > 64 || utf8.RuneCountInString(note) > 200 {
		return 0, errors.New("定价参数不完整")
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var scene string
	var old int64
	err = tx.QueryRowContext(ctx, `SELECT scene,stones FROM ai_pricing WHERE scene=? FOR UPDATE`, p.Scene).Scan(&scene, &old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	missing := errors.Is(err, sql.ErrNoRows)
	if create != missing || (!create && scene != p.Scene) {
		return 0, ErrPricingRevisionConflict
	}
	var current int64
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM ai_pricing_versions WHERE scene=?`, p.Scene).Scan(&current); err != nil {
		return 0, err
	}
	if current != expected || (create && expected != 0) {
		return 0, ErrPricingRevisionConflict
	}
	if create {
		_, err = tx.ExecContext(ctx, `INSERT INTO ai_pricing(scene,stones,extra_config) VALUES (?,?,?)`, p.Scene, p.Stones, p.ExtraConfig)
		if isDuplicateEntry(err) {
			return 0, ErrPricingRevisionConflict
		}
		// 新建没有可回滚的旧价。不可将缺失的旧价记作免费。
		old = p.Stones
		note = "【首次定价】" + note
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE ai_pricing SET stones=?,extra_config=COALESCE(?,extra_config),updated_at=NOW() WHERE scene=?`, p.Stones, p.ExtraConfig, p.Scene)
		if p.ExtraConfig.Valid {
			note = "【更新额外配置】" + note
		}
	}
	if err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO ai_pricing_versions(scene,old_stones,new_stones,operator,note) VALUES (?,?,?,?,?)`, p.Scene, old, p.Stones, operator, note)
	if err != nil {
		return 0, err
	}
	revision, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	if m.Redis != nil {
		if err = m.Redis.Del(ctx, aiPriceKey(p.Scene)).Err(); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return revision, nil
}

// ListByScene 某场景的调价历史（新→旧）
func (m *AIPricingVersionModel) ListByScene(scene string, limit int) ([]*AIPricingVersion, error) {
	if limit < 1 {
		limit = 20
	}
	rows, err := m.DB.Query(
		`SELECT id, scene, old_stones, new_stones, operator, COALESCE(note, ''), created_at
		 FROM ai_pricing_versions WHERE scene = ? ORDER BY id DESC LIMIT ?`, scene, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*AIPricingVersion
	for rows.Next() {
		v := &AIPricingVersion{}
		if err := rows.Scan(&v.ID, &v.Scene, &v.OldStones, &v.NewStones, &v.Operator, &v.Note, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
