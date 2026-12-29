package model

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
)

//go:embed withdrawal_transfers_up.sql
var withdrawalSchema string

func (m *UserOrderModel) InitWithdrawalTransfers() error {
	_, err := m.DB.Exec(withdrawalSchema)
	return err
}

type WithdrawalTransfer struct {
	UserID, AmountFen, Stones                   int64
	OrderNo, OpenID, MerchantID, AppID, SceneID string
	RequestID, BillNo, State                    string
	ConfirmationPackage                         string `json:"-"`
}

const WithdrawalHourlyLimitFen int64 = 100000

var ErrWithdrawalConsent = errors.New("缺少提现确认价或请求号，请刷新或升级小程序")
var ErrWithdrawalRequestConflict = errors.New("请求号已用于其他提现金额，请核对原单")
var ErrWithdrawalUnavailable = errors.New("提现服务暂不可用")

func validWithdrawalKey(s string) bool {
	if len(s) < 16 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

var ErrWithdrawalLimit = errors.New("1小时内累计提现不得超过1000元")
var ErrWithdrawalAmount = errors.New("提现金额无法按当前比例精确兑换灵石")

func (w WithdrawalTransfer) Description() string {
	return fmt.Sprintf("提现%d.%02d元", w.AmountFen/100, w.AmountFen%100)
}

// ReserveWithdrawal serializes eligibility, exact conversion, the rolling
// hourly quota and all local reservations before the provider is contacted.
func (m *CertificationApplicationModel) ReserveWithdrawal(w WithdrawalTransfer, unitFen, minFen int64, wallet *UserRedisModel, records *StoneRecordModel, orders *UserOrderModel) (*WithdrawalTransfer, error) {
	if m == nil || wallet == nil || records == nil || orders == nil || orders.DB != m.DB || wallet.DB != m.DB || records.DB != m.DB {
		return nil, ErrWalletUnavailable
	}
	if !validWithdrawalKey(w.RequestID) || w.Stones <= 0 || w.AmountFen <= 0 {
		return nil, ErrWithdrawalConsent
	}
	var replay *WithdrawalTransfer
	err := m.withAccount(w.UserID, 0, func(ctx context.Context, tx *sql.Tx, _ *CertificationApplication) error {
		previous, err := readWithdrawal(tx.QueryRowContext(ctx, "SELECT "+transferFields+" FROM withdrawal_transfers WHERE user_id=? AND request_id=? FOR UPDATE", w.UserID, w.RequestID))
		if err == nil {
			if previous.RequestID != w.RequestID || previous.Stones != w.Stones || previous.AmountFen != w.AmountFen {
				return ErrWithdrawalRequestConflict
			}
			replay = &previous
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if w.OrderNo == "" || w.OpenID == "" || w.MerchantID == "" || w.AppID == "" || w.SceneID == "" || unitFen <= 0 {
			return ErrWithdrawalUnavailable
		}
		if w.AmountFen < minFen || w.AmountFen%unitFen != 0 {
			return ErrWithdrawalAmount
		}
		if w.AmountFen > WithdrawalHourlyLimitFen {
			return ErrWithdrawalLimit
		}
		if w.Stones != w.AmountFen/unitFen {
			return ErrWithdrawalConsent
		}
		var payer string
		var accountActive bool
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(openid,''),status='active' AND merge_status<>'merged_source' AND merged_to_user_id IS NULL FROM users WHERE id=?`, w.UserID).Scan(&payer, &accountActive); err != nil {
			return err
		}
		eligible, err := syncWithdrawalEligibility(ctx, tx, w.UserID)
		if err != nil {
			return err
		}
		if !accountActive || !eligible || payer != w.OpenID {
			return CertificationConflict("提现资格或收款身份已变化，请刷新后重试")
		}
		// A legacy withdrawal without a frozen price cannot safely be converted
		// at today's rate. Count the full cap for that hour. Hidden orders count.
		var used int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN amount_fen>0 THEN amount_fen ELSE ? END),0)
      FROM user_orders WHERE user_id=? AND type='withdraw' AND created_at>=NOW()-INTERVAL 1 HOUR
      AND status NOT IN ('failed','cancelled')`, WithdrawalHourlyLimitFen, w.UserID).Scan(&used); err != nil {
			return err
		}
		if used > WithdrawalHourlyLimitFen-w.AmountFen {
			return ErrWithdrawalLimit
		}
		var review bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM withdrawal_transfers WHERE user_id=? AND provider_state='REVIEW')", w.UserID).Scan(&review); err != nil {
			return err
		}
		if review {
			return ErrWithdrawalReview
		}
		if err := wallet.DeductStonesWithTx(tx, w.UserID, w.Stones); err != nil {
			return err
		}
		if err := records.CreateWithTx(tx, w.UserID, "withdraw", -w.Stones, "余额提现", w.OrderNo); err != nil {
			return err
		}
		if err := orders.CreateDetailedWithTx(tx, &UserOrder{UserID: w.UserID, OrderNo: w.OrderNo, Type: "withdraw", OrderCategory: "withdraw", Amount: -w.Stones, AmountFen: w.AmountFen, Status: "pending", ReviewStatus: "not_applicable", Title: "余额提现", Description: w.Description()}); err != nil {
			return err
		}
		return certificationChanged(tx.ExecContext(ctx, `INSERT INTO withdrawal_transfers(order_no,user_id,request_id,merchant_id,app_id,openid,scene_id,amount_fen,stones,next_check_at)
      VALUES(?,?,?,?,?,?,?,?,?,NOW()+INTERVAL 1 MINUTE)`, w.OrderNo, w.UserID, w.RequestID, w.MerchantID, w.AppID, w.OpenID, w.SceneID, w.AmountFen, w.Stones))
	})
	return replay, err
}

