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
	ErrPhoneIdentityConflict             = errors.New("phone identity belongs to another user")
	ErrPhoneIdentityChanged              = errors.New("phone identity changed during login")
	ErrPhoneIdentityVerificationRequired = errors.New("phone identity requires explicit verification")
	ErrMergedIdentityCycle               = errors.New("merged identity cycle detected")
	ErrMergedIdentityDepth               = errors.New("merged identity chain exceeds limit")
	ErrMergedIdentityInvalid             = errors.New("merged identity target is invalid")
	// 号码挂在某个有效账号上却从未做过短信验证：不能靠短信登录把它认领走，也不能另起一个空账号。
	ErrPhoneIdentityUnverifiedOwner = errors.New("phone is registered on an existing account but never verified")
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
		"SELECT user_id FROM user_identities WHERE identity_type = 'phone' AND identity_key = ? AND verified_at IS NOT NULL",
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

	// 号码若已有归属：先无锁读出归属账号、锁它的账号链，再锁身份行。顺序与短信登录路径
	// （先账号行、后身份行）一致，同一号码的绑定与登录同时进行时才不会互相等待。
	var existingIdentityID, existingUserID int64
	err = tx.QueryRowContext(ctx,
		"SELECT id, user_id FROM user_identities WHERE identity_type = 'phone' AND identity_key = ?",
		phone,
	).Scan(&existingIdentityID, &existingUserID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("检查手机号归属失败: %w", err)
	}
	var existingEffectiveUserID int64
	if err == nil {
		if existingEffectiveUserID, err = resolveMergedUserIDOn(ctx, tx, existingUserID); err != nil {
			return fmt.Errorf("解析手机号归属失败: %w", err)
		}
	}
	var lockedIdentityID, lockedUserID int64
	err = tx.QueryRowContext(ctx,
		"SELECT id, user_id FROM user_identities WHERE identity_type = 'phone' AND identity_key = ? FOR UPDATE",
		phone,
	).Scan(&lockedIdentityID, &lockedUserID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("检查手机号归属失败: %w", err)
	}
	if err == nil && (lockedIdentityID != existingIdentityID || lockedUserID != existingUserID) {
		// 加锁期间归属变了（被换绑，或别的账号刚占了位）：让用户重新获取验证码再试。
		return ErrPhoneIdentityChanged
	}
	if lockedUserID > 0 && existingEffectiveUserID != effectiveUserID {
		return ErrPhoneIdentityConflict
	}
	existingIdentityID = lockedIdentityID
	accountUserIDs, err := mergedAccountUserIDsOn(ctx, tx, effectiveUserID)
	if err != nil {
		return fmt.Errorf("读取合并账号范围失败: %w", err)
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

	// Explicit binding is the only operation allowed to replace an effective
	// account's verified phone. Retire verified credentials on every merged
	// source as well, otherwise an old source OTP could reopen the account.
	deleteQuery := "DELETE FROM user_identities WHERE identity_type='phone' AND verified_at IS NOT NULL AND user_id IN (" + sqlPlaceholders(len(accountUserIDs)) + ")"
	deleteArgs := int64SQLArgs(accountUserIDs)
	if existingIdentityID > 0 {
		deleteQuery += " AND id<>?"
		deleteArgs = append(deleteArgs, existingIdentityID)
	}
	_, err = tx.ExecContext(ctx, deleteQuery, deleteArgs...)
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
	err = tx.QueryRowContext(ctx, "SELECT user_id FROM user_identities WHERE identity_type='phone' AND identity_key=?", phone).Scan(&existingUserID)
	if err == nil {
		// A concurrent verified signup may have committed after the caller's lookup.
		// Only the verified identity is authoritative; legacy username/profile matches are never claimed.
		effectiveUserID, err := confirmPhoneIdentityOn(ctx, tx, existingUserID, phone, deviceID)
		if err != nil {
			return nil, false, err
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
	// Lock the missing key range before creating the account. If another
	// transaction inserted the identity after the non-locking lookup, fail
	// explicitly and let the caller retry rather than creating a second user.
	err = tx.QueryRowContext(ctx, "SELECT user_id FROM user_identities WHERE identity_type='phone' AND identity_key=? FOR UPDATE", phone).Scan(&existingUserID)
	if err == nil {
		return nil, false, ErrPhoneIdentityChanged
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	if identityType != "" && !IsAllowedUserIdentityType(identityType) {
		return nil, false, errors.New("unsupported identity type")
	}
	// 号码没有身份行，但可能已经挂在某个有效账号上（资料里留着，或老账号直接拿号码当用户名）。
	// 这时不认领，也不另起一个空账号：资料手机号没经过短信验证，认领会带来盗号风险；
	// 静默新建则让用户「登录成功」却进了一个空号。
	if err := refuseUnverifiedPhoneOwnerOn(ctx, tx, phone); err != nil {
		return nil, false, err
	}

	// 用户名总长不超过 32 个字符：按用户名使用的接口（如找回密码）把上限设在 32。
	username := "phone_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:26]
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

// refuseUnverifiedPhoneOwnerOn 在号码没有身份行时调用。号码登记在某个有效账号的资料里，
// 或被某个有效账号用作历史用户名，都说明它挂在已有账号上却从未验证，应提示先登录原账号再显式绑定。
// 已被合并走的旧账号不在此列：换绑或合并后退下来的号码就留在它们的资料里，
// 日后被别人真实持有并完成短信验证时，必须能按新用户注册。
func refuseUnverifiedPhoneOwnerOn(ctx context.Context, tx *sql.Tx, phone string) error {
	const effectiveAccount = "COALESCE(u.merge_status, 'normal') <> 'merged_source'"
	var ownerID int64
	err := tx.QueryRowContext(ctx, `
		SELECT p.user_id
		FROM user_profiles p
		JOIN users u ON u.id = p.user_id
		WHERE p.phone = ? AND `+effectiveAccount+`
		LIMIT 1`, phone).Scan(&ownerID)
	if err == nil {
		return ErrPhoneIdentityUnverifiedOwner
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	err = tx.QueryRowContext(ctx, `
		SELECT u.id
		FROM users u
		WHERE u.username = ? AND `+effectiveAccount+`
		LIMIT 1`, "phone_"+phone).Scan(&ownerID)
	if err == nil {
		return ErrPhoneIdentityUnverifiedOwner
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

func (m *UserIdentityModel) ConfirmPhoneLogin(ctx context.Context, expectedOwnerID int64, phone, deviceID string) (*User, error) {
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	effectiveUserID, err := confirmPhoneIdentityOn(ctx, tx, expectedOwnerID, phone, deviceID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return NewUserModel(m.DB).GetByID(effectiveUserID)
}

func resolveMergedUserIDOn(ctx context.Context, tx *sql.Tx, userID int64) (int64, error) {
	currentUserID := userID
	seen := make(map[int64]struct{}, 5)
	for i := 0; i < 5; i++ {
		if _, exists := seen[currentUserID]; exists {
			return 0, ErrMergedIdentityCycle
		}
		seen[currentUserID] = struct{}{}
		var userType, mergeStatus string
		var mergedTo sql.NullInt64
		if err := tx.QueryRowContext(ctx, "SELECT user_type,COALESCE(merge_status,'normal'),merged_to_user_id FROM users WHERE id=? FOR UPDATE", currentUserID).Scan(&userType, &mergeStatus, &mergedTo); err != nil {
			// 链上的目标账号已经不存在：属于合并状态异常，按既有的「状态异常」处理，不当成数据库故障。
			if errors.Is(err, sql.ErrNoRows) && currentUserID != userID {
				return 0, ErrMergedIdentityInvalid
			}
			return 0, err
		}
		if userType != "miniprogram" {
			return 0, ErrMergedIdentityInvalid
		}
		if mergeStatus != "merged_source" {
			return currentUserID, nil
		}
		if !mergedTo.Valid || mergedTo.Int64 <= 0 {
			return 0, ErrMergedIdentityInvalid
		}
		if _, exists := seen[mergedTo.Int64]; exists {
			return 0, ErrMergedIdentityCycle
		}
		currentUserID = mergedTo.Int64
	}
	return 0, ErrMergedIdentityDepth
}

func mergedAccountUserIDsOn(ctx context.Context, tx *sql.Tx, effectiveUserID int64) ([]int64, error) {
	accountUserIDs := []int64{effectiveUserID}
	frontier := []int64{effectiveUserID}
	seen := map[int64]struct{}{effectiveUserID: {}}
	for depth := 1; depth < 5; depth++ {
		children, err := mergedChildrenOn(ctx, tx, frontier)
		if err != nil {
			return nil, err
		}
		if len(children) == 0 {
			return accountUserIDs, nil
		}
		frontier = frontier[:0]
		for _, childID := range children {
			if _, exists := seen[childID]; exists {
				return nil, ErrMergedIdentityCycle
			}
			seen[childID] = struct{}{}
			accountUserIDs = append(accountUserIDs, childID)
			frontier = append(frontier, childID)
		}
	}
	children, err := mergedChildrenOn(ctx, tx, frontier)
	if err != nil {
		return nil, err
	}
	if len(children) > 0 {
		return nil, ErrMergedIdentityDepth
	}
	return accountUserIDs, nil
}

func mergedChildrenOn(ctx context.Context, tx *sql.Tx, parentIDs []int64) ([]int64, error) {
	if len(parentIDs) == 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id,user_type
		FROM users
		WHERE merge_status='merged_source' AND merged_to_user_id IN (`+sqlPlaceholders(len(parentIDs))+`)
	`, int64SQLArgs(parentIDs)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var children []int64
	for rows.Next() {
		var childID int64
		var userType string
		if err := rows.Scan(&childID, &userType); err != nil {
			return nil, err
		}
		if userType != "miniprogram" {
			return nil, ErrMergedIdentityInvalid
		}
		children = append(children, childID)
	}
	return children, rows.Err()
}

func sqlPlaceholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

func int64SQLArgs(values []int64) []interface{} {
	args := make([]interface{}, len(values))
	for i, value := range values {
		args[i] = value
	}
	return args
}

func confirmPhoneIdentityOn(ctx context.Context, tx *sql.Tx, expectedOwnerID int64, phone, deviceID string) (int64, error) {
	// Lock the merge chain first. Every login converging on the same effective
	// account then serializes on that account row before touching phone rows.
	effectiveUserID, err := resolveMergedUserIDOn(ctx, tx, expectedOwnerID)
	if err != nil {
		return 0, err
	}

	var identityID, currentOwnerID int64
	var verifiedAt sql.NullTime
	if err := tx.QueryRowContext(ctx, `
		SELECT id,user_id,verified_at
		FROM user_identities
		WHERE identity_type='phone' AND identity_key=?
		FOR UPDATE
	`, phone).Scan(&identityID, &currentOwnerID, &verifiedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrPhoneIdentityChanged
		}
		return 0, err
	}
	if currentOwnerID != expectedOwnerID {
		return 0, ErrPhoneIdentityChanged
	}
	if !verifiedAt.Valid {
		return 0, ErrPhoneIdentityVerificationRequired
	}

	if currentOwnerID != effectiveUserID {
		// A source credential may recover an account only while the effective
		// account has no verified phone of its own. Replacing that phone requires
		// an authenticated explicit BindPhone operation.
		rows, err := tx.QueryContext(ctx, `
			SELECT id FROM user_identities
			WHERE identity_type='phone' AND user_id=? AND verified_at IS NOT NULL
			FOR UPDATE
		`, effectiveUserID)
		if err != nil {
			return 0, err
		}
		hasEffectivePhone := false
		for rows.Next() {
			var lockedID int64
			if err := rows.Scan(&lockedID); err != nil {
				_ = rows.Close()
				return 0, err
			}
			hasEffectivePhone = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if err := rows.Close(); err != nil {
			return 0, err
		}
		if hasEffectivePhone {
			return 0, ErrPhoneIdentityConflict
		}
		result, err := tx.ExecContext(ctx, "UPDATE user_identities SET user_id=?,updated_at=NOW() WHERE id=? AND user_id=?", effectiveUserID, identityID, currentOwnerID)
		if err != nil {
			return 0, err
		}
		if affected, err := result.RowsAffected(); err != nil || affected != 1 {
			if err != nil {
				return 0, err
			}
			return 0, ErrPhoneIdentityChanged
		}
	}

	profilePhone, err := lockPhoneProfileOn(ctx, tx, effectiveUserID, deviceID)
	if err != nil {
		return 0, err
	}
	if profilePhone != phone {
		if err := withdrawBusinessContactConsentOnPhoneChange(tx, effectiveUserID); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE user_profiles SET phone=?,updated_at=NOW() WHERE user_id=?", phone, effectiveUserID); err != nil {
			return 0, err
		}
	}
	return effectiveUserID, nil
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
