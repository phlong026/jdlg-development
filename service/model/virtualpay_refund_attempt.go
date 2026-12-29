package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

const (
	VirtualPayRefundStatusReserved  = "reserved"
	VirtualPayRefundStatusRetryable = "retryable"
	VirtualPayRefundStatusAccepted  = "accepted"
	VirtualPayRefundStatusConfirmed = "confirmed"
	VirtualPayRefundStatusReleased  = "released"
	VirtualPayRefundStatusCompleted = "completed"
)

var (
	ErrVirtualPayRefundUnavailable  = errors.New("virtualpay refund is unavailable for this order")
	ErrVirtualPayRefundStaleAttempt = errors.New("virtualpay refund attempt is stale")
	ErrVirtualPayRefundConflict     = errors.New("virtualpay refund evidence conflicts with persisted state")
)

// VirtualPayRefundAttempt is the durable boundary between the local debit and
// the provider request. RequestJSON is immutable so retries send exactly the
// request that was paired with the debit.
type VirtualPayRefundAttempt struct {
	ID               int64
	OrderID          int64
	OrderNo          string
	UserID           int64
	RefundID         string
	RequestJSON      []byte
	Amount           int64
	PreviousStones   int64
	RemainingStones  int64
	Status           string
	ProviderRefundID string
	ProviderOrderID  string
	FailureReceipt   []byte
	Created          bool
	debitRecordID    int64
}

type virtualPayRefundOrder struct {
	ID                int64
	UserID            int64
	OrderNo           string
	Type              string
	OrderCategory     string
	OpenID            string
	AmountFen         int64
	XPayEnv           *int
	Amount            int64
	Status            string
	PayChannel        string
	PayMode           string
	SettlementVersion int
	RefundID          string
	ProviderRefundID  string
}

func (o *virtualPayRefundOrder) matchesOriginal(q *UserOrder) bool {
	return q != nil && q.ID == o.ID && q.UserID == o.UserID && q.OrderNo == o.OrderNo && q.Type == o.Type && q.OrderCategory == o.OrderCategory &&
		q.PayChannel == o.PayChannel && q.PayMode == o.PayMode && q.Amount == o.Amount && q.AmountFen == o.AmountFen &&
		q.OpenID == o.OpenID && q.SettlementVersion == o.SettlementVersion &&
		(q.XPayEnv == nil && o.XPayEnv == nil || q.XPayEnv != nil && o.XPayEnv != nil && *q.XPayEnv == *o.XPayEnv)
}

type VirtualPayRefundReserveOptions struct {
	PreviousRefundID string
	ExpectedOrder    *UserOrder
	ProviderOrderID  string
}

// InitVirtualPayRefundAttemptTable installs the durable refund hand-off log.
// It is separate from user_orders so released attempts remain auditable while
// a later retry owns the order's current refund identifiers.
func (m *UserOrderModel) InitVirtualPayRefundAttemptTable() error {
	if m == nil || m.DB == nil {
		return errors.New("virtualpay refund database is nil")
	}
	_, err := m.DB.Exec(`
		CREATE TABLE IF NOT EXISTS virtualpay_refund_attempts (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			order_id BIGINT UNSIGNED NOT NULL,
			order_no VARCHAR(64) NOT NULL,
			user_id BIGINT UNSIGNED NOT NULL,
			refund_id VARCHAR(64) NOT NULL,
			request_json MEDIUMBLOB NOT NULL,
			amount BIGINT UNSIGNED NOT NULL,
			previous_stones BIGINT UNSIGNED NOT NULL,
			remaining_stones BIGINT UNSIGNED NOT NULL,
			debit_record_id BIGINT UNSIGNED NOT NULL,
			status VARCHAR(16) NOT NULL,
			provider_refund_id VARCHAR(128) NOT NULL DEFAULT '',
			provider_order_id VARCHAR(128) NOT NULL DEFAULT '',
			failure_receipt MEDIUMBLOB NULL,
			release_reason VARCHAR(255) NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
			UNIQUE KEY uk_virtualpay_refund_id (refund_id),
			KEY idx_virtualpay_refund_order (order_id, id),
			KEY idx_virtualpay_refund_status (status, updated_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='虚拟支付退款本地资金尝试'
	`)
	if err != nil {
		return err
	}
	if _, alterErr := m.DB.Exec(`ALTER TABLE virtualpay_refund_attempts ADD COLUMN provider_order_id VARCHAR(128) NOT NULL DEFAULT '' AFTER provider_refund_id`); alterErr != nil && !isMySQLDuplicateColumn(alterErr) {
		return fmt.Errorf("add virtualpay_refund_attempts.provider_order_id: %w", alterErr)
	}
	if _, alterErr := m.DB.Exec(`ALTER TABLE virtualpay_refund_attempts ADD COLUMN failure_receipt MEDIUMBLOB NULL AFTER release_reason`); alterErr != nil && !isMySQLDuplicateColumn(alterErr) {
		return fmt.Errorf("add virtualpay_refund_attempts.failure_receipt: %w", alterErr)
	}
	return nil
}

func validateVirtualPayRefundInput(refundID string, requestJSON []byte) error {
	if refundID = strings.TrimSpace(refundID); refundID == "" || len(refundID) > 64 {
		return errors.New("virtualpay refund id is invalid")
	}
	if len(requestJSON) == 0 || len(requestJSON) > 1024*1024 || !json.Valid(requestJSON) {
		return errors.New("virtualpay refund request json is invalid")
	}
	return nil
}

