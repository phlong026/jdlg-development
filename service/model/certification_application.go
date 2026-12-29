package model

import (
	"context"
	"database/sql"
	"log"
	"strings"
	"time"
)

// CertificationType 认证类型：个人设计师 / 企业
const (
	CertificationTypeDesigner   = "designer"
	CertificationTypeEnterprise = "enterprise"
)

// CertificationStatus 认证申请状态
const (
	CertificationStatusPendingPayment = "pending_payment" // 待支付（提交后需支付认证费）
	CertificationStatusPendingReview  = "pending_review"  // 待管理员审核（支付完成/阿里云基础核验通过后）
	CertificationStatusApproved       = "approved"
	CertificationRefundResolved       = "refund_resolved"
	CertificationRefundReview         = "refund_review"
	CertificationVerificationRequired = "verification_required" // derived; never overwrite a historical decision
	CertificationStatusRejected       = "rejected"
)

// CertificationApplication 认证申请（即工单：用户提交后由管理员审核其他证件）
// 系统先调用阿里云二要素/三要素完成基础核验，通过后创建本记录，状态 pending_review，由管理员审核施工队/设计师证、企业其他证件等
type CertificationApplication struct {
	ID     int64  `json:"id" db:"id"`
	UserID int64  `json:"user_id" db:"user_id"`
	Type   string `json:"type" db:"type"` // designer | enterprise

	// 二要素（个人）/ 三要素（企业）核验结果（阿里云接口返回，TODO 接入后写入）
	RealName     string `json:"real_name" db:"real_name"`
	IDCardNo     string `json:"id_card_no" db:"id_card_no"`
	CompanyName  string `json:"company_name" db:"company_name"`   // 企业：企业名称
	CreditCode   string `json:"credit_code" db:"credit_code"`     // 企业：统一社会信用代码
	LegalPerson  string `json:"legal_person" db:"legal_person"`   // 企业：法人姓名
	AliyunPassed bool   `json:"aliyun_passed" db:"aliyun_passed"` // 阿里云基础核验是否通过
	AliyunMsg    string `json:"aliyun_msg" db:"aliyun_msg"`       // 阿里云返回信息

	// 用户填写的其他证件说明（施工队、设计师证、企业执照等），供管理员审核
	ExtraDocsRemark string `json:"extra_docs_remark" db:"extra_docs_remark"`
	// 认证身份（个人：设计师/施工队等；企业：企业主等）
	IdentityType string `json:"identity_type" db:"identity_type"`

	RefundResolutionNote string     `json:"refund_resolution_note,omitempty"`
	RefundResolved       bool       `json:"refund_resolved"`
	RefundReview         bool       `json:"refund_review" db:"refund_review"`
	Status               string     `json:"status" db:"status"` // pending_payment | pending_review | approved | rejected
	AdminRemark          string     `json:"admin_remark" db:"admin_remark"`
	ReviewedAt           *time.Time `json:"reviewed_at" db:"reviewed_at"`
	ReviewedBy           int64      `json:"reviewed_by" db:"reviewed_by"` // 管理员 user_id

	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
}

// CertificationApplicationModel 认证申请数据访问
type CertificationApplicationModel struct {
	DB *sql.DB
}

func scanCertificationApplicationRow(scanner interface {
	Scan(dest ...interface{}) error
}) (*CertificationApplication, error) {
	app := &CertificationApplication{}
	var passed int
	var reviewedAt sql.NullTime
	err := scanner.Scan(
		&app.ID, &app.UserID, &app.Type, &app.RealName, &app.IDCardNo,
		&app.CompanyName, &app.CreditCode, &app.LegalPerson,
		&passed, &app.AliyunMsg, &app.ExtraDocsRemark, &app.IdentityType, &app.Status,
		&app.AdminRemark, &reviewedAt, &app.ReviewedBy, &app.CreatedAt, &app.UpdatedAt, &app.RefundReview, &app.RefundResolved,
	)
	if err != nil {
		return nil, err
	}
	app.AliyunPassed = passed == 1
	if reviewedAt.Valid {
		app.ReviewedAt = &reviewedAt.Time
	}
	return app, nil
}

