package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	CertificationPaymentReview = "payment_review"
	CertificationPaymentClosed = "payment_closed"
	// Dedicated only to unsigned certification quotes. A legacy NULL OpenID
	// alone is never sufficient proof that a charge could not have started.
	certificationQuoteReserved = 7
)

var ErrCertificationPaymentReview = errors.New("认证订单待人工核对")
var ErrCertificationReceiptRequired = errors.New("认证订单需要重新查验支付凭据")
var ErrCertificationPaymentMismatch = errors.New("认证订单与支付凭据不一致")

func (app *CertificationApplication) MatchesProduct(product string) bool {
	return app != nil && ((app.Type == CertificationTypeDesigner && product == "cert_designer") || (app.Type == CertificationTypeEnterprise && product == "cert_enterprise"))
}

// SettlePayment is called only after provider verification. Lock order is
// user, application, then order. Verify the order again before advancing the
// application, including old JSAPI orders that stored whole yuan, not fen.
func (m *CertificationApplicationModel) SettlePayment(order *UserOrder, applicationID int64, channel string, paidFen int64) error {
	return m.settlePayment(order, applicationID, channel, paidFen, true)
}

// CheckRecordedPayment accepts only a consistent, already settled order.
// It cannot advance an application or mark an order as paid.
func (m *CertificationApplicationModel) CheckRecordedPayment(order *UserOrder, applicationID, paidFen int64) error {
	return m.settlePayment(order, applicationID, "virtualpay", paidFen, false)
}