func validateVirtualPayRefundRequestEvidence(orderNo, refundID string, requestJSON []byte) error {
	request := struct {
		OrderID       string `json:"order_id"`
		RefundOrderID string `json:"refund_order_id"`
		LeftFee       int64  `json:"left_fee"`
		RefundFee     int64  `json:"refund_fee"`
	}{}
	if err := json.Unmarshal(requestJSON, &request); err != nil {
		return fmt.Errorf("decode virtualpay refund request evidence: %w", err)
	}
	if request.OrderID != orderNo || request.RefundOrderID != refundID {
		return errors.New("virtualpay refund request identifiers do not match locked order")
	}
	if request.LeftFee <= 0 || request.RefundFee <= 0 || request.LeftFee != request.RefundFee {
		return errors.New("virtualpay refund request fees must be equal positive integers")
	}
	return nil
}

// ReserveVirtualPayRefund atomically persists the provider request, debits the
// wallet, writes the ledger and claims the order. Concurrent/repeated calls for
// an in-flight order only return the already persisted attempt.
func (m *UserOrderModel) ReserveVirtualPayRefund(ctx context.Context, orderID int64, refundID string, requestJSON []byte, opts ...VirtualPayRefundReserveOptions) (*VirtualPayRefundAttempt, error) {
	if m == nil || m.DB == nil {
		return nil, errors.New("virtualpay refund database is nil")
	}
	if orderID <= 0 {
		return nil, errors.New("virtualpay refund order id is invalid")
	}
	if len(opts) > 1 {
		return nil, errors.New("virtualpay refund reserve accepts at most one options value")
	}
	refundID = strings.TrimSpace(refundID)
	options := VirtualPayRefundReserveOptions{}
	if len(opts) == 1 {
		options = opts[0]
	}
	previousID := strings.TrimSpace(options.PreviousRefundID)
	providerOrderID := strings.TrimSpace(options.ProviderOrderID)

	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	order, err := lockVirtualPayRefundOrder(ctx, tx, orderID)
	if err != nil {
		return nil, err
	}
	latest, latestErr := getVirtualPayRefundAttemptTx(ctx, tx, orderID, "", true)
	if latestErr != nil && !errors.Is(latestErr, sql.ErrNoRows) {
		return nil, latestErr
	}
	if order.Status == "refunding" {
		if latestErr == nil && (latest.Status == VirtualPayRefundStatusReserved || latest.Status == VirtualPayRefundStatusRetryable || latest.Status == VirtualPayRefundStatusAccepted || latest.Status == VirtualPayRefundStatusConfirmed) && latest.RefundID == order.RefundID {
			if err = tx.Commit(); err != nil {
				return nil, err
			}
			latest.Created = false
			return latest, nil
		}
		return nil, fmt.Errorf("%w: refunding order has no matching debit evidence", ErrVirtualPayRefundConflict)
	}
	if order.Status == "refunded" && latestErr == nil && latest.Status == VirtualPayRefundStatusCompleted && latest.RefundID == order.RefundID {
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		latest.Created = false
		return latest, nil
	}
	if order.Status != "success" {
		return nil, fmt.Errorf("%w: order status %q", ErrVirtualPayRefundUnavailable, order.Status)
	}
	if latestErr == nil && latest.Status == VirtualPayRefundStatusReleased {
		if previousID == "" || previousID != latest.RefundID {
			if err = tx.Commit(); err != nil {
				return nil, err
			}
			latest.Created = false
			return latest, nil
		}
	} else if previousID != "" {
		return nil, ErrVirtualPayRefundStaleAttempt
	}
	if latestErr == nil && (latest.Status == VirtualPayRefundStatusReserved || latest.Status == VirtualPayRefundStatusRetryable || latest.Status == VirtualPayRefundStatusAccepted || latest.Status == VirtualPayRefundStatusConfirmed) {
		return nil, fmt.Errorf("%w: active attempt exists while order is successful", ErrVirtualPayRefundConflict)
	}
	if order.Type != "recharge" || order.OrderCategory != "recharge" || order.PayChannel != "virtualpay" || order.PayMode != "short_series_coin" || order.Amount <= 0 {
		return nil, fmt.Errorf("%w: order is not an ordinary virtual coin recharge", ErrVirtualPayRefundUnavailable)
	}
	if order.SettlementVersion != RechargeSettlementVersionAtomic && order.SettlementVersion != RechargeSettlementVersionLegacyVerified {
		return nil, fmt.Errorf("%w: refund requires proven settlement version, got %d", ErrRechargeSettlementRequiresReview, order.SettlementVersion)
	}
	// The cash quote is read before this transaction. Recheck its exact
	// original order under the same row lock as the debit.
	if q := options.ExpectedOrder; q != nil && !order.matchesOriginal(q) {
		return nil, ErrVirtualPayRefundUnavailable
	}
	if err := validateVirtualPayRefundInput(refundID, requestJSON); err != nil {
		return nil, err
	}
	if err := validateVirtualPayRefundRequestEvidence(order.OrderNo, refundID, requestJSON); err != nil {
		return nil, err
	}
	if providerOrderID == "" {
		return nil, errors.New("virtualpay refund provider payment order id is required")
	}
	if latestErr == nil && latest.Status == VirtualPayRefundStatusReleased {
		if err = resetVerifiedRefundLogForNextAttempt(ctx, tx, order.OrderNo, latest.FailureReceipt); err != nil {
			return nil, err
		}
	}

	var previous int64
	if err = tx.QueryRowContext(ctx, `SELECT stones FROM users WHERE id=? FOR UPDATE`, order.UserID).Scan(&previous); err != nil {
		return nil, err
	}
	if previous < order.Amount {
		return nil, ErrInsufficientStones
	}
	remaining := previous - order.Amount
	result, err := tx.ExecContext(ctx, `UPDATE users SET stones=? WHERE id=? AND stones=?`, remaining, order.UserID, previous)
	if err != nil {
		return nil, err
	}
	if rows, rowsErr := result.RowsAffected(); rowsErr != nil || rows != 1 {
		return nil, fmt.Errorf("reserve virtualpay refund wallet: rows=%d err=%v", rows, rowsErr)
	}
	ledgerResult, err := tx.ExecContext(ctx, `
		INSERT INTO stone_records(user_id,type,amount,scene_desc,remark,template_id,created_at)
		VALUES(?,'refund_deduct',?,'虚拟支付退款预扣',?,NULL,NOW())`, order.UserID, order.Amount, refundID)
	if err != nil {
		return nil, err
	}
	debitRecordID, err := ledgerResult.LastInsertId()
	if err != nil {
		return nil, err
	}
	attemptResult, err := tx.ExecContext(ctx, `
		INSERT INTO virtualpay_refund_attempts(
			order_id,order_no,user_id,refund_id,request_json,amount,previous_stones,remaining_stones,debit_record_id,status,provider_order_id)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		order.ID, order.OrderNo, order.UserID, refundID, requestJSON, order.Amount, previous, remaining, debitRecordID, VirtualPayRefundStatusReserved, providerOrderID)
	if err != nil {
		return nil, err
	}
	attemptID, err := attemptResult.LastInsertId()
	if err != nil {
		return nil, err
	}
	result, err = tx.ExecContext(ctx, `
		UPDATE user_orders SET status='refunding',xpay_refund_id=?,xpay_refund_wx_id=NULL
		WHERE id=? AND status='success'`, refundID, order.ID)
	if err != nil {
		return nil, err
	}
	if rows, rowsErr := result.RowsAffected(); rowsErr != nil || rows != 1 {
		return nil, fmt.Errorf("reserve virtualpay refund order: rows=%d err=%v", rows, rowsErr)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &VirtualPayRefundAttempt{
		ID: attemptID, OrderID: order.ID, OrderNo: order.OrderNo, UserID: order.UserID,
		RefundID: refundID, RequestJSON: append([]byte(nil), requestJSON...), Amount: order.Amount,
		PreviousStones: previous, RemainingStones: remaining, Status: VirtualPayRefundStatusReserved,
		ProviderOrderID: providerOrderID, Created: true, debitRecordID: debitRecordID,
	}, nil
}

// GetVirtualPayRefundAttempt returns the newest attempt, including a released
// one when no attempt is currently active. Recovery code can therefore resend
// only the exact persisted request.
func (m *UserOrderModel) GetVirtualPayRefundAttempt(ctx context.Context, orderID int64) (*VirtualPayRefundAttempt, error) {
	if m == nil || m.DB == nil {
		return nil, errors.New("virtualpay refund database is nil")
	}
	return scanVirtualPayRefundAttempt(m.DB.QueryRowContext(ctx, virtualPayRefundAttemptSelect+` WHERE order_id=? ORDER BY id DESC LIMIT 1`, orderID))
}

// GetVirtualPayRefundAttemptByID binds an HTTP response to the exact request
// that produced it. Callers handling delayed responses must not substitute the
// newest attempt for the refund ID captured before the provider call.
func (m *UserOrderModel) GetVirtualPayRefundAttemptByID(ctx context.Context, orderID int64, refundID string) (*VirtualPayRefundAttempt, error) {
	if m == nil || m.DB == nil {
		return nil, errors.New("virtualpay refund database is nil")
	}
	refundID = strings.TrimSpace(refundID)
	if orderID <= 0 || refundID == "" {
		return nil, errors.New("virtualpay refund order and refund id are required")
	}
	return scanVirtualPayRefundAttempt(m.DB.QueryRowContext(ctx, virtualPayRefundAttemptSelect+` WHERE order_id=? AND refund_id=? LIMIT 1`, orderID, refundID))
}

// SetVirtualPayRefundRetryable is called only after the provider explicitly
// returns its retryable code. Network errors must leave the attempt reserved.
func (m *UserOrderModel) SetVirtualPayRefundRetryable(ctx context.Context, orderID int64, refundID string) error {
	return m.transitionVirtualPayRefundRetry(ctx, orderID, refundID, VirtualPayRefundStatusReserved, VirtualPayRefundStatusRetryable, nil)
}

// ClaimVirtualPayRefundRetry grants one recovery worker permission to resend
// the immutable RequestJSON. Ordinary duplicate HTTP requests never call it.
func (m *UserOrderModel) ClaimVirtualPayRefundRetry(ctx context.Context, original *UserOrder, refundID string) (bool, error) {
	if original == nil {
		return false, ErrVirtualPayRefundUnavailable
	}
	err := m.transitionVirtualPayRefundRetry(ctx, original.ID, refundID, VirtualPayRefundStatusRetryable, VirtualPayRefundStatusReserved, original)
	if errors.Is(err, ErrVirtualPayRefundConflict) || errors.Is(err, ErrVirtualPayRefundStaleAttempt) {
		return false, nil
	}
	return err == nil, err
}

func (m *UserOrderModel) transitionVirtualPayRefundRetry(ctx context.Context, orderID int64, refundID, from, to string, original *UserOrder) error {
	refundID = strings.TrimSpace(refundID)
	if refundID == "" {
		return errors.New("virtualpay refund id is empty")
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	order, err := lockVirtualPayRefundOrder(ctx, tx, orderID)
	if err != nil {
		return err
	}
	if order.Status != "refunding" || order.RefundID != refundID {
		return ErrVirtualPayRefundStaleAttempt
	}
	if from == VirtualPayRefundStatusRetryable && (!order.matchesOriginal(original) ||
		order.SettlementVersion != RechargeSettlementVersionAtomic && order.SettlementVersion != RechargeSettlementVersionLegacyVerified) {
		return ErrVirtualPayRefundUnavailable
	}
	if from == VirtualPayRefundStatusRetryable {
		attempt, err := getVirtualPayRefundAttemptTx(ctx, tx, orderID, refundID, true)
		if err != nil {
			return err
		}
		if err := verifyRefundDebit(ctx, tx, order, attempt); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE virtualpay_refund_attempts SET status=?
		WHERE order_id=? AND refund_id=? AND status=?`, to, orderID, refundID, from)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrVirtualPayRefundConflict
	}
	return tx.Commit()
}

