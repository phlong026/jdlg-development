package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

const WorkbenchSeatLimit = 10
const maxWorkbenchPurchasedSeats = math.MaxInt32 - WorkbenchSeatLimit

var (
	ErrWorkbenchOrganizationNotFound = errors.New("机构不存在")
	ErrWorkbenchMemberNotFound       = errors.New("该用户不在此机构中")
	ErrWorkbenchSeatLimit            = errors.New("机构账号名额已用满")
	ErrWorkbenchCapacityChanged      = errors.New("账号上限已被调整，请刷新机构详情后重试")
	ErrWorkbenchCapacityBelowUsed    = errors.New("调整后的上限低于已启用账号数，请先停用相应成员")
	ErrWorkbenchUnlimitedCapacity    = errors.New("不限名额的机构无需调整账号上限")
	ErrWorkbenchOtherOrganization    = errors.New("用户已在其他机构启用，请先停用原机构授权")
	ErrWorkbenchUserUnavailable      = errors.New("只能授权正常、未合并的已注册小程序用户")
)

type WorkbenchValidationError struct{ Message string }

func (e *WorkbenchValidationError) Error() string { return e.Message }

type WorkbenchOrganizationPatch struct {
	Name      *string    `json:"name"`
	Enabled   *bool      `json:"enabled"`
	StartsAt  *time.Time `json:"starts_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	Note      *string    `json:"note"`
}

func (p WorkbenchOrganizationPatch) apply(o *WorkbenchOrganization) {
	if p.Name != nil {
		o.Name = *p.Name
	}
	if p.Enabled != nil {
		o.Enabled = *p.Enabled
	}
	if p.StartsAt != nil {
		o.StartsAt = *p.StartsAt
	}
	if p.ExpiresAt != nil {
		o.ExpiresAt = *p.ExpiresAt
	}
	if p.Note != nil {
		o.Note = *p.Note
	}
}

type WorkbenchOrganization struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Enabled        bool      `json:"enabled"`
	StartsAt       time.Time `json:"starts_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	Note           string    `json:"note"`
	UnlimitedSeats bool      `json:"unlimited_seats"`
	PurchasedSeats int       `json:"purchased_seats"`
	SeatLimit      int       `json:"seat_limit"`
	UsedSeats      int       `json:"used_seats"`
	RemainingSeats int       `json:"remaining_seats"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type WorkbenchAuthorization struct {
	Allowed          bool       `json:"allowed"`
	Status           string     `json:"status"`
	Message          string     `json:"message"`
	OrganizationID   int64      `json:"organization_id,omitempty"`
	OrganizationName string     `json:"organization_name,omitempty"`
	StartsAt         *time.Time `json:"starts_at,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	MemberEnabled    *bool      `json:"member_enabled,omitempty"`
	UnlimitedSeats   bool       `json:"unlimited_seats"`
	SeatLimit        int        `json:"seat_limit"`
}

type WorkbenchOrganizationMember struct {
	UserID        int64                  `json:"user_id"`
	Username      string                 `json:"username"`
	Nickname      string                 `json:"nickname"`
	PhoneMasked   string                 `json:"phone_masked"`
	Enabled       bool                   `json:"enabled"`
	CreatedAt     time.Time              `json:"created_at"`
	UpdatedAt     time.Time              `json:"updated_at"`
	Authorization WorkbenchAuthorization `json:"authorization"`
}

type WorkbenchSeatChange struct {
	PreviousPurchasedSeats int       `json:"previous_purchased_seats"`
	PurchasedSeats         int       `json:"purchased_seats"`
	OperatorUserID         int64     `json:"operator_user_id"`
	CreatedAt              time.Time `json:"created_at"`
}

type WorkbenchOrganizationModel struct{ DB *sql.DB }

func NewWorkbenchOrganizationModel(db *sql.DB) *WorkbenchOrganizationModel {
	return &WorkbenchOrganizationModel{DB: db}
}

