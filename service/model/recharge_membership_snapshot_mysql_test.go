package model

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"service/internal/testmysql"
)

func snapshotFixture(t *testing.T) (*UserOrderModel, time.Time) {
	t.Helper()
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	resetRechargeSettlementTables(t, db)
	orders := NewUserOrderModel(db)
	if err := orders.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := NewSupportTicketModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO users(id,stones) VALUES(41,10)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO membership_plans(plan_code,title,recharge_amount_fen,duration_days,template_download_enabled)
 VALUES('limited-A','限时禁下载',1100,14,0),('month-C','可下载',2000,30,1)`); err != nil {
		t.Fatal(err)
	}
	return orders, time.Now().UTC().Truncate(time.Second)
}

func snapshotOrder(t *testing.T, m *UserOrderModel, no string, fen int64) {
	t.Helper()
	if _, err := m.DB.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,amount_fen,pay_channel,pay_mode,openid,xpay_env,status,settlement_version)
 VALUES(41,?,'recharge','recharge',100,?,'virtualpay','short_series_coin','payer-41',0,'pending',?)`, no, fen, RechargeSettlementVersionAtomicEligible); err != nil {
		t.Fatal(err)
	}
}

func snapshotGrant(t *testing.T, m *UserOrderModel, no string, fen int64, now time.Time) *UserMembership {
	t.Helper()
	snapshotOrder(t, m, no, fen)
	input := RechargeSettlementInput{OrderNo: no, PayChannel: "virtualpay", AmountFen: fen}
	for i := range 2 {
		result, err := SettleRechargeOrder(m.DB, input, now)
		if err != nil || result.AlreadySettled != (i == 1) || result.Settled != (i == 0) {
			t.Fatalf("grant %s: %+v %v", no, result, err)
		}
	}
	member, err := NewUserMembershipModel(m.DB).GetByUserID(41)
	if err != nil {
		t.Fatal(err)
	}
	return member
}

func snapshotRefund(t *testing.T, m *UserOrderModel, no string) {
	t.Helper()
	original, err := m.GetByOrderNo(no)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CompleteLegacyVirtualPayRefund(t.Context(), original, "refund-"+no, "wx-"+no); err != nil {
		t.Fatal(err)
	}
	current, err := m.GetByOrderNo(no)
	if err != nil || current.Status != "refunded" {
		t.Fatalf("entry not completed: %+v %v", current, err)
	}
}

func assertCurrentMembership(t *testing.T, m *UserOrderModel, want *UserMembership) {
	t.Helper()
	got, err := NewUserMembershipModel(m.DB).GetByUserID(41)
	if err != nil {
		t.Fatal(err)
	}
	got.UpdatedAt = want.UpdatedAt
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("membership mismatch\n got %+v\nwant %+v", got, want)
	}
}

func TestRechargeMembershipSnapshotRefundRestoresEveryFieldAndRenewal(t *testing.T) {
	m, now := snapshotFixture(t)
	a := snapshotGrant(t, m, "A", 1100, now)
	b := snapshotGrant(t, m, "B", 1000, now.Add(time.Minute))
	if a.TemplateDownloadEnabled || !b.TemplateDownloadEnabled || !IsLifetimeMembership(b) || b.PrevExpiredAt == nil {
		t.Fatal("invalid A/B setup")
	}
	snapshotRefund(t, m, "B")
	assertCurrentMembership(t, m, a)
	c := snapshotGrant(t, m, "C", 2000, now.Add(2*time.Minute))
	if c.SourceOrderNo != "C" || c.PlanCode != "month-C" || !c.ExpiredAt.Equal(a.ExpiredAt.AddDate(0, 0, 30)) {
		t.Fatalf("next paid plan not activated: %+v", c)
	}
	snapshotRefund(t, m, "C")
	assertCurrentMembership(t, m, a)
	snapshotRefund(t, m, "A")
	a.Status = "revoked"
	assertCurrentMembership(t, m, a)
	var count int
	if err := m.DB.QueryRow("SELECT COUNT(*) FROM recharge_membership_snapshots WHERE user_id=41").Scan(&count); err != nil || count != 3 {
		t.Fatalf("snapshots=%d err=%v", count, err)
	}
}