// PinVirtualPayRefundSuccess durably records that a verified callback matched
// this exact attempt before entitlement settlement begins. Confirmed attempts
// cannot be retried or released by later weaker evidence.
func (m *UserOrderModel) PinVirtualPayRefundSuccess(ctx context.Context, orderID int64, refundID, providerID, openID, raw string) error {
	refundID = strings.TrimSpace(refundID)
	providerID = strings.TrimSpace(providerID)
	if refundID == "" || strings.TrimSpace(raw) == "" {
		return errors.New("virtualpay confirmed refund id and raw receipt are required")
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	order, err := lockVirtualPayRefundOrder(ctx, tx, orderID)
	if err != nil {
		return err
	}
	if order.Status != "refunding" || order.RefundID != refundID {
		return ErrVirtualPayRefundStaleAttempt
	}
	if providerID != "" && order.ProviderRefundID != "" && order.ProviderRefundID != providerID {
		return ErrVirtualPayRefundConflict
	}
	attempt, err := getVirtualPayRefundAttemptTx(ctx, tx, orderID, refundID, true)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVirtualPayRefundConflict
		}
		return err
	}
	if providerID != "" && attempt.ProviderRefundID != "" && attempt.ProviderRefundID != providerID {
		return ErrVirtualPayRefundConflict
	}
	if attempt.Status != VirtualPayRefundStatusReserved && attempt.Status != VirtualPayRefundStatusRetryable && attempt.Status != VirtualPayRefundStatusAccepted && attempt.Status != VirtualPayRefundStatusConfirmed {
		return ErrVirtualPayRefundConflict
	}
	if err = pinVerifiedRefundReceipt(tx, order.OrderNo, openID, raw); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE virtualpay_refund_attempts
		SET status=?,provider_refund_id=CASE WHEN provider_refund_id='' AND ?<>'' THEN ? ELSE provider_refund_id END
		WHERE id=? AND status IN (?,?,?,?)`, VirtualPayRefundStatusConfirmed, providerID, providerID, attempt.ID,
		VirtualPayRefundStatusReserved, VirtualPayRefundStatusRetryable, VirtualPayRefundStatusAccepted, VirtualPayRefundStatusConfirmed); err != nil {
		return err
	}
	if providerID != "" {
		_, updateErr := tx.ExecContext(ctx, `UPDATE user_orders SET xpay_refund_wx_id=?
			WHERE id=? AND status='refunding' AND xpay_refund_id=?
			  AND (COALESCE(xpay_refund_wx_id,'')='' OR xpay_refund_wx_id=?)`, providerID, orderID, refundID, providerID)
		if updateErr != nil {
			return updateErr
		}
	}
	return tx.Commit()
}

// MarkVirtualPayRefundAccepted records provider acceptance only for the refund
// attempt that still owns the order. Conflicting or late provider receipts are
// never allowed to replace newer evidence.
func (m *UserOrderModel) MarkVirtualPayRefundAccepted(ctx context.Context, orderID int64, refundID, providerRefundID, providerOrderID string) error {
	refundID = strings.TrimSpace(refundID)
	providerRefundID = strings.TrimSpace(providerRefundID)
	providerOrderID = strings.TrimSpace(providerOrderID)
	if refundID == "" || providerRefundID == "" || providerOrderID == "" {
		return errors.New("virtualpay refund acceptance identifiers are required")
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	order, err := lockVirtualPayRefundOrder(ctx, tx, orderID)
	if err != nil {
		return err
	}
	if (order.Status != "refunding" && order.Status != "refunded") || order.RefundID != refundID {
		return ErrVirtualPayRefundStaleAttempt
	}
	if order.ProviderRefundID != "" && order.ProviderRefundID != providerRefundID {
		return ErrVirtualPayRefundConflict
	}
	attempt, err := getVirtualPayRefundAttemptTx(ctx, tx, orderID, refundID, true)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVirtualPayRefundConflict
		}
		return err
	}
	if attempt.Status == VirtualPayRefundStatusReleased {
		return ErrVirtualPayRefundStaleAttempt
	}
	if attempt.Status == VirtualPayRefundStatusCompleted || attempt.Status == VirtualPayRefundStatusConfirmed {
		if (attempt.ProviderRefundID != "" && attempt.ProviderRefundID != providerRefundID) || (attempt.ProviderOrderID != "" && attempt.ProviderOrderID != providerOrderID) {
			return ErrVirtualPayRefundConflict
		}
		if _, err = tx.ExecContext(ctx, `UPDATE virtualpay_refund_attempts
			SET provider_refund_id=CASE WHEN provider_refund_id='' THEN ? ELSE provider_refund_id END,
			    provider_order_id=CASE WHEN provider_order_id='' THEN ? ELSE provider_order_id END
			WHERE id=?`, providerRefundID, providerOrderID, attempt.ID); err != nil {
			return err
		}
		expectedOrderStatus := "refunded"
		if attempt.Status == VirtualPayRefundStatusConfirmed {
			expectedOrderStatus = "refunding"
		}
		if _, err = tx.ExecContext(ctx, `UPDATE user_orders SET xpay_refund_wx_id=?
			WHERE id=? AND status=? AND xpay_refund_id=?
			  AND (COALESCE(xpay_refund_wx_id,'')='' OR xpay_refund_wx_id=?)`, providerRefundID, orderID, expectedOrderStatus, refundID, providerRefundID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if attempt.Status == VirtualPayRefundStatusAccepted && (attempt.ProviderRefundID != providerRefundID || attempt.ProviderOrderID != providerOrderID) {
		return ErrVirtualPayRefundConflict
	}
	if attempt.Status == VirtualPayRefundStatusAccepted {
		return tx.Commit()
	}
	if attempt.Status != VirtualPayRefundStatusReserved && attempt.Status != VirtualPayRefundStatusRetryable && attempt.Status != VirtualPayRefundStatusAccepted && attempt.Status != VirtualPayRefundStatusConfirmed {
		return ErrVirtualPayRefundConflict
	}
	if _, err = tx.ExecContext(ctx, `UPDATE virtualpay_refund_attempts SET status=?,provider_refund_id=?,provider_order_id=? WHERE id=?`, VirtualPayRefundStatusAccepted, providerRefundID, providerOrderID, attempt.ID); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE user_orders SET xpay_refund_wx_id=?
		WHERE id=? AND status IN ('refunding','refunded') AND xpay_refund_id=?
		  AND (xpay_refund_wx_id IS NULL OR xpay_refund_wx_id='' OR xpay_refund_wx_id=?)`, providerRefundID, orderID, refundID, providerRefundID)
	if err != nil {
		return err
	}
	if _, rowsErr := result.RowsAffected(); rowsErr != nil {
		return rowsErr
	}
	return tx.Commit()
}

