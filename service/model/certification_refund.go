package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Adding a flag alone must not accidentally reactivate an old, refunded
// credential. Startup checks existing order evidence without rewriting history.
func (m *CertificationApplicationModel) initRefundReview() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var hasFlag, hasOrders, hasApplications bool
	if err := m.DB.QueryRowContext(ctx, `SELECT
      EXISTS(SELECT 1 FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='certification_applications' AND COLUMN_NAME='refund_review'),
      EXISTS(SELECT 1 FROM information_schema.TABLES WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='user_orders'),
      EXISTS(SELECT 1 FROM information_schema.TABLES WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='certification_applications')`).Scan(&hasFlag, &hasOrders, &hasApplications); err != nil {
		return err
	}
	if hasOrders {
		// An orphan or ambiguous legacy mapping must be investigated before startup.
		query := "SELECT EXISTS(SELECT 1 FROM user_orders o WHERE o.type='certification' AND o.status='refunded'"
		if hasFlag {
			query += ` AND NOT EXISTS(SELECT 1 FROM certification_applications a WHERE a.user_id=o.user_id AND BINARY o.description=BINARY CONCAT('certification:',a.id) AND a.refund_review=1)`
		}
		var unreviewed bool
		if err := m.DB.QueryRowContext(ctx, query+")").Scan(&unreviewed); err != nil {
			return err
		}
		if unreviewed {
			return errors.New("存在未进入复核或归属不明的历史认证退款，请先核对认证退款明细")
		}
	}
	if !hasFlag && hasApplications {
		if _, err := m.DB.ExecContext(ctx, `ALTER TABLE certification_applications ADD COLUMN refund_review TINYINT(1) NOT NULL DEFAULT 0 COMMENT '退款待人工核对，保留原审核决定'`); err != nil && !isMySQLDuplicateColumn(err) {
			return err
		}
	}
	return nil
}

// CompleteRefund runs only for a signed, successful full refund of a
// certification payment. Never reclaim a membership or a different approval.
func (m *CertificationApplicationModel) CompleteRefund(order *UserOrder, appID, amount int64, payer string, env int, merchantID, providerID string) error {
	if order == nil || order.UserID <= 0 || appID <= 0 || amount <= 0 || payer == "" || (env != 0 && env != 1) || (merchantID == "" && providerID == "") {
		return ErrCertificationPaymentMismatch
	}
	return m.recordRefund(order, appID, amount, amount, payer, &env, merchantID, providerID)
}

// CompleteWechatRefund receives a verified JSAPI refund and the payer from the
// original signed transaction query. Notification bodies alone omit the payer.
func (m *CertificationApplicationModel) CompleteWechatRefund(order *UserOrder, appID, total, amount int64, payer, merchantID, providerID string) error {
	if order == nil || order.UserID <= 0 || appID <= 0 || total <= 0 || amount < 0 || amount > total || payer == "" || merchantID == "" || providerID == "" {
		return ErrCertificationPaymentMismatch
	}
	return m.recordRefund(order, appID, total, amount, payer, nil, merchantID, providerID)
}

// CompleteDiscountedRefund requires a signed refund and a separate lookup of
// the original purchase proving the discount, full repayment and zero balance.
func (m *CertificationApplicationModel) CompleteDiscountedRefund(order *UserOrder, appID, expected, amount int64, payer string, env int, merchantID, providerID string) error {
	if order == nil || order.UserID <= 0 || appID <= 0 || amount <= 0 || amount >= expected || payer == "" || (env != 0 && env != 1) || (merchantID == "" && providerID == "") {
		return ErrCertificationPaymentMismatch
	}
	return m.recordRefund(order, appID, expected, amount, payer, &env, merchantID, providerID)
}