func TestRechargeMembershipSnapshotMissingTableAndWriteFailureRollback(t *testing.T) {
	for _, fault := range []string{"DROP TABLE recharge_membership_snapshots", "CREATE TRIGGER fail_snapshot BEFORE INSERT ON recharge_membership_snapshots FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='snapshot outage'"} {
		t.Run(fault[:4], func(t *testing.T) {
			m, now := snapshotFixture(t)
			snapshotOrder(t, m, "B", 1000)
			if _, err := m.DB.Exec(fault); err != nil {
				t.Fatal(err)
			}
			if _, err := SettleRechargeOrder(m.DB, RechargeSettlementInput{OrderNo: "B", PayChannel: "virtualpay", AmountFen: 1000}, now); err == nil {
				t.Fatal("settlement succeeded without durable snapshot")
			}
			var wallet, ledger, members int
			var status string
			if err := m.DB.QueryRow(`SELECT (SELECT stones FROM users WHERE id=41),(SELECT COUNT(*) FROM stone_records),(SELECT COUNT(*) FROM user_memberships),(SELECT status FROM user_orders WHERE order_no='B')`).Scan(&wallet, &ledger, &members, &status); err != nil || wallet != 10 || ledger != 0 || members != 0 || status != "pending" {
				t.Fatalf("partial settlement: %d %d %d %s %v", wallet, ledger, members, status, err)
			}
		})
	}
}

func TestRechargeMembershipSnapshotCannotBeBypassed(t *testing.T) {
	for _, action := range []string{"raw revoke", "order number", "order ID", "resurrect"} {
		t.Run(action, func(t *testing.T) {
			m, now := snapshotFixture(t)
			original := snapshotGrant(t, m, "A", 1100, now)
			o, err := m.GetByOrderNo("A")
			if err != nil {
				t.Fatal(err)
			}
			wantStatus := "success"
			switch action {
			case "raw revoke":
				_, err = NewUserMembershipModel(m.DB).RevokeMembershipBySourceOrderNo(o.OrderNo)
			case "order number":
				err = m.UpdateStatus(o.OrderNo, "refunded")
			case "order ID":
				err = m.UpdateStatusByID(o.ID, "refunding")
			case "resurrect":
				snapshotRefund(t, m, "A")
				original.Status = "revoked"
				wantStatus = "refunded"
				err = m.UpdateStatus(o.OrderNo, "success")
			}
			if err == nil {
				t.Errorf("bypassed receipt transaction: %s", action)
			}
			current, err := m.GetByID(o.ID)
			if err != nil || current.Status != wantStatus {
				t.Errorf("unexpected terminal status %+v %v", current, err)
			}
			assertCurrentMembership(t, m, original)
		})
	}
}

func TestRechargeMembershipSnapshotPriorPartialRollbackDoesNotBlockPaidRenewal(t *testing.T) {
	m, now := snapshotFixture(t)
	if _, err := m.DB.Exec(`INSERT INTO user_memberships(user_id,plan_code,source_order_no,status,started_at,granted_at,expired_at,prev_expired_at)
  VALUES(41,?,'old-B','active',?,?,?,?)`, DefaultRechargePermanentPlanCode, now, now, now.AddDate(0, 0, 14), now.AddDate(0, 0, 14)); err != nil {
		t.Fatal(err)
	}
	c := snapshotGrant(t, m, "renew-C", 2000, now)
	if c.PlanCode != "month-C" || c.SourceOrderNo != "renew-C" || !c.ExpiredAt.Equal(now.AddDate(0, 0, 44)) {
		t.Fatalf("stale lifetime code suppressed paid renewal: %+v", c)
	}
}

func snapshotPlan(t *testing.T, m *UserOrderModel, no, wantPlan, wantReason string) {
	t.Helper()
	o, err := m.GetByOrderNo(no)
	if err != nil {
		t.Fatal(err)
	}
	p, err := m.PreviewRechargeMembershipRecovery(t.Context(), o)
	if err != nil || p.Plan != wantPlan || p.ReviewReason != wantReason {
		t.Fatalf("preview %s: %+v %v", no, p, err)
	}
}