// The attempt, order and original debit must still describe the same
// transaction. MySQL's default case-insensitive collation is not sufficient
// for matching the merchant refund number.
func verifyRefundDebit(ctx context.Context, tx *sql.Tx, order *virtualPayRefundOrder, attempt *VirtualPayRefundAttempt) error {
	if order.ID != attempt.OrderID || order.OrderNo != attempt.OrderNo || order.UserID != attempt.UserID ||
		order.Amount != attempt.Amount || order.RefundID != attempt.RefundID || order.Type != "recharge" ||
		order.PayChannel != "virtualpay" || order.PayMode != "short_series_coin" || order.OrderCategory != "recharge" ||
		(order.SettlementVersion != RechargeSettlementVersionAtomic && order.SettlementVersion != RechargeSettlementVersionLegacyVerified) {
		return fmt.Errorf("%w: refund order no longer matches debit", ErrVirtualPayRefundConflict)
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM stone_records WHERE id=? AND user_id=? AND type='refund_deduct'
 AND amount=? AND BINARY remark=? FOR UPDATE`, attempt.debitRecordID, attempt.UserID, attempt.Amount, attempt.RefundID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: refund debit ledger is missing", ErrVirtualPayRefundConflict)
	}
	return err
}

// ReleaseVirtualPayRefund compensates a reserved debit after the caller has
// definite evidence that the matching provider attempt was not accepted. The
// debit ledger ID is verified before any credit is made.
func (m *UserOrderModel) ReleaseVirtualPayRefund(ctx context.Context, orderID int64, refundID, reason string) error {
	return m.releaseVirtualPayRefund(ctx, orderID, refundID, "", reason, false)
}

// FailVirtualPayRefund releases the debit after a verified final failure
// notification. Unlike a synchronous rejection, it may close an accepted or
// retryable attempt, but only when its provider refund ID is the latest bound
// identity for this order.
func (m *UserOrderModel) FailVirtualPayRefund(ctx context.Context, orderID int64, refundID, providerID, reason string, raw ...string) error {
	if len(raw) > 1 {
		return errors.New("virtualpay failed refund accepts at most one raw receipt")
	}
	providerID = strings.TrimSpace(providerID)
	failureRaw := ""
	if len(raw) == 1 {
		failureRaw = raw[0]
	}
	return m.releaseVirtualPayRefund(ctx, orderID, refundID, providerID, reason, true, failureRaw)
}

func (m *UserOrderModel) releaseVirtualPayRefund(ctx context.Context, orderID int64, refundID, providerID, reason string, finalFailure bool, failureRaw ...string) error {
	refundID = strings.TrimSpace(refundID)
	reason = strings.TrimSpace(reason)
	if refundID == "" || reason == "" {
		return errors.New("virtualpay refund release id and reason are required")
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	order, err := lockVirtualPayRefundOrder(ctx, tx, orderID)
	if err != nil {
		return err
	}
	attempt, err := getVirtualPayRefundAttemptTx(ctx, tx, orderID, refundID, true)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVirtualPayRefundStaleAttempt
		}
		return err
	}
	if attempt.Status == VirtualPayRefundStatusReleased {
		if order.Status == "success" && order.RefundID == "" {
			return tx.Commit()
		}
		return ErrVirtualPayRefundStaleAttempt
	}
	if order.Status != "refunding" || order.RefundID != refundID {
		return ErrVirtualPayRefundStaleAttempt
	}
	if providerID != "" && order.ProviderRefundID != "" && order.ProviderRefundID != providerID {
		return ErrVirtualPayRefundStaleAttempt
	}
	if finalFailure {
		if attempt.Status != VirtualPayRefundStatusReserved && attempt.Status != VirtualPayRefundStatusRetryable && attempt.Status != VirtualPayRefundStatusAccepted {
			return ErrVirtualPayRefundConflict
		}
		if providerID != "" && attempt.ProviderRefundID != "" && attempt.ProviderRefundID != providerID {
			return ErrVirtualPayRefundStaleAttempt
		}
	} else if attempt.Status != VirtualPayRefundStatusReserved {
		return ErrVirtualPayRefundConflict
	}
	if err := verifyRefundDebit(ctx, tx, order, attempt); err != nil {
		return err
	}
	var current int64
	if err = tx.QueryRowContext(ctx, `SELECT stones FROM users WHERE id=? FOR UPDATE`, attempt.UserID).Scan(&current); err != nil {
		return err
	}
	if attempt.Amount > math.MaxInt64-current {
		return errors.New("virtualpay refund release balance overflow")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE users SET stones=stones+? WHERE id=?`, attempt.Amount, attempt.UserID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO stone_records(user_id,type,amount,scene_desc,remark,template_id,created_at)
		VALUES(?,'refund_restore',?,'虚拟支付退款释放',?,NULL,NOW())`, attempt.UserID, attempt.Amount, refundID); err != nil {
		return err
	}
	allowedStatuses := []string{VirtualPayRefundStatusReserved}
	if finalFailure {
		allowedStatuses = []string{VirtualPayRefundStatusReserved, VirtualPayRefundStatusRetryable, VirtualPayRefundStatusAccepted}
	}
	rawReceipt := ""
	if len(failureRaw) > 0 {
		rawReceipt = failureRaw[0]
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE virtualpay_refund_attempts SET status=?,release_reason=?,
		       provider_refund_id=CASE WHEN provider_refund_id='' THEN ? ELSE provider_refund_id END,
		       failure_receipt=CASE WHEN ?<>'' AND failure_receipt IS NULL THEN ? ELSE failure_receipt END
		WHERE id=? AND status IN (?,?,?)`, VirtualPayRefundStatusReleased, reason, providerID,
		rawReceipt, rawReceipt, attempt.ID, allowedStatuses[0], statusAt(allowedStatuses, 1), statusAt(allowedStatuses, 2))
	if err != nil {
		return err
	}
	if rows, rowsErr := result.RowsAffected(); rowsErr != nil || rows != 1 {
		return ErrVirtualPayRefundConflict
	}
	if finalFailure && rawReceipt != "" {
		if err = archiveVerifiedRefundFailure(tx, order.OrderNo, rawReceipt); err != nil {
			return err
		}
	}
	result, err = tx.ExecContext(ctx, `
		UPDATE user_orders SET status='success',xpay_refund_id=NULL,xpay_refund_wx_id=NULL
		WHERE id=? AND status='refunding' AND xpay_refund_id=?`, orderID, refundID)
	if err != nil {
		return err
	}
	if rows, rowsErr := result.RowsAffected(); rowsErr != nil || rows != 1 {
		return ErrVirtualPayRefundStaleAttempt
	}
	return tx.Commit()
}

