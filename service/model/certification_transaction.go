package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrCertificationNotFound = errors.New("申请不存在")

// Every writer, including a read that repairs can_withdraw, takes the same user
// lock. Reading the owner before locking is only a hint; a merge may have
// changed the owner, so check it again on the locked application.
func (m *CertificationApplicationModel) withAccount(userID, applicationID int64, apply func(context.Context, *sql.Tx, *CertificationApplication) error) error {
	if m == nil || m.DB == nil {
		return errors.New("certification store unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if applicationID > 0 && userID == 0 {
		err = tx.QueryRowContext(ctx, "SELECT user_id FROM certification_applications WHERE id=?", applicationID).Scan(&userID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCertificationNotFound
		}
		if err != nil {
			return err
		}
	}
	if userID <= 0 {
		return errors.New("invalid certification account")
	}
	var lockedID int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM users WHERE id=? FOR UPDATE", userID).Scan(&lockedID); err != nil {
		return fmt.Errorf("lock certification account: %w", err)
	}
	var app *CertificationApplication
	if applicationID > 0 {
		app, err = getCertificationApplication(ctx, tx, applicationID, true)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCertificationNotFound
		}
		if err != nil {
			return err
		}
		if app.UserID != lockedID {
			return CertificationConflict("申请所属账号已变化，请刷新后重试")
		}
	}
	if err := apply(ctx, tx, app); err != nil {
		return err
	}
	return tx.Commit()
}

// CreateWithPaymentOrder also inserts the legacy JSAPI order, without exposing
// an orphaned pending application if the order write fails.
func (m *CertificationApplicationModel) CreateWithPaymentOrder(app *CertificationApplication, orders *UserOrderModel, orderNo, title string, amountFen int64) error {
	if m == nil || orders == nil || orders.DB != m.DB || orderNo == "" || amountFen <= 0 {
		return errors.New("invalid certification payment order")
	}
	return m.createPending(app, func(tx *sql.Tx, id int64) error {
		legacyYuan := int64(0)
		if amountFen%100 == 0 {
			legacyYuan = amountFen / 100
		}
		if err := orders.CreateWithTx(tx, app.UserID, orderNo, "certification", legacyYuan, "pending", title, fmt.Sprintf("certification:%d", id)); err != nil {
			return err
		}
		return certificationChanged(tx.Exec("UPDATE user_orders SET amount_fen=? WHERE order_no=? AND type='certification' AND user_id=?", amountFen, orderNo, app.UserID))
	})
}

