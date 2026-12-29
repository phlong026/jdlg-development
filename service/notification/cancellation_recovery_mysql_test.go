package notification

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func privacyDeliveryFixture(t *testing.T) (*SQLStore, time.Time) {
	t.Helper()
	s, now := deliveryRecoveryFixture(t)
	for _, part := range []struct{ file, table string }{{"share_tracking_up.sql", "tracking_records"}, {"phase3_notifications_up.sql", "mini_notification_event_jobs"}} {
		src, err := os.ReadFile("../sql/" + part.file)
		if err != nil {
			t.Fatal(err)
		}
		prefix := "CREATE TABLE IF NOT EXISTS " + part.table + " ("
		_, rest, ok := strings.Cut(string(src), prefix)
		if !ok {
			t.Fatal("missing schema", part.table)
		}
		stmt, _, _ := strings.Cut(rest, ";")
		deliveryExec(t, s.db, prefix+stmt)
	}
	deliveryExec(t, s.db, `INSERT INTO mini_notification_event_jobs(tenant_id,event_id,status,created_at,updated_at) VALUES('local','event-1','processed',?,?)`, now, now)
	deliveryExec(t, s.db, `INSERT INTO tracking_records(tenant_id,kind,record_id,visitor_key,occurred_at,payload)
 VALUES('local','notice_event','event-1','u:777',?,JSON_OBJECT('collection_id','collection-1','visitor_key','u:777','content_id','content-1','share_id','share-1'))`, now)
	deliveryExec(t, s.db, `UPDATE mini_notifications SET content_id='content-1',share_id='share-1',body='private-visitor-data'`)
	return s, now
}