func statusAt(statuses []string, index int) string {
	if index >= len(statuses) {
		return ""
	}
	return statuses[index]
}

// CompleteVirtualPayRefund publishes the terminal order and membership state
// in one transaction. A callback that arrives before the synchronous response
// may complete a reserved/retryable attempt; a released attempt can never be
// revived.
func (m *UserOrderModel) CompleteVirtualPayRefund(ctx context.Context, orderID int64, refundID, providerID string) error {
	refundID = strings.TrimSpace(refundID)
	providerID = strings.TrimSpace(providerID)
	if refundID == "" {
		return errors.New("virtualpay completed refund id is required")
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	order, err := lockVirtualPayRefundOrder(ctx, tx, orderID)
	if err != nil {
		return err
	}
	if order.RefundID != refundID || (order.Status != "refunding" && order.Status != "refunded") {
		return ErrVirtualPayRefundStaleAttempt
	}
	if providerID != "" && order.ProviderRefundID != "" && order.ProviderRefundID != providerID {
		return ErrVirtualPayRefundConflict
	}
	attempt, err := getVirtualPayRefundAttemptTx(ctx, tx, orderID, refundID, true)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVirtualPayRefundConflict
		}
		return err
	}
	if attempt.Status == VirtualPayRefundStatusReleased {
		return ErrVirtualPayRefundStaleAttempt
	}
	if providerID != "" && attempt.ProviderRefundID != "" && attempt.ProviderRefundID != providerID {
		return ErrVirtualPayRefundConflict
	}
	if attempt.Status == VirtualPayRefundStatusCompleted {
		if order.Status != "refunded" {
			return ErrVirtualPayRefundConflict
		}
		return tx.Commit()
	}
	if attempt.Status != VirtualPayRefundStatusReserved && attempt.Status != VirtualPayRefundStatusRetryable && attempt.Status != VirtualPayRefundStatusAccepted && attempt.Status != VirtualPayRefundStatusConfirmed {
		return ErrVirtualPayRefundConflict
	}
	if err := verifyRefundDebit(ctx, tx, order, attempt); err != nil {
		return err
	}
	if err = reclaimVirtualPayRefundMembership(ctx, tx, order.UserID, order.OrderNo); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE virtualpay_refund_attempts SET status=?,provider_refund_id=CASE WHEN provider_refund_id='' AND ?<>'' THEN ? ELSE provider_refund_id END
		WHERE id=? AND status IN (?,?,?,?)`, VirtualPayRefundStatusCompleted, providerID, providerID, attempt.ID,
		VirtualPayRefundStatusReserved, VirtualPayRefundStatusRetryable, VirtualPayRefundStatusAccepted, VirtualPayRefundStatusConfirmed)
	if err != nil {
		return err
	}
	if rows, rowsErr := result.RowsAffected(); rowsErr != nil || rows != 1 {
		return ErrVirtualPayRefundConflict
	}
	result, err = tx.ExecContext(ctx, `
		UPDATE user_orders SET status='refunded',xpay_refund_wx_id=CASE WHEN COALESCE(xpay_refund_wx_id,'')='' AND ?<>'' THEN ? ELSE xpay_refund_wx_id END
		WHERE id=? AND status IN ('refunding','refunded') AND xpay_refund_id=?
		  AND (?='' OR COALESCE(xpay_refund_wx_id,'')='' OR xpay_refund_wx_id=?)`, providerID, providerID, orderID, refundID, providerID, providerID)
	if err != nil {
		return err
	}
	if rows, rowsErr := result.RowsAffected(); rowsErr != nil {
		return rowsErr
	} else if rows == 0 && order.Status != "refunded" {
		return ErrVirtualPayRefundConflict
	}
	return tx.Commit()
}

// CompleteLegacyVirtualPayRefund is only for verified whole-order
// reimbursements with no local debit attempt. A merchant refund already in
// progress must match its persisted identity. A refund initiated outside the
// system additionally requires review of the unrecovered wallet credit.
func (m *UserOrderModel) CompleteLegacyVirtualPayRefund(ctx context.Context, expected *UserOrder, merchantID, providerID string) error {
	if expected == nil || expected.Type != "recharge" || expected.AmountFen <= 0 || expected.PayChannel != "virtualpay" || (merchantID == "" && providerID == "") {
		return ErrVirtualPayRefundConflict
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	order, err := lockVirtualPayRefundOrder(ctx, tx, expected.ID)
	if err != nil {
		return err
	}
	if !order.matchesOriginal(expected) || order.SettlementVersion == RechargeSettlementVersionManualReview {
		return ErrVirtualPayRefundConflict
	}
	if _, err := getVirtualPayRefundAttemptTx(ctx, tx, order.ID, "", true); err == nil {
		return ErrVirtualPayRefundConflict
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	external := order.Status == "success"
	switch order.Status {
	case "success":
		if expected.Status != "success" || order.OpenID == "" || order.RefundID != "" || order.ProviderRefundID != "" {
			return ErrVirtualPayRefundConflict
		}
	case "refunding", "refunded":
		identity := VirtualPayRefundIdentity{MchRefundID: order.RefundID, WxRefundID: order.ProviderRefundID}
		if !identity.MatchesRefundIDs(merchantID, providerID) {
			return ErrVirtualPayRefundConflict
		}
		if order.Status == "refunded" {
			return tx.Commit()
		}
		if expected.Status != "refunding" {
			return ErrVirtualPayRefundConflict
		}
	default:
		return ErrVirtualPayRefundConflict
	}
	if err := reclaimVirtualPayRefundMembership(ctx, tx, order.UserID, order.OrderNo); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE user_orders SET status='refunded',
   xpay_refund_id=COALESCE(NULLIF(xpay_refund_id,''),NULLIF(?,'')),
   xpay_refund_wx_id=COALESCE(NULLIF(xpay_refund_wx_id,''),NULLIF(?,'')) WHERE id=? AND status=?`,
		merchantID, providerID, order.ID, order.Status)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrVirtualPayRefundConflict
	}
	if external && order.Amount > 0 {
		if err := recordExternalRefundReview(ctx, tx, order); err != nil {
			return fmt.Errorf("record external refund review: %w", err)
		}
	}
	return tx.Commit()
}

