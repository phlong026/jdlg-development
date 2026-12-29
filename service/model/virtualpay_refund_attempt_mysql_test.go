package model

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"service/internal/testmysql"
)

func virtualPayRefundRequest(orderNo, refundID string, fee int64) []byte {
	return []byte(fmt.Sprintf(`{"order_id":%q,"refund_order_id":%q,"left_fee":%d,"refund_fee":%d}`, orderNo, refundID, fee, fee))
}

func virtualPayRefundReserveOptions(providerOrderID string, previousRefundID ...string) VirtualPayRefundReserveOptions {
	options := VirtualPayRefundReserveOptions{ProviderOrderID: providerOrderID}
	if len(previousRefundID) > 0 {
		options.PreviousRefundID = previousRefundID[0]
	}
	return options
}

func resetVirtualPayRefundAttemptTables(t *testing.T) *UserOrderModel {
	t.Helper()
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	for _, statement := range []string{
		`DROP TRIGGER IF EXISTS reject_refund_attempt_ledger`,
		`DROP TABLE IF EXISTS virtualpay_refund_attempts`,
		`DROP TABLE IF EXISTS xpay_message_logs`,
		`DROP TABLE IF EXISTS stone_records`,
		`DROP TABLE IF EXISTS user_orders`,
		`DROP TABLE IF EXISTS users`,
		`CREATE TABLE users (id BIGINT UNSIGNED PRIMARY KEY, stones BIGINT UNSIGNED NOT NULL) ENGINE=InnoDB`,
		`CREATE TABLE user_orders (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
			user_id BIGINT UNSIGNED NOT NULL,
			order_no VARCHAR(64) NOT NULL UNIQUE,
			type VARCHAR(32) NOT NULL,
			order_category VARCHAR(32) NOT NULL DEFAULT '',
			amount BIGINT NOT NULL,
			status VARCHAR(32) NOT NULL,
			pay_channel VARCHAR(16) NOT NULL,
			pay_mode VARCHAR(32) NOT NULL DEFAULT '',
			openid VARCHAR(64) NULL,amount_fen BIGINT NULL,xpay_env TINYINT UNSIGNED NULL,
settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0,
			completed_at DATETIME NULL,
            xpay_refund_id VARCHAR(64) NULL,
			xpay_refund_wx_id VARCHAR(128) NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
		`CREATE TABLE stone_records (
			id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
			user_id BIGINT UNSIGNED NOT NULL,
			type VARCHAR(32) NOT NULL,
			amount BIGINT UNSIGNED NOT NULL,
			scene_desc VARCHAR(255) NOT NULL DEFAULT '',
			remark VARCHAR(255) NOT NULL DEFAULT '',
			template_id BIGINT UNSIGNED NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		) ENGINE=InnoDB`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("fixture statement failed: %v", err)
		}
	}
	m := NewUserOrderModel(db)
	testmysql.InstallRechargeMembershipSnapshots(t, db)
	if err := NewSupportTicketModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := m.InitVirtualPayRefundAttemptTable(); err != nil {
		t.Fatal(err)
	}
	if err := NewXPayMessageLogModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	return m
}

func insertRefundableVirtualPayOrder(t *testing.T, m *UserOrderModel, orderNo string, userID, stones, amount int64) int64 {
	t.Helper()
	if _, err := m.DB.Exec(`INSERT INTO users(id, stones) VALUES(?, ?)`, userID, stones); err != nil {
		t.Fatal(err)
	}
	result, err := m.DB.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,settlement_version)
		VALUES(? ,?, 'recharge', 'recharge', ?, 'success', 'virtualpay', 'short_series_coin', ?)`,
		userID, orderNo, amount, RechargeSettlementVersionAtomic)
	if err != nil {
		t.Fatal(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestReserveVirtualPayRefundCommitsEvidenceWalletLedgerAndOrderOnce(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-once", 41, 250, 100)
	requestJSON := virtualPayRefundRequest("refund-once", "RF-once", 1000)

	created, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-once", requestJSON, virtualPayRefundReserveOptions("WX-pay-once"))
	if err != nil {
		t.Fatal(err)
	}
	if !created.Created || created.Status != VirtualPayRefundStatusReserved || created.ProviderOrderID != "WX-pay-once" || created.PreviousStones != 250 || created.RemainingStones != 150 || !bytes.Equal(created.RequestJSON, requestJSON) {
		t.Fatalf("unexpected created attempt: %+v", created)
	}

	repeated, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-other", []byte(`{"different":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if repeated.Created || repeated.ID != created.ID || repeated.RefundID != "RF-once" || !bytes.Equal(repeated.RequestJSON, requestJSON) {
		t.Fatalf("duplicate request did not reuse immutable evidence: %+v", repeated)
	}

	var stones, attempts, ledgers int64
	var status, refundID string
	if err := m.DB.QueryRow(`SELECT stones FROM users WHERE id=41`).Scan(&stones); err != nil {
		t.Fatal(err)
	}
	if err := m.DB.QueryRow(`SELECT COUNT(*) FROM virtualpay_refund_attempts WHERE order_id=?`, orderID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if err := m.DB.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE user_id=41 AND type='refund_deduct' AND amount=100`).Scan(&ledgers); err != nil {
		t.Fatal(err)
	}
	if err := m.DB.QueryRow(`SELECT status,COALESCE(xpay_refund_id,'') FROM user_orders WHERE id=?`, orderID).Scan(&status, &refundID); err != nil {
		t.Fatal(err)
	}
	if stones != 150 || attempts != 1 || ledgers != 1 || status != "refunding" || refundID != "RF-once" {
		t.Fatalf("inconsistent reservation: stones=%d attempts=%d ledgers=%d status=%q refund=%q", stones, attempts, ledgers, status, refundID)
	}
}

func TestReserveVirtualPayRefundSerializesConcurrentRequests(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-race", 42, 300, 100)

	var wg sync.WaitGroup
	results := make(chan *VirtualPayRefundAttempt, 12)
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			refundID := "RF-race-" + string(rune('a'+n))
			attempt, err := m.ReserveVirtualPayRefund(context.Background(), orderID, refundID, virtualPayRefundRequest("refund-race", refundID, 1000), virtualPayRefundReserveOptions("WX-pay-race"))
			if err != nil {
				errs <- err
				return
			}
			results <- attempt
		}(i)
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent reserve failed: %v", err)
	}
	var firstID int64
	createdCount := 0
	for attempt := range results {
		if firstID == 0 {
			firstID = attempt.ID
		}
		if attempt.ID != firstID {
			t.Fatalf("multiple attempts created: first=%d current=%d", firstID, attempt.ID)
		}
		if attempt.Created {
			createdCount++
		}
	}
	var stones, ledgers int64
	_ = m.DB.QueryRow(`SELECT stones FROM users WHERE id=42`).Scan(&stones)
	_ = m.DB.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE user_id=42 AND type='refund_deduct'`).Scan(&ledgers)
	if createdCount != 1 || stones != 200 || ledgers != 1 {
		t.Fatalf("concurrent reservation duplicated money movement: created=%d stones=%d ledgers=%d", createdCount, stones, ledgers)
	}
}

func TestReleaseVirtualPayRefundRestoresOnceAndRejectsStaleReceipt(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-release", 43, 250, 100)
	first, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-first", virtualPayRefundRequest("refund-release", "RF-first", 1000), virtualPayRefundReserveOptions("WX-pay-release"))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.ReleaseVirtualPayRefund(context.Background(), orderID, first.RefundID, "provider explicitly rejected"); err != nil {
		t.Fatal(err)
	}
	if err = m.ReleaseVirtualPayRefund(context.Background(), orderID, first.RefundID, "duplicate rejection"); err != nil {
		t.Fatal(err)
	}
	blocked, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-second", []byte(`{"attempt":2}`))
	if err != nil || blocked.Created || blocked.ID != first.ID || blocked.Status != VirtualPayRefundStatusReleased {
		t.Fatalf("released attempt was replaced without explicit handoff: attempt=%+v err=%v", blocked, err)
	}
	blocked, err = m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-second", []byte(`{"attempt":2}`), virtualPayRefundReserveOptions("WX-pay-release", "RF-stale"))
	if err != nil || blocked.Created || blocked.ID != first.ID {
		t.Fatalf("mismatched handoff replaced released attempt: attempt=%+v err=%v", blocked, err)
	}
	second, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-second", virtualPayRefundRequest("refund-release", "RF-second", 1000), virtualPayRefundReserveOptions("WX-pay-release", first.RefundID))
	if err != nil {
		t.Fatal(err)
	}
	if exact, exactErr := m.GetVirtualPayRefundAttemptByID(context.Background(), orderID, first.RefundID); exactErr != nil || exact.ID != first.ID || exact.Status != VirtualPayRefundStatusReleased {
		t.Fatalf("exact delayed-response lookup selected wrong attempt: attempt=%+v err=%v", exact, exactErr)
	}
	if err = m.MarkVirtualPayRefundAccepted(context.Background(), orderID, first.RefundID, "WX-old", "WX-pay-old"); !errors.Is(err, ErrVirtualPayRefundStaleAttempt) {
		t.Fatalf("stale acceptance should be rejected, got %v", err)
	}
	if err = m.ReleaseVirtualPayRefund(context.Background(), orderID, first.RefundID, "late rejection"); !errors.Is(err, ErrVirtualPayRefundStaleAttempt) {
		t.Fatalf("stale release should be rejected, got %v", err)
	}
	if err = m.MarkVirtualPayRefundAccepted(context.Background(), orderID, second.RefundID, "WX-second", "WX-pay-release"); err != nil {
		t.Fatal(err)
	}

	var stones, deducts, restores int64
	var orderRefund string
	_ = m.DB.QueryRow(`SELECT stones FROM users WHERE id=43`).Scan(&stones)
	_ = m.DB.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE user_id=43 AND type='refund_deduct'`).Scan(&deducts)
	_ = m.DB.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE user_id=43 AND type='refund_restore'`).Scan(&restores)
	_ = m.DB.QueryRow(`SELECT COALESCE(xpay_refund_id,'') FROM user_orders WHERE id=?`, orderID).Scan(&orderRefund)
	if stones != 150 || deducts != 2 || restores != 1 || orderRefund != "RF-second" {
		t.Fatalf("stale receipt changed current attempt: stones=%d deducts=%d restores=%d orderRefund=%q", stones, deducts, restores, orderRefund)
	}
}

