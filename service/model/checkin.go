package model

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"
)

// CheckinRecord 签到记录
type CheckinRecord struct {
	ID              int64     `json:"id" db:"id"`
	UserID          int64     `json:"user_id" db:"user_id"`
	CheckinDate     time.Time `json:"checkin_date" db:"checkin_date"`         // 签到日期（只包含日期部分）
	ConsecutiveDays int       `json:"consecutive_days" db:"consecutive_days"` // 连续签到天数
	Reward          int64     `json:"reward" db:"reward"`                     // 本次签到获得的灵石
	CreatedAt       time.Time `json:"created_at" db:"created_at"`
}

// CheckinModel 签到数据访问层
type CheckinModel struct {
	DB *sql.DB
}

// NewCheckinModel 创建签到模型
func NewCheckinModel(db *sql.DB) *CheckinModel {
	return &CheckinModel{DB: db}
}

// GetTodayCheckin 获取用户今天的签到记录
func (m *CheckinModel) GetTodayCheckin(userID int64) (*CheckinRecord, error) {
	record := &CheckinRecord{}
	query := `SELECT id, user_id, checkin_date, consecutive_days, reward, created_at 
	          FROM checkin_records 
	          WHERE user_id = ? AND DATE(checkin_date) = CURDATE()`
	err := m.DB.QueryRow(query, userID).Scan(
		&record.ID, &record.UserID, &record.CheckinDate, &record.ConsecutiveDays,
		&record.Reward, &record.CreatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil // 今天未签到
	}
	if err != nil {
		return nil, err
	}
	return record, nil
}

// GetConsecutiveDays 获取用户当前连续签到天数
func (m *CheckinModel) GetConsecutiveDays(userID int64) (int, error) {
	var days int
	err := m.DB.QueryRow(`SELECT consecutive_days FROM checkin_records
		WHERE user_id=? AND checkin_date BETWEEN DATE_SUB(CURDATE(), INTERVAL 1 DAY) AND CURDATE()
		ORDER BY checkin_date DESC LIMIT 1`, userID).Scan(&days)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return days, err
}

// CreateCheckin 创建签到记录
func (m *CheckinModel) CreateCheckin(userID int64, consecutiveDays int, reward int64) error {
	query := `INSERT INTO checkin_records (user_id, checkin_date, consecutive_days, reward, created_at) 
	          VALUES (?, CURDATE(), ?, ?, NOW())`
	_, err := m.DB.Exec(query, userID, consecutiveDays, reward)
	return err
}

// CheckinWithReward settles the daily record, wallet and ledger together.
// The user row is the serialization point for concurrent requests.
func (m *CheckinModel) CheckinWithReward(userID int64) (*CheckinRecord, bool, error) {
	if m == nil || m.DB == nil {
		return nil, false, errors.New("checkin database unavailable")
	}
	if userID <= 0 {
		return nil, false, errors.New("invalid checkin user")
	}
	// READ COMMITTED on purpose: under the default REPEATABLE READ a locking read
	// of a day that has no record yet takes a gap lock, so two users checking in
	// for the first time at once each wait for the other's insert. The user row
	// below is the serialization point these writes need.
	tx, err := m.DB.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var lockedID int64
	if err = tx.QueryRow("SELECT id FROM users WHERE id=? FOR UPDATE", userID).Scan(&lockedID); err != nil {
		return nil, false, err
	}
	record := &CheckinRecord{}
	var businessDate, businessTime time.Time
	if err := tx.QueryRow("SELECT CURDATE(), NOW()").Scan(&businessDate, &businessTime); err != nil {
		return nil, false, err
	}
	err = tx.QueryRow(`SELECT id,user_id,checkin_date,consecutive_days,reward,created_at
		FROM checkin_records WHERE user_id=? AND checkin_date=? FOR UPDATE`, userID, businessDate).Scan(
		&record.ID, &record.UserID, &record.CheckinDate, &record.ConsecutiveDays, &record.Reward, &record.CreatedAt,
	)
	if err == nil {
		return record, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}

	consecutiveDays := 1
	var previousDays, dateGap int
	err = tx.QueryRow(`SELECT consecutive_days,DATEDIFF(?,checkin_date)
		FROM checkin_records WHERE user_id=? ORDER BY checkin_date DESC LIMIT 1 FOR UPDATE`, businessDate, userID).Scan(&previousDays, &dateGap)
	if err == nil && dateGap == 1 {
		consecutiveDays = previousDays + 1
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	reward := checkinReward(consecutiveDays)
	result, err := tx.Exec(`INSERT INTO checkin_records
		(user_id,checkin_date,consecutive_days,reward,created_at)
		VALUES (?,?,?,?,?)`, userID, businessDate, consecutiveDays, reward, businessTime)
	if err != nil {
		return nil, false, err
	}
	record.ID, err = result.LastInsertId()
	if err != nil {
		return nil, false, err
	}
	updated, err := tx.Exec("UPDATE users SET stones=stones+? WHERE id=? AND stones<=?", reward, userID, int64(math.MaxInt64)-reward)
	if err != nil {
		return nil, false, err
	}
	rows, err := updated.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	if rows != 1 {
		return nil, false, errors.New("wallet missing or balance overflow")
	}
	if err = NewStoneRecordModel(m.DB).CreateWithTx(tx, userID, "checkin", reward, "每日签到", ""); err != nil {
		return nil, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	record.UserID = userID
	record.CheckinDate = businessDate
	record.ConsecutiveDays = consecutiveDays
	record.Reward = reward
	record.CreatedAt = businessTime
	return record, true, nil
}

func checkinReward(consecutiveDays int) int64 {
	switch consecutiveDays {
	case 1:
		return 5
	case 2:
		return 10
	case 3:
		return 20
	case 4:
		return 25
	case 5:
		return 30
	case 6:
		return 35
	default:
		return 40
	}
}

// InitTable 初始化签到记录表
func (m *CheckinModel) InitTable() error {
	schema := `
CREATE TABLE IF NOT EXISTS checkin_records (
	id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
	user_id BIGINT UNSIGNED NOT NULL COMMENT '用户ID',
	checkin_date DATE NOT NULL COMMENT '签到日期',
	consecutive_days INT NOT NULL DEFAULT 1 COMMENT '连续签到天数',
	reward BIGINT NOT NULL DEFAULT 0 COMMENT '本次签到获得的灵石',
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT '创建时间',
	UNIQUE KEY uk_user_date (user_id, checkin_date),
	INDEX idx_user_id (user_id),
	INDEX idx_checkin_date (checkin_date)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
`
	_, err := m.DB.Exec(schema)
	return err
}