func (m *CertificationApplicationModel) recordRefund(order *UserOrder, appID, total, amount int64, payer string, env *int, merchantID, providerID string) error {
	return m.withAccount(order.UserID, appID, func(ctx context.Context, tx *sql.Tx, app *CertificationApplication) error {
		var status, product, openid, number, previousMerchant, previousProvider, channel, mode string
		var expected, yuan int64
		var frozenEnv sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT order_no,status,COALESCE(product_id,''),COALESCE(openid,''),COALESCE(amount_fen,0),xpay_env,COALESCE(xpay_refund_id,''),COALESCE(xpay_refund_wx_id,''),pay_channel,COALESCE(pay_mode,''),amount
      FROM user_orders WHERE id=? AND user_id=? AND BINARY description=BINARY ? AND type='certification' FOR UPDATE`, order.ID, app.UserID, fmt.Sprintf("certification:%d", app.ID)).Scan(&number, &status, &product, &openid, &expected, &frozenEnv, &previousMerchant, &previousProvider, &channel, &mode, &yuan)
		if err != nil {
			return err
		}
		if number != order.OrderNo {
			return ErrCertificationPaymentMismatch
		}
		if env != nil {
			if channel != "virtualpay" || mode != "short_series_goods" || !app.MatchesProduct(product) || payer != openid || expected != total || !frozenEnv.Valid || int64(*env) != frozenEnv.Int64 {
				return ErrCertificationPaymentMismatch
			}
		} else {
			if channel != "wechatpay" || (expected != total && !(expected == 0 && total%100 == 0 && yuan == total/100)) {
				return ErrCertificationPaymentMismatch
			}
			if openid == "" {
				// Historical JSAPI orders predate the frozen payer. Only accept an
				// exact match to the locked owner of the original application.
				if err := tx.QueryRowContext(ctx, "SELECT COALESCE(openid,'') FROM users WHERE id=?", app.UserID).Scan(&openid); err != nil {
					return err
				}
			}
			if payer != openid {
				return ErrCertificationPaymentMismatch
			}
		}
		ticketCount, err := refundTicketCount(ctx, tx, number)
		if err != nil {
			return err
		}
		if status == "refunded" && app.RefundReview && previousMerchant == merchantID && previousProvider == providerID {
			var tickets int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM support_tickets
				WHERE user_id=? AND type='certification' AND source_type='external_refund'
				AND BINARY source_id=BINARY ? AND created_by IN ('system:external_refund','system:historical_refund')
				AND JSON_EXTRACT(source_payload,'$.application_id')=?
				AND COALESCE(JSON_EXTRACT(source_payload,'$.order_fee_fen'),JSON_EXTRACT(source_payload,'$.refund_fee_fen'))=?
				AND JSON_EXTRACT(source_payload,'$.refund_fee_fen')=?
				AND COALESCE(JSON_EXTRACT(source_payload,'$.coupon_fee_fen'),0)=?`,
				app.UserID, number, app.ID, total, amount, total-amount).Scan(&tickets); err != nil {
				return err
			}
			if ticketCount != 1 || tickets != 1 {
				return ErrCertificationPaymentReview
			}
			return nil
		}
		if ticketCount != 0 || previousMerchant != "" || previousProvider != "" || app.RefundReview {
			return ErrCertificationPaymentReview
		}
		// A verified full refund can outrun the payment notification. Leave
		// the original review intact and make the payment terminal now.
		switch status {
		case "success", "pending", "failed", "cancelled", CertificationPaymentClosed:
		default:
			return ErrCertificationPaymentReview
		}
		var ambiguous bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_orders
			WHERE user_id=? AND type='certification' AND description=? AND id<>?
			AND status IN ('success','delivering','payment_review','refunded'))`,
			app.UserID, fmt.Sprintf("certification:%d", app.ID), order.ID).Scan(&ambiguous); err != nil {
			return err
		}
		if ambiguous {
			return ErrCertificationPaymentReview
		}
		if err := certificationChanged(tx.ExecContext(ctx, `UPDATE user_orders SET status='refunded',openid=?,xpay_refund_id=NULLIF(?,''),xpay_refund_wx_id=NULLIF(?,'') WHERE id=? AND status=?`, payer, merchantID, providerID, order.ID, status)); err != nil {
			return err
		}
		if err := certificationChanged(tx.ExecContext(ctx, `UPDATE certification_applications SET refund_review=1,updated_at=NOW() WHERE id=? AND user_id=? AND refund_review=0`, app.ID, app.UserID)); err != nil {
			return err
		}
		if _, err := syncWithdrawalEligibility(ctx, tx, app.UserID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO support_tickets(user_id,type,source_type,source_id,title,content,priority,status,created_by,source_payload)
  VALUES(?,'certification','external_refund',?,'认证费已退款，请复核资格',?,'high','open','system:external_refund',JSON_OBJECT('order_no',?,'application_id',?,'order_fee_fen',?,'refund_fee_fen',?,'coupon_fee_fen',?))`, app.UserID, number, fmt.Sprintf("认证申请 %d 原单 %d 分，已整单退款，现金实退 %d 分。保留原审批记录并冻结该笔资格，其他有效认证照常生效。请核对退款和身份记录，关闭工单不会自动恢复资格。", app.ID, total, amount), number, app.ID, total, amount, total-amount)
		return err
	})
}

// A mismatching system ticket is evidence of an inconsistency, not permission
// to create or close another ticket. All writers already hold the account lock.
func refundTicketCount(ctx context.Context, tx *sql.Tx, number string) (int, error) {
	var count int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM support_tickets
		WHERE source_type='external_refund' AND source_id=? AND type='certification'
		AND created_by IN ('system:external_refund','system:historical_refund')`, number).Scan(&count)
	return count, err
}