var ErrWithdrawalReview = errors.New("转账结果待核对，请勿重复发起")

const transferFields = `order_no,user_id,request_id,merchant_id,app_id,openid,scene_id,amount_fen,stones,COALESCE(transfer_bill_no,''),provider_state`

func readWithdrawal(row *sql.Row) (WithdrawalTransfer, error) {
	var w WithdrawalTransfer
	err := row.Scan(&w.OrderNo, &w.UserID, &w.RequestID, &w.MerchantID, &w.AppID, &w.OpenID, &w.SceneID, &w.AmountFen, &w.Stones, &w.BillNo, &w.State)
	return w, err
}

// ClaimDueWithdrawal only schedules a GET of the original merchant bill.
// A crash leaves a bounded lease, never permission to submit a new transfer.
func (m *UserOrderModel) ClaimDueWithdrawal(ctx context.Context) (*WithdrawalTransfer, error) {
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	w, err := readWithdrawal(tx.QueryRowContext(ctx, `SELECT `+transferFields+` FROM withdrawal_transfers WHERE next_check_at<=NOW() ORDER BY next_check_at,order_no LIMIT 1 FOR UPDATE SKIP LOCKED`))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := certificationChanged(tx.ExecContext(ctx, "UPDATE withdrawal_transfers SET next_check_at=NOW()+INTERVAL 1 MINUTE,check_count=check_count+1 WHERE order_no=?", w.OrderNo)); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &w, nil
}

func (m *UserOrderModel) MarkWithdrawalReview(ctx context.Context, number string) error {
	// A late timeout cannot roll back a newer terminal response.
	_, err := m.DB.ExecContext(ctx, `UPDATE withdrawal_transfers SET provider_state='REVIEW',next_check_at=NOW()+INTERVAL 2 MINUTE
   WHERE order_no=? AND next_check_at IS NOT NULL`, number)
	return err
}