// ReleasedRefundReceipt identifies a signed success received after a hold was
// returned. It may authorize a review, never another debit or a refund closure.
type ReleasedRefundReceipt struct {
	MerchantID, ProviderID string
	FeeFen                 int64
	Raw                    string
}

// HoldReleasedRefundForReview keeps the original failure on the attempt and
// records the new evidence and the operator handoff under the same order lock
// as a fresh refund. A concurrent new attempt must never consume this evidence.
func (m *UserOrderModel) HoldReleasedRefundForReview(ctx context.Context, expected *UserOrder, previous *VirtualPayRefundAttempt, receipt ReleasedRefundReceipt) error {
	if expected == nil || previous == nil || expected.Status != "success" || expected.OpenID == "" ||
		receipt.Raw == "" || receipt.FeeFen <= 0 || receipt.FeeFen > expected.AmountFen ||
		(receipt.MerchantID == "" && receipt.ProviderID == "") {
		return ErrVirtualPayRefundConflict
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	order, err := lockVirtualPayRefundOrder(ctx, tx, expected.ID)
	if err != nil {
		return err
	}
	if !order.matchesOriginal(expected) || order.Status != "success" || order.RefundID != "" || order.ProviderRefundID != "" ||
		order.Type != "recharge" || order.OrderCategory != "recharge" || order.PayChannel != "virtualpay" || order.PayMode != "short_series_coin" {
		return ErrVirtualPayRefundConflict
	}
	latest, err := getVirtualPayRefundAttemptTx(ctx, tx, order.ID, "", true)
	if err != nil {
		return err
	}
	if latest.ID != previous.ID || latest.RefundID != previous.RefundID || latest.Status != VirtualPayRefundStatusReleased ||
		latest.UserID != order.UserID || latest.Amount != order.Amount || latest.OrderNo != order.OrderNo ||
		latest.ProviderOrderID != previous.ProviderOrderID || string(latest.RequestJSON) != string(previous.RequestJSON) {
		return ErrVirtualPayRefundConflict
	}

	var raw string
	var processed, pinned bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(raw_payload,''),processed,pinned_success FROM xpay_message_logs
        WHERE event='xpay_refund_notify' AND out_trade_no=? FOR UPDATE`, order.OrderNo).Scan(&raw, &processed, &pinned)
	if err != nil {
		return err
	}
	if pinned {
		// A retry can carry a different delivery timestamp. Match immutable
		// refund identifiers, leave the first signed payload and ticket intact.
		var same bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM support_tickets
            WHERE source_type='external_refund' AND source_id=? AND user_id=? AND type='order'
              AND created_by='system:external_refund' AND source_payload->>'$.review_reason'='refund_after_release'
              AND BINARY source_payload->>'$.previous_refund_id'=? AND BINARY source_payload->>'$.mch_refund_id'=?
              AND BINARY source_payload->>'$.wx_refund_id'=? AND source_payload->>'$.refund_fee_fen'=?)`,
			order.OrderNo, order.UserID, latest.RefundID, receipt.MerchantID, receipt.ProviderID, receipt.FeeFen).Scan(&same); err != nil {
			return err
		}
		if !same || processed || raw == "" {
			return ErrVirtualPayRefundConflict
		}
		return tx.Commit()
	}
	// SaveVerifiedRefundReceipt preserves a processed log. Only replace it
	// when that exact failure is already archived on the released attempt.
	if (processed && (raw == "" || raw != string(latest.FailureReceipt))) || (!processed && raw != receipt.Raw) {
		return ErrVirtualPayRefundConflict
	}
	if _, err = tx.ExecContext(ctx, `UPDATE xpay_message_logs SET raw_payload=?,openid=?,processed=0,pinned_success=1
        WHERE event='xpay_refund_notify' AND out_trade_no=?`, receipt.Raw, order.OpenID, order.OrderNo); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO support_tickets(user_id,type,source_type,source_id,title,content,priority,status,created_by,source_payload)
        VALUES(?,'order','external_refund',?,?,?,'high','open','system:external_refund',
        JSON_OBJECT('order_no',?,'user_id',?,'stones',?,'refund_fee_fen',?,'review_reason','refund_after_release',
                    'previous_refund_id',?,'mch_refund_id',?,'wx_refund_id',?))`,
		order.UserID, order.OrderNo, "退款释放后收到成功回执："+order.OrderNo,
		fmt.Sprintf("原申请已释放 %d 灵石，随后收到 %d 分成功回执。请核对原申请、微信退款流水、余额与会员权益。暂停再次退款，未自动扣回或结案。", order.Amount, receipt.FeeFen),
		order.OrderNo, order.UserID, order.Amount, receipt.FeeFen, latest.RefundID, receipt.MerchantID, receipt.ProviderID); err != nil {
		return err
	}
	return tx.Commit()
}

func recordExternalRefundReview(ctx context.Context, tx *sql.Tx, order *virtualPayRefundOrder) error {
	// Same order lock as settlement serializes callbacks and replay.
	var existing bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM support_tickets
 WHERE source_type='external_refund' AND source_id=? AND status IN ('open','in_progress'))`, order.OrderNo).Scan(&existing); err != nil || existing {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO support_tickets(user_id,type,source_type,source_id,title,content,priority,status,created_by,source_payload)
 VALUES(?,'order','external_refund',?,?,?,'high','open','system:external_refund',JSON_OBJECT('order_no',?,'user_id',?,'stones',?,'refund_fee_fen',?))`,
		order.UserID, order.OrderNo, "微信侧已退款，灵石未回收："+order.OrderNo,
		fmt.Sprintf("这笔充值已在微信侧整单退款 %d 分，订单已置为已退款。入账的 %d 灵石没有自动扣回，请核对用户余额、到账流水和会员权益后再决定是否扣回。", order.AmountFen, order.Amount),
		order.OrderNo, order.UserID, order.Amount, order.AmountFen)
	return err
}

func reclaimVirtualPayRefundMembership(ctx context.Context, tx *sql.Tx, userID int64, orderNo string) error {
	var membershipID int64
	var sourceOrderNo, status string
	var previous sql.NullTime
	var live bool
	err := tx.QueryRowContext(ctx, `
		SELECT id,source_order_no,status,prev_expired_at,expired_at > NOW()
		FROM user_memberships WHERE user_id=? FOR UPDATE`, userID).Scan(
		&membershipID, &sourceOrderNo, &status, &previous, &live)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lock refund membership: %w", err)
	}
	if sourceOrderNo != orderNo || status != "active" || !live {
		return nil
	}
	if previous.Valid {
		_, err = tx.ExecContext(ctx, `UPDATE user_memberships SET expired_at=?,updated_at=NOW() WHERE id=? AND source_order_no=? AND status='active'`, previous.Time, membershipID, orderNo)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE user_memberships SET status='revoked',updated_at=NOW() WHERE id=? AND source_order_no=? AND status='active'`, membershipID, orderNo)
	}
	if err != nil {
		return fmt.Errorf("reclaim refund membership: %w", err)
	}
	return nil
}

