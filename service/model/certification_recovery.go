package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const recoveryConflict = CertificationConflict("认证或收款记录不一致，请联系客服核对")

var ErrReverificationUnavailable = errors.New("实名认证服务暂不可用")
var ErrReverificationMismatch = errors.New("原实名资料核验未通过，请联系客服核对")

// Only an explicit admin decision completes a review. Closing a generic
// support ticket cannot reinstate an approval or authorize a new purchase.
func (m *CertificationApplicationModel) ResolveRefund(id, admin int64, note string) error {
	note = strings.TrimSpace(note)
	if id <= 0 || admin <= 0 || note == "" || utf8.RuneCountInString(note) > 500 {
		return recoveryConflict
	}
	return m.withAccount(0, id, func(ctx context.Context, tx *sql.Tx, a *CertificationApplication) error {
		if !a.RefundReview || a.RefundResolved {
			return CertificationConflict("该申请不在退款复核队列中，请刷新")
		}
		// An ambiguous refund or a payment still in flight must be reconciled first.
		var count int
		var number string
		var fee int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MAX(order_no),''),COALESCE(MAX(IF(amount_fen>0,amount_fen,amount*100)),0)
       FROM user_orders WHERE user_id=? AND type='certification' AND BINARY description=BINARY ? AND status NOT IN ('payment_closed','failed')`,
			a.UserID, fmt.Sprintf("certification:%d", id)).Scan(&count, &number, &fee); err != nil {
			return err
		}
		if count != 1 || fee <= 0 || number == "" {
			return recoveryConflict
		}
		tickets, err := refundTicketCount(ctx, tx, number)
		if err != nil {
			return err
		}
		if tickets != 1 {
			return recoveryConflict
		}
		var orderID int64
		var channel string
		err = tx.QueryRowContext(ctx, `SELECT id,pay_channel FROM user_orders WHERE user_id=? AND type='certification' AND BINARY description=BINARY ?
         AND status='refunded' AND order_no=? AND IF(amount_fen>0,amount_fen,amount*100)=?
         AND (COALESCE(xpay_refund_id,'')<>'' OR COALESCE(xpay_refund_wx_id,'')<>'') FOR UPDATE`,
			a.UserID, fmt.Sprintf("certification:%d", id), number, fee).Scan(&orderID, &channel)
		if errors.Is(err, sql.ErrNoRows) {
			return recoveryConflict
		}
		if err != nil {
			return err
		}
		if err := certificationChanged(tx.ExecContext(ctx, `UPDATE certification_applications SET refund_resolved_by=?,updated_at=NOW()
            WHERE id=? AND user_id=? AND refund_review=1 AND refund_resolved_by=0`, admin, id, a.UserID)); err != nil {
			return err
		}
		if err := certificationChanged(tx.ExecContext(ctx, `UPDATE support_tickets SET status='closed', closed_at=NOW(),
       resolution_note=CONCAT_WS(CHAR(10),NULLIF(resolution_note,''),?),
       source_payload=JSON_SET(source_payload,'$.resolution',JSON_OBJECT('action','keep_frozen','admin_id',?,'order_id',?,'note',?,'at',NOW(6)))
       WHERE user_id=? AND type='certification' AND source_type='external_refund' AND BINARY source_id=BINARY ?
        AND created_by IN ('system:external_refund','system:historical_refund')
        AND JSON_UNQUOTE(JSON_EXTRACT(source_payload,'$.application_id'))=?
        AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(source_payload,'$.order_fee_fen')),JSON_UNQUOTE(JSON_EXTRACT(source_payload,'$.refund_fee_fen')))=?
        AND JSON_TYPE(JSON_EXTRACT(source_payload,'$.refund_fee_fen'))='INTEGER'
        AND (JSON_EXTRACT(source_payload,'$.refund_fee_fen')>0
             OR (?='wechatpay' AND JSON_EXTRACT(source_payload,'$.refund_fee_fen')=0))
        AND COALESCE(JSON_TYPE(JSON_EXTRACT(source_payload,'$.coupon_fee_fen')),'INTEGER')='INTEGER'
        AND COALESCE(JSON_EXTRACT(source_payload,'$.coupon_fee_fen'),0)>=0
        AND JSON_EXTRACT(source_payload,'$.refund_fee_fen')+COALESCE(JSON_EXTRACT(source_payload,'$.coupon_fee_fen'),0)=?
        AND JSON_EXTRACT(source_payload,'$.resolution') IS NULL`, note, admin, orderID, note, a.UserID, number, strconv.FormatInt(id, 10), strconv.FormatInt(fee, 10), channel, fee)); err != nil {
			return err
		}
		_, err = syncWithdrawalEligibility(ctx, tx, a.UserID)
		return err
	})
}

// Reverification is free only for the original owner of a paid, reviewed
// credential. A local pending order or an unsupported historical claim is
// insufficient. Recheck all evidence after the external call.
func reverifyOrder(ctx context.Context, tx *sql.Tx, a *CertificationApplication) (int64, error) {
	if a.EffectiveStatus() != CertificationVerificationRequired || a.ReviewedBy <= 0 || a.ReviewedAt == nil ||
		(a.Type != CertificationTypeDesigner && a.Type != CertificationTypeEnterprise) {
		return 0, recoveryConflict
	}
	var n, order int64
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MAX(CASE WHEN o.status='success' AND BINARY o.openid=BINARY u.openid AND o.openid<>''
   AND u.status='active' AND u.merge_status<>'merged_source' AND u.merged_to_user_id IS NULL
   AND ((o.pay_channel='wechatpay' AND (o.amount_fen>0 OR (COALESCE(o.amount_fen,0)=0 AND o.amount>0))) OR
        (o.pay_channel='virtualpay' AND o.amount_fen>0 AND o.pay_mode='short_series_goods' AND o.xpay_env IN (0,1) AND BINARY o.product_id=BINARY ?))
   THEN o.id END),0) FROM user_orders o JOIN users u ON o.user_id=u.id WHERE u.id=? AND o.type='certification'
   AND BINARY o.description=BINARY ? AND o.status NOT IN ('payment_closed','failed')`, "cert_"+a.Type, a.UserID, fmt.Sprintf("certification:%d", a.ID)).Scan(&n, &order)
	if err != nil {
		return 0, err
	}
	if n != 1 || order <= 0 {
		return 0, recoveryConflict
	}
	if err := validateCertificationAccount(ctx, tx, a, a.ID); err != nil {
		return 0, err
	}
	return order, nil
}

