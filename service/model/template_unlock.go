package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// TemplateUnlockModel 模板解锁记录（用户解锁付费模板后，查看提示词/用提示词生成/下载均不再扣费）
type TemplateUnlockModel struct {
	DB *sql.DB
}

// NewTemplateUnlockModel 创建模型
func NewTemplateUnlockModel(db *sql.DB) *TemplateUnlockModel {
	return &TemplateUnlockModel{DB: db}
}

// InitTable 创建 template_unlocks 表
func (m *TemplateUnlockModel) InitTable() error {
	schema := `
CREATE TABLE IF NOT EXISTS template_unlocks (
	user_id BIGINT UNSIGNED NOT NULL COMMENT '用户ID',
	template_id BIGINT UNSIGNED NOT NULL COMMENT '模板ID',
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (user_id, template_id),
	KEY idx_template_id (template_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='模板解锁记录';
`
	_, err := m.DB.Exec(schema)
	return err
}

// HasUnlocked 是否已解锁
func (m *TemplateUnlockModel) HasUnlocked(userID, templateID int64) (bool, error) {
	if m == nil || m.DB == nil {
		return false, errors.New("template unlock database unavailable")
	}
	return hasTemplateGrant(context.Background(), m.DB, userID, templateID)
}

// GrantsForPage reads the viewer's actual grants in one bounded lookup.
// Free items and the current author do not depend on the grants table.
func (m *TemplateUnlockModel) GrantsForPage(ctx context.Context, userID int64, ids []int64) (map[int64]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if m == nil || m.DB == nil {
		return nil, errors.New("template unlock database unavailable")
	}
	args := append([]any{userID}, int64SQLArgs(ids)...)
	rows, err := m.DB.QueryContext(ctx, "SELECT template_id FROM template_unlocks WHERE user_id=? AND template_id IN ("+sqlPlaceholders(len(ids))+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	unlocked := make(map[int64]bool, len(ids))
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		unlocked[id] = true
	}
	return unlocked, rows.Err()
}

func hasTemplateGrant(ctx context.Context, q SQLRowQueryer, userID, templateID int64) (bool, error) {
	var exists bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM template_unlocks WHERE user_id=? AND template_id=?)`, userID, templateID).Scan(&exists)
	return exists, err
}

var (
	ErrTemplateWalletUnavailable   = errors.New("当前账号无法购买模板")
	ErrTemplateUnlockNotFound      = errors.New("模板不存在")
	ErrTemplateUnlockConfirmation  = errors.New("请升级小程序并重新确认解锁价格")
	ErrTemplateUnlockPriceChanged  = errors.New("模板价格已变更，请刷新后重新确认")
	ErrTemplateUnlockOrderConflict = errors.New("已有成功订单但未找到解锁记录，请联系客服核对")
)

type TemplateUnlockResult struct {
	Free, Replayed bool
	Price, Balance int64
}

// Purchase serializes purchases against price/publication changes and against
// every other debit on the buyer. The grant's (user_id, template_id) primary
// key and user_orders.uk_order_no are independent last lines of defence.
func (m *TemplateUnlockModel) Purchase(ctx context.Context, userID, templateID int64, expectedPrice *int64) (TemplateUnlockResult, error) {
	var result TemplateUnlockResult
	if m == nil || m.DB == nil || userID <= 0 || templateID <= 0 {
		return result, errors.New("invalid template purchase")
	}
	// A second grant lookup after waiting for the wallet must see the winner.
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	// Lock first, then use the same full read as template detail. A partial
	// projection could charge for a malformed row the buyer cannot open.
	var id int64
	err = tx.QueryRowContext(ctx, "SELECT id FROM templates WHERE id=? FOR SHARE", templateID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrTemplateUnlockNotFound
	}
	if err != nil {
		return result, err
	}
	item, err := GetTemplateByID(ctx, tx, id)
	if err != nil {
		return result, err
	}
	if !item.IsPublicSquare() {
		return result, ErrTemplateUnlockNotFound
	}
	creatorID := item.CreatorUserID
	result.Price = item.Price
	if creatorID < 0 || result.Price < 0 {
		return result, errors.New("invalid template settlement data")
	}
	if !item.RequiresPaidGrant(userID) {
		result.Free = true
		return result, nil
	}
	result.Replayed, err = hasTemplateGrant(ctx, tx, userID, templateID)
	if err != nil || result.Replayed {
		return result, err
	}
	result.Balance, err = lockTemplateWallets(ctx, tx, userID, creatorID)
	if err != nil {
		return result, err
	}
	result.Replayed, err = hasTemplateGrant(ctx, tx, userID, templateID)
	if err != nil || result.Replayed {
		return result, err
	}

	// Legacy orders were inserted before the grant, outside a transaction.
	// Do not charge again or silently infer that every other write succeeded.
	var prior bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_orders
        WHERE user_id=? AND template_id=? AND type='culture' AND order_category='template' AND status='success')`, userID, templateID).Scan(&prior)
	if err != nil {
		return result, err
	}
	if prior {
		return result, ErrTemplateUnlockOrderConflict
	}
	// An older client can still read a free or previously acquired grant.
	// Without a confirmed price, the current price is not an authorization.
	if expectedPrice == nil {
		return result, ErrTemplateUnlockConfirmation
	}
	if *expectedPrice != result.Price {
		return result, ErrTemplateUnlockPriceChanged
	}
	if result.Balance < result.Price {
		return result, ErrInsufficientStones
	}

	order := &UserOrder{
		UserID: userID, DesignerUserID: creatorID, TemplateID: &templateID,
		OrderNo: fmt.Sprintf("ORDTU%dT%d", userID, templateID), Type: "culture", OrderCategory: "template",
		Amount: -result.Price, Status: "success", ReviewStatus: "not_applicable", Title: "模板解锁", Description: item.Name,
	}
	if creatorID > 0 {
		order.ReviewStatus = "pending_review"
	}
	if err = m.writePurchase(ctx, tx, order); err != nil {
		return result, err
	}
	if err = tx.Commit(); err != nil {
		// COMMIT may have succeeded before its response was lost. Never issue
		// a compensating credit. Verify the same order AND grant on the writer.
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		var confirmed bool
		readErr := m.DB.QueryRowContext(check, `SELECT EXISTS(SELECT 1 FROM user_orders o
            JOIN template_unlocks g ON g.user_id=o.user_id AND g.template_id=o.template_id
            WHERE o.order_no=? AND o.user_id=? AND o.template_id=? AND o.designer_user_id=?
              AND o.amount=? AND o.type='culture' AND o.order_category='template' AND o.status='success')`,
			order.OrderNo, userID, templateID, creatorID, order.Amount).Scan(&confirmed)
		if readErr != nil || !confirmed {
			return result, errors.Join(err, readErr)
		}
	}
	return result, nil
}