func certificationSubjectSignature(app *CertificationApplication) (string, string) {
	if app == nil {
		return "", ""
	}
	switch strings.TrimSpace(app.Type) {
	case CertificationTypeEnterprise:
		creditCode := strings.ToUpper(strings.TrimSpace(app.CreditCode))
		if creditCode == "" {
			return CertificationTypeEnterprise, ""
		}
		return CertificationTypeEnterprise, creditCode
	default:
		realName := strings.TrimSpace(app.RealName)
		idCardNo := strings.TrimSpace(app.IDCardNo)
		if realName == "" && idCardNo == "" {
			return "personal", ""
		}
		return "personal", realName + "|" + idCardNo
	}
}

// NewCertificationApplicationModel 创建模型
func NewCertificationApplicationModel(db *sql.DB) *CertificationApplicationModel {
	return &CertificationApplicationModel{DB: db}
}

// InitTable 初始化表
func (m *CertificationApplicationModel) InitTable() error {
	if err := m.initRefundReview(); err != nil {
		return err
	}
	schema := `
CREATE TABLE IF NOT EXISTS certification_applications (
	id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
	user_id BIGINT UNSIGNED NOT NULL COMMENT '用户ID',
	type VARCHAR(32) NOT NULL COMMENT 'designer-个人设计师, enterprise-企业',
	real_name VARCHAR(64) NOT NULL DEFAULT '' COMMENT '真实姓名',
	id_card_no VARCHAR(32) NOT NULL DEFAULT '' COMMENT '身份证号',
	company_name VARCHAR(128) NOT NULL DEFAULT '' COMMENT '企业名称(企业认证)',
	credit_code VARCHAR(64) NOT NULL DEFAULT '' COMMENT '统一社会信用代码(企业认证)',
	legal_person VARCHAR(64) NOT NULL DEFAULT '' COMMENT '法人姓名(企业认证)',
	aliyun_passed TINYINT(1) NOT NULL DEFAULT 0 COMMENT '阿里云二要素/三要素是否通过',
	aliyun_msg VARCHAR(255) DEFAULT '' COMMENT '阿里云返回信息',
	extra_docs_remark TEXT COMMENT '用户填写的其他证件说明(施工队/设计师证/企业证件等)',
	identity_type VARCHAR(64) NOT NULL DEFAULT '' COMMENT '认证身份(设计师/施工队/企业主等)',
	status VARCHAR(32) NOT NULL DEFAULT 'pending_payment' COMMENT 'pending_payment/pending_review/approved/rejected',
	admin_remark TEXT COMMENT '管理员审核备注',
	reviewed_at DATETIME NULL DEFAULT NULL,
	reviewed_by BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '审核人user_id',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
	refund_review TINYINT(1) NOT NULL DEFAULT 0 COMMENT '退款待人工核对，保留原审核决定',
    refund_resolved_by BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '退款人工结案管理员，0 尚未结案',
    INDEX idx_user_id (user_id),
	INDEX idx_status (status),
	INDEX idx_created_at (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='认证申请(工单)-阿里云基础核验后由管理员审核其他证件';
`
	_, err := m.DB.Exec(schema)
	if err != nil {
		return err
	}
	var hasResolution bool
	if err := m.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='certification_applications' AND COLUMN_NAME='refund_resolved_by')").Scan(&hasResolution); err != nil {
		return err
	}
	if !hasResolution {
		if _, err := m.DB.Exec("ALTER TABLE certification_applications ADD COLUMN refund_resolved_by BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '退款人工结案管理员，0 尚未结案'"); err != nil && !isMySQLDuplicateColumn(err) {
			return err
		}
	}
	// 兼容老库：补充缺失的列 / 修正字段类型
	if err := m.InitIdentityTypeColumn(); err != nil {
		return err
	}
	if err := m.InitReviewedByColumnType(); err != nil {
		return err
	}
	return nil
}

