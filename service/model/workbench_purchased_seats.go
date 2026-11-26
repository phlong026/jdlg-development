package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// UpdatePurchasedSeats serializes capacity changes with SetMember. Audit and
// capacity updates commit together so a successful change always has a history record.
func (m *WorkbenchOrganizationModel) UpdatePurchasedSeats(ctx context.Context, orgID, operatorID int64, expected, purchased int) (WorkbenchOrganization, error) {
	var organization WorkbenchOrganization
	if operatorID <= 0 {
		return organization, &WorkbenchValidationError{"缺少操作人"}
	}
	if min(expected, purchased) < 0 || max(expected, purchased) > maxWorkbenchPurchasedSeats {
		return organization, &WorkbenchValidationError{"加购名额应为有效的非负整数"}
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return organization, fmt.Errorf("begin purchased seats update: %w", err)
	}
	defer tx.Rollback()
	const organizationByID = `SELECT ` + workbenchOrganizationColumns + ` FROM workbench_organizations o WHERE o.id=?`
	// Acquire the row lock before measuring usage. A member update already
	// holding the lock must commit before the subsequent count is evaluated.
	var lockedID int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM workbench_organizations WHERE id=? FOR UPDATE`, orgID).Scan(&lockedID)
	if errors.Is(err, sql.ErrNoRows) {
		return organization, ErrWorkbenchOrganizationNotFound
	}
	if err != nil {
		return organization, fmt.Errorf("lock institution for purchased seats: %w", err)
	}
	organization, err = scanWorkbenchOrganization(tx.QueryRowContext(ctx, organizationByID, lockedID), time.Now())
	if err != nil {
		return organization, fmt.Errorf("read current purchased seats and usage: %w", err)
	}
	if organization.UnlimitedSeats {
		return organization, ErrWorkbenchUnlimitedCapacity
	}
	previous := organization.PurchasedSeats
	if purchased == previous {
		return organization, nil
	}
	if expected != previous {
		return organization, ErrWorkbenchCapacityChanged
	}
	if workbenchSeatLimit(false, purchased) < organization.UsedSeats {
		return organization, ErrWorkbenchCapacityBelowUsed
	}
	if _, err = tx.ExecContext(ctx, `UPDATE workbench_organizations SET purchased_seats=? WHERE id=?`, purchased, lockedID); err != nil {
		return organization, fmt.Errorf("update purchased seats: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workbench_organization_seat_changes
 (organization_id,previous_purchased_seats,purchased_seats,operator_user_id) VALUES(?,?,?,?)`, lockedID, previous, purchased, operatorID); err != nil {
		return organization, fmt.Errorf("record purchased seats adjustment: %w", err)
	}
	organization, err = scanWorkbenchOrganization(tx.QueryRowContext(ctx, organizationByID, lockedID), time.Now())
	if err != nil {
		return organization, fmt.Errorf("read adjusted purchased seats: %w", err)
	}
	return organization, tx.Commit()
}

func (m *WorkbenchOrganizationModel) RecentSeatChanges(ctx context.Context, orgID int64) ([]WorkbenchSeatChange, error) {
	rows, err := m.DB.QueryContext(ctx, `SELECT previous_purchased_seats,purchased_seats,operator_user_id,created_at
 FROM workbench_organization_seat_changes WHERE organization_id=? ORDER BY id DESC LIMIT 10`, orgID)
	if err != nil {
		return nil, fmt.Errorf("list purchased seats history: %w", err)
	}
	defer rows.Close()
	changes := []WorkbenchSeatChange{}
	for rows.Next() {
		var change WorkbenchSeatChange
		if err := rows.Scan(&change.PreviousPurchasedSeats, &change.PurchasedSeats, &change.OperatorUserID, &change.CreatedAt); err != nil {
			return nil, err
		}
		changes = append(changes, change)
	}
	return changes, rows.Err()
}