// ApplyWithdrawalReceipt accepts verified provider responses only. Frozen
// identity and units survive changes to the account, rate, or authentication
// settings. Both a callback race and an identical terminal replay are safe.
func (m *CertificationApplicationModel) ApplyWithdrawalReceipt(receipt WithdrawalTransfer, wallet *UserRedisModel, records *StoneRecordModel) error {
	if m == nil || wallet == nil || records == nil || wallet.DB != m.DB || records.DB != m.DB {
		return ErrWalletUnavailable
	}
	if receipt.OrderNo == "" || receipt.BillNo == "" || receipt.UserID <= 0 || receipt.OpenID == "" || receipt.MerchantID == "" || receipt.AppID == "" || receipt.AmountFen <= 0 {
		return ErrWithdrawalReview
	}
	var target string
	switch receipt.State {
	case "SUCCESS":
		target = "success"
	case "FAIL", "CANCELLED":
		target = "failed"
	case "ACCEPTED", "PROCESSING", "WAIT_USER_CONFIRM", "TRANSFERING", "CANCELING":
		target = "pending"
	default:
		return ErrWithdrawalReview
	}
	return m.withAccount(receipt.UserID, 0, func(ctx context.Context, tx *sql.Tx, _ *CertificationApplication) error {
		frozen, err := readWithdrawal(tx.QueryRowContext(ctx, "SELECT "+transferFields+" FROM withdrawal_transfers WHERE order_no=? FOR UPDATE", receipt.OrderNo))
		if err != nil {
			return err
		}
		if frozen.RequestID != receipt.RequestID || frozen.UserID != receipt.UserID || frozen.MerchantID != receipt.MerchantID || frozen.AppID != receipt.AppID || frozen.OpenID != receipt.OpenID || frozen.AmountFen != receipt.AmountFen || frozen.Stones <= 0 || frozen.Stones != receipt.Stones ||
			frozen.SceneID != receipt.SceneID || frozen.OrderNo != receipt.OrderNo || (frozen.BillNo != "" && frozen.BillNo != receipt.BillNo) {
			return ErrWithdrawalReview
		}
		var orderStatus string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM user_orders WHERE order_no=? AND user_id=? AND type='withdraw' AND pay_channel='wechatpay' AND amount_fen=? AND amount=? FOR UPDATE`, frozen.OrderNo, frozen.UserID, frozen.AmountFen, -frozen.Stones).Scan(&orderStatus); err != nil {
			return err
		}
		if orderStatus != "pending" {
			if frozen.State == receipt.State && frozen.BillNo == receipt.BillNo && orderStatus == target {
				return nil
			}
			return ErrWithdrawalReview
		}
		if frozen.State == "SUCCESS" || frozen.State == "FAIL" || frozen.State == "CANCELLED" {
			return ErrWithdrawalReview
		}
		if _, err := tx.ExecContext(ctx, `UPDATE withdrawal_transfers SET transfer_bill_no=?,provider_state=?,
			confirmation_package=IF(?='WAIT_USER_CONFIRM',COALESCE(confirmation_package,NULLIF(?,'')),NULL),
			next_check_at=IF(?,NOW()+INTERVAL 1 MINUTE,NULL) WHERE order_no=?`, receipt.BillNo, receipt.State, receipt.State, receipt.ConfirmationPackage, target == "pending", frozen.OrderNo); err != nil {
			return err
		}
		if target == "pending" {
			return nil
		}
		if err := certificationChanged(tx.ExecContext(ctx, `UPDATE user_orders SET status=?, completed_at=IF(?='success',NOW(),NULL) WHERE user_id=? AND order_no=? AND type='withdraw' AND status='pending'`, target, target, frozen.UserID, frozen.OrderNo)); err != nil {
			return err
		}
		if target == "success" {
			return nil
		}
		if err := wallet.AddStonesWithTx(tx, frozen.UserID, frozen.Stones); err != nil {
			return err
		}
		return records.CreateWithTx(tx, frozen.UserID, "task", frozen.Stones, "提现失败退回", frozen.OrderNo)
	})
}

func (m *UserOrderModel) WithdrawalByRequest(ctx context.Context, userID int64, requestID string) (WithdrawalTransfer, error) {
	if userID <= 0 || !validWithdrawalKey(requestID) {
		return WithdrawalTransfer{}, ErrWithdrawalConsent
	}
	return readWithdrawal(m.DB.QueryRowContext(ctx, "SELECT "+transferFields+" FROM withdrawal_transfers WHERE user_id=? AND request_id=?", userID, requestID))
}

// WithdrawalConfirmation reads the short-lived package separately from order
// history and worker snapshots. A stale WAIT read cannot expose a terminal bill.
func (m *UserOrderModel) WithdrawalConfirmation(ctx context.Context, w WithdrawalTransfer) (string, error) {
	var pkg string
	err := m.DB.QueryRowContext(ctx, `SELECT COALESCE(t.confirmation_package,'')
    FROM withdrawal_transfers t JOIN users u ON u.id=t.user_id AND BINARY u.openid=BINARY t.openid
    WHERE t.user_id=? AND t.request_id=? AND t.order_no=? AND t.transfer_bill_no=?
      AND BINARY t.merchant_id=BINARY ? AND BINARY t.app_id=BINARY ? AND t.provider_state='WAIT_USER_CONFIRM'
      AND u.status='active' AND u.merge_status<>'merged_source' AND u.merged_to_user_id IS NULL`,
		w.UserID, w.RequestID, w.OrderNo, w.BillNo, w.MerchantID, w.AppID).Scan(&pkg)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return pkg, err
}