func TestVirtualPayRefundRetryRequiresExplicitClaimAndSerializesWorkers(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-retry", 45, 250, 100)
	attempt, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-retry", virtualPayRefundRequest("refund-retry", "RF-retry", 1000), virtualPayRefundReserveOptions("WX-pay-retry"))
	if err != nil {
		t.Fatal(err)
	}
	expected := &UserOrder{ID: orderID, OrderNo: "refund-retry", UserID: 45, Type: "recharge", OrderCategory: "recharge", Amount: 100, PayChannel: "virtualpay", PayMode: "short_series_coin", Status: "refunding", SettlementVersion: RechargeSettlementVersionAtomic}
	claimed, err := m.ClaimVirtualPayRefundRetry(context.Background(), expected, attempt.RefundID)
	if err != nil || claimed {
		t.Fatalf("reserved attempt must not be resent without explicit retryable state: claimed=%v err=%v", claimed, err)
	}
	if err = m.SetVirtualPayRefundRetryable(context.Background(), orderID, attempt.RefundID); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	claims := make(chan bool, 10)
	errs := make(chan error, 10)
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, claimErr := m.ClaimVirtualPayRefundRetry(context.Background(), expected, attempt.RefundID)
			claims <- ok
			errs <- claimErr
		}()
	}
	wg.Wait()
	close(claims)
	close(errs)
	claimedCount := 0
	for ok := range claims {
		if ok {
			claimedCount++
		}
	}
	for claimErr := range errs {
		if claimErr != nil {
			t.Fatal(claimErr)
		}
	}
	got, err := m.GetVirtualPayRefundAttempt(context.Background(), orderID)
	if err != nil {
		t.Fatal(err)
	}
	if claimedCount != 1 || got.Status != VirtualPayRefundStatusReserved || !bytes.Equal(got.RequestJSON, attempt.RequestJSON) {
		t.Fatalf("retry claim was not exclusive: claimed=%d attempt=%+v", claimedCount, got)
	}
}