// Two users can buy each other's work. Always lock lower IDs first.
func lockTemplateWallets(ctx context.Context, tx *sql.Tx, buyer, creator int64) (int64, error) {
	ids := []int64{buyer}
	if creator > 0 && creator != buyer {
		ids = []int64{min(buyer, creator), max(buyer, creator)}
	}
	var balance int64
	for _, id := range ids {
		var stones int64
		var merged, active bool
		err := tx.QueryRowContext(ctx, `SELECT stones,merge_status='merged_source',status='active' FROM users WHERE id=? FOR UPDATE`, id).Scan(&stones, &merged, &active)
		if err != nil {
			return 0, err
		}
		if id == buyer && (merged || !active) {
			return 0, ErrTemplateWalletUnavailable
		}
		if merged {
			return 0, errors.New("template wallet account changed")
		}
		if id == buyer {
			balance = stones
		}
	}
	return balance, nil
}

func (m *TemplateUnlockModel) writePurchase(ctx context.Context, tx *sql.Tx, order *UserOrder) error {
	wallet := NewUserRedisModel(m.DB, nil)
	records := NewStoneRecordModel(m.DB)
	price, templateID := -order.Amount, *order.TemplateID
	if err := wallet.DeductStonesWithTx(tx, order.UserID, price); err != nil {
		return err
	}
	if err := records.CreateWithTemplateIDTx(tx, order.UserID, "consume", price, order.Title, order.Description, templateID); err != nil {
		return err
	}
	if err := NewUserOrderModel(m.DB).CreateDetailedWithTx(tx, order); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO template_unlocks(user_id,template_id) VALUES(?,?)`, order.UserID, templateID); err != nil {
		return err
	}
	// Platform-owned templates have no creator wallet.
	if order.DesignerUserID > 0 {
		if err := wallet.AddStonesWithTx(tx, order.DesignerUserID, price); err != nil {
			return err
		}
		return records.CreateWithTemplateIDTx(tx, order.DesignerUserID, "task", price, "模板付费", order.Description, templateID)
	}
	return nil
}