func (m *CertificationApplicationModel) createPending(app *CertificationApplication, order func(*sql.Tx, int64) error) error {
	if order == nil || app == nil || app.Status != CertificationStatusPendingPayment || !app.AliyunPassed || (app.Type != CertificationTypeDesigner && app.Type != CertificationTypeEnterprise) {
		return errors.New("invalid certification application")
	}
	var id int64
	err := m.withAccount(app.UserID, 0, func(ctx context.Context, tx *sql.Tx, _ *CertificationApplication) error {
		if err := validateCertificationAccount(ctx, tx, app, 0); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO certification_applications
            (user_id,type,real_name,id_card_no,company_name,credit_code,legal_person,aliyun_passed,aliyun_msg,extra_docs_remark,identity_type,status,created_at,updated_at)
            VALUES (?,?,?,?,?,?,?,?,?,?,?,?,NOW(),NOW())`, app.UserID, app.Type, app.RealName, app.IDCardNo,
			app.CompanyName, app.CreditCode, app.LegalPerson, app.AliyunPassed, app.AliyunMsg, app.ExtraDocsRemark, app.IdentityType, app.Status)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return err
		}
		return order(tx, id)
	})
	if err != nil {
		return err
	}
	app.ID = id
	app.CreatedAt = time.Now()
	app.UpdatedAt = app.CreatedAt
	return nil
}

func certificationChanged(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return CertificationConflict("申请或订单状态已变化，请刷新后重试")
	}
	return nil
}

// UpdateReview includes the eligibility projection and automatic visibility
// in the same commit. A rejection must not hide a manually visible profile or
// revoke a different approved application belonging to the same user.
func (m *CertificationApplicationModel) UpdateReview(id int64, status, adminRemark string, reviewedBy int64) error {
	if status == CertificationStatusRejected && strings.TrimSpace(adminRemark) == "" {
		return CertificationConflict("请填写拒绝原因")
	}
	if reviewedBy <= 0 || id <= 0 || (status != CertificationStatusApproved && status != CertificationStatusRejected) {
		return CertificationConflict("无效的审核信息")
	}
	return m.withAccount(0, id, func(ctx context.Context, tx *sql.Tx, app *CertificationApplication) error {
		if app.RefundReview || app.Status != CertificationStatusPendingReview {
			return CertificationConflict("该申请已审核，无法重复操作")
		}
		if status == CertificationStatusApproved {
			if !app.AliyunPassed {
				return CertificationConflict("实名核验未通过，无法批准")
			}
			if err := validateCertificationAccount(ctx, tx, app, id); err != nil {
				return err
			}
		}
		err := certificationChanged(tx.ExecContext(ctx, `UPDATE certification_applications
            SET status=?,admin_remark=?,reviewed_at=NOW(),reviewed_by=?,updated_at=NOW()
            WHERE id=? AND user_id=? AND status='pending_review' AND refund_review=0`, status, adminRemark, reviewedBy, id, app.UserID))
		if err != nil {
			return err
		}
		if _, err := syncWithdrawalEligibility(ctx, tx, app.UserID); err != nil {
			return err
		}
		if status == CertificationStatusApproved {
			_, err = tx.ExecContext(ctx, `INSERT INTO user_profiles (user_id,designer_visible,device_bind_time)
                VALUES (?,1,NOW()) ON DUPLICATE KEY UPDATE designer_visible=1,updated_at=NOW()`, app.UserID)
		}
		return err
	})
}

func syncWithdrawalEligibility(ctx context.Context, tx *sql.Tx, userID int64) (bool, error) {
	var approved bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM certification_applications WHERE user_id=? AND status='approved' AND aliyun_passed=1 AND refund_review=0)`, userID).Scan(&approved); err != nil {
		return false, err
	}
	return approved, setWithdrawalEligibility(ctx, tx, userID, approved)
}

func setWithdrawalEligibility(ctx context.Context, tx *sql.Tx, userID int64, approved bool) error {
	// Unchanged values legitimately affect zero rows. withAccount has already
	// checked and locked the referenced user.
	_, err := tx.ExecContext(ctx, `UPDATE users SET can_withdraw=?,updated_at=NOW() WHERE id=? AND COALESCE(can_withdraw,0)<>?`, approved, userID, approved)
	return err
}

// LatestAndSync returns the same approval-first snapshot that drives the
// stored flag. Reads never write a result computed before the account lock.
func (m *CertificationApplicationModel) LatestAndSync(userID int64) (*CertificationApplication, error) {
	return m.latestAndSync(userID, nil)
}

// CertificationDesignerExists checks every approval for one account, independently
// of which application is selected for display. The video gate uses this same rule.
const CertificationDesignerExists = `EXISTS (SELECT 1 FROM certification_applications WHERE user_id=? AND type='designer' AND status='approved' AND aliyun_passed=1 AND refund_review=0 AND TRIM(identity_type)='设计师')`

type CertificationAccess struct {
	Refund         CertificationApplication
	CanUseDesigner bool
}

func (m *CertificationApplicationModel) latestAndSync(userID int64, access *CertificationAccess) (*CertificationApplication, error) {
	var app *CertificationApplication
	err := m.withAccount(userID, 0, func(ctx context.Context, tx *sql.Tx, _ *CertificationApplication) error {
		if access != nil {
			refund := &access.Refund
			err := tx.QueryRowContext(ctx, `SELECT IFNULL(a.id,0),IFNULL(a.type,''),IFNULL(a.identity_type,''),`+CertificationDesignerExists+`
				FROM users u LEFT JOIN certification_applications a ON a.user_id=u.id AND a.refund_review=1 AND a.refund_resolved_by=0
				WHERE u.id=? ORDER BY a.updated_at DESC,a.id DESC LIMIT 1`, userID, userID).
				Scan(&refund.ID, &refund.Type, &refund.IdentityType, &access.CanUseDesigner)
			if err != nil {
				return err
			}
		}
		var err error
		app, err = latestCertification(ctx, tx, userID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return setWithdrawalEligibility(ctx, tx, userID, app.AllowsWithdrawal())
	})
	if err != nil {
		return nil, err
	}
	return app, nil
}

func (m *CertificationApplicationModel) SyncUserCanWithdraw(userModel *UserModel, userID int64) (bool, error) {
	if m == nil || userModel == nil || userModel.DB != m.DB {
		return false, errors.New("certification account store unavailable")
	}
	var approved bool
	err := m.withAccount(userID, 0, func(ctx context.Context, tx *sql.Tx, _ *CertificationApplication) error {
		var err error
		approved, err = syncWithdrawalEligibility(ctx, tx, userID)
		return err
	})
	return approved && err == nil, err
}

// StatusAndSync reads refund and active approval under the same account lock.
func (m *CertificationApplicationModel) StatusAndSync(userID int64) (*CertificationApplication, CertificationAccess, error) {
	var access CertificationAccess
	app, err := m.latestAndSync(userID, &access)
	if err != nil {
		return nil, CertificationAccess{}, err
	}
	return app, access, nil
}