func TestAcceptedVirtualPayRefundPersistsProviderPairAndCannotBeReleased(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-accepted", 46, 250, 100)
	attempt, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-accepted", virtualPayRefundRequest("refund-accepted", "RF-accepted", 1000), virtualPayRefundReserveOptions("WX-pay-accepted"))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.MarkVirtualPayRefundAccepted(context.Background(), orderID, attempt.RefundID, "WX-refund", "WX-pay-accepted"); err != nil {
		t.Fatal(err)
	}
	if err = m.MarkVirtualPayRefundAccepted(context.Background(), orderID, attempt.RefundID, "WX-refund", "WX-pay-accepted"); err != nil {
		t.Fatalf("duplicate acceptance must be idempotent: %v", err)
	}
	if err = m.ReleaseVirtualPayRefund(context.Background(), orderID, attempt.RefundID, "late rejected response"); !errors.Is(err, ErrVirtualPayRefundConflict) {
		t.Fatalf("accepted attempt was released by late response: %v", err)
	}
	got, err := m.GetVirtualPayRefundAttempt(context.Background(), orderID)
	if err != nil {
		t.Fatal(err)
	}
	var stones, restores int64
	_ = m.DB.QueryRow(`SELECT stones FROM users WHERE id=46`).Scan(&stones)
	_ = m.DB.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE user_id=46 AND type='refund_restore'`).Scan(&restores)
	if got.Status != VirtualPayRefundStatusAccepted || got.ProviderRefundID != "WX-refund" || got.ProviderOrderID != "WX-pay-accepted" || stones != 150 || restores != 0 {
		t.Fatalf("acceptance evidence changed: attempt=%+v stones=%d restores=%d", got, stones, restores)
	}
}

func TestMarkVirtualPayRefundAcceptedAfterSuccessCallback(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-callback-first", 47, 250, 100)
	attempt, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-callback", virtualPayRefundRequest("refund-callback-first", "RF-callback", 1000), virtualPayRefundReserveOptions("WX-pay-callback"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.DB.Exec(`UPDATE user_orders SET status='refunded',xpay_refund_wx_id='WX-callback' WHERE id=?`, orderID); err != nil {
		t.Fatal(err)
	}
	if err = m.MarkVirtualPayRefundAccepted(context.Background(), orderID, attempt.RefundID, "WX-callback", "WX-pay-callback"); err != nil {
		t.Fatalf("callback-first acceptance was lost: %v", err)
	}
	got, err := m.GetVirtualPayRefundAttempt(context.Background(), orderID)
	if err != nil || got.Status != VirtualPayRefundStatusAccepted || got.ProviderOrderID != "WX-pay-callback" {
		t.Fatalf("callback-first evidence not persisted: attempt=%+v err=%v", got, err)
	}
}

// Use a real 100-stone credit for the original 250-stone fixture. This
// exercises the same snapshot and ledger as a live grant.
func insertSettledMembershipOrder(t *testing.T, m *UserOrderModel, no string, uid int64) int64 {
	t.Helper()
	if err := NewMembershipPlanModel(m.DB).InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DB.Exec("INSERT INTO membership_plans(plan_code,title,recharge_amount_fen,duration_days) VALUES('month','月卡',1000,30)"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DB.Exec("INSERT INTO users(id,stones) VALUES(?,150)", uid); err != nil {
		t.Fatal(err)
	}
	result, err := m.DB.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,pay_mode,settlement_version)
  VALUES(?,?,'recharge','recharge',100,'pending','virtualpay','short_series_coin',?)`, uid, no, RechargeSettlementVersionAtomicEligible)
	if err != nil {
		t.Fatal(err)
	}
	orderID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = SettleRechargeOrder(m.DB, RechargeSettlementInput{OrderNo: no, PayChannel: "virtualpay", AmountFen: 1000}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return orderID
}