// InitIdentityTypeColumn 为已有表添加 identity_type 列（兼容老库）
func (m *CertificationApplicationModel) InitIdentityTypeColumn() error {
	var exists int
	err := m.DB.QueryRow(`SELECT COUNT(*) FROM information_schema.COLUMNS 
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'certification_applications' AND COLUMN_NAME = 'identity_type'`).Scan(&exists)
	if err != nil {
		return err
	}
	if exists == 0 {
		_, err = m.DB.Exec(`ALTER TABLE certification_applications ADD COLUMN identity_type VARCHAR(64) NOT NULL DEFAULT '' COMMENT '认证身份(设计师/施工队/企业主等)' AFTER extra_docs_remark`)
		return err
	}
	return nil
}

// InitReviewedByColumnType 兼容老库：将 reviewed_by 字段类型修正为 BIGINT，避免扫描失败导致列表 data 为空
func (m *CertificationApplicationModel) InitReviewedByColumnType() error {
	var dataType string
	err := m.DB.QueryRow(`SELECT DATA_TYPE FROM information_schema.COLUMNS 
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'certification_applications' AND COLUMN_NAME = 'reviewed_by'`).Scan(&dataType)
	if err != nil {
		// 没查到列就忽略
		return nil
	}
	if dataType != "bigint" {
		_, err = m.DB.Exec(`ALTER TABLE certification_applications MODIFY COLUMN reviewed_by BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '审核人user_id'`)
		return err
	}
	return nil
}

const certificationSelect = `SELECT id, user_id, type, IFNULL(real_name,''), IFNULL(id_card_no,''), IFNULL(company_name,''), IFNULL(credit_code,''), IFNULL(legal_person,''),
	       aliyun_passed, IFNULL(aliyun_msg,''), IFNULL(extra_docs_remark,''), IFNULL(identity_type,''), status, IFNULL(admin_remark,''), reviewed_at, reviewed_by, created_at, updated_at, refund_review, refund_resolved_by>0
	      FROM certification_applications`

// GetByID 根据 ID 获取
func (m *CertificationApplicationModel) GetByID(id int64) (*CertificationApplication, error) {
	return getCertificationApplication(context.Background(), m.DB, id, false)
}

func getCertificationApplication(ctx context.Context, db SQLRowQueryer, id int64, lock bool) (*CertificationApplication, error) {
	q := certificationSelect + ` WHERE id = ?`
	if lock {
		q += " FOR UPDATE"
	}
	return scanCertificationApplicationRow(db.QueryRowContext(ctx, q, id))
}

// List 分页列表，status 为空则不过滤
// CertificationStats 认证队列全库口径统计（审核页队列 Tab 与 KPI 的数据源）
type CertificationStats struct {
	RefundResolved int64 `json:"refund_resolved"`
	RefundReview   int64 `json:"refund_review"`
	PendingReview  int64 `json:"pending_review"`
	Overdue48h     int64 `json:"overdue_48h"` // 待审核且提交超 48 小时
	PendingPayment int64 `json:"pending_payment"`
	Approved       int64 `json:"approved"`
	Rejected       int64 `json:"rejected"`
	Total          int64 `json:"total"`
}

