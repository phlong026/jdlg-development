package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrPhoneIdentityConflict = errors.New("phone identity belongs to another user")
	ErrPhoneIdentityChanged  = errors.New("phone identity changed during login")
)

type UserIdentity struct {
	ID             int64      `json:"id" db:"id"`
	UserID         int64      `json:"user_id" db:"user_id"`
	IdentityType   string     `json:"identity_type" db:"identity_type"`
	IdentityKey    string     `json:"identity_key" db:"identity_key"`
	CredentialHash string     `json:"-" db:"credential_hash"`
	VerifiedAt     *time.Time `json:"verified_at" db:"verified_at"`
	CreatedAt      time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at" db:"updated_at"`
}

type UserIdentityModel struct {
	DB *sql.DB
}

func NewUserIdentityModel(db *sql.DB) *UserIdentityModel {
	return &UserIdentityModel{DB: db}
}

func (m *UserIdentityModel) InitTable() error {
	_, err := m.DB.Exec(`
CREATE TABLE IF NOT EXISTS user_identities (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  user_id BIGINT UNSIGNED NOT NULL,
  identity_type VARCHAR(32) NOT NULL,
  identity_key VARCHAR(191) NOT NULL,
  credential_hash VARCHAR(255) DEFAULT '',
  verified_at TIMESTAMP NULL DEFAULT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_identity_type_key (identity_type, identity_key),
  KEY idx_identity_type_user (identity_type, user_id)
)`)
	return err
}

func (m *UserIdentityModel) GetUserIDByPhone(phone string) (int64, error) {
	var userID int64
	err := m.DB.QueryRow(
		"SELECT user_id FROM user_identities WHERE identity_type = 'phone' AND identity_key = ?",
		phone,
	).Scan(&userID)
	if err != nil {
		return 0, err
	}
	return userID, nil
}

func (m *UserIdentityModel) BindPhone(userID int64, phone string) error {
	ctx := context.Background()
	tx, err := m.DB.Begin()
	if err != nil {
		return fmt.Errorf("开启事务失败: %w", err)
	}
	defer tx.Rollback()

	effectiveUserID, err := resolveMergedUserIDOn(ctx, tx, userID)
	if err != nil {
		return fmt.Errorf("解析账号失败: %w", err)
	}

	var existingIdentityID, existingUserID int64
	err = tx.QueryRowContext(ctx,
		"SELECT id, user_id FROM user_identities WHERE identity_type = 'phone' AND identity_key = ? FOR UPDATE",
		phone,
	).Scan(&existingIdentityID, &existingUserID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("检查手机号归属失败: %w", err)
	}
	if err == nil {
		existingEffectiveUserID, resolveErr := resolveMergedUserIDOn(ctx, tx, existingUserID)
		if resolveErr != nil {
			return fmt.Errorf("解析手机号归属失败: %w", resolveErr)
		}
		if existingEffectiveUserID != effectiveUserID {
			return ErrPhoneIdentityConflict
		}
	}

	profilePhone, err := lockPhoneProfileOn(ctx, tx, effectiveUserID, "")
	if err != nil {
		return fmt.Errorf("读取手机号资料失败: %w", err)
	}
	if profilePhone != phone {
		if err := withdrawBusinessContactConsentOnPhoneChange(tx, effectiveUserID); err != nil {
			return fmt.Errorf("撤回旧手机号联系授权失败: %w", err)
		}
	}

	// 用户身份和资料在同一个事务内同步，避免下载资格与登录身份分叉。
	_, err = tx.Exec(
		"DELETE FROM user_identities WHERE user_id = ? AND identity_type = 'phone' AND identity_key != ?",
		effectiveUserID, phone,
	)
	if err != nil {
		return fmt.Errorf("清理旧手机号绑定失败: %w", err)
	}

	if existingIdentityID > 0 {
		_, err = tx.Exec(
			"UPDATE user_identities SET user_id = ?, verified_at = NOW() WHERE id = ?",
			effectiveUserID, existingIdentityID,
		)
	} else {
		_, err = tx.Exec(
			"INSERT INTO user_identities (user_id, identity_type, identity_key, verified_at) VALUES (?, 'phone', ?, NOW())",
			effectiveUserID, phone,
		)
	}
	if err != nil {
		return fmt.Errorf("绑定手机号失败: %w", err)
	}

	if _, err = tx.Exec(
		"UPDATE user_profiles SET phone = ?, updated_at = NOW() WHERE user_id = ?",
		phone, effectiveUserID,
	); err != nil {
		return fmt.Errorf("同步用户资料手机号失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交手机号绑定失败: %w", err)
	}
	return nil
}