func TestCompleteVirtualPayRefundCommitsMembershipOrderAndAttemptTogether(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	if err := NewUserMembershipModel(m.DB).InitTable(); err != nil {
		t.Fatal(err)
	}
	orderID := insertSettledMembershipOrder(t, m, "refund-complete", 48)
	attempt, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-complete", virtualPayRefundRequest("refund-complete", "RF-complete", 1000), virtualPayRefundReserveOptions("WX-payment-complete"))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.MarkVirtualPayRefundAccepted(context.Background(), orderID, attempt.RefundID, "WX-complete", "WX-payment-complete"); err != nil {
		t.Fatal(err)
	}
	if err = m.CompleteVirtualPayRefund(context.Background(), orderID, attempt.RefundID, ""); err != nil {
		t.Fatal(err)
	}
	if err = m.CompleteVirtualPayRefund(context.Background(), orderID, attempt.RefundID, ""); err != nil {
		t.Fatalf("duplicate completion must be idempotent: %v", err)
	}
	if err = m.MarkVirtualPayRefundAccepted(context.Background(), orderID, attempt.RefundID, "WX-complete", "WX-payment-complete"); err != nil {
		t.Fatalf("late accepted response must fill original provider order id: %v", err)
	}
	repeated, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-new", []byte(`{"different":true}`))
	if err != nil || repeated.Created || repeated.ID != attempt.ID {
		t.Fatalf("completed order must return persisted attempt: attempt=%+v err=%v", repeated, err)
	}
	var orderStatus, membershipStatus string
	_ = m.DB.QueryRow(`SELECT status FROM user_orders WHERE id=?`, orderID).Scan(&orderStatus)
	_ = m.DB.QueryRow(`SELECT status FROM user_memberships WHERE user_id=48`).Scan(&membershipStatus)
	got, err := m.GetVirtualPayRefundAttempt(context.Background(), orderID)
	if err != nil || orderStatus != "refunded" || membershipStatus != "revoked" || got.Status != VirtualPayRefundStatusCompleted || got.ProviderRefundID != "WX-complete" || got.ProviderOrderID != "WX-payment-complete" {
		t.Fatalf("completion was not atomic: order=%q membership=%q attempt=%+v err=%v", orderStatus, membershipStatus, got, err)
	}
}

func TestMerchantOnlyCompletionCanBeEnrichedByAcceptedResponse(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	if err := NewUserMembershipModel(m.DB).InitTable(); err != nil {
		t.Fatal(err)
	}
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-merchant-only", 51, 250, 100)
	attempt, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-merchant-only", virtualPayRefundRequest("refund-merchant-only", "RF-merchant-only", 1000), virtualPayRefundReserveOptions("WX-pay-merchant-only"))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.CompleteVirtualPayRefund(context.Background(), orderID, attempt.RefundID, ""); err != nil {
		t.Fatalf("merchant-only success receipt should complete: %v", err)
	}
	if err = m.MarkVirtualPayRefundAccepted(context.Background(), orderID, attempt.RefundID, "WX-late-refund", "WX-pay-merchant-only"); err != nil {
		t.Fatalf("late accepted response should enrich completed evidence: %v", err)
	}
	got, err := m.GetVirtualPayRefundAttemptByID(context.Background(), orderID, attempt.RefundID)
	if err != nil {
		t.Fatal(err)
	}
	var orderProviderID string
	_ = m.DB.QueryRow(`SELECT COALESCE(xpay_refund_wx_id,'') FROM user_orders WHERE id=?`, orderID).Scan(&orderProviderID)
	if got.Status != VirtualPayRefundStatusCompleted || got.ProviderRefundID != "WX-late-refund" || got.ProviderOrderID != "WX-pay-merchant-only" || orderProviderID != "WX-late-refund" {
		t.Fatalf("late provider evidence not persisted: attempt=%+v orderProviderID=%q", got, orderProviderID)
	}
}

func TestMerchantOnlyFinalFailureReleasesMatchingAttempt(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-merchant-fail", 52, 250, 100)
	attempt, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-merchant-fail", virtualPayRefundRequest("refund-merchant-fail", "RF-merchant-fail", 1000), virtualPayRefundReserveOptions("WX-pay-merchant-fail"))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.FailVirtualPayRefund(context.Background(), orderID, attempt.RefundID, "", "verified merchant-only final failure"); err != nil {
		t.Fatalf("merchant-only final failure should release: %v", err)
	}
	var stones int64
	_ = m.DB.QueryRow(`SELECT stones FROM users WHERE id=52`).Scan(&stones)
	got, err := m.GetVirtualPayRefundAttemptByID(context.Background(), orderID, attempt.RefundID)
	if err != nil || stones != 250 || got.Status != VirtualPayRefundStatusReleased || got.ProviderRefundID != "" {
		t.Fatalf("merchant-only failure evidence changed unexpectedly: stones=%d attempt=%+v err=%v", stones, got, err)
	}
}