// Validity is stored as UTC epoch milliseconds, independently of the application's
// MySQL loc/time_zone settings. API dates are RFC3339 and intervals are [start,end).
// No certification rows are copied: every existing account requires an explicit grant.
func (m *WorkbenchOrganizationModel) InitTable() error {
	for _, schema := range []string{
		`CREATE TABLE IF NOT EXISTS workbench_organizations (
   id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
   name VARCHAR(120) NOT NULL,
   enabled BOOLEAN NOT NULL DEFAULT TRUE,
   starts_at_ms BIGINT NOT NULL,
   expires_at_ms BIGINT NOT NULL,
   note VARCHAR(2000) NOT NULL DEFAULT '',
   unlimited_seats BOOLEAN NOT NULL DEFAULT FALSE,
   purchased_seats INT UNSIGNED NOT NULL DEFAULT 0,
   created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
   updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
   INDEX idx_workbench_organization_name (name),
   INDEX idx_workbench_organization_validity (enabled,expires_at_ms)
  ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS workbench_organization_members (
   id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
   organization_id BIGINT UNSIGNED NOT NULL,
   user_id BIGINT UNSIGNED NOT NULL,
   enabled BOOLEAN NOT NULL DEFAULT TRUE,
   enabled_user_id BIGINT UNSIGNED GENERATED ALWAYS AS (IF(enabled, user_id, NULL)) STORED,
   created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
   updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
   UNIQUE KEY uk_workbench_member (organization_id,user_id),
   UNIQUE KEY uk_workbench_enabled_user (enabled_user_id),
   INDEX idx_workbench_user_history (user_id,enabled,updated_at,id),
   INDEX idx_workbench_org_seats (organization_id,enabled)
  ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS workbench_organization_seat_changes (
   id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
   organization_id BIGINT UNSIGNED NOT NULL,
   previous_purchased_seats INT UNSIGNED NOT NULL,
   purchased_seats INT UNSIGNED NOT NULL,
   operator_user_id BIGINT UNSIGNED NOT NULL,
   created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
   INDEX idx_workbench_seat_change_org (organization_id,id)
  ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	} {
		if _, err := m.DB.Exec(schema); err != nil {
			return err
		}
	}
	for _, migration := range []struct{ column, statement string }{
		{"unlimited_seats", `ALTER TABLE workbench_organizations ADD COLUMN unlimited_seats BOOLEAN NOT NULL DEFAULT FALSE`},
		{"purchased_seats", `ALTER TABLE workbench_organizations ADD COLUMN purchased_seats INT UNSIGNED NOT NULL DEFAULT 0`},
	} {
		var exists bool
		if err := m.DB.QueryRow(`SELECT EXISTS(SELECT 1 FROM information_schema.COLUMNS
 WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='workbench_organizations' AND COLUMN_NAME=?)`, migration.column).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := m.DB.Exec(migration.statement); err != nil && !isIdempotentAlterSkip(err) {
				return err
			}
		}
	}
	return nil
}

func ValidateWorkbenchOrganization(o *WorkbenchOrganization) error {
	o.Name = strings.TrimSpace(o.Name)
	o.Note = strings.TrimSpace(o.Note)
	if utf8.RuneCountInString(o.Name) < 1 || utf8.RuneCountInString(o.Name) > 120 {
		return &WorkbenchValidationError{"机构名称须为 1 至 120 个字符"}
	}
	if utf8.RuneCountInString(o.Note) > 2000 {
		return &WorkbenchValidationError{"备注不能超过 2000 个字符"}
	}
	if o.StartsAt.IsZero() || o.ExpiresAt.IsZero() || o.StartsAt.UnixMilli() <= 0 || !o.ExpiresAt.After(o.StartsAt) || o.ExpiresAt.Year() > 9999 {
		return &WorkbenchValidationError{"有效期结束时间必须晚于开始时间"}
	}
	o.StartsAt = o.StartsAt.UTC().Truncate(time.Millisecond)
	o.ExpiresAt = o.ExpiresAt.UTC().Truncate(time.Millisecond)
	if !o.ExpiresAt.After(o.StartsAt) {
		return &WorkbenchValidationError{"有效期至少为 1 毫秒"}
	}
	return nil
}

// Unlimited capacity is a stored operations policy. Zero is the API's
// non-applicable value for a limit, never a cap for an unrestricted institution.
func workbenchSeatLimit(unlimited bool, purchased int) int {
	if unlimited {
		return 0
	}
	return WorkbenchSeatLimit + purchased
}

func (o *WorkbenchOrganization) present(now time.Time) {
	o.SeatLimit = workbenchSeatLimit(o.UnlimitedSeats, o.PurchasedSeats)
	o.RemainingSeats = max(0, o.SeatLimit-o.UsedSeats)
	switch {
	case !o.Enabled:
		o.Status = "disabled"
	case now.Before(o.StartsAt):
		o.Status = "not_started"
	case !now.Before(o.ExpiresAt):
		o.Status = "expired"
	default:
		o.Status = "active"
	}
}

type workbenchRowScanner interface{ Scan(...any) error }

const workbenchOrganizationColumns = `o.id,o.name,o.enabled,o.starts_at_ms,o.expires_at_ms,o.note,o.created_at,o.updated_at,o.unlimited_seats,o.purchased_seats,
 (SELECT COUNT(*) FROM workbench_organization_members wm WHERE wm.organization_id=o.id AND wm.enabled=TRUE)`

func scanWorkbenchOrganization(row workbenchRowScanner, now time.Time) (WorkbenchOrganization, error) {
	var o WorkbenchOrganization
	var start, end int64
	err := row.Scan(&o.ID, &o.Name, &o.Enabled, &start, &end, &o.Note, &o.CreatedAt, &o.UpdatedAt, &o.UnlimitedSeats, &o.PurchasedSeats, &o.UsedSeats)
	o.StartsAt = time.UnixMilli(start).UTC()
	o.ExpiresAt = time.UnixMilli(end).UTC()
	o.present(now)
	return o, err
}
func (m *WorkbenchOrganizationModel) Get(ctx context.Context, id int64) (WorkbenchOrganization, error) {
	o, err := scanWorkbenchOrganization(m.DB.QueryRowContext(ctx, `SELECT `+workbenchOrganizationColumns+` FROM workbench_organizations o WHERE o.id=?`, id), time.Now())
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrWorkbenchOrganizationNotFound
	}
	return o, err
}
func (m *WorkbenchOrganizationModel) List(ctx context.Context, keyword, status string, limit, offset int) ([]WorkbenchOrganization, int64, error) {
	where := []string{"1=1"}
	args := []any{}
	now := time.Now()
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		where = append(where, `o.name LIKE ?`)
		args = append(args, "%"+keyword+"%")
	}
	switch status {
	case "active":
		where = append(where, `o.enabled=TRUE AND o.starts_at_ms<=? AND o.expires_at_ms>?`)
		args = append(args, now.UnixMilli(), now.UnixMilli())
	case "not_started":
		where = append(where, `o.enabled=TRUE AND o.starts_at_ms>?`)
		args = append(args, now.UnixMilli())
	case "expired":
		where = append(where, `o.enabled=TRUE AND o.expires_at_ms<=?`)
		args = append(args, now.UnixMilli())
	case "disabled":
		where = append(where, `o.enabled=FALSE`)
	case "", "all":
	default:
		return nil, 0, errors.New("无效的机构状态")
	}
	suffix := ` FROM workbench_organizations o WHERE ` + strings.Join(where, " AND ")
	var total int64
	if err := m.DB.QueryRowContext(ctx, `SELECT COUNT(*)`+suffix, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := m.DB.QueryContext(ctx, `SELECT `+workbenchOrganizationColumns+suffix+` ORDER BY o.id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	list := []WorkbenchOrganization{}
	for rows.Next() {
		o, err := scanWorkbenchOrganization(rows, now)
		if err != nil {
			return nil, 0, err
		}
		list = append(list, o)
	}
	return list, total, rows.Err()
}
func (m *WorkbenchOrganizationModel) Create(ctx context.Context, o *WorkbenchOrganization) error {
	if err := ValidateWorkbenchOrganization(o); err != nil {
		return err
	}
	result, err := m.DB.ExecContext(ctx, `INSERT INTO workbench_organizations(name,enabled,starts_at_ms,expires_at_ms,note) VALUES(?,?,?,?,?)`, o.Name, o.Enabled, o.StartsAt.UnixMilli(), o.ExpiresAt.UnixMilli(), o.Note)
	if err != nil {
		return err
	}
	o.ID, err = result.LastInsertId()
	return err
}
func (m *WorkbenchOrganizationModel) Update(ctx context.Context, o *WorkbenchOrganization) error {
	_, err := m.Patch(ctx, o.ID, WorkbenchOrganizationPatch{Name: &o.Name, Enabled: &o.Enabled, StartsAt: &o.StartsAt, ExpiresAt: &o.ExpiresAt, Note: &o.Note})
	return err
}

// Apply partial changes to the locked current row. Concurrent renewal and pause
// requests must not overwrite fields each administrator did not change.
func (m *WorkbenchOrganizationModel) Patch(ctx context.Context, id int64, patch WorkbenchOrganizationPatch) (WorkbenchOrganization, error) {
	var o WorkbenchOrganization
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return o, err
	}
	defer tx.Rollback()
	o, err = scanWorkbenchOrganization(tx.QueryRowContext(ctx, `SELECT `+workbenchOrganizationColumns+` FROM workbench_organizations o WHERE o.id=? FOR UPDATE`, id), time.Now())
	if errors.Is(err, sql.ErrNoRows) {
		return o, ErrWorkbenchOrganizationNotFound
	}
	if err != nil {
		return o, err
	}
	patch.apply(&o)
	if err = ValidateWorkbenchOrganization(&o); err != nil {
		return o, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE workbench_organizations SET name=?,enabled=?,starts_at_ms=?,expires_at_ms=?,note=? WHERE id=?`, o.Name, o.Enabled, o.StartsAt.UnixMilli(), o.ExpiresAt.UnixMilli(), o.Note, o.ID); err != nil {
		return o, err
	}
	o, err = scanWorkbenchOrganization(tx.QueryRowContext(ctx, `SELECT `+workbenchOrganizationColumns+` FROM workbench_organizations o WHERE o.id=?`, id), time.Now())
	if err != nil {
		return o, err
	}
	if err = tx.Commit(); err != nil {
		return o, err
	}
	o.present(time.Now())
	return o, nil
}

// SetMember serializes allocation by both account and institution. Locking the
// user first also prevents two organizations concurrently claiming the same user.
// Lock the institution before evaluating its policy and counting any capped seats.
func (m *WorkbenchOrganizationModel) SetMember(ctx context.Context, organizationID, userID int64, enabled, create bool) error {
	if organizationID <= 0 || userID <= 0 {
		return ErrWorkbenchUserUnavailable
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var userType, status, mergeStatus string
	err = tx.QueryRowContext(ctx, `SELECT user_type,COALESCE(status,'active'),COALESCE(merge_status,'normal') FROM users WHERE id=? FOR UPDATE`, userID).Scan(&userType, &status, &mergeStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrWorkbenchUserUnavailable
	}
	if err != nil {
		return err
	}
	if userType != "miniprogram" || (enabled && (status != "active" || mergeStatus == "merged_source")) {
		return ErrWorkbenchUserUnavailable
	}
	var unlimited bool
	var purchased int
	err = tx.QueryRowContext(ctx, `SELECT unlimited_seats,purchased_seats FROM workbench_organizations WHERE id=? FOR UPDATE`, organizationID).Scan(&unlimited, &purchased)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrWorkbenchOrganizationNotFound
	}
	if err != nil {
		return err
	}
	var existingEnabled bool
	err = tx.QueryRowContext(ctx, `SELECT enabled FROM workbench_organization_members WHERE organization_id=? AND user_id=? FOR UPDATE`, organizationID, userID).Scan(&existingEnabled)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if !exists && !create {
		return ErrWorkbenchMemberNotFound
	}
	if exists && existingEnabled == enabled {
		return tx.Commit()
	}
	if enabled {
		var other int64
		err = tx.QueryRowContext(ctx, `SELECT organization_id FROM workbench_organization_members WHERE user_id=? AND enabled=TRUE AND organization_id<>? LIMIT 1 FOR UPDATE`, userID, organizationID).Scan(&other)
		if err == nil {
			return ErrWorkbenchOtherOrganization
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !unlimited {
			var used int
			if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workbench_organization_members WHERE organization_id=? AND enabled=TRUE`, organizationID).Scan(&used); err != nil {
				return err
			}
			if limit := workbenchSeatLimit(false, purchased); used >= limit {
				return fmt.Errorf("%w，当前上限 %d 个", ErrWorkbenchSeatLimit, limit)
			}
		}
	}
	if exists {
		_, err = tx.ExecContext(ctx, `UPDATE workbench_organization_members SET enabled=?,updated_at=CURRENT_TIMESTAMP(3) WHERE organization_id=? AND user_id=?`, enabled, organizationID, userID)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO workbench_organization_members(organization_id,user_id,enabled) VALUES(?,?,?)`, organizationID, userID, enabled)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

const workbenchAuthorizationColumns = `u.user_type,COALESCE(u.status,'active'),COALESCE(u.merge_status,'normal'),
 wm.organization_id,wm.enabled,o.name,o.enabled,o.starts_at_ms,o.expires_at_ms,o.unlimited_seats,COALESCE(o.purchased_seats,0)`
const workbenchAuthorizationJoins = ` LEFT JOIN workbench_organization_members wm ON wm.id=(
 SELECT wm2.id FROM workbench_organization_members wm2 WHERE wm2.user_id=u.id ORDER BY wm2.enabled DESC,wm2.updated_at DESC,wm2.id DESC LIMIT 1)
 LEFT JOIN workbench_organizations o ON o.id=wm.organization_id`

// ResolveWorkbenchAuthorization uses a caller-supplied transaction when present;
// it deliberately has no Redis/cache, identity, certification, or payment fallback.
func ResolveWorkbenchAuthorization(ctx context.Context, q SQLRowQueryer, userID int64, now time.Time) (WorkbenchAuthorization, error) {
	if userID <= 0 {
		return unauthorizedWorkbench(), nil
	}
	if q == nil {
		return unauthorizedWorkbench(), errors.New("workbench authorization database unavailable")
	}
	return scanWorkbenchAuthorization(q.QueryRowContext(ctx, `SELECT `+workbenchAuthorizationColumns+` FROM users u`+workbenchAuthorizationJoins+` WHERE u.id=?`, userID), now, nil)
}
func unauthorizedWorkbench() WorkbenchAuthorization {
	return WorkbenchAuthorization{Status: "unauthorized", Message: "暂未获得设计师工作台授权，请联系管理员", SeatLimit: WorkbenchSeatLimit}
}
func scanWorkbenchAuthorization(row workbenchRowScanner, now time.Time, userID *int64) (WorkbenchAuthorization, error) {
	a := unauthorizedWorkbench()
	var userType, status, mergeStatus string
	var orgID, start, end sql.NullInt64
	var name sql.NullString
	var member, orgEnabled, unlimited sql.NullBool
	var purchased int
	dest := []any{&userType, &status, &mergeStatus, &orgID, &member, &name, &orgEnabled, &start, &end, &unlimited, &purchased}
	if userID != nil {
		dest = append([]any{userID}, dest...)
	}
	err := row.Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	if name.Valid && orgID.Valid && member.Valid && orgEnabled.Valid && start.Valid && end.Valid {
		a.OrganizationID = orgID.Int64
		a.OrganizationName = name.String
		enabled := member.Bool
		a.MemberEnabled = &enabled
		s, e := time.UnixMilli(start.Int64).UTC(), time.UnixMilli(end.Int64).UTC()
		a.StartsAt = &s
		a.ExpiresAt = &e
		a.UnlimitedSeats = unlimited.Bool
		a.SeatLimit = workbenchSeatLimit(a.UnlimitedSeats, purchased)
	}
	return evaluateWorkbenchAuthorization(a, userType, status, mergeStatus, orgEnabled.Valid && orgEnabled.Bool, now), nil
}

// Management pages resolve the whole visible page in one bounded query.
func WorkbenchAuthorizationsForUsers(ctx context.Context, db *sql.DB, userIDs []int64) (map[int64]WorkbenchAuthorization, error) {
	result := map[int64]WorkbenchAuthorization{}
	if len(userIDs) == 0 {
		return result, nil
	}
	args := make([]any, len(userIDs))
	marks := make([]string, len(userIDs))
	for i, id := range userIDs {
		result[id] = unauthorizedWorkbench()
		args[i] = id
		marks[i] = "?"
	}
	rows, err := db.QueryContext(ctx, `SELECT u.id,`+workbenchAuthorizationColumns+` FROM users u`+workbenchAuthorizationJoins+` WHERE u.id IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now()
	for rows.Next() {
		var id int64
		a, err := scanWorkbenchAuthorization(rows, now, &id)
		if err != nil {
			return nil, err
		}
		result[id] = a
	}
	return result, rows.Err()
}