// Stats 按状态全量计数；一次 GROUP BY + 一次超时计数
func (m *CertificationApplicationModel) Stats() (*CertificationStats, error) {
	stats := &CertificationStats{}
	rows, err := m.DB.Query(`SELECT IF(refund_review=1,IF(refund_resolved_by>0,'refund_resolved','refund_review'),status) AS bucket, COUNT(*) FROM certification_applications GROUP BY bucket`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var count int64
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		stats.Total += count
		switch status {
		case CertificationRefundResolved:
			stats.RefundResolved = count
		case CertificationRefundReview:
			stats.RefundReview = count
		case CertificationStatusPendingReview:
			stats.PendingReview = count
		case CertificationStatusPendingPayment:
			stats.PendingPayment = count
		case CertificationStatusApproved:
			stats.Approved = count
		case CertificationStatusRejected:
			stats.Rejected = count
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := m.DB.QueryRow(`SELECT COUNT(*) FROM certification_applications WHERE status = ? AND refund_review=0 AND created_at < DATE_SUB(NOW(), INTERVAL 48 HOUR)`,
		CertificationStatusPendingReview).Scan(&stats.Overdue48h); err != nil {
		return nil, err
	}
	return stats, nil
}

func (m *CertificationApplicationModel) List(status, keyword string, limit, offset int) ([]*CertificationApplication, int64, error) {
	return m.ListWithOverdue(status, keyword, false, limit, offset, 0)
}

// ListWithOverdue overdue=true 时仅返回待审核且提交超 48 小时的申请（超时队列）
func (m *CertificationApplicationModel) ListWithOverdue(status, keyword string, overdue bool, limit, offset int, userID int64) ([]*CertificationApplication, int64, error) {
	where := "1=1"
	args := []interface{}{}
	if userID > 0 {
		where += " AND user_id=?"
		args = append(args, userID)
	}
	if status == CertificationRefundReview {
		where += " AND refund_review=1 AND refund_resolved_by=0"
	} else if status == CertificationRefundResolved {
		where += " AND refund_review=1 AND refund_resolved_by>0"
	} else if status != "" {
		where += " AND status = ? AND refund_review=0"
		args = append(args, status)
	}
	if overdue {
		where += " AND status = ? AND refund_review=0 AND created_at < DATE_SUB(NOW(), INTERVAL 48 HOUR)"
		args = append(args, CertificationStatusPendingReview)
	}
	trimmedKeyword := strings.TrimSpace(keyword)
	if trimmedKeyword != "" {
		likeKeyword := "%" + trimmedKeyword + "%"
		where += ` AND (
			CAST(user_id AS CHAR) LIKE ?
			OR COALESCE(real_name, '') LIKE ?
			OR COALESCE(company_name, '') LIKE ?
			OR COALESCE(id_card_no, '') LIKE ?
			OR COALESCE(credit_code, '') LIKE ?
			OR COALESCE(legal_person, '') LIKE ?
			OR COALESCE(identity_type, '') LIKE ?
		)`
		args = append(args, likeKeyword, likeKeyword, likeKeyword, likeKeyword, likeKeyword, likeKeyword, likeKeyword)
	}
	var total int64
	if err := m.DB.QueryRow("SELECT COUNT(*) FROM certification_applications WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	// 字符串列统一 IFNULL：历史数据可能存在 NULL（本地种子即触发过整页 500），scan 进 string 会失败
	q := certificationSelect + ` WHERE ` + where + ` ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`
	rows, err := m.DB.Query(q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	// 初始化为空切片，避免返回 null
	list := make([]*CertificationApplication, 0, limit)
	for rows.Next() {
		app, err := scanCertificationApplicationRow(rows)
		if err != nil {
			log.Printf("[CertificationApplicationModel.List] scan row error: %v", err)
			return nil, 0, err
		}
		list = append(list, app)
	}
	if err := rows.Err(); err != nil {
		log.Printf("[CertificationApplicationModel.List] rows error: %v", err)
		return nil, 0, err
	}
	return list, total, nil
}

// GetPendingByUser 获取用户最近一条待支付或待审核申请（用于防止重复提交）
func (m *CertificationApplicationModel) GetPendingByUser(userID int64) (*CertificationApplication, error) {
	q := certificationSelect + ` WHERE user_id = ? AND status IN ('pending_payment','pending_review') AND refund_review=0 ORDER BY id DESC LIMIT 1`
	return scanCertificationApplicationRow(m.DB.QueryRow(q, userID))
}

type certificationQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func listEffectiveByUser(ctx context.Context, db certificationQueryer, userID, excludeID int64) ([]*CertificationApplication, error) {
	q := certificationSelect + `
	      WHERE user_id = ? AND (status IN ('pending_payment','pending_review','approved')
                  OR (refund_review=1 AND refund_resolved_by=0))`
	args := []interface{}{userID}
	if excludeID > 0 {
		q += ` AND id <> ?`
		args = append(args, excludeID)
	}
	q += ` ORDER BY id DESC`
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]*CertificationApplication, 0)
	for rows.Next() {
		app, scanErr := scanCertificationApplicationRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		list = append(list, app)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

func (m *CertificationApplicationModel) HasApprovedByUser(userID int64) (bool, error) {
	var count int
	err := m.DB.QueryRow(`SELECT COUNT(*) FROM certification_applications WHERE user_id = ? AND status = ? AND aliyun_passed=1 AND refund_review=0`, userID, CertificationStatusApproved).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// CertificationConflict 是可安全展示的业务冲突。数据库错误不能当成主体冲突，更不能据此自动拒绝申请。
type CertificationConflict string

func (e CertificationConflict) Error() string { return string(e) }

func (m *CertificationApplicationModel) ValidateAccountConsistency(app *CertificationApplication, excludeID int64) error {
	return validateCertificationAccount(context.Background(), m.DB, app, excludeID)
}

func validateCertificationAccount(ctx context.Context, db certificationQueryer, app *CertificationApplication, excludeID int64) error {
	if app == nil || app.UserID <= 0 {
		return nil
	}
	currentType := strings.TrimSpace(app.Type)
	currentSubjectKind, currentSubjectKey := certificationSubjectSignature(app)
	effectiveApps, err := listEffectiveByUser(ctx, db, app.UserID, excludeID)
	if err != nil {
		return err
	}
	for _, existing := range effectiveApps {
		if existing.RefundReview && existing.RefundResolved {
			continue
		}
		if existing.RefundReview || existing.EffectiveStatus() == CertificationVerificationRequired {
			return ErrCertificationPaymentReview
		}
		existingType := strings.TrimSpace(existing.Type)
		existingSubjectKind, existingSubjectKey := certificationSubjectSignature(existing)
		if existingType == currentType {
			if existingSubjectKind == currentSubjectKind && existingSubjectKey == currentSubjectKey {
				return CertificationConflict("当前账号已存在该类型认证申请或已通过认证，无需重复提交")
			}
			return CertificationConflict("当前账号已存在其他主体的同类型认证，不能重复提交，请更换账号或联系管理员处理")
		}
		if currentSubjectKind != "" && existingSubjectKind != "" && (currentSubjectKind != existingSubjectKind || currentSubjectKey != existingSubjectKey) {
			return CertificationConflict("当前账号已绑定其他认证主体，暂不允许在同一账号下挂载新的认证主体，请更换账号或联系管理员处理")
		}
	}
	return nil
}

// CertificationDisplayOrder prioritizes usable approvals, then unresolved holds.
// Resolved refunds stay in history behind any fresh application.
const CertificationDisplayOrder = `CASE
            WHEN status='approved' AND aliyun_passed=1 AND refund_review=0 THEN 0
            WHEN refund_review=1 AND refund_resolved_by=0 THEN 1
            WHEN refund_review=1 THEN 5
            WHEN status='approved' THEN 2
            WHEN status='pending_review' THEN 3
            WHEN status='pending_payment' THEN 4
            ELSE 5
        END, id DESC`

// GetLatestByUser 获取用户最近一条认证申请（任意状态，用于状态展示）
func (m *CertificationApplicationModel) GetLatestByUser(userID int64) (*CertificationApplication, error) {
	return latestCertification(context.Background(), m.DB, userID)
}

func latestCertification(ctx context.Context, db SQLRowQueryer, userID int64) (*CertificationApplication, error) {
	q := certificationSelect + `
	      WHERE user_id = ?
	      ORDER BY ` + CertificationDisplayOrder + `
	      LIMIT 1`
	return scanCertificationApplicationRow(db.QueryRowContext(ctx, q, userID))
}

func (app *CertificationApplication) AllowsWithdrawal() bool {
	return app != nil && app.Status == CertificationStatusApproved && app.AliyunPassed && !app.RefundReview
}

// EffectiveStatus separates the historical review decision from usable
// credentials. Admin records retain the original decision and audit fields.
func (app *CertificationApplication) EffectiveStatus() string {
	if app == nil {
		return ""
	}
	if app.RefundReview {
		if app.RefundResolved {
			return CertificationRefundResolved
		}
		return CertificationRefundReview
	}
	if app.Status == CertificationStatusApproved && !app.AliyunPassed {
		return CertificationVerificationRequired
	}
	return app.Status
}