func sameVerificationSubject(a, b *CertificationApplication) bool {
	return a.UserID == b.UserID && a.ID == b.ID && a.Type == b.Type && a.RealName == b.RealName && a.IDCardNo == b.IDCardNo &&
		a.LegalPerson == b.LegalPerson && a.CompanyName == b.CompanyName && a.CreditCode == b.CreditCode && a.IdentityType == b.IdentityType &&
		a.ReviewedBy == b.ReviewedBy && a.ReviewedAt != nil && b.ReviewedAt != nil && a.ReviewedAt.Equal(*b.ReviewedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}

// The existing closed ticket history is the audit trail, not a new actionable
// ticket. Its ID fences concurrent attempts across replicas. The 30s lease
// exceeds the 10s provider timeout. No DB transaction spans a provider call.
func (m *CertificationApplicationModel) Reverify(ctx context.Context, userID, id int64, verify func(context.Context, *CertificationApplication) (bool, string, error)) error {
	if userID <= 0 || id <= 0 || verify == nil {
		return ErrCertificationNotFound
	}
	var attempt, order int64
	var snapshot CertificationApplication
	key := strconv.FormatInt(id, 10)
	err := m.withAccount(userID, id, func(dbctx context.Context, tx *sql.Tx, a *CertificationApplication) error {
		var err error
		order, err = reverifyOrder(dbctx, tx, a)
		if err != nil {
			return err
		}
		var limited bool
		if err := tx.QueryRowContext(dbctx, `SELECT COUNT(*)>=5 OR COUNT(CASE WHEN created_at>=NOW()-INTERVAL 30 SECOND
             AND JSON_UNQUOTE(JSON_EXTRACT(source_payload,'$.outcome'))='checking' THEN 1 END)>0
         FROM support_tickets WHERE user_id=? AND source_type='certification_reverify' AND source_id=? AND created_by='system:certification_reverify'
           AND created_at>=NOW()-INTERVAL 1 MINUTE`, userID, key).Scan(&limited); err != nil {
			return err
		}
		if limited {
			return CertificationConflict("正在核验或尝试过于频繁，请稍后刷新")
		}
		result, err := tx.ExecContext(dbctx, `INSERT INTO support_tickets(user_id,type,source_type,source_id,title,content,status,closed_at,created_by,source_payload)
       VALUES(?,'certification','certification_reverify',?,'本人申请重新核验原认证资料','未发起新收费','closed',NOW(),'system:certification_reverify',
       JSON_OBJECT('consent','reverify_stored_identity_v1','order_id',?,'outcome','checking'))`, userID, key, order)
		if err != nil {
			return err
		}
		snapshot = *a
		attempt, err = result.LastInsertId()
		return err
	})
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	input := snapshot
	passed, _, verifyErr := verify(callCtx, &input)
	unavailable := verifyErr != nil || callCtx.Err() != nil
	cancel()
	var failure error
	err = m.withAccount(userID, id, func(dbctx context.Context, tx *sql.Tx, a *CertificationApplication) error {
		outcome := "passed"
		current, checkErr := reverifyOrder(dbctx, tx, a)
		if checkErr != nil && !errors.Is(checkErr, recoveryConflict) {
			return checkErr
		}
		switch {
		case current != order || !sameVerificationSubject(a, &snapshot):
			outcome, failure = "changed", recoveryConflict
		case unavailable || ctx.Err() != nil:
			outcome, failure = "unavailable", ErrReverificationUnavailable
		case !passed:
			outcome, failure = "mismatch", ErrReverificationMismatch
		}
		if err := certificationChanged(tx.ExecContext(dbctx, `UPDATE support_tickets
        SET source_payload=JSON_SET(source_payload,'$.outcome',?,'$.completed_at',NOW(6)),closed_at=NOW()
        WHERE id=? AND user_id=? AND source_type='certification_reverify' AND source_id=?
         AND created_by='system:certification_reverify' AND JSON_UNQUOTE(JSON_EXTRACT(source_payload,'$.outcome'))='checking'
         AND created_at>=NOW()-INTERVAL 30 SECOND`, outcome, attempt, userID, key)); err != nil {
			return err
		}
		if failure != nil {
			return nil
		}
		if err := certificationChanged(tx.ExecContext(dbctx, `UPDATE certification_applications SET aliyun_passed=1,updated_at=NOW()
       WHERE id=? AND user_id=? AND status='approved' AND aliyun_passed=0 AND refund_review=0`, id, userID)); err != nil {
			return err
		}
		_, err := syncWithdrawalEligibility(dbctx, tx, userID)
		return err
	})
	if err != nil {
		return err
	}
	return failure
}

// LoadResolutionNote reads the audited decision. A subsequent edit of the
// general support note must never replace the original certification decision.
func (m *CertificationApplicationModel) LoadResolutionNote(ctx context.Context, a *CertificationApplication) error {
	if a == nil || !a.RefundReview || !a.RefundResolved {
		return recoveryConflict
	}
	return m.DB.QueryRowContext(ctx, `SELECT JSON_UNQUOTE(JSON_EXTRACT(t.source_payload,'$.resolution.note'))
   FROM support_tickets t JOIN user_orders o ON o.user_id=t.user_id AND o.order_no=t.source_id AND BINARY o.order_no=BINARY t.source_id
    JOIN certification_applications a ON a.user_id=o.user_id AND BINARY o.description=BINARY CONCAT('certification:',a.id)
   WHERE t.user_id=? AND a.id=? AND o.type='certification' AND o.status='refunded'
     AND t.type='certification' AND t.source_type='external_refund' AND t.created_by IN ('system:external_refund','system:historical_refund')
     AND JSON_EXTRACT(t.source_payload,'$.resolution.order_id')=o.id AND JSON_EXTRACT(t.source_payload,'$.resolution.admin_id')=a.refund_resolved_by`, a.UserID, a.ID).Scan(&a.RefundResolutionNote)
}