func TestPinnedVirtualPayRefundSuccessSurvivesBusinessFailureAndLateFailure(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	logs := NewXPayMessageLogModel(m.DB)
	if err := logs.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := NewUserMembershipModel(m.DB).InitTable(); err != nil {
		t.Fatal(err)
	}
	orderID := insertSettledMembershipOrder(t, m, "refund-pinned", 53)
	attempt, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-pinned", virtualPayRefundRequest("refund-pinned", "RF-pinned", 1000), virtualPayRefundReserveOptions("WX-pay-pinned"))
	if err != nil {
		t.Fatal(err)
	}
	successRaw := `{"ret_code":0,"mch_refund_id":"RF-pinned"}`
	if err = m.PinVirtualPayRefundSuccess(context.Background(), orderID, attempt.RefundID, "", "openid-53", successRaw); err != nil {
		t.Fatal(err)
	}
	if err = m.MarkVirtualPayRefundAccepted(context.Background(), orderID, attempt.RefundID, "WX-refund-pinned", "WX-pay-pinned"); err != nil {
		t.Fatalf("late acceptance should enrich confirmed attempt: %v", err)
	}
	confirmed, err := m.GetVirtualPayRefundAttemptByID(context.Background(), orderID, attempt.RefundID)
	if err != nil || confirmed.Status != VirtualPayRefundStatusConfirmed || confirmed.ProviderRefundID != "WX-refund-pinned" || confirmed.ProviderOrderID != "WX-pay-pinned" {
		t.Fatalf("confirmed attempt was downgraded or not enriched: attempt=%+v err=%v", confirmed, err)
	}
	if _, err = m.DB.Exec(`CREATE TRIGGER reject_pinned_membership BEFORE UPDATE ON user_memberships FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture rejects pinned membership'`); err != nil {
		t.Fatal(err)
	}
	if err = m.CompleteVirtualPayRefund(context.Background(), orderID, attempt.RefundID, ""); err == nil {
		t.Fatal("expected temporary membership failure")
	}
	if err = logs.SaveVerifiedRefundReceipt("refund-pinned", "openid-late-failure", `{"ret_code":-1}`); err != nil {
		t.Fatal(err)
	}
	if err = m.FailVirtualPayRefund(context.Background(), orderID, attempt.RefundID, "", "late failure"); !errors.Is(err, ErrVirtualPayRefundConflict) {
		t.Fatalf("confirmed success was released: %v", err)
	}
	if err = m.SetVirtualPayRefundRetryable(context.Background(), orderID, attempt.RefundID); !errors.Is(err, ErrVirtualPayRefundConflict) {
		t.Fatalf("confirmed success became retryable: %v", err)
	}
	if _, err = m.DB.Exec(`DROP TRIGGER reject_pinned_membership`); err != nil {
		t.Fatal(err)
	}
	if err = m.PinVirtualPayRefundSuccess(context.Background(), orderID, attempt.RefundID, "", "openid-53", successRaw); err != nil {
		t.Fatalf("success replay pin must be idempotent: %v", err)
	}
	if err = m.CompleteVirtualPayRefund(context.Background(), orderID, attempt.RefundID, ""); err != nil {
		t.Fatal(err)
	}
	if err = logs.MarkVerifiedRefundProcessed("refund-pinned", "openid-53", successRaw); err != nil {
		t.Fatal(err)
	}
	got, err := m.GetVirtualPayRefundAttemptByID(context.Background(), orderID, attempt.RefundID)
	if err != nil || got.Status != VirtualPayRefundStatusCompleted {
		t.Fatalf("pinned success did not complete: attempt=%+v err=%v", got, err)
	}
	var raw string
	var processed, pinned bool
	if err = m.DB.QueryRow(`SELECT raw_payload,processed,pinned_success FROM xpay_message_logs WHERE event='xpay_refund_notify' AND out_trade_no='refund-pinned'`).Scan(&raw, &processed, &pinned); err != nil {
		t.Fatal(err)
	}
	if raw != successRaw || !processed || !pinned {
		t.Fatalf("success evidence was not stable: raw=%q processed=%v pinned=%v", raw, processed, pinned)
	}
}

func TestArchivedFailureHandoffReopensLogForNextSuccessfulAttempt(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	logs := NewXPayMessageLogModel(m.DB)
	if err := NewUserMembershipModel(m.DB).InitTable(); err != nil {
		t.Fatal(err)
	}
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-handoff", 54, 250, 100)
	first, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-handoff-1", virtualPayRefundRequest("refund-handoff", "RF-handoff-1", 1000), virtualPayRefundReserveOptions("WX-pay-handoff"))
	if err != nil {
		t.Fatal(err)
	}
	failureRaw := `{"ret_code":-1,"mch_refund_id":"RF-handoff-1"}`
	if err = m.FailVirtualPayRefund(context.Background(), orderID, first.RefundID, "", "verified final failure", failureRaw); err != nil {
		t.Fatal(err)
	}
	archived, err := m.GetVirtualPayRefundAttemptByID(context.Background(), orderID, first.RefundID)
	if err != nil || string(archived.FailureReceipt) != failureRaw || archived.Status != VirtualPayRefundStatusReleased {
		t.Fatalf("final failure was not archived: attempt=%+v err=%v", archived, err)
	}
	repeated, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-handoff-2", virtualPayRefundRequest("refund-handoff", "RF-handoff-2", 1000), virtualPayRefundReserveOptions("WX-pay-handoff"))
	if err != nil || repeated.Created || repeated.ID != first.ID {
		t.Fatalf("ordinary repeat bypassed explicit handoff: attempt=%+v err=%v", repeated, err)
	}
	second, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-handoff-2", virtualPayRefundRequest("refund-handoff", "RF-handoff-2", 1000), virtualPayRefundReserveOptions("WX-pay-handoff", first.RefundID))
	if err != nil || !second.Created {
		t.Fatalf("archived failure did not hand off: attempt=%+v err=%v", second, err)
	}
	var raw string
	var processed, pinned bool
	if err = m.DB.QueryRow(`SELECT COALESCE(raw_payload,''),processed,pinned_success FROM xpay_message_logs WHERE event='xpay_refund_notify' AND out_trade_no='refund-handoff'`).Scan(&raw, &processed, &pinned); err != nil {
		t.Fatal(err)
	}
	if raw != "" || processed || pinned {
		t.Fatalf("new attempt log slot was not reopened: raw=%q processed=%v pinned=%v", raw, processed, pinned)
	}
	if err = m.FailVirtualPayRefund(context.Background(), orderID, first.RefundID, "", "late old failure", `{"ret_code":-2}`); !errors.Is(err, ErrVirtualPayRefundStaleAttempt) {
		t.Fatalf("old failure closed new attempt: %v", err)
	}
	successRaw := `{"ret_code":0,"mch_refund_id":"RF-handoff-2"}`
	if err = m.PinVirtualPayRefundSuccess(context.Background(), orderID, second.RefundID, "WX-refund-handoff-2", "openid-54", successRaw); err != nil {
		t.Fatal(err)
	}
	if err = m.CompleteVirtualPayRefund(context.Background(), orderID, second.RefundID, "WX-refund-handoff-2"); err != nil {
		t.Fatal(err)
	}
	if err = logs.MarkVerifiedRefundProcessed("refund-handoff", "openid-54", successRaw); err != nil {
		t.Fatal(err)
	}
	if err = m.DB.QueryRow(`SELECT raw_payload,processed,pinned_success FROM xpay_message_logs WHERE event='xpay_refund_notify' AND out_trade_no='refund-handoff'`).Scan(&raw, &processed, &pinned); err != nil {
		t.Fatal(err)
	}
	if raw != successRaw || !processed || !pinned {
		t.Fatalf("new success was blocked by old failure log: raw=%q processed=%v pinned=%v", raw, processed, pinned)
	}
}