func (m *UserIdentityModel) RegisterPhoneUser(ctx context.Context, phone, deviceID, identityType string) (*User, bool, error) {
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	var existingUserID int64
	err = tx.QueryRowContext(ctx, "SELECT user_id FROM user_identities WHERE identity_type='phone' AND identity_key=? FOR UPDATE", phone).Scan(&existingUserID)
	if err == nil {
		// A concurrent verified signup may have committed after the caller's lookup.
		// Only the verified identity is authoritative; legacy username/profile matches are never claimed.
		effectiveUserID, err := resolveMergedUserIDOn(ctx, tx, existingUserID)
		if err != nil {
			return nil, false, err
		}
		profilePhone, err := lockPhoneProfileOn(ctx, tx, effectiveUserID, deviceID)
		if err != nil {
			return nil, false, err
		}
		if profilePhone != phone {
			if err := withdrawBusinessContactConsentOnPhoneChange(tx, effectiveUserID); err != nil {
				return nil, false, err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE user_profiles SET phone=?,updated_at=NOW() WHERE user_id=?", phone, effectiveUserID); err != nil {
				return nil, false, err
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		user, err := NewUserModel(m.DB).GetByID(effectiveUserID)
		return user, false, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	if identityType != "" && !IsAllowedUserIdentityType(identityType) {
		return nil, false, errors.New("unsupported identity type")
	}

	username := "phone_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	result, err := tx.ExecContext(ctx, "INSERT INTO users(username,password,openid,unionid,user_type,can_withdraw,created_at,updated_at) VALUES (?,'',NULL,NULL,'miniprogram',0,NOW(),NOW())", username)
	if err != nil {
		return nil, false, err
	}
	userID, err := result.LastInsertId()
	if err != nil {
		return nil, false, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO user_profiles(user_id,device_id,device_bind_time,phone,identity_type) VALUES (?,?,IF(?='',NULL,NOW()),?,?)", userID, deviceID, deviceID, phone, identityType); err != nil {
		return nil, false, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (?,'phone',?,NOW())", userID, phone); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	user, err := NewUserModel(m.DB).GetByID(userID)
	return user, true, err
}

func (m *UserIdentityModel) ConfirmPhoneLogin(ctx context.Context, expectedOwnerID int64, phone, deviceID string) (*User, error) {
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var currentOwnerID int64
	if err := tx.QueryRowContext(ctx, "SELECT user_id FROM user_identities WHERE identity_type='phone' AND identity_key=? FOR UPDATE", phone).Scan(&currentOwnerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPhoneIdentityChanged
		}
		return nil, err
	}
	if currentOwnerID != expectedOwnerID {
		// Login must not behave like explicit binding: a stale pre-transaction lookup
		// cannot move or recreate an identity that was concurrently changed.
		return nil, ErrPhoneIdentityChanged
	}
	effectiveUserID, err := resolveMergedUserIDOn(ctx, tx, currentOwnerID)
	if err != nil {
		return nil, err
	}
	profilePhone, err := lockPhoneProfileOn(ctx, tx, effectiveUserID, deviceID)
	if err != nil {
		return nil, err
	}
	if profilePhone != phone {
		if err := withdrawBusinessContactConsentOnPhoneChange(tx, effectiveUserID); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE user_profiles SET phone=?,updated_at=NOW() WHERE user_id=?", phone, effectiveUserID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return NewUserModel(m.DB).GetByID(effectiveUserID)
}

func resolveMergedUserIDOn(ctx context.Context, tx *sql.Tx, userID int64) (int64, error) {
	currentUserID := userID
	for i := 0; i < 5; i++ {
		var userType, mergeStatus string
		var mergedTo sql.NullInt64
		if err := tx.QueryRowContext(ctx, "SELECT user_type,COALESCE(merge_status,'normal'),merged_to_user_id FROM users WHERE id=? FOR UPDATE", currentUserID).Scan(&userType, &mergeStatus, &mergedTo); err != nil {
			return 0, err
		}
		if userType != "miniprogram" || mergeStatus != "merged_source" || !mergedTo.Valid || mergedTo.Int64 <= 0 || mergedTo.Int64 == currentUserID {
			return currentUserID, nil
		}
		currentUserID = mergedTo.Int64
	}
	return currentUserID, nil
}

func lockPhoneProfileOn(ctx context.Context, tx *sql.Tx, userID int64, deviceID string) (string, error) {
	var phone string
	err := tx.QueryRowContext(ctx, "SELECT COALESCE(phone,'') FROM user_profiles WHERE user_id=? FOR UPDATE", userID).Scan(&phone)
	if err == nil {
		return phone, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO user_profiles(user_id,device_id,device_bind_time,phone) VALUES (?,?,IF(?='',NULL,NOW()),'')", userID, deviceID, deviceID); err != nil {
		return "", err
	}
	return "", nil
}

func withdrawBusinessContactConsentOnPhoneChange(tx *sql.Tx, userID int64) error {
	state, err := lockBusinessContactConsent(tx, userID)
	if err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE business_contact_consents SET accepted=0,revision=?,purpose=?,consent_version=?,updated_at=NOW() WHERE user_id=?", state.Revision+1, BusinessContactConsentPurpose, BusinessContactConsentVersion, userID)
	return err
}

func (m *UserIdentityModel) GetUserPhones(userID int64) ([]string, error) {
	rows, err := m.DB.Query(
		"SELECT identity_key FROM user_identities WHERE identity_type = 'phone' AND user_id = ?",
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var phones []string
	for rows.Next() {
		var phone string
		if err := rows.Scan(&phone); err != nil {
			return nil, err
		}
		phones = append(phones, phone)
	}
	return phones, rows.Err()
}

func (m *UserIdentityModel) GetPhoneUserID(phone string) (int64, error) {
	return m.GetUserIDByPhone(phone)
}

func (m *UserIdentityModel) HasPhone(phone string) (bool, error) {
	var exists bool
	err := m.DB.QueryRow(
		"SELECT EXISTS(SELECT 1 FROM user_identities WHERE identity_type = 'phone' AND identity_key = ?)",
		phone,
	).Scan(&exists)
	return exists, err
}
