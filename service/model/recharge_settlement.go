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
	rechargeSettlementAtomic         = 1
	rechargeSettlementLegacyVerified = 2
	rechargeSettlementProviderClosed = 3
	rechargeSettlementManualReview   = 4
)

type rechargeSettlementOrder struct {
	UserID            int64
	Type              string
	OrderCategory     string
	Amount            int64
	Status            string
	PayChannel        string
	AmountFen         int64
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
		SELECT user_id, type, order_category, amount, status,
		       COALESCE(pay_channel, 'wechatpay'), COALESCE(amount_fen, 0),
		       COALESCE(settlement_version, 0)
		FROM user_orders WHERE order_no = ? FOR UPDATE`, input.OrderNo).Scan(
		&order.UserID, &order.Type, &order.OrderCategory, &order.Amount,
		&order.Status, &order.PayChannel, &order.AmountFen, &order.SettlementVersion,
	)
	if err != nil {
		return RechargeSettlementResult{}, err
	}
	if order.Type != "recharge" || order.PayChannel != input.PayChannel {
		return RechargeSettlementResult{}, fmt.Errorf("recharge settlement order mismatch: type=%q channel=%q", order.Type, order.PayChannel)
	}
	if order.AmountFen > 0 && input.AmountFen != order.AmountFen {
		return RechargeSettlementResult{}, fmt.Errorf("recharge settlement paid amount mismatch: order=%d notify=%d", order.AmountFen, input.AmountFen)
	}
	if order.OrderCategory == "enterprise_recharge" && order.Status == "success" {
		return RechargeSettlementResult{AlreadySettled: true}, nil
	}
	if order.SettlementVersion == rechargeSettlementManualReview {
		return RechargeSettlementResult{}, fmt.Errorf("%w: order %s is marked for review", ErrRechargeSettlementRequiresReview, input.OrderNo)
	}
	if order.SettlementVersion == rechargeSettlementAtomic || order.SettlementVersion == rechargeSettlementLegacyVerified {
		if order.Status == "success" {
			return RechargeSettlementResult{AlreadySettled: true}, nil
		}
		return RechargeSettlementResult{}, fmt.Errorf("recharge settlement marker/status mismatch: version=%d status=%q", order.SettlementVersion, order.Status)
	}
	if order.OrderCategory != "enterprise_recharge" && order.SettlementVersion == 0 {
		evidence, evidenceErr := inspectLegacyRechargeEvidence(ctx, tx, order.UserID, input.OrderNo, order.Amount)
		if evidenceErr != nil {
			return RechargeSettlementResult{}, evidenceErr
		}
		if evidence == legacyRechargeEvidenceComplete {
			if _, err = tx.ExecContext(ctx, `
				UPDATE user_orders SET status='success', settlement_version=?, completed_at=COALESCE(completed_at, NOW())
				WHERE order_no=? AND settlement_version=0`, rechargeSettlementLegacyVerified, input.OrderNo); err != nil {
				return RechargeSettlementResult{}, err
			}
			if err = tx.Commit(); err != nil {
				return RechargeSettlementResult{}, err
			}
			return RechargeSettlementResult{AlreadySettled: true}, nil
		}
		if evidence == legacyRechargeEvidencePartial || order.Status == "success" || order.Status == "delivering" {
			if _, err = tx.ExecContext(ctx, `UPDATE user_orders SET settlement_version=? WHERE order_no=? AND settlement_version=0`, rechargeSettlementManualReview, input.OrderNo); err != nil {
				return RechargeSettlementResult{}, err
			}
			if err = tx.Commit(); err != nil {
				return RechargeSettlementResult{}, err
			}
			return RechargeSettlementResult{}, fmt.Errorf("%w: ambiguous legacy evidence for order %s", ErrRechargeSettlementRequiresReview, input.OrderNo)
		}
	}
	if order.Status != "pending" && !(input.AllowFailed && order.Status == "failed") {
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
		if err = settleRechargeMembership(ctx, tx, order.UserID, input.OrderNo, input.AmountFen, now); err != nil {
			return RechargeSettlementResult{}, err
		}
	}

	result, err := tx.ExecContext(ctx, `
		UPDATE user_orders
		SET status='success', settlement_version=?,
		    amount_fen=CASE WHEN ? > 0 THEN ? ELSE amount_fen END,
		    completed_at=NOW()
		WHERE order_no=? AND status=?`,
		rechargeSettlementAtomic, input.AmountFen, input.AmountFen, input.OrderNo, order.Status,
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

type legacyRechargeEvidence int

const (
	legacyRechargeEvidenceNone legacyRechargeEvidence = iota
	legacyRechargeEvidencePartial
	legacyRechargeEvidenceComplete
)

func inspectLegacyRechargeEvidence(ctx context.Context, tx *sql.Tx, userID int64, orderNo string, amount int64) (legacyRechargeEvidence, error) {
	var ledgerCount, membershipCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM stone_records
		WHERE user_id=? AND type='recharge' AND remark=? AND amount=?`, userID, orderNo, amount).Scan(&ledgerCount); err != nil {
		return legacyRechargeEvidenceNone, fmt.Errorf("inspect legacy recharge ledger: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM user_memberships
		WHERE user_id=? AND source_order_no=?`, userID, orderNo).Scan(&membershipCount); err != nil {
		return legacyRechargeEvidenceNone, fmt.Errorf("inspect legacy recharge membership: %w", err)
	}
	if ledgerCount == 1 && membershipCount == 1 {
		return legacyRechargeEvidenceComplete, nil
	}
	if ledgerCount != 0 || membershipCount != 0 {
		return legacyRechargeEvidencePartial, nil
	}
	return legacyRechargeEvidenceNone, nil
}

type rechargeMembershipState struct {
	Status    string
	PlanCode  string
	StartedAt time.Time
	ExpiredAt time.Time
}

func settleRechargeMembership(ctx context.Context, tx *sql.Tx, userID int64, orderNo string, amountFen int64, now time.Time) error {
	plan, err := findRechargeMembershipPlanTx(ctx, tx, amountFen)
	if err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("find recharge membership plan: %w", err)
	}

	existing := rechargeMembershipState{}
	existingErr := tx.QueryRowContext(ctx, `
		SELECT status, plan_code, started_at, expired_at
		FROM user_memberships WHERE user_id=? FOR UPDATE`, userID).Scan(
		&existing.Status, &existing.PlanCode, &existing.StartedAt, &existing.ExpiredAt,
	)
	if existingErr != nil && existingErr != sql.ErrNoRows {
		return existingErr
	}
	if existingErr == nil && existing.Status == "active" && IsLifetimeMembership(&UserMembership{PlanCode: existing.PlanCode, ExpiredAt: existing.ExpiredAt}) {
		return nil
	}

	item := &UserMembership{
		UserID:                  userID,
		SourceOrderNo:           orderNo,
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
		if existingErr == nil && existing.Status == "active" && existing.ExpiredAt.After(now) {
			item.StartedAt = existing.StartedAt
			item.ExpiredAt = existing.ExpiredAt.AddDate(0, 0, plan.DurationDays)
			previous := existing.ExpiredAt
			item.PrevExpiredAt = &previous
		}
	} else {
		item.PlanCode = DefaultRechargePermanentPlanCode
		item.PlanTitle = DefaultRechargePermanentPlanTitle
		item.ExpiredAt = LifetimeMembershipExpiredAt()
		if existingErr == nil && existing.Status == "active" && existing.StartedAt.Before(now) {
			item.StartedAt = existing.StartedAt
			previous := existing.ExpiredAt
			item.PrevExpiredAt = &previous
		}
	}
	return upsertRechargeMembershipTx(ctx, tx, item)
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

func upsertRechargeMembershipTx(ctx context.Context, tx *sql.Tx, item *UserMembership) error {
	var previous interface{}
	if item.PrevExpiredAt != nil {
		previous = *item.PrevExpiredAt
	}
	enabled := 0
	if item.TemplateDownloadEnabled {
		enabled = 1
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO user_memberships
			(user_id, plan_id, plan_code, plan_title, source_order_no, status,
			 template_download_enabled, started_at, granted_at, expired_at, prev_expired_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE
			plan_id=VALUES(plan_id), plan_code=VALUES(plan_code), plan_title=VALUES(plan_title),
			source_order_no=VALUES(source_order_no), status=VALUES(status),
			template_download_enabled=VALUES(template_download_enabled),
			started_at=VALUES(started_at), granted_at=VALUES(granted_at),
			expired_at=VALUES(expired_at), prev_expired_at=VALUES(prev_expired_at), updated_at=NOW()`,
		item.UserID, item.PlanID, item.PlanCode, item.PlanTitle, item.SourceOrderNo,
		item.Status, enabled, item.StartedAt, item.GrantedAt, item.ExpiredAt, previous,
	)
	return err
}