func snapshotReview(t *testing.T, m *UserOrderModel, no, source, reason string) {
	t.Helper()
	var total, exact int
	if err := m.DB.QueryRow(`SELECT COUNT(*),COALESCE(SUM(source_type=? AND user_id=41 AND type='order' AND priority='high'
    AND status='open' AND created_by=CONCAT('system:',?) AND source_payload->>'$.order_no'=?
    AND source_payload->>'$.user_id'=41 AND source_payload->>'$.review_reason'=?),0)
    FROM support_tickets WHERE source_id=?`, source, source, no, reason, no).Scan(&total, &exact); err != nil || total != 1 || exact != 1 {
		t.Fatalf("%s review: total=%d exact=%d err=%v", no, total, exact, err)
	}
}

func TestRechargeMembershipSnapshotUntrustedOrEditedGrantRequiresReview(t *testing.T) {
	for _, x := range []struct{ name, sql, reason string }{
		{"missing", "DELETE FROM recharge_membership_snapshots WHERE order_no='B'", membershipMissing},
		{"invalid payload", "UPDATE recharge_membership_snapshots SET snapshot_payload='{}' WHERE order_no='B'", membershipMismatch},
		{"another account", "UPDATE recharge_membership_snapshots SET user_id=99 WHERE order_no='B'", membershipMismatch},
		{"old evidence", "UPDATE user_orders SET settlement_version=4 WHERE order_no='A'", membershipUnverified},
		{"manual permission", "UPDATE user_memberships SET template_download_enabled=0", membershipChanged},
		{"manual plan", "UPDATE user_memberships SET plan_id=799,plan_code='admin',plan_title='人工修复'", membershipChanged},
		{"manual prior date", "UPDATE user_memberships SET prev_expired_at=NULL", membershipChanged},
		{"manual expiry", "UPDATE user_memberships SET expired_at=DATE_ADD(expired_at,INTERVAL 1 DAY)", membershipChanged},
		{"manual status", "UPDATE user_memberships SET status='revoked'", membershipChanged},
		{"manual source", "UPDATE user_memberships SET source_order_no='assigned-by-staff'", membershipChanged},
		{"other account owns predecessor", "UPDATE user_orders SET user_id=99 WHERE order_no='A'", membershipUnverified},
		{"missing historical ancestor", "DELETE FROM user_orders WHERE order_no='A'", membershipUnverified},
	} {
		t.Run(x.name, func(t *testing.T) {
			m, now := snapshotFixture(t)
			snapshotGrant(t, m, "A", 1100, now)
			snapshotGrant(t, m, "B", 1000, now.Add(time.Minute))
			snapshotPlan(t, m, "B", "restored_prev", "")
			if _, err := m.DB.Exec(x.sql); err != nil {
				t.Fatal(err)
			}
			manual, err := NewUserMembershipModel(m.DB).GetByUserID(41)
			if err != nil {
				t.Fatal(err)
			}
			snapshotPlan(t, m, "B", "manual_review", x.reason)
			snapshotRefund(t, m, "B")
			snapshotRefund(t, m, "B")
			assertCurrentMembership(t, m, manual)
			snapshotReview(t, m, "B", "external_refund", x.reason)
		})
	}
}

func TestRechargeMembershipSnapshotOutOfOrderSkipsOnlyProvenRefunds(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missingAncestor=%t", missing), func(t *testing.T) {
			m, now := snapshotFixture(t)
			a := snapshotGrant(t, m, "A", 1100, now)
			snapshotGrant(t, m, "B", 2000, now.Add(time.Minute))
			c := snapshotGrant(t, m, "C", 2000, now.Add(2*time.Minute))
			snapshotPlan(t, m, "B", "skipped_superseded", membershipSuperseded)
			snapshotRefund(t, m, "B")
			assertCurrentMembership(t, m, c)
			snapshotReview(t, m, "B", "external_refund", membershipSuperseded)
			if missing {
				if _, err := m.DB.Exec("DELETE FROM recharge_membership_snapshots WHERE order_no='B'"); err != nil {
					t.Fatal(err)
				}
				snapshotPlan(t, m, "C", "manual_review", membershipUnverified)
				snapshotRefund(t, m, "C")
				assertCurrentMembership(t, m, c)
				snapshotReview(t, m, "C", "external_refund", membershipUnverified)
			} else {
				snapshotPlan(t, m, "C", "restored_prev", "")
				snapshotRefund(t, m, "C")
				assertCurrentMembership(t, m, a)
			}
		})
	}
}