func evaluateWorkbenchAuthorization(a WorkbenchAuthorization, userType, status, mergeStatus string, organizationEnabled bool, now time.Time) WorkbenchAuthorization {
	a.Allowed = false
	switch {
	case userType != "miniprogram" || mergeStatus == "merged_source":
		a.Status = "unauthorized"
		a.Message = "暂未获得设计师工作台授权，请联系管理员"
	case status != "active":
		a.Status = "account_banned"
		a.Message = "账号已停用，请联系管理员"
	case a.OrganizationID <= 0 || a.StartsAt == nil || a.ExpiresAt == nil || a.MemberEnabled == nil:
		a.Status = "unauthorized"
		a.Message = "暂未获得设计师工作台授权，请联系管理员"
	case !*a.MemberEnabled:
		a.Status = "member_disabled"
		a.Message = "工作台账号授权已停用，请联系管理员"
	case !organizationEnabled:
		a.Status = "organization_disabled"
		a.Message = "机构授权已暂停，请联系管理员"
	case now.Before(*a.StartsAt):
		a.Status = "not_started"
		a.Message = "机构授权尚未生效，请在有效期内使用"
	case !now.Before(*a.ExpiresAt):
		a.Status = "expired"
		a.Message = "机构授权已到期，请联系管理员续期"
	default:
		a.Status = "active"
		a.Message = "授权期内工作台功能无需另行付费"
		a.Allowed = true
	}
	return a
}