func removeNotice(t *testing.T, s *SQLStore, how string, now time.Time) {
	t.Helper()
	ctx := context.Background()
	if how == "visitor" {
		if n, err := s.DeleteVisitorData(ctx, "u:777", now); err != nil || n != 1 {
			t.Fatalf("delete visitor count=%d err=%v", n, err)
		}
		return
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	switch how {
	case "event":
		err = s.DeleteEventProjectionsTx(ctx, tx, []string{"event-1"})
	case "collection":
		err = s.CancelCollectionPendingTx(ctx, tx, "collection-1", now)
	case "share":
		err = s.CancelPendingTx(ctx, tx, "", "share-1", now)
	case "content":
		err = s.CancelPendingTx(ctx, tx, "content-1", "", now)
	default:
		t.Fatal("unexpected removal")
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestCancellationFencesBothSidesOfDispatchMySQL(t *testing.T) {
	for _, how := range []string{"content", "share", "collection"} {
		for _, phase := range []string{"unsent", "sent", "legacy"} {
			t.Run(how+"_"+phase, func(t *testing.T) {
				ctx := context.Background()
				s, now := privacyDeliveryFixture(t)
				job, err := s.ClaimDelivery(ctx, "official_account", now, time.Minute, 3)
				if err != nil {
					t.Fatal(err)
				}
				token := job.Delivery.LeaseToken
				if phase == "sent" {
					token, err = s.BeginDelivery(ctx, job.Delivery.ID, token, now)
					if err != nil {
						t.Fatal(err)
					}
				} else if phase == "legacy" {
					deliveryExec(t, s.db, "UPDATE mini_notification_deliveries SET lease_token='old-worker-token'")
				}
				removeNotice(t, s, how, now)
				if n, err := s.UnreadCount(ctx, 9); err != nil || n != 0 {
					t.Fatal("cancelled inbox visible", n, err)
				}
				var status string
				if err := s.db.QueryRow("SELECT status FROM mini_notification_deliveries").Scan(&status); err != nil {
					t.Fatal(err)
				}
				if phase == "unsent" {
					if status != DeliveryCancelled {
						t.Fatal("unsent not cancelled", status)
					}
					if _, err = s.BeginDelivery(ctx, job.Delivery.ID, token, now); !errors.Is(err, ErrConflict) {
						t.Fatal("cancelled lease reusable", err)
					}
				} else if status != DeliveryUnknown {
					t.Fatal("possibly sent evidence discarded", status)
				}
				if phase == "sent" {
					if err := s.CompleteDelivery(ctx, job.Delivery.ID, token, DeliveryAccepted, "provider-after-revoke"); err != nil {
						t.Fatal("late provider acknowledgement lost", err)
					}
					if ok, err := s.RecordProviderReceipt(ctx, "provider-after-revoke", "success", now); err != nil || !ok {
						t.Fatal("receipt did not match", ok, err)
					}
				}
				if _, err = s.ClaimDelivery(ctx, "official_account", now.Add(time.Hour), time.Minute, 3); !errors.Is(err, ErrNoJob) {
					t.Fatal("revoked message requeued", err)
				}
			})
		}
	}
}

func TestErasureKeepsOnlyAnonymousProviderEvidenceMySQL(t *testing.T) {
	for _, how := range []string{"visitor", "event"} {
		for _, phase := range []string{"unsent", "sent", "accepted", "expired", "cancelled"} {
			t.Run(how+"_"+phase, func(t *testing.T) {
				s, now := privacyDeliveryFixture(t)
				ctx := context.Background()
				job, err := s.ClaimDelivery(ctx, "official_account", now, time.Minute, 3)
				if err != nil {
					t.Fatal(err)
				}
				token := job.Delivery.LeaseToken
				if phase != "unsent" {
					token, err = s.BeginDelivery(ctx, job.Delivery.ID, token, now)
					if err != nil {
						t.Fatal(err)
					}
				}
				const providerID = "message-private-101"
				if phase == "accepted" {
					if err := s.CompleteDelivery(ctx, job.Delivery.ID, token, DeliveryAccepted, providerID); err != nil {
						t.Fatal(err)
					}
					if _, err := s.RecordProviderReceipt(ctx, providerID, "early-private-text", now); err != nil {
						t.Fatal(err)
					}
				}
				if phase == "expired" {
					if _, err := s.ClaimDelivery(ctx, "official_account", now.Add(2*time.Minute), time.Minute, 3); !errors.Is(err, ErrNoJob) {
						t.Fatal(err)
					}
				}
				if phase == "cancelled" {
					removeNotice(t, s, "content", now)
				}
				removeNotice(t, s, how, now)
				for _, table := range []string{"mini_notifications", "mini_notification_deliveries", "mini_notification_event_jobs"} {
					var count int
					if err := s.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 0 {
						t.Fatalf("retained %s count=%d err=%v", table, count, err)
					}
				}
				if phase != "unsent" && phase != "accepted" {
					if err := s.CompleteDelivery(ctx, job.Delivery.ID, "sent:wrong-attempt", DeliveryAccepted, "other-id"); !errors.Is(err, ErrConflict) {
						t.Fatal("different attempt attached evidence", err)
					}
					if _, err := s.RecordProviderReceipt(ctx, providerID, "early-private-text", now); err != nil {
						t.Fatal(err)
					}
					if err := s.CompleteDelivery(ctx, job.Delivery.ID, token, DeliveryAccepted, providerID); err != nil {
						t.Fatal("late acknowledgement lost", err)
					}
				}
				if phase != "unsent" {
					if _, err := s.RecordProviderReceipt(ctx, providerID, "success", now.Add(time.Minute)); err != nil {
						t.Fatal(err)
					}
					if _, err := s.RecordProviderReceipt(ctx, providerID, "older", now); err != nil {
						t.Fatal(err)
					}
				}
				var count int
				if err := s.db.QueryRow("SELECT COUNT(*) FROM mini_notification_provider_receipts").Scan(&count); err != nil || count != 0 {
					t.Fatal("raw provider evidence retained after erasure", count, err)
				}
				if err := s.db.QueryRow("SELECT COUNT(*) FROM mini_notification_erased_evidence").Scan(&count); err != nil {
					t.Fatal(err)
				}
				if phase == "unsent" {
					if count != 0 {
						t.Fatal("unsent became evidence")
					}
					return
				}
				if count != 1 {
					t.Fatal("wrong anonymous evidence count", count)
				}
				var valid bool
				err = s.db.QueryRow(`SELECT receipt_result='success' AND receipt_at=? AND provider_hash=SHA2(CONCAT('local:',?),256) AND attempt_hash<>? FROM mini_notification_erased_evidence`, now.Add(time.Minute), providerID, token).Scan(&valid)
				if err != nil || !valid {
					t.Fatal("late receipt missing or obsolete after deletion", err)
				}
				if _, err := s.ClaimDelivery(ctx, "official_account", now.Add(time.Hour), time.Minute, 3); !errors.Is(err, ErrNoJob) {
					t.Fatal("erasure recreated a dispatch", err)
				}
			})
		}
	}
}

func TestErasureLocksUnsentAttemptBeforeFinalDeleteMySQL(t *testing.T) {
	s, _ := privacyDeliveryFixture(t)
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	from := " FROM mini_notification_deliveries d WHERE tenant_id=?"
	if err := s.preserveErasedDispatches(ctx, tx, from, []any{"local"}); err != nil {
		t.Fatal(err)
	}
	contender, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer contender.Rollback()
	var id string
	err = contender.QueryRowContext(ctx, "SELECT delivery_id FROM mini_notification_deliveries WHERE tenant_id='local' AND delivery_id='delivery-1' FOR UPDATE NOWAIT").Scan(&id)
	if err == nil || !strings.Contains(err.Error(), "3572") {
		t.Fatalf("unsent delivery was not fenced during deletion: %v", err)
	}
}

func TestLegacyDispatchLateReceiptMySQL(t *testing.T) {
	for _, how := range []string{"content", "collection", "expiry", "event", "visitor", "expiry_then_delete", "cancel_then_delete"} {
		t.Run(how, func(t *testing.T) {
			s, now := privacyDeliveryFixture(t)
			ctx := context.Background()
			token, err := randomToken()
			if err != nil {
				t.Fatal(err)
			}
			deliveryExec(t, s.db, "UPDATE mini_notification_deliveries SET status='processing', lease_token=?, lease_until=?", token, now)
			if how == "expiry" || how == "expiry_then_delete" {
				if _, err := s.ClaimDelivery(ctx, "official_account", now.Add(time.Minute), time.Minute, 3); !errors.Is(err, ErrNoJob) {
					t.Fatal("legacy reissued", err)
				}
			} else if how == "cancel_then_delete" {
				removeNotice(t, s, "content", now)
			} else {
				removeNotice(t, s, how, now)
			}
			if strings.HasSuffix(how, "_then_delete") {
				removeNotice(t, s, "event", now)
			}
			other, err := randomToken()
			if err != nil {
				t.Fatal(err)
			}
			if err := s.CompleteDelivery(ctx, "delivery-1", other, DeliveryAccepted, "wrong"); !errors.Is(err, ErrConflict) {
				t.Fatal("other attempt matched", err)
			}
			if err := s.CompleteDelivery(ctx, "delivery-1", token, DeliveryAccepted, "legacy-reply"); err != nil {
				t.Fatal("lost legacy reply", err)
			}
			if err := s.CompleteDelivery(ctx, "delivery-1", token, DeliveryAccepted, "replacement"); !errors.Is(err, ErrConflict) {
				t.Fatal("replaced legacy evidence", err)
			}
			if _, err := s.RecordProviderReceipt(ctx, "legacy-reply", "success", now); err != nil {
				t.Fatal(err)
			}
			var ok bool
			if how == "content" || how == "collection" || how == "expiry" {
				err = s.db.QueryRow("SELECT status='unknown' AND lease_token IS NULL AND lease_until IS NULL AND provider_msg_id='legacy-reply' AND provider_status='success' FROM mini_notification_deliveries").Scan(&ok)
			} else {
				err = s.db.QueryRow("SELECT dispatch_state='unknown' AND attempt_hash=SHA2(?,256) AND provider_hash=SHA2('local:legacy-reply',256) AND receipt_result='success' AND NOT EXISTS(SELECT 1 FROM mini_notification_provider_receipts) FROM mini_notification_erased_evidence", token).Scan(&ok)
			}
			if err != nil || !ok {
				t.Fatal("legacy evidence lost or status changed", err)
			}
			if _, err := s.ClaimDelivery(ctx, "official_account", now.Add(time.Hour), time.Minute, 3); !errors.Is(err, ErrNoJob) {
				t.Fatal("legacy late reply reissued", err)
			}
		})
	}
}
func TestMalformedDispatchCannotSupplyEvidenceMySQL(t *testing.T) {
	for _, token := range []string{"", "plain-legacy", "sent:predictable", strings.Repeat("A", 32), "sent:" + strings.Repeat("g", 32), "unsent:" + strings.Repeat("g", 32), "unsent:" + strings.Repeat("A", 32)} {
		s, now := privacyDeliveryFixture(t)
		deliveryExec(t, s.db, "UPDATE mini_notification_deliveries SET status='processing',lease_token=?,lease_until=?", token, now)
		removeNotice(t, s, "content", now)
		var fenced bool
		if err := s.db.QueryRow("SELECT status='unknown' AND lease_token IS NULL FROM mini_notification_deliveries").Scan(&fenced); err != nil || !fenced {
			t.Fatal("malformed token retained", err)
		}
		removeNotice(t, s, "event", now)
		if err := s.CompleteDelivery(context.Background(), "delivery-1", token, DeliveryAccepted, "unsafe"); err == nil {
			t.Fatal("malformed token matched")
		}
	}
}