func TestRechargeMembershipSnapshotPermanentUnchangedAndIndependentGrant(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%t", reverse), func(t *testing.T) {
			m, now := snapshotFixture(t)
			a := snapshotGrant(t, m, "A", 1000, now)
			snapshotGrant(t, m, "B", 2000, now.Add(time.Minute))
			assertCurrentMembership(t, m, a)
			snapshotPlan(t, m, "B", "unchanged", "")
			if reverse {
				snapshotRefund(t, m, "A")
				assertCurrentMembership(t, m, a)
				snapshotReview(t, m, "A", "external_refund", membershipSuperseded)
				snapshotRefund(t, m, "B")
				snapshotReview(t, m, "B", "external_refund", membershipUnverified)
				assertCurrentMembership(t, m, a)
			} else {
				snapshotRefund(t, m, "B")
				assertCurrentMembership(t, m, a)
				snapshotPlan(t, m, "A", "revoke", "")
				snapshotRefund(t, m, "A")
				a.Status = "revoked"
				assertCurrentMembership(t, m, a)
			}
		})
	}
}

func TestRechargeMembershipSnapshotPreservesPreexistingManualStates(t *testing.T) {
	for _, state := range []string{"active", "expired", "revoked", "inactive"} {
		t.Run(state, func(t *testing.T) {
			m, now := snapshotFixture(t)
			expiry := now.AddDate(0, 0, 16)
			if state == "expired" {
				expiry = now.AddDate(0, 0, -2)
			}
			if _, err := m.DB.Exec(`INSERT INTO user_memberships(user_id,plan_id,plan_code,plan_title,source_order_no,status,template_download_enabled,started_at,granted_at,expired_at,prev_expired_at)
    VALUES(41,9,'manual','保留的历史资格','manual-source',?,0,?,?,?,?)`, state, now.AddDate(0, 0, -20), now.AddDate(0, 0, -5), expiry, expiry.AddDate(0, 0, -3)); err != nil {
				t.Fatal(err)
			}
			original, err := NewUserMembershipModel(m.DB).GetByUserID(41)
			if err != nil {
				t.Fatal(err)
			}
			snapshotGrant(t, m, "B", 1000, now)
			snapshotRefund(t, m, "B")
			assertCurrentMembership(t, m, original)
		})
	}
}

func TestRechargeMembershipSnapshotRechecksLegacyOrderBeforeAccess(t *testing.T) {
	for _, refunded := range []bool{false, true} {
		t.Run(fmt.Sprintf("oldRefunded=%t", refunded), func(t *testing.T) {
			m, now := snapshotFixture(t)
			for _, stmt := range []string{
				"CREATE TABLE legacy_download_entitlement_snapshots(snapshot_key VARCHAR(64) PRIMARY KEY, completed_at DATETIME NULL)",
				"CREATE TABLE legacy_download_entitlements(order_id BIGINT UNSIGNED PRIMARY KEY,order_no VARCHAR(64),user_id BIGINT,snapshot_key VARCHAR(64))",
				"INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,settlement_version) VALUES(41,'old','recharge','recharge',500,'success','wechatpay',2)",
				"INSERT INTO legacy_download_entitlement_snapshots VALUES('pre_managed_membership_v1',NOW())",
				"INSERT INTO legacy_download_entitlements SELECT id,order_no,user_id,'pre_managed_membership_v1' FROM user_orders WHERE order_no='old'",
			} {
				if _, err := m.DB.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			snapshotGrant(t, m, "new", 1100, now)
			if refunded {
				if _, err := m.DB.Exec("UPDATE user_orders SET status='refunded' WHERE order_no='old'"); err != nil {
					t.Fatal(err)
				}
			}
			snapshotRefund(t, m, "new")
			if _, err := NewUserMembershipModel(m.DB).GetByUserID(41); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("legacy entitlement masked: %v", err)
			}
			if eligible, ready, err := m.LegacyDownloadEntitlement(41); err != nil || !ready || eligible == refunded {
				t.Fatalf("legacy access %v ready %v err %v", eligible, ready, err)
			}
		})
	}
}

