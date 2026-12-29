package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
)

var allowedUserIdentityTypes = map[string]bool{
	"乡墅业主": true,
	"设计师":  true,
	"施工队":  true,
	"建材商":  true,
	"机构用户": true,
}

func IsAllowedUserIdentityType(identityType string) bool {
	return allowedUserIdentityTypes[identityType]
}

// UserProfile 用户扩展信息
type UserProfile struct {
	ID                         int64      `json:"id" db:"id"`
	UserID                     int64      `json:"user_id" db:"user_id"`
	Nickname                   string     `json:"nickname" db:"nickname"`
	Avatar                     string     `json:"avatar" db:"avatar"`
	DesignerBio                string     `json:"designer_bio" db:"designer_bio"`
	SpecialtyStyles            string     `json:"specialty_styles" db:"specialty_styles"`
	DesignerRegion             string     `json:"designer_region" db:"designer_region"`
	DesignerExperienceYears    int64      `json:"designer_experience_years" db:"designer_experience_years"`
	ServiceTitle               string     `json:"service_title" db:"service_title"`
	ServiceQuote               int64      `json:"service_quote" db:"service_quote"`
	ServiceIntro               string     `json:"service_intro" db:"service_intro"`
	ServiceEnabled             bool       `json:"service_enabled" db:"service_enabled"`
	DesignerVisible            bool       `json:"designer_visible" db:"designer_visible"`
	EnterpriseWechatVerified   bool       `json:"enterprise_wechat_verified" db:"enterprise_wechat_verified"`
	EnterpriseWechatVerifiedAt *time.Time `json:"enterprise_wechat_verified_at" db:"enterprise_wechat_verified_at"`
	EnterpriseWechatContact    string     `json:"enterprise_wechat_contact" db:"enterprise_wechat_contact"`
	DeviceID                   string     `json:"device_id" db:"device_id"`
	DeviceBindTime             *time.Time `json:"device_bind_time" db:"device_bind_time"`               // 设备绑定时间
	LastDeviceChangeTime       *time.Time `json:"last_device_change_time" db:"last_device_change_time"` // 上次换绑设备时间
	HasPassword                bool       `json:"has_password" db:"has_password"`                       // 是否设置了密码
	Phone                      string     `json:"phone" db:"phone"`                                     // 手机号
	IdentityType               string     `json:"identity_type" db:"identity_type"`                     // 用户身份类型：乡墅业主/设计师/施工队/建材商/机构用户
	CreatedAt                  time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt                  time.Time  `json:"updated_at" db:"updated_at"`
}

// UserProfileModel 用户扩展信息数据访问层
type UserProfileModel struct {
	DB *sql.DB
	squareStatements
}

// NewUserProfileModel 创建用户扩展信息模型
func NewUserProfileModel(db *sql.DB) *UserProfileModel {
	return &UserProfileModel{DB: db}
}

const userProfileSelectColumns = `id, user_id, COALESCE(nickname, '') AS nickname, COALESCE(avatar, '') AS avatar, COALESCE(designer_bio, '') AS designer_bio, COALESCE(specialty_styles, '') AS specialty_styles, COALESCE(designer_region, '') AS designer_region, designer_experience_years, COALESCE(service_title, '') AS service_title, service_quote, COALESCE(service_intro, '') AS service_intro, service_enabled, designer_visible, enterprise_wechat_verified, enterprise_wechat_verified_at, COALESCE(enterprise_wechat_contact, '') AS enterprise_wechat_contact, COALESCE(device_id, '') AS device_id, device_bind_time, last_device_change_time, has_password, COALESCE(phone, '') AS phone, COALESCE(identity_type, '') AS identity_type, created_at, updated_at`