func (m *WorkbenchOrganizationModel) Members(ctx context.Context, organization WorkbenchOrganization) ([]WorkbenchOrganizationMember, error) {
	rows, err := m.DB.QueryContext(ctx, `SELECT wm.user_id,COALESCE(u.username,''),COALESCE(p.nickname,''),COALESCE(NULLIF(p.phone,''),p.enterprise_wechat_contact,''),wm.enabled,wm.created_at,wm.updated_at,COALESCE(u.user_type,''),COALESCE(u.status,'active'),COALESCE(u.merge_status,'normal')
 FROM workbench_organization_members wm JOIN users u ON u.id=wm.user_id LEFT JOIN user_profiles p ON p.user_id=wm.user_id WHERE wm.organization_id=? ORDER BY wm.enabled DESC,wm.id DESC`, organization.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []WorkbenchOrganizationMember{}
	now := time.Now()
	for rows.Next() {
		var item WorkbenchOrganizationMember
		var phone, userType, status, mergeStatus string
		if err = rows.Scan(&item.UserID, &item.Username, &item.Nickname, &phone, &item.Enabled, &item.CreatedAt, &item.UpdatedAt, &userType, &status, &mergeStatus); err != nil {
			return nil, err
		}
		item.PhoneMasked = maskWorkbenchPhone(phone)
		enabled := item.Enabled
		item.Authorization = evaluateWorkbenchAuthorization(WorkbenchAuthorization{UnlimitedSeats: organization.UnlimitedSeats, SeatLimit: workbenchSeatLimit(organization.UnlimitedSeats, organization.PurchasedSeats), OrganizationID: organization.ID, OrganizationName: organization.Name, StartsAt: &organization.StartsAt, ExpiresAt: &organization.ExpiresAt, MemberEnabled: &enabled}, userType, status, mergeStatus, organization.Enabled, now)
		items = append(items, item)
	}
	return items, rows.Err()
}
func maskWorkbenchPhone(phone string) string {
	r := []rune(strings.TrimSpace(phone))
	if len(r) == 0 {
		return ""
	}
	if len(r) <= 4 {
		return strings.Repeat("*", len(r))
	}
	if len(r) == 11 {
		return string(r[:3]) + "****" + string(r[7:])
	}
	return fmt.Sprintf("%s****%s", string(r[:1]), string(r[len(r)-2:]))
}