func TestRechargeMembershipSnapshotMissingTableFailsRefundAndKeepsOriginalGrant(t *testing.T) {
	m, now := snapshotFixture(t)
	b := snapshotGrant(t, m, "B", 1000, now)
	if _, err := m.DB.Exec("RENAME TABLE recharge_membership_snapshots TO offline_snapshots"); err != nil {
		t.Fatal(err)
	}
	o, err := m.GetByOrderNo("B")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.PreviewRechargeMembershipRecovery(t.Context(), o); err == nil {
		t.Error("missing table treated as missing evidence")
	}
	if err := m.CompleteLegacyVirtualPayRefund(t.Context(), o, "refund-B", "wx-B"); err == nil {
		t.Error("missing table allowed refund")
	}
	current, err := m.GetByID(o.ID)
	if err != nil || current.Status != "success" {
		t.Fatalf("premature close %+v %v", current, err)
	}
	assertCurrentMembership(t, m, b)
	if _, err = m.DB.Exec("RENAME TABLE offline_snapshots TO recharge_membership_snapshots"); err != nil {
		t.Fatal(err)
	}
	snapshotRefund(t, m, "B")
	b.Status = "revoked"
	assertCurrentMembership(t, m, b)
}

func TestRechargeMembershipSnapshotConcurrentMixedRefundsAreIdempotent(t *testing.T) {
	m, now := snapshotFixture(t)
	a := snapshotGrant(t, m, "A", 1100, now)
	snapshotGrant(t, m, "B", 2000, now.Add(time.Minute))
	snapshotGrant(t, m, "C", 2000, now.Add(2*time.Minute))
	start := make(chan struct{})
	results := make(chan error, 12)
	for i := range 12 {
		no := []string{"B", "C"}[i%2]
		order, err := m.GetByOrderNo(no)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			results <- m.CompleteLegacyVirtualPayRefund(t.Context(), order, "refund-"+no, "wx-"+no)
		}()
	}
	close(start)
	for range 12 {
		if err := <-results; err != nil {
			t.Errorf("duplicate refund: %v", err)
		}
	}
	assertCurrentMembership(t, m, a)
	var completed, reviews, unique int
	if err := m.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM user_orders WHERE status='refunded'),COUNT(*),COUNT(DISTINCT source_id) FROM support_tickets`).Scan(&completed, &reviews, &unique); err != nil || completed != 2 || reviews != 2 || unique != 2 {
		t.Fatalf("closed %d reviews %d unique %d err %v", completed, reviews, unique, err)
	}
}

func TestRechargeMembershipSnapshotStatusGuardLeavesUnrelatedOrdersAlone(t *testing.T) {
	m, now := snapshotFixture(t)
	for _, x := range []struct{ no, typ, channel string }{
		{"legacy-wechat", "recharge", "wechatpay"}, {"other-order", "consume", "virtualpay"},
	} {
		result, err := m.DB.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,status,pay_channel,completed_at) VALUES(41,?,?,'other',100,'success',?,?)`, x.no, x.typ, x.channel, now)
		if err != nil {
			t.Fatal(err)
		}
		id, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if err = m.UpdateStatusByID(id, "refunding"); err != nil {
			t.Fatal(err)
		}
		if err = m.UpdateStatus(x.no, "refunded"); err != nil {
			t.Fatal(err)
		}
		got, err := m.GetByID(id)
		if err != nil || got.Status != "refunded" {
			t.Fatalf("unrelated order changed %+v %v", got, err)
		}
	}
}

func TestRechargeMembershipSnapshotOriginalPaymentFactsRequired(t *testing.T) {
	m, now := snapshotFixture(t)
	snapshotGrant(t, m, "A", 1100, now)
	b := snapshotGrant(t, m, "B", 1000, now.Add(time.Minute))
	if _, err := m.DB.Exec("UPDATE user_orders SET amount_fen=1001 WHERE order_no='A'"); err != nil {
		t.Fatal(err)
	}
	snapshotPlan(t, m, "B", "manual_review", membershipUnverified)
	snapshotRefund(t, m, "B")
	assertCurrentMembership(t, m, b)
	snapshotReview(t, m, "B", "external_refund", membershipUnverified)
}