func TestCompleteVirtualPayRefundRollsBackWhenMembershipUpdateFails(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	if err := NewUserMembershipModel(m.DB).InitTable(); err != nil {
		t.Fatal(err)
	}
	orderID := insertSettledMembershipOrder(t, m, "refund-membership-fail", 49)
	attempt, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-membership-fail", virtualPayRefundRequest("refund-membership-fail", "RF-membership-fail", 1000), virtualPayRefundReserveOptions("WX-pay-membership-fail"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.DB.Exec(`CREATE TRIGGER reject_membership_reclaim BEFORE UPDATE ON user_memberships FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture rejects membership reclaim'`); err != nil {
		t.Fatal(err)
	}
	if err = m.CompleteVirtualPayRefund(context.Background(), orderID, attempt.RefundID, "WX-membership-fail"); err == nil {
		t.Fatal("expected membership failure")
	}
	var orderStatus, attemptStatus, membershipStatus string
	_ = m.DB.QueryRow(`SELECT status FROM user_orders WHERE id=?`, orderID).Scan(&orderStatus)
	_ = m.DB.QueryRow(`SELECT status FROM virtualpay_refund_attempts WHERE id=?`, attempt.ID).Scan(&attemptStatus)
	_ = m.DB.QueryRow(`SELECT status FROM user_memberships WHERE user_id=49`).Scan(&membershipStatus)
	if orderStatus != "refunding" || attemptStatus != VirtualPayRefundStatusReserved || membershipStatus != "active" {
		t.Fatalf("failed membership reclaim leaked terminal state: order=%q attempt=%q membership=%q", orderStatus, attemptStatus, membershipStatus)
	}
}

func TestFailVirtualPayRefundRequiresLatestProviderBinding(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-final-fail", 50, 250, 100)
	attempt, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-final-fail", virtualPayRefundRequest("refund-final-fail", "RF-final-fail", 1000), virtualPayRefundReserveOptions("WX-payment"))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.MarkVirtualPayRefundAccepted(context.Background(), orderID, attempt.RefundID, "WX-final-fail", "WX-payment"); err != nil {
		t.Fatal(err)
	}
	if err = m.FailVirtualPayRefund(context.Background(), orderID, attempt.RefundID, "WX-other", "verified final failure"); !errors.Is(err, ErrVirtualPayRefundStaleAttempt) {
		t.Fatalf("mismatched provider failure was accepted: %v", err)
	}
	if err = m.FailVirtualPayRefund(context.Background(), orderID, attempt.RefundID, "", "verified merchant-only final failure"); err != nil {
		t.Fatal(err)
	}
	var stones, restores int64
	_ = m.DB.QueryRow(`SELECT stones FROM users WHERE id=50`).Scan(&stones)
	_ = m.DB.QueryRow(`SELECT COUNT(*) FROM stone_records WHERE user_id=50 AND type='refund_restore'`).Scan(&restores)
	got, getErr := m.GetVirtualPayRefundAttemptByID(context.Background(), orderID, attempt.RefundID)
	if stones != 250 || restores != 1 || getErr != nil || got.ProviderRefundID != "WX-final-fail" {
		t.Fatalf("verified final failure did not release once or erased provider evidence: stones=%d restores=%d attempt=%+v err=%v", stones, restores, got, getErr)
	}
}

func TestReserveVirtualPayRefundRejectsUnprovenAndNonOrdinaryOrders(t *testing.T) {
	tests := []struct {
		name     string
		version  int
		category string
		channel  string
	}{
		{name: "unknown settlement", version: RechargeSettlementVersionUnknown, category: "recharge", channel: "virtualpay"},
		{name: "manual review", version: RechargeSettlementVersionManualReview, category: "recharge", channel: "virtualpay"},
		{name: "enterprise", version: RechargeSettlementVersionAtomic, category: "enterprise_recharge", channel: "virtualpay"},
		{name: "wrong channel", version: RechargeSettlementVersionAtomic, category: "recharge", channel: "wechatpay"},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := resetVirtualPayRefundAttemptTables(t)
			userID := int64(100 + i)
			orderID := insertRefundableVirtualPayOrder(t, m, "reject-"+tt.name, userID, 250, 100)
			if _, err := m.DB.Exec(`UPDATE user_orders SET settlement_version=?,order_category=?,pay_channel=? WHERE id=?`, tt.version, tt.category, tt.channel, orderID); err != nil {
				t.Fatal(err)
			}
			_, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-reject", virtualPayRefundRequest("reject-"+tt.name, "RF-reject", 1000), virtualPayRefundReserveOptions("WX-pay-reject"))
			if err == nil {
				t.Fatal("unsafe order was accepted")
			}
			var stones, attempts, ledgers int64
			_ = m.DB.QueryRow(`SELECT stones FROM users WHERE id=?`, userID).Scan(&stones)
			_ = m.DB.QueryRow(`SELECT COUNT(*) FROM virtualpay_refund_attempts`).Scan(&attempts)
			_ = m.DB.QueryRow(`SELECT COUNT(*) FROM stone_records`).Scan(&ledgers)
			if stones != 250 || attempts != 0 || ledgers != 0 {
				t.Fatalf("rejected order changed money: stones=%d attempts=%d ledgers=%d", stones, attempts, ledgers)
			}
		})
	}
}

