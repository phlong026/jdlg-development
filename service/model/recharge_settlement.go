package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"
)

var ErrRechargeSettlementRequiresReview = errors.New("recharge settlement requires manual review")

type RechargeSettlementInput struct {
	OrderNo     string
	PayChannel  string
	AmountFen   int64
	SceneDesc   string
	AllowFailed bool
}

type RechargeSettlementResult struct {
	Settled        bool
	AlreadySettled bool
}

const (
	RechargeSettlementVersionUnknown        = 0
	RechargeSettlementVersionAtomic         = 1
	RechargeSettlementVersionLegacyVerified = 2
	RechargeSettlementVersionLegacyTerminal = 3
	RechargeSettlementVersionManualReview   = 4
	RechargeSettlementVersionAtomicEligible = 5
	RechargeSettlementVersionAtomicTerminal = 6
)

type rechargeSettlementOrder struct {
	rechargeMembershipOrder
	Status            string
	SettlementVersion int
}

// SettleRechargeOrder commits the wallet balance, ledger, optional membership,
// and order terminal state as one unit. Locking the order row makes retries and
// concurrent notifications idempotent.
func SettleRechargeOrder(db *sql.DB, input RechargeSettlementInput, now time.Time) (RechargeSettlementResult, error) {
	if db == nil {
		return RechargeSettlementResult{}, errors.New("recharge settlement database is nil")
	}
	if input.OrderNo == "" || input.PayChannel == "" {
		return RechargeSettlementResult{}, errors.New("recharge settlement order and channel are required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return RechargeSettlementResult{}, err
	}
	defer tx.Rollback()

	order := rechargeSettlementOrder{}
	err = tx.QueryRowContext(ctx, `
		SELECT id, order_no, user_id, type, order_category, amount, status,
		       COALESCE(pay_channel, 'wechatpay'), COALESCE(amount_fen, 0),
		       COALESCE(settlement_version, 0)
		FROM user_orders WHERE order_no = ? FOR UPDATE`, input.OrderNo).Scan(
		&order.ID, &order.OrderNo, &order.UserID, &order.Type, &order.OrderCategory, &order.Amount,
		&order.Status, &order.PayChannel, &order.AmountFen, &order.SettlementVersion,
	)
	if err != nil {
		return RechargeSettlementResult{}, err
	}
	if order.OrderNo != input.OrderNo || order.Type != "recharge" || order.PayChannel != input.PayChannel {
		return RechargeSettlementResult{}, fmt.Errorf("recharge settlement order mismatch: type=%q channel=%q", order.Type, order.PayChannel)
	}
	if order.AmountFen > 0 && input.AmountFen != order.AmountFen {
		return RechargeSettlementResult{}, fmt.Errorf("recharge settlement paid amount mismatch: order=%d notify=%d", order.AmountFen, input.AmountFen)
	}
	// cancelled only says the reader closed the order locally: WeChat can
	// still attest a payment made before that cancellation reached us.
	if order.Status != "pending" && order.Status != "failed" && order.Status != "delivering" && order.Status != "success" && order.Status != "cancelled" {
		return RechargeSettlementResult{}, fmt.Errorf("recharge settlement terminal status %q", order.Status)
	}
	if order.OrderCategory == "enterprise_recharge" && order.Status == "success" {
		return RechargeSettlementResult{AlreadySettled: true}, nil
	}
	if order.SettlementVersion == RechargeSettlementVersionManualReview {
		return RechargeSettlementResult{}, fmt.Errorf("%w: order %s is marked for review", ErrRechargeSettlementRequiresReview, input.OrderNo)
	}
	if order.SettlementVersion == RechargeSettlementVersionAtomic || order.SettlementVersion == RechargeSettlementVersionLegacyVerified {
		if order.Status == "success" {
			return RechargeSettlementResult{AlreadySettled: true}, nil
		}
		return RechargeSettlementResult{}, fmt.Errorf("recharge settlement marker/status mismatch: version=%d status=%q", order.SettlementVersion, order.Status)
	}
	if order.SettlementVersion == RechargeSettlementVersionUnknown || order.SettlementVersion == RechargeSettlementVersionLegacyTerminal {
		if order.OrderCategory == "enterprise_recharge" {
			return markRechargeSettlementForReview(ctx, tx, input.OrderNo, order.SettlementVersion, "historical enterprise order")
		}
		evidence, evidenceErr := inspectLegacyRechargeEvidence(ctx, tx, order.UserID, input.OrderNo, order.Amount)
		if evidenceErr != nil {
			return RechargeSettlementResult{}, evidenceErr
		}
		if evidence == legacyRechargeEvidenceComplete {
			result, updateErr := tx.ExecContext(ctx, `
				UPDATE user_orders SET status='success', settlement_version=?, completed_at=COALESCE(completed_at, NOW())
				WHERE order_no=? AND settlement_version=?`, RechargeSettlementVersionLegacyVerified, input.OrderNo, order.SettlementVersion)
			if updateErr != nil {
				return RechargeSettlementResult{}, updateErr
			}
			if updated, rowsErr := result.RowsAffected(); rowsErr != nil || updated != 1 {
				return RechargeSettlementResult{}, fmt.Errorf("verify legacy settlement marker: rows=%d err=%v", updated, rowsErr)
			}
			if err = tx.Commit(); err != nil {
				return RechargeSettlementResult{}, err
			}
			return RechargeSettlementResult{AlreadySettled: true}, nil
		}
		return markRechargeSettlementForReview(ctx, tx, input.OrderNo, order.SettlementVersion, fmt.Sprintf("historical evidence=%d status=%s", evidence, order.Status))
	}
	if order.SettlementVersion != RechargeSettlementVersionAtomicEligible && order.SettlementVersion != RechargeSettlementVersionAtomicTerminal {
		return RechargeSettlementResult{}, fmt.Errorf("recharge settlement unsupported version %d", order.SettlementVersion)
	}
	if order.Status == "success" || order.Status == "delivering" {
		return markRechargeSettlementForReview(ctx, tx, input.OrderNo, order.SettlementVersion, "atomic marker/status mismatch")
	}
	// A cancelled order is settled on the same terms as a timed-out one: only
	// a caller holding attested payment evidence opts in.
	if order.Status != "pending" && !(input.AllowFailed && (order.Status == "failed" || order.Status == "cancelled")) {
		return RechargeSettlementResult{}, fmt.Errorf("recharge settlement invalid status %q", order.Status)
	}
	if order.OrderCategory != "enterprise_recharge" {
		if order.Amount <= 0 {
			return RechargeSettlementResult{}, errors.New("recharge settlement amount must be positive")
		}
		if input.AmountFen <= 0 {
			return RechargeSettlementResult{}, errors.New("recharge settlement paid amount must be positive")
		}
		result, updateErr := tx.ExecContext(ctx,
			`UPDATE users SET stones = stones + ? WHERE id = ? AND stones <= ?`,
			order.Amount, order.UserID, int64(math.MaxInt64)-order.Amount,
		)
		if updateErr != nil {
			return RechargeSettlementResult{}, updateErr
		}
		updated, rowsErr := result.RowsAffected()
		if rowsErr != nil {
			return RechargeSettlementResult{}, rowsErr
		}
		if updated != 1 {
			return RechargeSettlementResult{}, errors.New("recharge settlement wallet missing or balance overflow")
		}
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO stone_records(user_id, type, amount, scene_desc, remark, template_id, created_at)
			VALUES(?, 'recharge', ?, ?, ?, NULL, NOW())`,
			order.UserID, order.Amount, input.SceneDesc, input.OrderNo,
		); err != nil {
			return RechargeSettlementResult{}, err
		}
		order.AmountFen = input.AmountFen
		if err = settleRechargeMembership(ctx, tx, order.rechargeMembershipOrder, now); err != nil {
			return RechargeSettlementResult{}, err
		}
	}

	result, err := tx.ExecContext(ctx, `
		UPDATE user_orders
		SET status='success', settlement_version=?,
		    amount_fen=CASE WHEN ? > 0 THEN ? ELSE amount_fen END,
		    completed_at=NOW()
		WHERE order_no=? AND status=?`,
		RechargeSettlementVersionAtomic, input.AmountFen, input.AmountFen, input.OrderNo, order.Status,
	)
	if err != nil {
		return RechargeSettlementResult{}, err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return RechargeSettlementResult{}, err
	}
	if updated != 1 {
		return RechargeSettlementResult{}, errors.New("recharge settlement lost order ownership")
	}
	if err = tx.Commit(); err != nil {
		return RechargeSettlementResult{}, err
	}
	return RechargeSettlementResult{Settled: true}, nil
}

func markRechargeSettlementForReview(ctx context.Context, tx *sql.Tx, orderNo string, currentVersion int, reason string) (RechargeSettlementResult, error) {
	result, err := tx.ExecContext(ctx, `UPDATE user_orders SET settlement_version=? WHERE order_no=? AND settlement_version=?`, RechargeSettlementVersionManualReview, orderNo, currentVersion)
	if err != nil {
		return RechargeSettlementResult{}, err
	}
	if updated, rowsErr := result.RowsAffected(); rowsErr != nil || updated != 1 {
		return RechargeSettlementResult{}, fmt.Errorf("mark recharge settlement review: rows=%d err=%v", updated, rowsErr)
	}
	if err = tx.Commit(); err != nil {
		return RechargeSettlementResult{}, err
	}
	return RechargeSettlementResult{}, fmt.Errorf("%w: %s for order %s", ErrRechargeSettlementRequiresReview, reason, orderNo)
}

type legacyRechargeEvidence int

const (
	legacyRechargeEvidenceNone legacyRechargeEvidence = iota
	legacyRechargeEvidencePartial
	legacyRechargeEvidenceComplete
)

func inspectLegacyRechargeEvidence(ctx context.Context, tx *sql.Tx, userID int64, orderNo string, amount int64) (legacyRechargeEvidence, error) {
	var exactLedgerCount, relatedLedgerCount, exactMembershipCount, relatedMembershipCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(user_id=? AND type='recharge' AND amount=?),0), COUNT(*)
		FROM stone_records WHERE remark=?`, userID, amount, orderNo).Scan(&exactLedgerCount, &relatedLedgerCount); err != nil {
		return legacyRechargeEvidenceNone, fmt.Errorf("inspect legacy recharge ledger: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(user_id=?),0), COUNT(*)
		FROM user_memberships WHERE source_order_no=?`, userID, orderNo).Scan(&exactMembershipCount, &relatedMembershipCount); err != nil {
		return legacyRechargeEvidenceNone, fmt.Errorf("inspect legacy recharge membership: %w", err)
	}
	if exactLedgerCount == 1 && relatedLedgerCount == 1 && exactMembershipCount == 1 && relatedMembershipCount == 1 {
		return legacyRechargeEvidenceComplete, nil
	}
	if relatedLedgerCount != 0 || relatedMembershipCount != 0 {
		return legacyRechargeEvidencePartial, nil
	}
	return legacyRechargeEvidenceNone, nil
}

func settleRechargeMembership(ctx context.Context, tx *sql.Tx, order rechargeMembershipOrder, now time.Time) error {
	plan, err := findRechargeMembershipPlanTx(ctx, tx, order.AmountFen)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	existing, err := readRechargeMembership(ctx, tx, order.UserID, true)
	if err != nil {
		return err
	}
	if existing != nil && existing.Status == "active" && IsLifetimeMembership(existing) {
		return saveRechargeMembershipSnapshot(ctx, tx, order, existing, existing)
	}

	item := &UserMembership{
		UserID:                  order.UserID,
		SourceOrderNo:           order.OrderNo,
		Status:                  "active",
		TemplateDownloadEnabled: true,
		StartedAt:               now,
		GrantedAt:               now,
	}
	if plan != nil && plan.DurationDays > 0 {
		item.PlanID = plan.ID
		item.PlanCode = plan.PlanCode
		item.PlanTitle = plan.Title
		item.TemplateDownloadEnabled = plan.TemplateDownloadEnabled
		item.ExpiredAt = now.AddDate(0, 0, plan.DurationDays)
		if existing != nil && existing.Status == "active" && existing.ExpiredAt.After(now) {
			item.StartedAt = existing.StartedAt
			item.ExpiredAt = existing.ExpiredAt.AddDate(0, 0, plan.DurationDays)
			previous := existing.ExpiredAt
			item.PrevExpiredAt = &previous
		}
	} else {
		item.PlanCode = DefaultRechargePermanentPlanCode
		item.PlanTitle = DefaultRechargePermanentPlanTitle
		item.ExpiredAt = LifetimeMembershipExpiredAt()
		if existing != nil && existing.Status == "active" && existing.StartedAt.Before(now) {
			item.StartedAt = existing.StartedAt
			previous := existing.ExpiredAt
			item.PrevExpiredAt = &previous
		}
	}
	if existing != nil {
		item.ID = existing.ID
	}
	if err = persistRechargeMembershipTx(ctx, tx, item); err != nil {
		return err
	}
	// Capture the persisted precision, database id and both timestamps.
	granted, err := readRechargeMembership(ctx, tx, order.UserID, true)
	if err != nil {
		return err
	}
	return saveRechargeMembershipSnapshot(ctx, tx, order, existing, granted)
}

func findRechargeMembershipPlanTx(ctx context.Context, tx *sql.Tx, amountFen int64) (*MembershipPlan, error) {
	row := tx.QueryRowContext(ctx, `
		SELECT id, plan_code, title, duration_days, template_download_enabled
		FROM membership_plans
		WHERE is_enabled=1 AND recharge_amount_fen=?
		ORDER BY sort_order ASC, id ASC LIMIT 1`, amountFen)
	plan := &MembershipPlan{}
	var enabled int
	if err := row.Scan(&plan.ID, &plan.PlanCode, &plan.Title, &plan.DurationDays, &enabled); err != nil {
		return nil, err
	}
	plan.TemplateDownloadEnabled = enabled == 1
	return plan, nil
}

// A missing row is not gap-locked under READ COMMITTED. An intervening
// administrative insert must abort this settlement so it can reread and
// snapshot that row on retry, never silently overwrite the grant.
func persistRechargeMembershipTx(ctx context.Context, tx *sql.Tx, item *UserMembership) error {
	if item.ID == 0 {
		_, err := tx.ExecContext(ctx, `INSERT INTO user_memberships
        (user_id,plan_id,plan_code,plan_title,source_order_no,status,template_download_enabled,
         started_at,granted_at,expired_at,prev_expired_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			item.UserID, item.PlanID, item.PlanCode, item.PlanTitle, item.SourceOrderNo, item.Status,
			item.TemplateDownloadEnabled, item.StartedAt, item.GrantedAt, item.ExpiredAt, item.PrevExpiredAt)
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE user_memberships SET plan_id=?,plan_code=?,plan_title=?,
     source_order_no=?,status=?,template_download_enabled=?,started_at=?,granted_at=?,expired_at=?,
     prev_expired_at=?,updated_at=NOW() WHERE id=? AND user_id=?`,
		item.PlanID, item.PlanCode, item.PlanTitle, item.SourceOrderNo, item.Status, item.TemplateDownloadEnabled,
		item.StartedAt, item.GrantedAt, item.ExpiredAt, item.PrevExpiredAt, item.ID, item.UserID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errors.New("membership row did not change under lock")
	}
	return nil
}