func TestRechargeMembershipSnapshotConcurrentAdministrativeGrantSurvives(t *testing.T) {
	m, now := snapshotFixture(t)
	tx, err := m.DB.BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	before, err := readRechargeMembership(t.Context(), tx, 41, true)
	if err != nil || before != nil {
		t.Fatalf("unexpected prior grant %+v %v", before, err)
	}
	if _, err := m.DB.Exec(`INSERT INTO user_memberships(user_id,plan_code,source_order_no,status,template_download_enabled,started_at,granted_at,expired_at)
   VALUES(41,'manual','staff','active',0,?,?,?)`, now, now, now.AddDate(0, 0, 30)); err != nil {
		t.Fatal(err)
	}
	staff, err := NewUserMembershipModel(m.DB).GetByUserID(41)
	if err != nil {
		t.Fatal(err)
	}
	newGrant := &UserMembership{UserID: 41, Status: "active", PlanCode: "overlap", SourceOrderNo: "A", TemplateDownloadEnabled: true, StartedAt: now, GrantedAt: now, ExpiredAt: now.AddDate(0, 0, 14)}
	if err := persistRechargeMembershipTx(t.Context(), tx, newGrant); err == nil {
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		t.Error("first grant overwrote an intervening administrative insert")
	}
	assertCurrentMembership(t, m, staff)
}