func TestReserveVirtualPayRefundRollsBackWhenLedgerFails(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-rollback", 44, 250, 100)
	if _, err := m.DB.Exec(`CREATE TRIGGER reject_refund_attempt_ledger BEFORE INSERT ON stone_records FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture rejects ledger'`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-rollback", virtualPayRefundRequest("refund-rollback", "RF-rollback", 1000), virtualPayRefundReserveOptions("WX-pay-rollback")); err == nil {
		t.Fatal("expected ledger failure")
	}
	var stones, attempts int64
	var status string
	_ = m.DB.QueryRow(`SELECT stones FROM users WHERE id=44`).Scan(&stones)
	_ = m.DB.QueryRow(`SELECT COUNT(*) FROM virtualpay_refund_attempts`).Scan(&attempts)
	_ = m.DB.QueryRow(`SELECT status FROM user_orders WHERE id=?`, orderID).Scan(&status)
	if stones != 250 || attempts != 0 || status != "success" {
		t.Fatalf("failed reservation leaked partial state: stones=%d attempts=%d status=%q", stones, attempts, status)
	}
}

func TestReserveVirtualPayRefundRejectsMismatchedRequestEvidenceBeforeDebit(t *testing.T) {
	tests := []struct {
		name string
		body []byte
	}{
		{name: "refund id", body: virtualPayRefundRequest("refund-evidence", "RF-other", 1000)},
		{name: "order id", body: virtualPayRefundRequest("other-order", "RF-evidence", 1000)},
		{name: "zero fee", body: []byte(`{"order_id":"refund-evidence","refund_order_id":"RF-evidence","left_fee":0,"refund_fee":0}`)},
		{name: "different fees", body: []byte(`{"order_id":"refund-evidence","refund_order_id":"RF-evidence","left_fee":1000,"refund_fee":900}`)},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := resetVirtualPayRefundAttemptTables(t)
			userID := int64(70 + i)
			orderID := insertRefundableVirtualPayOrder(t, m, "refund-evidence", userID, 250, 100)
			if _, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-evidence", tt.body, virtualPayRefundReserveOptions("WX-pay-evidence")); err == nil {
				t.Fatal("mismatched request evidence was accepted")
			}
			var stones, attempts, ledgers int64
			var status string
			_ = m.DB.QueryRow(`SELECT stones FROM users WHERE id=?`, userID).Scan(&stones)
			_ = m.DB.QueryRow(`SELECT COUNT(*) FROM virtualpay_refund_attempts`).Scan(&attempts)
			_ = m.DB.QueryRow(`SELECT COUNT(*) FROM stone_records`).Scan(&ledgers)
			_ = m.DB.QueryRow(`SELECT status FROM user_orders WHERE id=?`, orderID).Scan(&status)
			if stones != 250 || attempts != 0 || ledgers != 0 || status != "success" {
				t.Fatalf("invalid request changed funds: stones=%d attempts=%d ledgers=%d status=%q", stones, attempts, ledgers, status)
			}
		})
	}
}

func TestReserveVirtualPayRefundRequiresProviderPaymentEvidenceBeforeDebit(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	orderID := insertRefundableVirtualPayOrder(t, m, "refund-provider-order", 80, 250, 100)
	if _, err := m.ReserveVirtualPayRefund(context.Background(), orderID, "RF-provider-order", virtualPayRefundRequest("refund-provider-order", "RF-provider-order", 1000)); err == nil {
		t.Fatal("missing provider payment order id was accepted")
	}
	var stones, attempts, ledgers int64
	_ = m.DB.QueryRow(`SELECT stones FROM users WHERE id=80`).Scan(&stones)
	_ = m.DB.QueryRow(`SELECT COUNT(*) FROM virtualpay_refund_attempts`).Scan(&attempts)
	_ = m.DB.QueryRow(`SELECT COUNT(*) FROM stone_records`).Scan(&ledgers)
	if stones != 250 || attempts != 0 || ledgers != 0 {
		t.Fatalf("missing payment evidence changed funds: stones=%d attempts=%d ledgers=%d", stones, attempts, ledgers)
	}
}

