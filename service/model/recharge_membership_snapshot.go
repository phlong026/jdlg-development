package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Keep the original order identity inside the evidence. Comparing only the
// user/order number would allow a renamed, reused or merged order to restore
// another membership.
type rechargeMembershipOrder struct {
	ID, UserID                               int64
	OrderNo, Type, OrderCategory, PayChannel string
	Amount, AmountFen                        int64
}

func (o *virtualPayRefundOrder) membershipOrder() rechargeMembershipOrder {
	return rechargeMembershipOrder{ID: o.ID, UserID: o.UserID, OrderNo: o.OrderNo, Type: o.Type,
		OrderCategory: o.OrderCategory, PayChannel: o.PayChannel, Amount: o.Amount, AmountFen: o.AmountFen}
}

type rechargeMembershipSnapshot struct {
	Version        int
	Order          rechargeMembershipOrder
	Before, After  *UserMembership
	PreviousOrder  *rechargeMembershipOrder
	PreviousLegacy bool
	Changed        bool
}

func readRechargeMembership(ctx context.Context, db SQLRowQueryer, userID int64, lock bool) (*UserMembership, error) {
	query := `SELECT id,user_id,plan_id,plan_code,plan_title,source_order_no,status,
    template_download_enabled,started_at,granted_at,expired_at,prev_expired_at,created_at,updated_at
    FROM user_memberships WHERE user_id=?`
	if lock {
		query += " FOR UPDATE"
	}
	row, err := scanUserMembership(db.QueryRowContext(ctx, query, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

// UpdatedAt changes on a legitimate rollback of a later grant. All effective
// fields, the source and the row identity must still match the recorded grant.
func sameMembership(a, b *UserMembership) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ID == b.ID && a.UserID == b.UserID && a.PlanID == b.PlanID && a.PlanCode == b.PlanCode &&
		a.PlanTitle == b.PlanTitle && a.SourceOrderNo == b.SourceOrderNo && a.Status == b.Status &&
		a.TemplateDownloadEnabled == b.TemplateDownloadEnabled && a.StartedAt.Equal(b.StartedAt) &&
		a.GrantedAt.Equal(b.GrantedAt) && a.ExpiredAt.Equal(b.ExpiredAt) && a.CreatedAt.Equal(b.CreatedAt) &&
		(a.PrevExpiredAt == nil && b.PrevExpiredAt == nil || a.PrevExpiredAt != nil && b.PrevExpiredAt != nil && a.PrevExpiredAt.Equal(*b.PrevExpiredAt))
}

func saveRechargeMembershipSnapshot(ctx context.Context, tx *sql.Tx, order rechargeMembershipOrder, before, after *UserMembership) error {
	s := rechargeMembershipSnapshot{Version: 1, Order: order, Before: before, After: after, Changed: !sameMembership(before, after)}
	if after == nil || after.UserID != order.UserID || after.Status != "active" ||
		(s.Changed && after.SourceOrderNo != order.OrderNo) || (!s.Changed && !IsLifetimeMembership(after)) {
		return errors.New("unverified membership grant")
	}
	var source string
	if before == nil {
		// Save the existence of a previous source, never an authorization.
		// A refund in progress can still fail after this grant is rolled back.
		frozen, err := legacyDownloadSnapshotReady(ctx, tx)
		if err != nil {
			return err
		}
		s.PreviousLegacy, err = legacyRechargeSourceExists(ctx, tx, order.UserID, frozen, order.ID)
		if err != nil {
			return err
		}
	} else {
		source = before.SourceOrderNo
		if source != "" {
			prior, _, _, err := readMembershipSource(ctx, tx, source)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil {
				s.PreviousOrder = &prior
			}
		}
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	_, err = tx.ExecContext(ctx, `INSERT INTO recharge_membership_snapshots
   (order_id,order_no,user_id,prior_source_order_no,changed,snapshot_payload,snapshot_sha256)
   VALUES(?,?,?,?,?,?,?)`, order.ID, order.OrderNo, order.UserID, source, s.Changed, raw, digest[:])
	return err
}

const (
	membershipMissing    = "membership_snapshot_missing"
	membershipMismatch   = "membership_snapshot_mismatch"
	membershipChanged    = "membership_changed"
	membershipSuperseded = "membership_superseded"
	membershipUnverified = "membership_previous_unverified"
)

// Absence of a row is a historical evidence gap. A missing table or failed
// query is an infrastructure failure and must roll back the transaction.
func loadRechargeMembershipSnapshot(ctx context.Context, db SQLRowQueryer, order rechargeMembershipOrder) (*rechargeMembershipSnapshot, string, error) {
	var raw, digest []byte
	var userID int64
	var no, source string
	var changed bool
	err := db.QueryRowContext(ctx, `SELECT order_no,user_id,prior_source_order_no,changed,snapshot_payload,snapshot_sha256
    FROM recharge_membership_snapshots WHERE order_id=?`, order.ID).Scan(&no, &userID, &source, &changed, &raw, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, membershipMissing, nil
	}
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	var s rechargeMembershipSnapshot
	if !bytes.Equal(sum[:], digest) || json.Unmarshal(raw, &s) != nil || s.Version != 1 || s.Order != order ||
		no != order.OrderNo || userID != order.UserID || s.Changed != changed || s.After == nil || s.After.ID <= 0 ||
		s.After.UserID != userID || s.After.Status != "active" || changed == sameMembership(s.Before, s.After) ||
		(changed && s.After.SourceOrderNo != order.OrderNo) || (!changed && !IsLifetimeMembership(s.After)) ||
		(s.Before == nil && (source != "" || s.PreviousOrder != nil)) ||
		(s.Before != nil && (s.Before.SourceOrderNo != source || s.Before.UserID != userID || s.Before.ID != s.After.ID || s.PreviousLegacy)) {
		return nil, membershipMismatch, nil
	}
	return &s, "", nil
}

type RechargeMembershipRecovery struct {
	Plan, ReviewReason string
	Current, Restore   *UserMembership
	restoreLegacy      bool
}

func (r *RechargeMembershipRecovery) review(reason string) *RechargeMembershipRecovery {
	r.Plan = "manual_review"
	if reason == membershipSuperseded {
		r.Plan = "skipped_superseded"
	}
	r.ReviewReason = reason
	return r
}

func (m *UserOrderModel) PreviewRechargeMembershipRecovery(ctx context.Context, order *UserOrder) (*RechargeMembershipRecovery, error) {
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	o := rechargeMembershipOrder{ID: order.ID, OrderNo: order.OrderNo, UserID: order.UserID, Type: order.Type, OrderCategory: order.OrderCategory, PayChannel: order.PayChannel, Amount: order.Amount, AmountFen: order.AmountFen}
	result, err := planRechargeMembershipRecovery(ctx, tx, o, false)
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

func readMembershipSource(ctx context.Context, db SQLRowQueryer, no string) (rechargeMembershipOrder, string, int, error) {
	var o rechargeMembershipOrder
	var status string
	var version int
	err := db.QueryRowContext(ctx, `SELECT id,user_id,order_no,type,order_category,COALESCE(pay_channel,''),amount,COALESCE(amount_fen,0),status,settlement_version
    FROM user_orders WHERE order_no=?`, no).Scan(&o.ID, &o.UserID, &o.OrderNo, &o.Type, &o.OrderCategory, &o.PayChannel, &o.Amount, &o.AmountFen, &status, &version)
	return o, status, version, err
}

// All settlements and refunds lock their own order and then the membership.
// Reading other orders without taking their locks avoids an A↔B deadlock. A
// concurrent refund of A cannot finish until we release this membership.
func planRechargeMembershipRecovery(ctx context.Context, db SQLRowQueryer, o rechargeMembershipOrder, lock bool) (*RechargeMembershipRecovery, error) {
	current, err := readRechargeMembership(ctx, db, o.UserID, lock)
	if err != nil {
		return nil, err
	}
	r := &RechargeMembershipRecovery{Current: current}
	s, reason, err := loadRechargeMembershipSnapshot(ctx, db, o)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		return r.review(reason), nil
	}
	if !sameMembership(current, s.After) {
		if current != nil && current.SourceOrderNo != "" && current.SourceOrderNo != o.OrderNo {
			next, status, version, err := readMembershipSource(ctx, db, current.SourceOrderNo)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if err == nil && next.UserID == o.UserID && next.OrderNo == current.SourceOrderNo && status == "success" && version == RechargeSettlementVersionAtomic {
				subsequent, _, err := loadRechargeMembershipSnapshot(ctx, db, next)
				if err != nil {
					return nil, err
				}
				if subsequent != nil && sameMembership(current, subsequent.After) {
					return r.review(membershipSuperseded), nil
				}
			}
		}
		return r.review(membershipChanged), nil
	}

	// A later paid order can leave a permanent membership unchanged. Do not
	// remove that credential under an independently paid, still-active order.
	if IsLifetimeMembership(current) {
		var dependent bool
		err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM recharge_membership_snapshots s
     JOIN user_orders o ON o.id=s.order_id AND o.user_id=s.user_id AND o.order_no=s.order_no
     WHERE s.user_id=? AND s.prior_source_order_no=? AND s.changed=0 AND s.order_id<>?
       AND o.status IN ('success','refunding'))`, o.UserID, current.SourceOrderNo, o.ID).Scan(&dependent)
		if err != nil {
			return nil, err
		}
		if dependent && s.Changed {
			return r.review(membershipSuperseded), nil
		}
		if dependent && !s.Changed {
			r.Plan = "unchanged"
			return r, nil
		}
	}

	// Skip refunded ancestors only when their immutable after-image exactly
	// matches the next order's before-image. Never infer a plan from expiry.
	visited := map[int64]bool{}
	for {
		if visited[s.Order.ID] {
			return r.review(membershipUnverified), nil
		}
		visited[s.Order.ID] = true
		prior := s.Before
		if prior == nil {
			r.Plan = "revoke"
			if s.PreviousLegacy {
				r.Plan = "restored_prev"
				r.restoreLegacy = true
			}
			return r, nil
		}
		if prior.Status == "active" && prior.SourceOrderNo != "" {
			previous, status, version, err := readMembershipSource(ctx, db, prior.SourceOrderNo)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			// An administrative grant may have a source label but no order.
			if s.PreviousOrder != nil || err == nil {
				if err != nil || s.PreviousOrder == nil || previous != *s.PreviousOrder || previous.UserID != o.UserID || previous.OrderNo != prior.SourceOrderNo || previous.Type != "recharge" || version == RechargeSettlementVersionManualReview {
					return r.review(membershipUnverified), nil
				}
				switch status {
				case "refunded":
					if !s.Changed {
						return r.review(membershipUnverified), nil
					}
					ancestor, _, err := loadRechargeMembershipSnapshot(ctx, db, previous)
					if err != nil {
						return nil, err
					}
					if ancestor == nil || !ancestor.Changed || !sameMembership(ancestor.After, prior) {
						return r.review(membershipUnverified), nil
					}
					s = ancestor
					continue
				case "success", "refunding":
				default:
					return r.review(membershipUnverified), nil
				}
			}
		}
		if !s.Changed {
			r.Plan = "unchanged"
			return r, nil
		}
		r.Plan = "restored_prev"
		r.Restore = prior
		return r, nil
	}
}

func applyRechargeMembershipRecovery(ctx context.Context, tx *sql.Tx, r *RechargeMembershipRecovery) error {
	var result sql.Result
	var err error
	switch r.Plan {
	case "unchanged", "manual_review", "skipped_superseded":
		return nil
	case "revoke":
		result, err = tx.ExecContext(ctx, `UPDATE user_memberships SET status='revoked',updated_at=NOW()
       WHERE id=? AND user_id=? AND source_order_no=? AND status='active'`, r.Current.ID, r.Current.UserID, r.Current.SourceOrderNo)
	case "restored_prev":
		if r.restoreLegacy {
			// The verified pre-grant state had no managed row. The historical
			// entitlement resolver will recheck its own live order on every read.
			result, err = tx.ExecContext(ctx, `DELETE FROM user_memberships WHERE id=? AND user_id=? AND source_order_no=? AND status='active'`, r.Current.ID, r.Current.UserID, r.Current.SourceOrderNo)
		} else {
			if r.Restore == nil {
				return ErrVirtualPayRefundConflict
			}
			return persistRechargeMembershipTx(ctx, tx, r.Restore)
		}
	default:
		return ErrVirtualPayRefundConflict
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrVirtualPayRefundConflict
	}
	return nil
}

func reclaimVirtualPayRefundMembership(ctx context.Context, tx *sql.Tx, order *virtualPayRefundOrder, external bool) (*RechargeMembershipRecovery, error) {
	r, err := planRechargeMembershipRecovery(ctx, tx, order.membershipOrder(), true)
	if err != nil {
		return nil, fmt.Errorf("plan membership refund: %w", err)
	}
	if err = applyRechargeMembershipRecovery(ctx, tx, r); err != nil {
		return nil, fmt.Errorf("apply membership refund: %w", err)
	}
	if r.ReviewReason != "" && !external {
		// Under the same order lock as the terminal transition. Repeated
		// finalized callbacks cannot create a second review.
		_, err = tx.ExecContext(ctx, `INSERT INTO support_tickets(user_id,type,source_type,source_id,title,content,priority,status,created_by,source_payload)
      VALUES(?,'order','membership_refund',?,?,?,'high','open','system:membership_refund',
             JSON_OBJECT('order_no',?,'user_id',?,'review_reason',?))`, order.UserID, order.OrderNo,
			"退款会员权益待核对："+order.OrderNo, "本单退款已确认。会员权益没有自动改动，请核对变更前后权益和后续订单。此工单只核对会员权益，不得再次退款或扣减灵石。",
			order.OrderNo, order.UserID, r.ReviewReason)
		if err != nil {
			return nil, fmt.Errorf("record membership refund review: %w", err)
		}
	}
	return r, nil
}
