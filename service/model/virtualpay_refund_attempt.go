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
	Amount            int64
	Status            string
	PayChannel        string
	PayMode           string
	SettlementVersion int
	RefundID          string
	ProviderRefundID  string
}

type VirtualPayRefundReserveOptions struct {
	PreviousRefundID string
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
	if err := validateVirtualPayRefundInput(refundID, requestJSON); err != nil {
		return nil, err
	}
	if err := validateVirtualPayRefundRequestEvidence(order.OrderNo, refundID, requestJSON); err != nil {
		return nil, err
	}
	if providerOrderID == "" {
		return nil, errors.New("virtualpay refund provider payment order id is required")
	}
	if latestErr == nil && latest.Status == VirtualPayRefundStatusReleased && len(latest.FailureReceipt) > 0 {
		if err = resetVerifiedRefundLogForNextAttempt(tx, order.OrderNo); err != nil {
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
	return m.transitionVirtualPayRefundRetry(ctx, orderID, refundID, VirtualPayRefundStatusReserved, VirtualPayRefundStatusRetryable)
}

// ClaimVirtualPayRefundRetry grants one recovery worker permission to resend
// the immutable RequestJSON. Ordinary duplicate HTTP requests never call it.
func (m *UserOrderModel) ClaimVirtualPayRefundRetry(ctx context.Context, orderID int64, refundID string) (bool, error) {
	err := m.transitionVirtualPayRefundRetry(ctx, orderID, refundID, VirtualPayRefundStatusRetryable, VirtualPayRefundStatusReserved)
	if errors.Is(err, ErrVirtualPayRefundConflict) || errors.Is(err, ErrVirtualPayRefundStaleAttempt) {
		return false, nil
	}
	return err == nil, err
}

func (m *UserOrderModel) transitionVirtualPayRefundRetry(ctx context.Context, orderID int64, refundID, from, to string) error {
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
	var debitProof int64
	if err = tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM stone_records
		WHERE id=? AND user_id=? AND type='refund_deduct' AND amount=? AND remark=?`,
		attempt.debitRecordID, attempt.UserID, attempt.Amount, refundID).Scan(&debitProof); err != nil {
		return err
	}
	if debitProof != 1 {
		return fmt.Errorf("%w: refund debit ledger is missing", ErrVirtualPayRefundConflict)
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

// CompleteExternalVirtualPayRefund closes an order whose refund was started
// outside this system (merchant platform, App Store), so it has no local
// attempt. The payer already has the money back: reclaim what the order
// granted and publish the refunded state under the same order lock a local
// completion takes. It reports false when a local refund owns the order or it
// was already closed.
func (m *UserOrderModel) CompleteExternalVirtualPayRefund(ctx context.Context, orderID int64, refundID, providerID string) (bool, error) {
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	order, err := lockVirtualPayRefundOrder(ctx, tx, orderID)
	if err != nil {
		return false, err
	}
	if order.Status != "success" || order.RefundID != "" || order.ProviderRefundID != "" {
		return false, nil
	}
	if err = reclaimVirtualPayRefundMembership(ctx, tx, order.UserID, order.OrderNo); err != nil {
		return false, err
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE user_orders SET status='refunded',
		    xpay_refund_id=CASE WHEN ?<>'' THEN ? ELSE xpay_refund_id END,
		    xpay_refund_wx_id=CASE WHEN ?<>'' THEN ? ELSE xpay_refund_wx_id END
		WHERE id=? AND status='success' AND COALESCE(xpay_refund_id,'')='' AND COALESCE(xpay_refund_wx_id,'')=''`,
		refundID, refundID, providerID, providerID, orderID)
	if err != nil {
		return false, err
	}
	if rows, rowsErr := result.RowsAffected(); rowsErr != nil || rows != 1 {
		return false, ErrVirtualPayRefundConflict
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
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
		       COALESCE(pay_channel,''),COALESCE(pay_mode,''),COALESCE(settlement_version,0),COALESCE(xpay_refund_id,''),COALESCE(xpay_refund_wx_id,'')
		FROM user_orders WHERE id=? FOR UPDATE`, orderID).Scan(
		&order.ID, &order.UserID, &order.OrderNo, &order.Type, &order.OrderCategory, &order.Amount,
		&order.Status, &order.PayChannel, &order.PayMode, &order.SettlementVersion, &order.RefundID, &order.ProviderRefundID)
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
