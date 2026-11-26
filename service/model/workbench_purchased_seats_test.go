package model

import (
	"context"
	"errors"
	"testing"
)

func TestWorkbenchAuthorizationMySQLPurchasedSeatsFollowInstitution(t *testing.T) {
	db := workbenchAuthorizationTestDB(t)
	m := NewWorkbenchOrganizationModel(db)
	ctx := context.Background()
	regular := createWorkbenchTestOrganization(t, m, "普通机构")
	unlimited := createWorkbenchTestOrganization(t, m, "不限名额机构")
	if _, err := db.Exec(`UPDATE workbench_organizations SET unlimited_seats=TRUE WHERE id=?`, unlimited.ID); err != nil {
		t.Fatal(err)
	}
	for id := int64(1); id <= 10; id++ {
		if err := m.SetMember(ctx, regular.ID, id, true, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.SetMember(ctx, regular.ID, 11, true, true); !errors.Is(err, ErrWorkbenchSeatLimit) {
		t.Fatalf("default cap: %v", err)
	}
	if _, err := m.UpdatePurchasedSeats(ctx, unlimited.ID, 99, 0, 1); !errors.Is(err, ErrWorkbenchUnlimitedCapacity) {
		t.Fatalf("unlimited institution accepted purchased seats: %v", err)
	}
	expanded, err := m.UpdatePurchasedSeats(ctx, regular.ID, 99, 0, 1)
	if err != nil || expanded.PurchasedSeats != 1 || expanded.SeatLimit != 11 || expanded.RemainingSeats != 1 {
		t.Fatalf("capacity after purchase: %+v %v", expanded, err)
	}
	if err := m.SetMember(ctx, regular.ID, 11, true, true); err != nil {
		t.Fatal(err)
	}
	if err := m.SetMember(ctx, regular.ID, 12, true, true); !errors.Is(err, ErrWorkbenchSeatLimit) {
		t.Fatalf("expanded cap: %v", err)
	}
	after, err := ResolveWorkbenchAuthorization(ctx, db, 11, expanded.ExpiresAt)
	if err != nil || after.Allowed || after.SeatLimit != 11 || after.Status != "expired" {
		t.Fatalf("expiry of purchased seat: %+v %v", after, err)
	}
	if _, err := m.UpdatePurchasedSeats(ctx, regular.ID, 99, 0, 2); !errors.Is(err, ErrWorkbenchCapacityChanged) {
		t.Fatalf("stale adjustment: %v", err)
	}
	if _, err := m.UpdatePurchasedSeats(ctx, regular.ID, 99, 1, 0); !errors.Is(err, ErrWorkbenchCapacityBelowUsed) {
		t.Fatalf("adjustment below usage: %v", err)
	}
	if _, err := m.UpdatePurchasedSeats(ctx, regular.ID, 99, 0, 1); err != nil {
		t.Fatalf("request retry: %v", err)
	}
	history, err := m.RecentSeatChanges(ctx, regular.ID)
	if err != nil || len(history) != 1 || history[0].PreviousPurchasedSeats != 0 || history[0].PurchasedSeats != 1 || history[0].OperatorUserID != 99 || history[0].CreatedAt.IsZero() {
		t.Fatalf("purchase audit: %+v %v", history, err)
	}
	if err := m.SetMember(ctx, regular.ID, 11, false, false); err != nil {
		t.Fatal(err)
	}
	reset, err := m.UpdatePurchasedSeats(ctx, regular.ID, 99, 1, 0)
	if err != nil || reset.SeatLimit != 10 || reset.UsedSeats != 10 {
		t.Fatalf("capacity correction: %+v %v", reset, err)
	}
}

func TestWorkbenchAuthorizationMySQLPurchasedSeatsConcurrentAndAtomic(t *testing.T) {
	db := workbenchAuthorizationTestDB(t)
	m := NewWorkbenchOrganizationModel(db)
	ctx := context.Background()
	regular := createWorkbenchTestOrganization(t, m, "并发扩容")
	ready := make(chan struct{})
	results := make(chan error, 2)
	for _, purchased := range []int{1, 2} {
		go func(seats int) {
			<-ready
			_, err := m.UpdatePurchasedSeats(ctx, regular.ID, 99, 0, seats)
			results <- err
		}(purchased)
	}
	close(ready)
	successful := 0
	for range 2 {
		err := <-results
		if err == nil {
			successful++
		} else if !errors.Is(err, ErrWorkbenchCapacityChanged) {
			t.Fatal(err)
		}
	}
	history, err := m.RecentSeatChanges(ctx, regular.ID)
	if err != nil || successful != 1 || len(history) != 1 {
		t.Fatalf("concurrent capacity audit: %d %+v %v", successful, history, err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_seat_history BEFORE INSERT ON workbench_organization_seat_changes
 FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test seat history write failure'`); err != nil {
		t.Fatal(err)
	}
	before := history[0].PurchasedSeats
	if _, err := m.UpdatePurchasedSeats(ctx, regular.ID, 99, before, before+1); err == nil {
		t.Fatal("adjustment with failed audit committed")
	}
	after, err := m.Get(ctx, regular.ID)
	if err != nil || after.PurchasedSeats != before {
		t.Fatalf("quota survived audit error: %+v %v", after, err)
	}
}