func TestRechargeMembershipSnapshotRollbackOnlyDropsEmptyTable(t *testing.T) {
	m, now := snapshotFixture(t)
	raw, err := os.ReadFile("../sql/manual/recharge_membership_snapshots_v1_down.sql")
	if err != nil {
		t.Fatal(err)
	}
	rollback := func() {
		t.Helper()
		conn, err := m.DB.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		for _, stmt := range strings.Split(string(raw), ";") {
			if strings.TrimSpace(stmt) == "" {
				continue
			}
			if _, err := conn.ExecContext(t.Context(), stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	rollback()
	var exists bool
	if err := m.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='recharge_membership_snapshots')").Scan(&exists); err != nil || exists {
		t.Fatalf("empty rollback exists=%v err=%v", exists, err)
	}
	testmysql.InstallRechargeMembershipSnapshots(t, m.DB)
	snapshotGrant(t, m, "A", 1100, now)
	digest := func() string {
		t.Helper()
		var sum string
		if err := m.DB.QueryRow("SELECT HEX(snapshot_sha256) FROM recharge_membership_snapshots WHERE order_no='A' AND snapshot_sha256=UNHEX(SHA2(snapshot_payload,256))").Scan(&sum); err != nil {
			t.Fatal(err)
		}
		return sum
	}
	before := digest()
	rollback()
	testmysql.InstallRechargeMembershipSnapshots(t, m.DB)
	if after := digest(); after != before {
		t.Fatal("nonempty rollback or reapply replaced evidence")
	}
	snapshotRefund(t, m, "A")
}

func seedLegacyMembershipSource(t *testing.T, m *UserOrderModel, mode string) {
	t.Helper()
	if _, err := m.DB.Exec(`INSERT INTO user_orders(user_id,order_no,type,order_category,amount,amount_fen,status,pay_channel,pay_mode,settlement_version)
     VALUES(41,'in-flight-A','recharge','recharge',100,1000,'refunding','virtualpay','short_series_coin',1)`); err != nil {
		t.Fatal(err)
	}
	if mode == "absent" {
		return
	}
	for _, stmt := range []string{
		"CREATE TABLE legacy_download_entitlement_snapshots(snapshot_key VARCHAR(64) PRIMARY KEY,completed_at DATETIME NULL)",
		"CREATE TABLE legacy_download_entitlements(order_id BIGINT UNSIGNED PRIMARY KEY,order_no VARCHAR(64),user_id BIGINT,snapshot_key VARCHAR(64))",
		"INSERT INTO legacy_download_entitlement_snapshots VALUES('pre_managed_membership_v1',NULL)",
	} {
		if _, err := m.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if mode == "incomplete" {
		return
	}
	for _, stmt := range []string{
		"INSERT INTO legacy_download_entitlements SELECT id,order_no,user_id,'pre_managed_membership_v1' FROM user_orders WHERE order_no='in-flight-A'",
		"UPDATE legacy_download_entitlement_snapshots SET completed_at=NOW()",
	} {
		if _, err := m.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRechargeMembershipSnapshotPendingLegacySourceFollowsFinalOrder(t *testing.T) {
	for _, mode := range []string{"absent", "incomplete", "frozen"} {
		for _, outcome := range []string{"released-first", "released-last", "refunded-first", "refunded-last"} {
			t.Run(mode+"/"+outcome, func(t *testing.T) {
				m, now := snapshotFixture(t)
				seedLegacyMembershipSource(t, m, mode)
				released := strings.HasPrefix(outcome, "released")
				check := func(want bool) {
					t.Helper()
					active, ready, err := m.LegacyDownloadEntitlement(41)
					if err != nil || active != want || ready != (mode == "frozen") {
						t.Fatalf("legacy eligible=%v ready=%v want=%v err=%v", active, ready, want, err)
					}
				}
				check(false)
				snapshotGrant(t, m, "B", 1100, now)
				finish := func() {
					state := "refunded"
					if released {
						state = "success"
					}
					if _, err := m.DB.Exec("UPDATE user_orders SET status=? WHERE order_no='in-flight-A' AND status='refunding'", state); err != nil {
						t.Fatal(err)
					}
				}
				if strings.HasSuffix(outcome, "-first") {
					finish()
				}
				snapshotRefund(t, m, "B")
				if _, err := NewUserMembershipModel(m.DB).GetByUserID(41); !errors.Is(err, sql.ErrNoRows) {
					t.Errorf("new row masks historical grant: %v", err)
				}
				if strings.HasSuffix(outcome, "-last") {
					check(false)
					finish()
				}
				check(released)
			})
		}
	}
}

func TestRechargeMembershipSnapshotPendingSourceCannotPromoteUnrelatedGrant(t *testing.T) {
	for _, tc := range []struct{ mode, sql string }{
		{"absent", "UPDATE user_orders SET user_id=99"},
		{"incomplete", "UPDATE user_orders SET type='certification'"},
		{"absent", "UPDATE user_orders SET amount=0"},
		{"incomplete", "UPDATE user_orders SET order_category='enterprise_recharge'"},
		{"absent", "UPDATE user_orders SET settlement_version=4"},
		{"frozen", "UPDATE user_orders SET settlement_version=4"},
		{"frozen", "UPDATE user_orders SET user_id=91"},
		{"frozen", "UPDATE user_orders SET amount=0"},
		{"frozen", "UPDATE user_orders SET order_category='enterprise_recharge'"},
		{"frozen", "UPDATE legacy_download_entitlements SET order_no='not-a-match'"},
		{"frozen", "UPDATE legacy_download_entitlements SET order_no='in-flight-a'"},
		{"frozen", "UPDATE legacy_download_entitlements SET snapshot_key='unknown'"},
		{"frozen", "DELETE FROM legacy_download_entitlements"},
	} {
		t.Run(tc.mode+"/"+tc.sql, func(t *testing.T) {
			m, now := snapshotFixture(t)
			seedLegacyMembershipSource(t, m, tc.mode)
			if _, err := m.DB.Exec(tc.sql); err != nil {
				t.Fatal(err)
			}
			b := snapshotGrant(t, m, "B", 1100, now)
			if _, err := m.DB.Exec("UPDATE user_orders SET status='success' WHERE order_no='in-flight-A'"); err != nil {
				t.Fatal(err)
			}
			snapshotRefund(t, m, "B")
			b.Status = "revoked"
			assertCurrentMembership(t, m, b)
		})
	}
}

func TestRechargeMembershipSnapshotManagedDenialOverridesPendingLegacySource(t *testing.T) {
	m, now := snapshotFixture(t)
	seedLegacyMembershipSource(t, m, "frozen")
	if _, err := m.DB.Exec(`INSERT INTO user_memberships(user_id,plan_code,status,template_download_enabled,started_at,granted_at,expired_at)
     VALUES(41,'staff-denial','active',0,?,?,?)`, now.Add(-time.Hour), now.Add(-time.Hour), now.AddDate(0, 0, 7)); err != nil {
		t.Fatal(err)
	}
	before, err := NewUserMembershipModel(m.DB).GetByUserID(41)
	if err != nil {
		t.Fatal(err)
	}
	snapshotGrant(t, m, "B", 1000, now)
	if _, err := m.DB.Exec("UPDATE user_orders SET status='success' WHERE order_no='in-flight-A'"); err != nil {
		t.Fatal(err)
	}
	snapshotRefund(t, m, "B")
	if active, ready, err := m.LegacyDownloadEntitlement(41); err != nil || !active || !ready {
		t.Fatalf("bad historical proof %v %v %v", active, ready, err)
	}
	assertCurrentMembership(t, m, before)
}
