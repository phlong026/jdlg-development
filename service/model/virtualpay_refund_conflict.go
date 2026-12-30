package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// This is an audit classification, not a provider event. The signed payload
// retains its original xpay_refund_notify name. Never dispatch this audit row.
const XPayRefundConflictEvent = "xpay_refund_conflict"

func hasRefundConflict(ctx context.Context, db SQLRowQueryer, no string) (bool, error) {
	var pending bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM xpay_message_logs WHERE out_trade_no=? AND event=?
    AND pinned_success=1 AND processed=0)`, no, XPayRefundConflictEvent).Scan(&pending)
	return pending, err
}

func (m *UserOrderModel) HasRefundConflict(ctx context.Context, no string) (bool, error) {
	return hasRefundConflict(ctx, m.DB, no)
}

// The caller holds the same order lock as HoldConflictingRefundForReview.
func rejectConflictingRefund(ctx context.Context, tx *sql.Tx, no string) error {
	pending, err := hasRefundConflict(ctx, tx, no)
	if err != nil {
		return err
	}
	if pending {
		return ErrVirtualPayRefundConflict
	}
	return nil
}

// CanSendReservedRefund is the final local check immediately before the
// outbound call. No database locks are held during network I/O.
func (m *UserOrderModel) CanSendReservedRefund(ctx context.Context, a *VirtualPayRefundAttempt) (bool, error) {
	var ready bool
	err := m.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM virtualpay_refund_attempts a
   JOIN user_orders o ON o.id=a.order_id AND o.user_id=a.user_id AND o.order_no=a.order_no
   WHERE a.id=? AND a.status='reserved' AND o.status='refunding' AND a.refund_id=? AND o.xpay_refund_id=a.refund_id
   AND NOT EXISTS(SELECT 1 FROM xpay_message_logs l WHERE l.out_trade_no=o.order_no AND
      l.event IN ('xpay_refund_notify','xpay_refund_conflict') AND (l.pinned_success=1 OR (l.processed=0 AND COALESCE(l.raw_payload,'')<>''))))`, a.ID, a.RefundID).Scan(&ready)
	return ready, err
}

// HoldConflictingRefundForReview preserves a signed, matching payment's
// success on a different refund id. The current attempt's request, provider
// ids, wallet debit, original notification and membership remain untouched.
func (m *UserOrderModel) HoldConflictingRefundForReview(ctx context.Context, observed *VirtualPayRefundAttempt, payer string, r ReleasedRefundReceipt, sameReceipt func(string) bool) error {
	if observed == nil || payer == "" || r.Raw == "" || r.FeeFen <= 0 || (r.MerchantID == "" && r.ProviderID == "") {
		return ErrVirtualPayRefundConflict
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	o, err := lockVirtualPayRefundOrder(ctx, tx, observed.OrderID)
	if err != nil {
		return err
	}
	if o.Type != "recharge" || o.PayChannel != "virtualpay" || o.PayMode != "short_series_coin" || o.OrderCategory != "recharge" ||
		o.Status != "refunding" || o.RefundID != observed.RefundID || o.OpenID != payer || o.AmountFen < r.FeeFen || o.OrderNo != observed.OrderNo || o.UserID != observed.UserID {
		return ErrVirtualPayRefundConflict
	}
	a, err := getVirtualPayRefundAttemptTx(ctx, tx, o.ID, "", true)
	if err != nil {
		return err
	}
	if a.ID != observed.ID || a.RefundID != observed.RefundID || a.ProviderOrderID != observed.ProviderOrderID ||
		a.ProviderRefundID != observed.ProviderRefundID || string(a.RequestJSON) != string(observed.RequestJSON) ||
		(a.Status != VirtualPayRefundStatusReserved && a.Status != VirtualPayRefundStatusAccepted && a.Status != VirtualPayRefundStatusRetryable && a.Status != VirtualPayRefundStatusConfirmed) {
		return ErrVirtualPayRefundConflict
	}
	if err = verifyRefundDebit(ctx, tx, o, a); err != nil {
		return err
	}
	// At least one supplied id conflicts, or a provider-only success has no
	// known binding to this hold. A matched success belongs to normal settlement.
	if (r.MerchantID == "" || r.MerchantID == a.RefundID) && (r.ProviderID == "" || a.ProviderRefundID == "" || r.ProviderID == a.ProviderRefundID) &&
		(r.MerchantID == a.RefundID || r.ProviderID != "" && r.ProviderID == a.ProviderRefundID) {
		return ErrVirtualPayRefundConflict
	}

	var saved string
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(raw_payload,'') FROM xpay_message_logs
    WHERE out_trade_no=? AND event=? AND pinned_success=1 AND processed=0 FOR UPDATE`, o.OrderNo, XPayRefundConflictEvent).Scan(&saved)
	if err == nil && (saved == "" || saved != r.Raw && (sameReceipt == nil || !sameReceipt(saved))) {
		return ErrVirtualPayRefundConflict
	}
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `INSERT INTO xpay_message_logs(event,out_trade_no,openid,raw_payload,pinned_success,processed)
     VALUES(?,?,?,?,1,0)`, XPayRefundConflictEvent, o.OrderNo, payer, r.Raw)
	}
	if err != nil {
		return err
	}

	// The order lock serializes callback retries. Compare exact case-sensitive
	// identifiers even if another delivery changes its timestamp or formatting.
	var same bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM support_tickets WHERE type='order' AND source_type='external_refund'
  AND source_id=? AND user_id=? AND created_by='system:external_refund' AND source_payload->>'$.review_reason'='refund_during_hold'
  AND BINARY source_payload->>'$.current_refund_id'=? AND BINARY source_payload->>'$.mch_refund_id'=?
  AND BINARY source_payload->>'$.wx_refund_id'=? AND source_payload->>'$.refund_fee_fen'=?)`,
		o.OrderNo, o.UserID, a.RefundID, r.MerchantID, r.ProviderID, r.FeeFen).Scan(&same)
	if err == nil && !same {
		_, err = tx.ExecContext(ctx, `INSERT INTO support_tickets(user_id,type,source_type,source_id,title,content,priority,status,created_by,source_payload)
      VALUES(?,'order','external_refund',?,?,?,'high','open','system:external_refund',
      JSON_OBJECT('order_no',?,'user_id',?,'stones',?,'refund_fee_fen',?,'review_reason','refund_during_hold',
      'current_refund_id',?,'mch_refund_id',?,'wx_refund_id',?))`, o.UserID, o.OrderNo, "退款号冲突，预扣已冻结："+o.OrderNo,
			fmt.Sprintf("本单已预扣 %d 灵石，另收到不同退款号的 %d 分成功回执。请核对退款号、微信退款流水和余额，不得自动结算、释放、重发或重复扣减。", o.Amount, r.FeeFen),
			o.OrderNo, o.UserID, o.Amount, r.FeeFen, a.RefundID, r.MerchantID, r.ProviderID)
	}
	// Only evidence and the ticket are written here. If the queue is offline,
	// keep the original and freeze the hold, but do not ACK until the ticket
	// exists. A transaction-level failure is also returned for redelivery.
	if err != nil {
		return errors.Join(err, tx.Commit())
	}
	return tx.Commit()
}