func lockVirtualPayRefundOrder(ctx context.Context, tx *sql.Tx, orderID int64) (*virtualPayRefundOrder, error) {
	order := &virtualPayRefundOrder{}
	err := tx.QueryRowContext(ctx, `
		SELECT id,user_id,order_no,type,order_category,amount,status,
		       COALESCE(pay_channel,''),COALESCE(pay_mode,''),COALESCE(settlement_version,0),COALESCE(xpay_refund_id,''),COALESCE(xpay_refund_wx_id,''),
               COALESCE(openid,''),COALESCE(amount_fen,0),xpay_env
		FROM user_orders WHERE id=? FOR UPDATE`, orderID).Scan(
		&order.ID, &order.UserID, &order.OrderNo, &order.Type, &order.OrderCategory, &order.Amount,
		&order.Status, &order.PayChannel, &order.PayMode, &order.SettlementVersion, &order.RefundID, &order.ProviderRefundID, &order.OpenID, &order.AmountFen, &order.XPayEnv)
	return order, err
}

const virtualPayRefundAttemptSelect = `
	SELECT id,order_id,order_no,user_id,refund_id,request_json,amount,previous_stones,
	       remaining_stones,status,provider_refund_id,provider_order_id,failure_receipt,debit_record_id
	FROM virtualpay_refund_attempts`

