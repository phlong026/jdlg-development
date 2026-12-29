package model

import (
	"context"
	"database/sql"
	"time"
)

// WalletFirstView 仅含钱包首屏所需字段，完整分页和累计签到仍由原接口提供。
type WalletFirstView struct {
	Stones        int64                `json:"stones"`
	RecentGain    int64                `json:"recent_gain"`
	RecentConsume int64                `json:"recent_consume"`
	List          []WalletRecentRecord `json:"list"`
}

type WalletRecentRecord struct {
	ID        int64     `json:"id"`
	Type      string    `json:"type"`
	Amount    int64     `json:"amount"`
	SceneDesc string    `json:"scene_desc"`
	Remark    string    `json:"remark"`
	CreatedAt time.Time `json:"created_at"`
}

// 在同一份 InnoDB 读视图内取实时余额、近 30 天收支和最近五条。
// 单独限制最新流水，不让 30 天窗口截掉低频用户的历史明细。
const walletFirstViewSQL = `
 SELECT u.stones, s.recent_gain, s.recent_consume,
        r.id, r.type, r.amount, r.scene_desc, r.remark, r.created_at
 FROM users u
 CROSS JOIN (
   SELECT COALESCE(SUM(CASE WHEN type IN ('recharge','checkin','task','invite','invite_reward','manual_grant') THEN amount ELSE 0 END),0) AS recent_gain,
          COALESCE(SUM(CASE WHEN type IN ('consume','manual_deduct') THEN amount ELSE 0 END),0) AS recent_consume
   FROM stone_records
   WHERE user_id=? AND created_at >= DATE_SUB(NOW(), INTERVAL 30 DAY)
 ) s
 LEFT JOIN (
   SELECT id, type, amount, scene_desc, remark, created_at
   FROM stone_records WHERE user_id=?
   ORDER BY created_at DESC, id DESC LIMIT 5
 ) r ON TRUE
 WHERE u.id=?
 ORDER BY r.created_at DESC, r.id DESC`

func (m *UserRedisModel) WalletFirstView(ctx context.Context, userID int64) (*WalletFirstView, error) {
	if err := m.available(); err != nil {
		return nil, err
	}
	rows, err := m.DB.QueryContext(ctx, walletFirstViewSQL, userID, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	view := &WalletFirstView{List: make([]WalletRecentRecord, 0, 5)}
	found := false
	for rows.Next() {
		var id, amount sql.NullInt64
		var typ, desc, remark sql.NullString
		var createdAt sql.NullTime
		if err := rows.Scan(&view.Stones, &view.RecentGain, &view.RecentConsume, &id, &typ, &amount, &desc, &remark, &createdAt); err != nil {
			return nil, err
		}
		found = true
		if id.Valid {
			view.List = append(view.List, WalletRecentRecord{ID: id.Int64, Type: typ.String, Amount: amount.Int64, SceneDesc: desc.String, Remark: remark.String, CreatedAt: createdAt.Time})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, sql.ErrNoRows
	}
	return view, nil
}