func TestRefundCannotCompleteOrReleaseMismatchedDebitProof(t *testing.T) {
	for _, tc := range []struct{ name, change string }{
		{"wrong debit identity", "UPDATE stone_records SET remark=LOWER(remark) WHERE type='refund_deduct'"},
		{"wrong amount", "UPDATE user_orders SET amount=99"},
		{"manual review", "UPDATE user_orders SET settlement_version=4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := resetVirtualPayRefundAttemptTables(t)
			if err := NewUserMembershipModel(m.DB).InitTable(); err != nil {
				t.Fatal(err)
			}
			id := insertRefundableVirtualPayOrder(t, m, "review-refund", 41, 250, 100)
			const refundID = "RF-proof"
			if _, err := m.ReserveVirtualPayRefund(t.Context(), id, refundID, virtualPayRefundRequest("review-refund", refundID, 1000), virtualPayRefundReserveOptions("wx-pay")); err != nil {
				t.Fatal(err)
			}
			if _, err := m.DB.Exec(tc.change); err != nil {
				t.Fatal(err)
			}
			if err := m.CompleteVirtualPayRefund(t.Context(), id, refundID, "wx-refund"); !errors.Is(err, ErrVirtualPayRefundConflict) {
				t.Errorf("settled without matching original debit: %v", err)
			}
			if err := m.ReleaseVirtualPayRefund(t.Context(), id, refundID, "provider rejected"); !errors.Is(err, ErrVirtualPayRefundConflict) {
				t.Errorf("released without matching original debit: %v", err)
			}
			var status string
			var balance int
			if err := m.DB.QueryRow("SELECT status,stones FROM user_orders o JOIN users u ON o.user_id=u.id WHERE o.id=?", id).Scan(&status, &balance); err != nil || status != "refunding" || balance != 150 {
				t.Fatalf("conflict changed order or funds: %s %d %v", status, balance, err)
			}
		})
	}
}

func TestVirtualPayRefundStaleInitialPreviewCannotDebitAfterExternalSuccess(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	id := insertRefundableVirtualPayOrder(t, m, "external-before-debit", 72, 250, 100)
	// The operator already has a valid preview. While its form is open an
	// authenticated external refund is pinned and is awaiting settlement.
	logs := NewXPayMessageLogModel(m.DB)
	const raw = `{"Event":"xpay_refund_notify","RetCode":0,"MchOrderId":"external-before-debit","MchRefundId":"direct","RefundFee":1000}`
	if err := logs.PinVerifiedRefundReceipt("external-before-debit", "payer", raw); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReserveVirtualPayRefund(t.Context(), id, "RF-new", virtualPayRefundRequest("external-before-debit", "RF-new", 1000), virtualPayRefundReserveOptions("wx-pay")); !errors.Is(err, ErrVirtualPayRefundConflict) {
		t.Errorf("accepted stale reservation %v", err)
	}
	var stones, attempts, ledger, pending int
	if err := m.DB.QueryRow(`SELECT (SELECT stones FROM users WHERE id=72),(SELECT COUNT(*) FROM virtualpay_refund_attempts),
  (SELECT COUNT(*) FROM stone_records),(SELECT COUNT(*) FROM xpay_message_logs WHERE pinned_success=1 AND processed=0 AND raw_payload=?)`, raw).Scan(&stones, &attempts, &ledger, &pending); err != nil || stones != 250 || attempts != 0 || ledger != 0 || pending != 1 {
		t.Fatalf("wallet=%d attempts=%d ledger=%d pending=%d err=%v", stones, attempts, ledger, pending, err)
	}
}

func TestVirtualPayRefundPendingEvidenceAndEmptySlot(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending=%t", pending), func(t *testing.T) {
			m := resetVirtualPayRefundAttemptTables(t)
			id := insertRefundableVirtualPayOrder(t, m, "first-slot", 73, 250, 100)
			const raw = `{"Event":"xpay_refund_notify","RetCode":0,"MchOrderId":"first-slot","MchRefundId":"outside"}`
			if pending {
				if err := NewXPayMessageLogModel(m.DB).SaveVerifiedRefundReceipt("first-slot", "payer", raw); err != nil {
					t.Fatal(err)
				}
			}
			a, err := m.ReserveVirtualPayRefund(t.Context(), id, "RF-fresh", virtualPayRefundRequest("first-slot", "RF-fresh", 1000), virtualPayRefundReserveOptions("wx-pay"))
			if pending {
				if !errors.Is(err, ErrVirtualPayRefundConflict) {
					t.Fatalf("pending evidence ignored %+v %v", a, err)
				}
				var saved string
				if err := m.DB.QueryRow("SELECT raw_payload FROM xpay_message_logs WHERE out_trade_no='first-slot'").Scan(&saved); err != nil || saved != raw {
					t.Fatalf("lost evidence %v", err)
				}
			} else {
				if err != nil || !a.Created {
					t.Fatalf("reservation blocked: %+v %v", a, err)
				}
				var n int
				if err := m.DB.QueryRow("SELECT COUNT(*) FROM xpay_message_logs").Scan(&n); err != nil || n != 0 {
					t.Fatalf("blank placeholder published: %d %v", n, err)
				}
			}
		})
	}
}

func TestVirtualPayRefundReceiptSlotSerializesConcurrentInsertUntilCommit(t *testing.T) {
	m := resetVirtualPayRefundAttemptTables(t)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const no = "locked-slot"
	if err := lockRefundReceiptSlot(ctx, tx, no, nil); err != nil {
		t.Fatal(err)
	}
	if err := deleteEmptyRefundSlot(ctx, tx, no); err != nil {
		t.Fatal(err)
	}
	logs := NewXPayMessageLogModel(m.DB)
	const raw = `{"Event":"xpay_refund_notify","RetCode":0,"MchOrderId":"locked-slot","MchRefundId":"external"}`
	result := make(chan error, 1)
	go func() { result <- logs.SaveVerifiedRefundReceipt(no, "buyer", raw) }()
	for {
		var waiting bool
		if err := m.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM performance_schema.data_locks WHERE OBJECT_SCHEMA=DATABASE() AND OBJECT_NAME='xpay_message_logs' AND LOCK_STATUS='WAITING')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("lock gap during reservation commit: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	var pending int
	if err := m.DB.QueryRow("SELECT COUNT(*) FROM xpay_message_logs WHERE out_trade_no=? AND BINARY raw_payload=? AND processed=0", no, raw).Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("lost waiting receipt %d %v", pending, err)
	}
}