type virtualPayRefundRow interface {
	Scan(dest ...any) error
}

func scanVirtualPayRefundAttempt(row virtualPayRefundRow) (*VirtualPayRefundAttempt, error) {
	attempt := &VirtualPayRefundAttempt{}
	err := row.Scan(&attempt.ID, &attempt.OrderID, &attempt.OrderNo, &attempt.UserID, &attempt.RefundID,
		&attempt.RequestJSON, &attempt.Amount, &attempt.PreviousStones, &attempt.RemainingStones,
		&attempt.Status, &attempt.ProviderRefundID, &attempt.ProviderOrderID, &attempt.FailureReceipt, &attempt.debitRecordID)
	if err != nil {
		return nil, err
	}
	attempt.RequestJSON = append([]byte(nil), attempt.RequestJSON...)
	return attempt, nil
}

func getVirtualPayRefundAttemptTx(ctx context.Context, tx *sql.Tx, orderID int64, refundID string, lock bool) (*VirtualPayRefundAttempt, error) {
	query := virtualPayRefundAttemptSelect + ` WHERE order_id=?`
	args := []any{orderID}
	if refundID != "" {
		query += ` AND refund_id=?`
		args = append(args, refundID)
	}
	query += ` ORDER BY id DESC LIMIT 1`
	if lock {
		query += ` FOR UPDATE`
	}
	return scanVirtualPayRefundAttempt(tx.QueryRowContext(ctx, query, args...))
}