func (m *CertificationApplicationModel) settlePayment(order *UserOrder, applicationID int64, channel string, paidFen int64, verified bool) error {
	if order == nil || order.UserID <= 0 || applicationID <= 0 || paidFen <= 0 || order.OrderNo == "" || order.Type != "certification" || order.PayChannel != channel {
		return ErrCertificationPaymentMismatch
	}
	review := false
	err := m.withAccount(order.UserID, applicationID, func(ctx context.Context, tx *sql.Tx, app *CertificationApplication) error {
		var current UserOrder
		err := tx.QueryRowContext(ctx, `SELECT id,user_id,type,status,amount,COALESCE(amount_fen,0),COALESCE(pay_channel,'wechatpay'),
                COALESCE(pay_mode,''),COALESCE(product_id,''),COALESCE(description,''),COALESCE(openid,'')
                FROM user_orders WHERE order_no=? FOR UPDATE`, order.OrderNo).Scan(&current.ID, &current.UserID, &current.Type, &current.Status,
			&current.Amount, &current.AmountFen, &current.PayChannel, &current.PayMode, &current.ProductID, &current.Description, &current.OpenID)
		if err != nil {
			return err
		}
		if current.ID != order.ID || current.UserID != app.UserID || current.Type != "certification" || current.PayChannel != channel || current.Description != fmt.Sprintf("certification:%d", app.ID) {
			return ErrCertificationPaymentMismatch
		}
		switch channel {
		case "wechatpay":
			if current.AmountFen != paidFen && !(current.AmountFen == 0 && paidFen%100 == 0 && current.Amount == paidFen/100) {
				return ErrCertificationPaymentMismatch
			}
		case "virtualpay":
			if current.OpenID == "" || current.AmountFen != paidFen || current.PayMode != "short_series_goods" || current.OpenID != order.OpenID || current.ProductID != order.ProductID || !app.MatchesProduct(current.ProductID) {
				return ErrCertificationPaymentMismatch
			}
		default:
			return ErrCertificationPaymentMismatch
		}

		var accountPayer string
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(openid,'') FROM users WHERE id=?", app.UserID).Scan(&accountPayer); err != nil {
			return err
		}
		invalidPayer := order.OpenID == "" || accountPayer != order.OpenID || (current.OpenID != "" && current.OpenID != order.OpenID)
		if !verified && current.Status != "success" {
			return ErrCertificationPaymentReview
		}
		if current.Status == CertificationPaymentReview || current.Status == "delivering" {
			return ErrCertificationPaymentReview
		}
		var settledElsewhere, held bool
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(CASE WHEN status IN ('success','delivering') THEN 1 END)>0, COUNT(CASE WHEN status='payment_review' THEN 1 END)>0
            FROM user_orders WHERE user_id=? AND type='certification' AND description=? AND id<>?`,
			app.UserID, current.Description, current.ID).Scan(&settledElsewhere, &held); err != nil {
			return err
		}
		if current.Status == "success" {
			if settledElsewhere || invalidPayer || app.RefundReview {
				return ErrCertificationPaymentReview
			}
			if app.Status == CertificationStatusPendingPayment {
				// The pre-transaction writer could persist success without
				// advancing the application. Only fresh provider evidence
				// reaches this branch. Never infer a receipt from local status.
				if held || !app.AliyunPassed {
					return ErrCertificationPaymentReview
				}
				if !verified {
					return ErrCertificationReceiptRequired
				}
				if err := validateCertificationAccount(ctx, tx, app, app.ID); err != nil {
					var conflict CertificationConflict
					if errors.As(err, &conflict) {
						return ErrCertificationPaymentReview
					}
					return err
				}
				return moveToReview(ctx, tx, app)
			}
			if app.Status != CertificationStatusPendingReview && app.Status != CertificationStatusApproved && app.Status != CertificationStatusRejected {
				return ErrCertificationPaymentReview
			}
			return nil
		}
		// A local expiry or cancellation can race a payment that the provider has verified.
		if current.Status != "pending" && current.Status != "failed" && current.Status != "cancelled" && current.Status != CertificationPaymentClosed {
			return errors.New("certification order is not payable")
		}
		if settledElsewhere || held || invalidPayer || app.RefundReview || !app.AliyunPassed {
			// Commit the exception, not another successful delivery. Neither
			// order's money nor the original review may be changed here.
			review = true
			return certificationChanged(tx.ExecContext(ctx, `UPDATE user_orders SET status=?
                WHERE id=? AND user_id=? AND status=?`, CertificationPaymentReview, current.ID, app.UserID, current.Status))
		}
		switch app.Status {
		case CertificationStatusPendingPayment:
			if err := advanceCertification(ctx, tx, app, order.OrderNo, paidFen); err != nil {
				return err
			}
		case CertificationStatusPendingReview, CertificationStatusApproved, CertificationStatusRejected:
			// A delayed payment cannot reopen a reviewed application.
		default:
			return errors.New("unknown certification application status")
		}
		return certificationChanged(tx.ExecContext(ctx, `UPDATE user_orders SET status='success',completed_at=NOW()
            WHERE id=? AND user_id=? AND status=?`, current.ID, app.UserID, current.Status))
	})
	if err != nil {
		return err
	}
	if review {
		return ErrCertificationPaymentReview
	}
	return nil
}

func advanceCertification(ctx context.Context, tx *sql.Tx, app *CertificationApplication, number string, paidFen int64) error {
	var conflict CertificationConflict
	if err := validateCertificationAccount(ctx, tx, app, app.ID); err != nil {
		if !errors.As(err, &conflict) {
			return err
		}
		// A verified payment remains paid even if an older application now
		// conflicts. Only a proven conflict can trigger the existing closure.
		const reason = "系统自动关闭：支付成功后复核发现该账号当前认证主体或有效认证状态已发生变化，当前申请不能继续进入管理员审核，请联系管理员处理。"
		if err := certificationChanged(tx.ExecContext(ctx, `UPDATE certification_applications
            SET status='rejected',admin_remark=?,reviewed_at=NOW(),reviewed_by=0,updated_at=NOW()
            WHERE id=? AND user_id=? AND status='pending_payment'`, reason, app.ID, app.UserID)); err != nil {
			return err
		}
		if _, err = syncWithdrawalEligibility(ctx, tx, app.UserID); err != nil {
			return err
		}
		return certificationChanged(tx.ExecContext(ctx, `INSERT INTO support_tickets(user_id,type,source_type,source_id,title,content,priority,status,created_by,source_payload)
            VALUES(?,'certification','payment_conflict',?,'认证已付款但主体冲突，请核对款项',?,'high','open','system:certification',JSON_OBJECT('order_no',?,'application_id',?,'paid_fen',?))`,
			app.UserID, number, fmt.Sprintf("认证申请 %d 收到实付 %d 分，账号已有冲突的认证主体或状态，系统已关闭本申请。请核对原单、现有权益和资金处置，避免重复收费。", app.ID, paidFen), number, app.ID, paidFen))
	}
	return moveToReview(ctx, tx, app)
}

func moveToReview(ctx context.Context, tx *sql.Tx, app *CertificationApplication) error {
	return certificationChanged(tx.ExecContext(ctx, `UPDATE certification_applications SET status='pending_review',updated_at=NOW()
        WHERE id=? AND user_id=? AND status='pending_payment'`, app.ID, app.UserID))
}

// SetJSAPIPrepayStatus may race a verified callback. It may only switch
// between pre-payment states and never reopen success, cancellation or refund.
func (m *CertificationApplicationModel) SetJSAPIPrepayStatus(orderNo string, userID int64, status string) error {
	if status != "pending" && status != "failed" {
		return ErrCertificationPaymentMismatch
	}
	result, err := m.DB.Exec(`UPDATE user_orders SET status=? WHERE order_no=? AND user_id=? AND type='certification'
        AND pay_channel='wechatpay' AND status IN ('pending','failed')`, status, orderNo, userID)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil || changed == 1 {
		return err
	}
	var previous string
	if err := m.DB.QueryRow("SELECT status FROM user_orders WHERE order_no=? AND user_id=? AND type='certification' AND pay_channel='wechatpay'", orderNo, userID).Scan(&previous); err != nil {
		return err
	}
	if previous != status {
		return ErrCertificationPaymentReview
	}
	return nil
}

type certificationReservation struct {
	UserOrder
	attach string
	env    sql.NullInt64
}

const certificationOrderConflict = CertificationConflict("该认证申请已有其他支付订单，请联系客服核对，勿重复付款")

// Only a provider-confirmed closure superseded in the same transaction can
// be ignored. Local expiry, cancellation or a second receipt remain evidence.
func singleCertificationOrder(ctx context.Context, tx *sql.Tx, app *CertificationApplication) (*certificationReservation, error) {
	if app.Status != CertificationStatusPendingPayment || !app.AliyunPassed || app.RefundReview {
		return nil, certificationOrderConflict
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,order_no,status,COALESCE(pay_channel,'wechatpay'),COALESCE(pay_mode,''),COALESCE(product_id,''),COALESCE(openid,''),
        COALESCE(xpay_attach,''),COALESCE(amount_fen,0),xpay_env,amount,COALESCE(settlement_version,0) FROM user_orders
        WHERE user_id=? AND type='certification' AND description=? AND status<>'payment_closed' ORDER BY id LIMIT 2 FOR UPDATE`, app.UserID, fmt.Sprintf("certification:%d", app.ID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var reserved *certificationReservation
	for rows.Next() {
		if reserved != nil {
			return nil, certificationOrderConflict
		}
		reserved = &certificationReservation{}
		if err := rows.Scan(&reserved.ID, &reserved.OrderNo, &reserved.Status, &reserved.PayChannel, &reserved.PayMode, &reserved.ProductID, &reserved.OpenID, &reserved.attach, &reserved.AmountFen, &reserved.env, &reserved.Amount, &reserved.SettlementVersion); err != nil {
			return nil, err
		}
		reserved.UserID = app.UserID
		reserved.Type = "certification"
		if reserved.Status != "pending" && reserved.Status != "failed" {
			return nil, certificationOrderConflict
		}
		switch reserved.PayChannel {
		case "wechatpay":
			if reserved.AmountFen == 0 && reserved.Amount > 0 {
				reserved.AmountFen = reserved.Amount * 100
			}
		case "virtualpay":
			if !app.MatchesProduct(reserved.ProductID) || reserved.PayMode != "short_series_goods" ||
				(reserved.OpenID == "") != (reserved.SettlementVersion == certificationQuoteReserved) ||
				(reserved.SettlementVersion == certificationQuoteReserved && (reserved.env.Valid || reserved.Status != "pending")) {
				return nil, certificationOrderConflict
			}
		default:
			return nil, certificationOrderConflict
		}
		if reserved.AmountFen <= 0 {
			return nil, certificationOrderConflict
		}
	}
	return reserved, rows.Err()
}

// PendingPayment reads the only resumable order. Passing a new quote repairs
// an old, verified application with no order. Replacement additionally needs a
// fresh CLOSED/REVOKED response for the exact order returned by the last read.
func (m *CertificationApplicationModel) PendingPayment(userID, id int64, quote *VirtualPayOrderInput, replace string) (*UserOrder, error) {
	if id <= 0 || userID <= 0 {
		return nil, ErrCertificationPaymentMismatch
	}
	var order *UserOrder
	err := m.withAccount(userID, id, func(ctx context.Context, tx *sql.Tx, app *CertificationApplication) error {
		prior, err := singleCertificationOrder(ctx, tx, app)
		if err != nil {
			return err
		}
		if replace != "" {
			if prior == nil || prior.OrderNo != replace || prior.PayChannel != "virtualpay" || prior.OpenID == "" || quote == nil || prior.ProductID != quote.ProductID || quote.AmountFen != prior.AmountFen {
				return certificationOrderConflict
			}
			if err := certificationChanged(tx.ExecContext(ctx, `UPDATE user_orders SET status='payment_closed' WHERE id=? AND status IN ('pending','failed')`, prior.ID)); err != nil {
				return err
			}
		} else if prior != nil {
			order = &prior.UserOrder
			return nil
		}
		if quote == nil {
			return nil
		}
		if err := validateCertificationAccount(ctx, tx, app, app.ID); err != nil {
			return err
		}
		if err := insertCertificationQuote(tx, app, id, quote); err != nil {
			return err
		}
		created, err := singleCertificationOrder(ctx, tx, app)
		if err != nil {
			return err
		}
		if created == nil {
			return certificationOrderConflict
		}
		order = &created.UserOrder
		return nil
	})
	return order, err
}

func (m *CertificationApplicationModel) CreateWithVirtualPaymentOrder(app *CertificationApplication, quote *VirtualPayOrderInput) error {
	return m.createPending(app, func(tx *sql.Tx, id int64) error { return insertCertificationQuote(tx, app, id, quote) })
}

func insertCertificationQuote(tx *sql.Tx, app *CertificationApplication, id int64, quote *VirtualPayOrderInput) error {
	if quote == nil || quote.UserID != app.UserID || quote.OrderNo == "" || !app.MatchesProduct(quote.ProductID) || quote.AmountFen <= 0 || quote.Type != "certification" || quote.OrderCategory != "certification" || quote.PayMode != "short_series_goods" || quote.OpenID != "" || quote.XPayEnv != nil {
		return ErrCertificationPaymentMismatch
	}
	quote.Description = fmt.Sprintf("certification:%d", id)
	return insertVirtualPayOrder(tx, quote)
}

func (m *CertificationApplicationModel) reserveVirtualOrder(in *VirtualPayOrderInput) error {
	id, err := strconv.ParseInt(strings.TrimPrefix(in.Description, "certification:"), 10, 64)
	if err != nil || id <= 0 || in.Description != fmt.Sprintf("certification:%d", id) || in.UserID <= 0 || in.OrderNo == "" || in.OpenID == "" ||
		in.PayMode != "short_series_goods" || in.AmountFen <= 0 || in.XPayEnv == nil || (*in.XPayEnv != 0 && *in.XPayEnv != 1) {
		return ErrCertificationPaymentMismatch
	}
	var replay *certificationReservation
	err = m.withAccount(in.UserID, id, func(ctx context.Context, tx *sql.Tx, app *CertificationApplication) error {
		if !app.MatchesProduct(in.ProductID) {
			return ErrCertificationPaymentMismatch
		}
		var payer string
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(openid,'') FROM users WHERE id=?", in.UserID).Scan(&payer); err != nil {
			return err
		}
		if payer == "" || payer != in.OpenID {
			return ErrCertificationPaymentMismatch
		}
		prior, err := singleCertificationOrder(ctx, tx, app)
		if err != nil {
			return err
		}
		if err := validateCertificationAccount(ctx, tx, app, id); err != nil {
			return err
		}
		if prior == nil {
			if in.ExpectedOrderNo != "" {
				return certificationOrderConflict
			}
			return insertVirtualPayOrder(tx, in)
		}
		if prior.PayChannel != "virtualpay" || prior.ProductID != in.ProductID || prior.PayMode != in.PayMode || (in.ExpectedOrderNo != "" && (prior.OrderNo != in.ExpectedOrderNo || prior.AmountFen != in.AmountFen)) {
			return certificationOrderConflict
		}
		if prior.OpenID == "" && !prior.env.Valid && prior.Status == "pending" {
			if err := certificationChanged(tx.ExecContext(ctx, `UPDATE user_orders SET openid=?,xpay_env=?,xpay_attach=?,settlement_version=0
             WHERE id=? AND status='pending' AND COALESCE(openid,'')='' AND xpay_env IS NULL AND settlement_version=?`, in.OpenID, *in.XPayEnv, in.XPayAttach, prior.ID, certificationQuoteReserved)); err != nil {
				return err
			}
			prior.attach = in.XPayAttach
		} else if in.ExpectedOrderNo != "" || prior.OpenID != in.OpenID || !prior.env.Valid || prior.env.Int64 != int64(*in.XPayEnv) || prior.Status != "pending" {
			return certificationOrderConflict
		}
		replay = prior
		return nil
	})
	if err == nil && replay != nil {
		in.OrderNo, in.AmountFen, in.XPayAttach = replay.OrderNo, replay.AmountFen, replay.attach
	}
	return err
}

func (m *CertificationApplicationModel) BindJSAPIPayer(userID, id int64, number, payer string, amountFen int64) error {
	if payer == "" || userID <= 0 || id <= 0 {
		return ErrCertificationPaymentMismatch
	}
	return m.withAccount(userID, id, func(ctx context.Context, tx *sql.Tx, app *CertificationApplication) error {
		prior, err := singleCertificationOrder(ctx, tx, app)
		if err != nil {
			return err
		}
		if prior == nil || prior.PayChannel != "wechatpay" || prior.OrderNo != number || prior.AmountFen != amountFen || (prior.OpenID != "" && prior.OpenID != payer) {
			return ErrCertificationPaymentMismatch
		}
		if err := validateCertificationAccount(ctx, tx, app, id); err != nil {
			return err
		}
		var bound string
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(openid,'') FROM users WHERE id=?", userID).Scan(&bound); err != nil {
			return err
		}
		if bound != payer {
			return ErrCertificationPaymentMismatch
		}
		if prior.OpenID != "" {
			return nil
		}
		return certificationChanged(tx.ExecContext(ctx, "UPDATE user_orders SET openid=? WHERE id=? AND COALESCE(openid,'')=''", payer, prior.ID))
	})
}

// Unbound historical orders must remain visible for manual investigation.
// The explicit unsigned-quote marker protects legitimate, not-yet-issued orders.
func (m *UserOrderModel) HoldUnboundCertification(ctx context.Context, number string) error {
	_, err := m.DB.ExecContext(ctx, `UPDATE user_orders SET status='payment_review' WHERE order_no=? AND type='certification' AND pay_channel='virtualpay' AND status IN ('pending','delivering') AND (COALESCE(openid,'')='' OR xpay_env IS NULL OR xpay_env NOT IN (0,1)) AND COALESCE(settlement_version,0)<>?`, number, certificationQuoteReserved)
	return err
}
