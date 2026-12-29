package notification

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"service/internal/testmysql"
)

func deliveryExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func deliveryRecoveryFixture(t *testing.T) (*SQLStore, time.Time) {
	t.Helper()
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	source, err := os.ReadFile("../sql/phase3_notifications_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	// Use the exact inbox, delivery and provider receipt definitions. The
	// unrelated event-job backfill requires the full tracking subsystem.
	_, schema, ok := strings.Cut(string(source), "CREATE TABLE IF NOT EXISTS mini_notifications (")
	if !ok {
		t.Fatal("notification schema missing")
	}
	for _, stmt := range strings.Split("CREATE TABLE IF NOT EXISTS mini_notifications ("+schema, ";") {
		if strings.TrimSpace(stmt) != "" {
			deliveryExec(t, db, stmt)
		}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	deliveryExec(t, db, `INSERT INTO mini_notifications(tenant_id,notification_id,event_id,recipient_id,kind,title,body,route_key,created_at)
 VALUES ('local','notice-1','event-1',9,'browse','提醒','浏览','detail',?)`, now)
	deliveryExec(t, db, `INSERT INTO mini_notification_deliveries(tenant_id,delivery_id,notification_id,recipient_id,channel,status,binding_version,created_at,updated_at)
 VALUES ('local','delivery-1','notice-1',9,'official_account','pending',2,?,?)`, now, now)
	store, err := NewSQLStore(db, "local")
	if err != nil {
		t.Fatal(err)
	}
	return store, now
}

func recoveryWorker(t *testing.T, s DeliveryStore, now *time.Time, send DeliverySend) *DeliveryWorker {
	t.Helper()
	worker, err := NewDeliveryWorker(s, DeliveryWorkerConfig{Channel: "official_account", PollInterval: time.Second, LeaseDuration: time.Minute,
		RetryBase: time.Second, RetryMax: time.Minute, MaxAttempts: 1,
		Eligibility: func(context.Context, DeliveryJob) (bool, error) { return true, nil }, Send: send})
	if err != nil {
		t.Fatal(err)
	}
	worker.now = func() time.Time { return *now }
	return worker
}

func TestNotificationRecoveryOnlyReclaimsProvenUnsentLeaseMySQL(t *testing.T) {
	for _, scenario := range []string{"unsent", "legacy", "malformed", "provider_evidence"} {
		t.Run(scenario, func(t *testing.T) {
			s, now := deliveryRecoveryFixture(t)
			ctx := context.Background()
			first, err := s.ClaimDelivery(ctx, "official_account", now, time.Minute, 1)
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "legacy":
				deliveryExec(t, s.db, "UPDATE mini_notification_deliveries SET lease_token='0123456789abcdef0123456789abcdef',last_error='previous_error'")
			case "malformed":
				deliveryExec(t, s.db, "UPDATE mini_notification_deliveries SET lease_token='unsent:NOT_A_VALID_LEASE'")
			case "provider_evidence":
				deliveryExec(t, s.db, "UPDATE mini_notification_deliveries SET provider_msg_id='already-sent'")
			}
			now = now.Add(2 * time.Minute)
			calls := 0
			w := recoveryWorker(t, s, &now, func(context.Context, DeliveryJob) DeliveryResult {
				calls++
				return DeliveryResult{Status: DeliveryAccepted, ProviderMessageID: "msg-1"}
			})
			worked, err := w.RunOnce(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var status, reason string
			if err := s.db.QueryRow("SELECT status,last_error FROM mini_notification_deliveries").Scan(&status, &reason); err != nil {
				t.Fatal(err)
			}
			if scenario == "unsent" {
				if !worked || calls != 1 || status != DeliveryAccepted {
					t.Fatalf("proved unsent claim lost: worked=%v calls=%d status=%s", worked, calls, status)
				}
			} else if worked || calls != 0 || status != DeliveryUnknown || scenario == "legacy" && reason != "previous_error" {
				t.Fatalf("unsafe legacy recovery: worked=%v calls=%d status=%s reason=%s", worked, calls, status, reason)
			}
			if err := s.FailDelivery(ctx, "delivery-1", first.Delivery.LeaseToken, "late", now); !errors.Is(err, ErrConflict) {
				t.Fatal("obsolete worker overwrote recovered state", err)
			}
		})
	}
}

func TestNotificationRecoveryChecksLeaseAfterEligibilityMySQL(t *testing.T) {
	s, now := deliveryRecoveryFixture(t)
	calls := 0
	w := recoveryWorker(t, s, &now, func(context.Context, DeliveryJob) DeliveryResult {
		calls++
		return DeliveryResult{Status: DeliveryAccepted}
	})
	w.cfg.Eligibility = func(context.Context, DeliveryJob) (bool, error) { now = now.Add(2 * time.Minute); return true, nil }
	if worked, err := w.RunOnce(context.Background()); !worked || !errors.Is(err, ErrConflict) || calls != 0 {
		t.Fatalf("expired eligible worker sent: worked=%v calls=%d err=%v", worked, calls, err)
	}
}

func TestNotificationRecoveryPreservesProviderEvidenceAfterCancellationMySQL(t *testing.T) {
	s, now := deliveryRecoveryFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := recoveryWorker(t, s, &now, func(context.Context, DeliveryJob) DeliveryResult {
		cancel()
		return DeliveryResult{Status: DeliveryUnknown, ProviderMessageID: "msg-1", Reason: "provider_timeout"}
	})
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	var status, provider, reason string
	if err := s.db.QueryRow("SELECT status,provider_msg_id,last_error FROM mini_notification_deliveries").Scan(&status, &provider, &reason); err != nil {
		t.Fatal(err)
	}
	if status != DeliveryUnknown || provider != "msg-1" || reason != "provider_timeout" {
		t.Fatal("lost uncertain provider result", status, provider, reason)
	}
	now = now.Add(2 * time.Minute)
	if worked, err := w.RunOnce(context.Background()); worked || err != nil {
		t.Fatal("unknown request reissued", worked, err)
	}
}

func TestNotificationRecoveryReceiptNeverRegressesAndRepairsInterruptedWriteMySQL(t *testing.T) {
	s, now := deliveryRecoveryFixture(t)
	ctx := context.Background()
	receipt := func(status string, at time.Time) {
		t.Helper()
		if _, err := s.RecordProviderReceipt(ctx, "msg-1", status, at); err != nil {
			t.Fatal(err)
		}
	}
	receipt("delivered", now)
	receipt("stale_before_send", now.Add(-time.Minute))
	w := recoveryWorker(t, s, &now, func(context.Context, DeliveryJob) DeliveryResult {
		return DeliveryResult{Status: DeliveryAccepted, ProviderMessageID: "msg-1"}
	})
	if worked, err := w.RunOnce(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	receipt("stale_after_send", now.Add(-time.Second))
	receipt("same_timestamp_conflict", now)
	verify := func(want string) {
		t.Helper()
		var first, second string
		err := s.db.QueryRow(`SELECT d.provider_status,r.provider_status FROM mini_notification_deliveries d JOIN mini_notification_provider_receipts r ON r.tenant_id=d.tenant_id AND r.provider_msg_id=d.provider_msg_id`).Scan(&first, &second)
		if err != nil || first != want || second != want {
			t.Fatalf("receipt evidence = %q / %q want %q, err=%v", first, second, want, err)
		}
	}
	verify("delivered")
	// A process interruption between receipt storage and the delivery update.
	now = now.Add(2 * time.Minute)
	deliveryExec(t, s.db, "UPDATE mini_notification_provider_receipts SET provider_status='read',received_at=?", now)
	restarted, err := NewSQLStore(s.db, "local")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = restarted.ClaimDelivery(ctx, "official_account", now, time.Minute, 1); !errors.Is(err, ErrNoJob) {
		t.Fatal("receipt recovery resubmitted", err)
	}
	verify("read")
}

func TestNotificationRecoveryReadsBackLostCompletionCommitMySQL(t *testing.T) {
	s, now := deliveryRecoveryFixture(t)
	calls := 0
	worker := recoveryWorker(t, s, &now, func(context.Context, DeliveryJob) DeliveryResult {
		calls++
		// The real send is outside the claim transaction. Lose the following
		// completion COMMIT response without changing either write.
		s.db = testmysql.LoseReply(t, s.db, "JDLG_TEST_MYSQL_DSN", "COMMIT")
		return DeliveryResult{Status: DeliveryAccepted, ProviderMessageID: "msg-accepted"}
	})
	if worked, err := worker.RunOnce(context.Background()); !worked || err != nil {
		t.Fatalf("completion response lost: %v %v", worked, err)
	}
	now = now.Add(2 * time.Minute)
	if worked, err := worker.RunOnce(context.Background()); worked || err != nil || calls != 1 {
		t.Fatal("duplicate send", worked, err, calls)
	}
}

func TestNotificationRecoveryLostReceiptReplyMySQL(t *testing.T) {
	for _, fault := range []string{"INSERT INTO mini_notification_provider_receipts", "SET d.provider_status=r.provider_status"} {
		t.Run(fault, func(t *testing.T) {
			s, now := deliveryRecoveryFixture(t)
			ctx := context.Background()
			w := recoveryWorker(t, s, &now, func(context.Context, DeliveryJob) DeliveryResult {
				return DeliveryResult{Status: DeliveryAccepted, ProviderMessageID: "msg-receipt"}
			})
			if worked, err := w.RunOnce(ctx); !worked || err != nil {
				t.Fatal(worked, err)
			}
			s.db = testmysql.LoseReply(t, s.db, "JDLG_TEST_MYSQL_DSN", fault)
			if matched, err := s.RecordProviderReceipt(ctx, "msg-receipt", "success", now); !matched || err != nil {
				t.Fatal("did not read committed receipt", matched, err)
			}
			var status string
			if err := s.db.QueryRow("SELECT provider_status FROM mini_notification_deliveries").Scan(&status); err != nil || status != "success" {
				t.Fatal("missing receipt", status, err)
			}
		})
	}
}

func TestNotificationRecoveryLateProviderEvidenceIsBoundToOriginalAttemptMySQL(t *testing.T) {
	s, now := deliveryRecoveryFixture(t)
	ctx := context.Background()
	sent := 0
	w := recoveryWorker(t, s, &now, func(ctx context.Context, job DeliveryJob) DeliveryResult {
		sent++
		if _, err := s.RecordProviderReceipt(ctx, "msg-late", "success", now); err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Minute)
		if _, err := s.ClaimDelivery(ctx, "official_account", now, time.Minute, 1); !errors.Is(err, ErrNoJob) {
			t.Fatal("lease expiry repeated provider call", err)
		}
		if err := s.CompleteDelivery(ctx, job.Delivery.ID, "sent:bad-token", DeliveryAccepted, "other"); !errors.Is(err, ErrConflict) {
			t.Fatal("mismatched attempt supplied evidence", err)
		}
		return DeliveryResult{Status: DeliveryAccepted, ProviderMessageID: "msg-late"}
	})
	if worked, err := w.RunOnce(ctx); !worked || err != nil {
		t.Fatal("late reply discarded", worked, err)
	}
	var preserved bool
	if err := s.db.QueryRow(`SELECT status='unknown' AND lease_until IS NULL AND provider_msg_id='msg-late' AND provider_status='success' FROM mini_notification_deliveries`).Scan(&preserved); err != nil || !preserved {
		t.Fatal("late response changed status or lost evidence", err)
	}
	if worked, err := w.RunOnce(ctx); worked || err != nil || sent != 1 {
		t.Fatal("uncertain delivery reissued", worked, err, sent)
	}
}

func TestNotificationRecoveryLostFailureOrCancellationReplyMySQL(t *testing.T) {
	for _, terminal := range []string{DeliveryFailed, DeliveryCancelled} {
		t.Run(terminal, func(t *testing.T) {
			s, now := deliveryRecoveryFixture(t)
			w := recoveryWorker(t, s, &now, func(context.Context, DeliveryJob) DeliveryResult {
				s.db = testmysql.LoseReply(t, s.db, "JDLG_TEST_MYSQL_DSN", "SET status=")
				return DeliveryResult{Status: terminal, Reason: "known_rejection"}
			})
			if worked, err := w.RunOnce(context.Background()); !worked || err != nil {
				t.Fatal("lost final write response", worked, err)
			}
			var status, reason string
			if err := s.db.QueryRow("SELECT status,last_error FROM mini_notification_deliveries").Scan(&status, &reason); err != nil || status != terminal || reason != "known_rejection" {
				t.Fatal("lost terminal evidence", status, reason, err)
			}
		})
	}
}