func scanUserProfile(scanner interface {
	Scan(dest ...interface{}) error
}) (*UserProfile, error) {
	profile := &UserProfile{}
	err := scanner.Scan(
		&profile.ID, &profile.UserID, &profile.Nickname, &profile.Avatar, &profile.DesignerBio, &profile.SpecialtyStyles, &profile.DesignerRegion, &profile.DesignerExperienceYears, &profile.ServiceTitle, &profile.ServiceQuote, &profile.ServiceIntro, &profile.ServiceEnabled, &profile.DesignerVisible, &profile.EnterpriseWechatVerified, &profile.EnterpriseWechatVerifiedAt, &profile.EnterpriseWechatContact, &profile.DeviceID,
		&profile.DeviceBindTime, &profile.LastDeviceChangeTime, &profile.HasPassword,
		&profile.Phone, &profile.IdentityType,
		&profile.CreatedAt, &profile.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return profile, nil
}

// InitTable 初始化用户扩展信息表
func (m *UserProfileModel) InitTable() error {
	schema := `
CREATE TABLE IF NOT EXISTS user_profiles (
	id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
	user_id BIGINT UNSIGNED NOT NULL UNIQUE,
	nickname VARCHAR(64) DEFAULT '',
	avatar VARCHAR(512) DEFAULT '',
	designer_bio VARCHAR(1024) DEFAULT '',
	specialty_styles VARCHAR(512) DEFAULT '',
	designer_region VARCHAR(128) NOT NULL DEFAULT '',
	designer_experience_years BIGINT NOT NULL DEFAULT 0,
	service_title VARCHAR(128) DEFAULT '',
	service_quote BIGINT NOT NULL DEFAULT 0,
	service_intro VARCHAR(1024) DEFAULT '',
	service_enabled TINYINT(1) NOT NULL DEFAULT 0,
	designer_visible TINYINT(1) NOT NULL DEFAULT 1,
	enterprise_wechat_verified TINYINT(1) NOT NULL DEFAULT 0,
	enterprise_wechat_verified_at TIMESTAMP NULL DEFAULT NULL,
	enterprise_wechat_contact VARCHAR(128) DEFAULT '',
	device_id VARCHAR(128) DEFAULT '',
	device_bind_time TIMESTAMP NULL DEFAULT NULL COMMENT '设备绑定时间',
	last_device_change_time TIMESTAMP NULL DEFAULT NULL COMMENT '上次换绑设备时间',
	has_password TINYINT(1) NOT NULL DEFAULT 0 COMMENT '是否设置了密码',
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
	INDEX idx_user_id (user_id),
	INDEX idx_device_id (device_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
`
	_, err := m.DB.Exec(schema)
	if err != nil {
		return err
	}
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN designer_bio VARCHAR(1024) DEFAULT ''`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN specialty_styles VARCHAR(512) DEFAULT ''`)
	if _, err := m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN designer_region VARCHAR(128) NOT NULL DEFAULT ''`); err != nil {
		var mysqlErr *mysql.MySQLError
		if !errors.As(err, &mysqlErr) || mysqlErr.Number != 1060 {
			return fmt.Errorf("add user_profiles.designer_region: %w", err)
		}
	}
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN designer_experience_years BIGINT NOT NULL DEFAULT 0`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN service_title VARCHAR(128) DEFAULT ''`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN service_quote BIGINT NOT NULL DEFAULT 0`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN service_intro VARCHAR(1024) DEFAULT ''`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN service_enabled TINYINT(1) NOT NULL DEFAULT 0`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN designer_visible TINYINT(1) NOT NULL DEFAULT 1`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN enterprise_wechat_verified TINYINT(1) NOT NULL DEFAULT 0`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN enterprise_wechat_verified_at TIMESTAMP NULL DEFAULT NULL`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN enterprise_wechat_contact VARCHAR(128) DEFAULT ''`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN phone VARCHAR(32) DEFAULT '' COMMENT '手机号'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_profiles ADD COLUMN identity_type VARCHAR(32) DEFAULT '' COMMENT '用户身份类型：乡墅业主/设计师/施工队/建材商/机构用户'`)
	return nil
}

// GetByUserID 根据用户ID获取扩展信息
func (m *UserProfileModel) GetByUserID(userID int64) (*UserProfile, error) {
	return GetUserProfileByUserID(context.Background(), m.DB, userID)
}

// Directory cards and standalone profile reads must accept exactly the same
// legacy rows. Treat a missing LEFT JOIN as a missing profile, not a new card.
const cardProfileColumns = `COALESCE(p.user_id,0), COALESCE(p.nickname,''), COALESCE(p.avatar,''),
 COALESCE(p.designer_bio,''), COALESCE(p.specialty_styles,''), COALESCE(p.designer_region,''),
 IF(p.user_id IS NULL,0,p.designer_experience_years), COALESCE(p.service_title,''),
 CASE WHEN p.user_id IS NULL THEN 0 WHEN ` + cardProfileValid + ` THEN p.designer_visible ELSE NULL END`

const cardProfileValid = `p.service_enabled IN (0,1) AND p.has_password IN (0,1)
 AND p.enterprise_wechat_verified IN (0,1) AND p.designer_visible IN (0,1)`

func (p *UserProfile) cardColumns() []any {
	return []any{&p.UserID, &p.Nickname, &p.Avatar, &p.DesignerBio, &p.SpecialtyStyles, &p.DesignerRegion, &p.DesignerExperienceYears, &p.ServiceTitle, &p.DesignerVisible}
}

// ProfilesByUserID loads only display fields for public cards. Keep device,
// phone, contact and verification data out of these page-sized reads.
// The old single-row scanner rejected invalid bools. Check them in SQL
// without transferring the values of unrelated flags to the application.
func (m *UserProfileModel) ProfilesByUserID(ctx context.Context, ids []int64) (map[int64]*UserProfile, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return loadCardProfiles(ctx, m.DB, ids, cardProfileValid+" AND ")
}

// Legacy template attribution can fall back to just a username. The directory
// must distinguish bad visibility data (a NULL boolean scan fails) from no row.
func loadCardProfiles(ctx context.Context, db SQLProfileQueryer, ids []int64, filter string) (map[int64]*UserProfile, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+cardProfileColumns+" FROM user_profiles p WHERE "+filter+
		"p.user_id IN ("+sqlPlaceholders(len(ids))+")", int64SQLArgs(ids)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	profiles := make(map[int64]*UserProfile, len(ids))
	for rows.Next() {
		p := &UserProfile{}
		if err := rows.Scan(p.cardColumns()...); err != nil {
			return nil, err
		}
		profiles[p.UserID] = p
	}
	return profiles, rows.Err()
}

const userProfileByIDQuery = `SELECT ` + userProfileSelectColumns + ` FROM user_profiles WHERE user_id = ?`

// Each homepage reader owns its plans on its own pool, even when accounts
// and profiles are stored separately. Legacy drivers may only support queries.
func (s *squareStatements) homepageRow(ctx context.Context, db *sql.DB, query string, id int64) (*sql.Row, error) {
	if _, native := db.Driver().(*mysql.MySQLDriver); !native {
		return db.QueryRowContext(ctx, query, id), nil
	}
	stmt, err := s.squareStmt(ctx, db, query)
	if err != nil {
		return nil, err
	}
	return stmt.QueryRowContext(ctx, id), nil
}

func (m *UserProfileModel) HomepageProfile(ctx context.Context, id int64) (*UserProfile, error) {
	row, err := m.homepageRow(ctx, m.DB, userProfileByIDQuery, id)
	if err != nil {
		return nil, err
	}
	return scanUserProfile(row)
}

// GetUserProfileByUserID preserves the model's read and normalization semantics while
// allowing callers to reuse an existing transaction without another pool borrow.
func GetUserProfileByUserID(ctx context.Context, q SQLRowQueryer, userID int64) (*UserProfile, error) {
	return scanUserProfile(q.QueryRowContext(ctx, userProfileByIDQuery, userID))
}

// Create 创建用户扩展信息
func (m *UserProfileModel) Create(profile *UserProfile) error {
	query := `INSERT INTO user_profiles (user_id, nickname, avatar, designer_bio, specialty_styles, designer_region, designer_experience_years, service_title, service_quote, service_intro, service_enabled, designer_visible, enterprise_wechat_verified, enterprise_wechat_verified_at, enterprise_wechat_contact, device_id, device_bind_time, has_password, phone, identity_type, created_at, updated_at)
	          VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NOW(), NOW())`
	result, err := m.DB.Exec(query, profile.UserID, profile.Nickname, profile.Avatar, profile.DesignerBio, profile.SpecialtyStyles, profile.DesignerRegion, profile.DesignerExperienceYears, profile.ServiceTitle, profile.ServiceQuote, profile.ServiceIntro, profile.ServiceEnabled, profile.DesignerVisible, profile.EnterpriseWechatVerified, profile.EnterpriseWechatVerifiedAt, profile.EnterpriseWechatContact, profile.DeviceID, profile.DeviceBindTime, profile.HasPassword, profile.Phone, profile.IdentityType)
	if err != nil {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	profile.ID = id
	return nil
}

// GetOrCreate 获取或创建用户扩展信息
func (m *UserProfileModel) GetOrCreate(userID int64, deviceID string) (*UserProfile, error) {
	profile, err := m.GetByUserID(userID)
	if err == nil {
		return profile, nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	// 不存在则创建
	now := time.Now()
	profile = &UserProfile{
		UserID:                     userID,
		Nickname:                   "",
		Avatar:                     "",
		DesignerBio:                "",
		SpecialtyStyles:            "",
		DesignerExperienceYears:    0,
		ServiceTitle:               "",
		ServiceQuote:               0,
		ServiceIntro:               "",
		ServiceEnabled:             false,
		DesignerVisible:            true,
		EnterpriseWechatVerified:   false,
		EnterpriseWechatVerifiedAt: nil,
		EnterpriseWechatContact:    "",
		DeviceID:                   deviceID,
		DeviceBindTime:             &now,
		HasPassword:                false,
	}
	if err := m.Create(profile); err != nil {
		return nil, err
	}
	return profile, nil
}

// UpdateNickname 更新昵称
func NormalizeNickname(raw string) (string, error) {
	nickname := strings.TrimSpace(raw)
	if nickname == "" || !utf8.ValidString(nickname) || utf8.RuneCountInString(nickname) > 32 {
		return "", fmt.Errorf("昵称须为 1 至 32 个字符")
	}
	return nickname, nil
}

func (m *UserProfileModel) UpdateNickname(userID int64, raw string) error {
	nickname, err := NormalizeNickname(raw)
	if err != nil {
		return err
	}
	if userID <= 0 {
		return fmt.Errorf("无效用户")
	}
	// Atomic upsert also handles a missing profile and unchanged values. No
	// check/update gap and no assumption that RowsAffected==0 means failure.
	_, err = m.DB.Exec(`INSERT INTO user_profiles (user_id, nickname) VALUES (?, ?)
 ON DUPLICATE KEY UPDATE nickname = VALUES(nickname), updated_at = NOW()`, userID, nickname)
	return err
}

// UpdateAvatar is the manager's explicit avatar edit. Take the review lock
// before the profile lock, just as Complete does. Saving an unchanged form
// must not cancel the user's pending upload.
func (m *UserProfileModel) UpdateAvatar(userID int64, avatar string) error {
	tx, err := m.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	err = tx.QueryRow("SELECT status FROM profile_avatar_reviews WHERE user_id=? FOR UPDATE", userID).Scan(&status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var previous string
	if err := tx.QueryRow("SELECT COALESCE(avatar, '') FROM user_profiles WHERE user_id=? FOR UPDATE", userID).Scan(&previous); err != nil {
		return err
	}
	if avatar == previous {
		return tx.Commit()
	}
	if status == "pending" {
		if _, err := tx.Exec("UPDATE profile_avatar_reviews SET status='expired' WHERE user_id=? AND status='pending'", userID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE user_profiles SET avatar=?, updated_at=NOW() WHERE user_id=?", avatar, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func NormalizeDesignerRegion(raw string) (string, error) {
	if !utf8.ValidString(raw) || utf8.RuneCountInString(raw) > 128 {
		return "", fmt.Errorf("所在地不能超过 128 个字符")
	}
	return strings.Join(strings.Fields(raw), " "), nil
}

func (m *UserProfileModel) UpdateDesignerProfile(userID int64, bio, specialtyStyles string, designerExperienceYears int64, serviceTitle string, serviceQuote int64, serviceIntro string, serviceEnabled bool, designerRegion ...*string) error {
	var region *string
	if len(designerRegion) > 0 && designerRegion[0] != nil {
		value, err := NormalizeDesignerRegion(*designerRegion[0])
		if err != nil {
			return err
		}
		region = &value
	}
	// 旧客户端、服务配置与后台更新未传所在地时保留原值；显式空串允许清空。
	query := `UPDATE user_profiles SET designer_bio = ?, specialty_styles = ?, designer_experience_years = ?, service_title = ?, service_quote = ?, service_intro = ?, service_enabled = ?, designer_region = COALESCE(?, designer_region), updated_at = NOW() WHERE user_id = ?`
	_, err := m.DB.Exec(query, bio, specialtyStyles, designerExperienceYears, serviceTitle, serviceQuote, serviceIntro, serviceEnabled, region, userID)
	return err
}

func (m *UserProfileModel) SetDesignerVisible(userID int64, visible bool) error {
	query := `UPDATE user_profiles SET designer_visible = ?, updated_at = NOW() WHERE user_id = ?`
	_, err := m.DB.Exec(query, visible, userID)
	return err
}

func (m *UserProfileModel) SetServiceEnabled(userID int64, enabled bool) error {
	query := `UPDATE user_profiles SET service_enabled = ?, updated_at = NOW() WHERE user_id = ?`
	_, err := m.DB.Exec(query, enabled, userID)
	return err
}

// SetHasPassword 设置是否有密码
func (m *UserProfileModel) SetHasPassword(userID int64, hasPassword bool) error {
	query := `UPDATE user_profiles SET has_password = ?, updated_at = NOW() WHERE user_id = ?`
	_, err := m.DB.Exec(query, hasPassword, userID)
	return err
}

// UpdateIdentityType 更新用户身份类型
func (m *UserProfileModel) UpdateIdentityType(userID int64, identityType string) error {
	if identityType != "" && !IsAllowedUserIdentityType(identityType) {
		return fmt.Errorf("不支持的用户身份类型")
	}
	tx, err := m.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := `UPDATE user_profiles SET identity_type = ?, updated_at = NOW() WHERE user_id = ?`
	if _, err := tx.Exec(query, identityType, userID); err != nil {
		return err
	}
	// Identity changes move existing leads between sales and partner queues,
	// but are not follow-ups and therefore must not refresh updated_at.
	if _, err := tx.Exec(`UPDATE customer_leads SET identity_type = ?, updated_at = updated_at WHERE user_id = ? AND identity_type <> ?`, identityType, userID, identityType); err != nil {
		return fmt.Errorf("同步线索身份 user=%d: %w", userID, err)
	}
	return tx.Commit()
}

// UpdatePhone 更新用户手机号
func (m *UserProfileModel) UpdatePhone(userID int64, phone string) error {
	query := `UPDATE user_profiles SET phone = ?, updated_at = NOW() WHERE user_id = ?`
	_, err := m.DB.Exec(query, phone, userID)
	return err
}

func (m *UserProfileModel) SetEnterpriseWechatVerification(userID int64, verified bool, contact string) error {
	if verified {
		query := `UPDATE user_profiles SET enterprise_wechat_verified = 1, enterprise_wechat_verified_at = NOW(), enterprise_wechat_contact = ?, updated_at = NOW() WHERE user_id = ?`
		_, err := m.DB.Exec(query, contact, userID)
		return err
	}
	query := `UPDATE user_profiles SET enterprise_wechat_verified = 0, enterprise_wechat_verified_at = NULL, enterprise_wechat_contact = ?, updated_at = NOW() WHERE user_id = ?`
	_, err := m.DB.Exec(query, contact, userID)
	return err
}
