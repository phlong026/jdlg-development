package contentimport

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"service/internal/testmysql"
)

// e2c6e941: exercise the actual migrations and reconnect at each point where an
// interrupted import could cause a second provider request. The provider, media
// storage and draft writer are the existing worker test doubles.
func TestHistoryGapImportRestartMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	testmysql.Apply(t, db, "share_tracking_up.sql", "phase3_content_import_up.sql", "phase3_content_import_history_up.sql", "phase3_import_reconciliation_up.sql")
	for _, tc := range []struct {
		name        string
		sent, saved bool
		wantStatus  string
		calls       []string
	}{
		{"before_send", false, false, Ready, []string{"resolve", "media", "draft"}},
		{"sent_without_result", true, false, Uncertain, nil},
		{"resolution_saved", true, true, Ready, []string{"media", "draft"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newStore := func() *SQLStore {
				t.Helper()
				store, err := NewSQLStore(db, tc.name)
				if err != nil {
					t.Fatal(err)
				}
				return store
			}
			worker, calls := workerFixture()
			job := calls.job
			request := Request{Tenant: tc.name, Actor: job.Actor, Owner: job.Owner, URL: job.URL, Platform: job.Platform, Rights: "own", Key: "request-001"}
			store := newStore()
			submitted, err := store.Submit(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			lease, err := store.Claim(ctx, time.Now(), time.Minute)
			if err != nil || lease.ID != submitted.ID {
				t.Fatalf("claim: %v", err)
			}
			if tc.sent {
				if err := store.BeginResolve(ctx, lease.ID, lease.LeaseToken); err != nil {
					t.Fatal(err)
				}
			}
			if tc.saved {
				result, err := worker.Resolvers[job.Platform].ResolveDocument(ctx, job.URL)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.SaveResolution(ctx, lease.ID, lease.LeaseToken, result); err != nil {
					t.Fatal(err)
				}
			}
			// Discard all pooled connections. Advance only the fixture clock past
			// the lease, keeping both Worker and SQLStore on the same time base.
			db.SetMaxIdleConns(0)
			db.SetMaxIdleConns(2)
			reopened := newStore()
			worker.Store = reopened
			worker.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
			reopened.now = worker.Now
			calls.order = nil
			worked, err := worker.RunOnce(ctx)
			if err != nil || worked != (tc.wantStatus == Ready) || !slices.Equal(calls.order, tc.calls) {
				t.Fatalf("resume worked=%t, calls=%v, err=%v", worked, calls.order, err)
			}
			if err := store.Finish(ctx, lease.ID, lease.LeaseToken, Failed, "", "late_failure"); !errors.Is(err, ErrConflict) {
				t.Fatalf("stale worker changed final state: %v", err)
			}
			again, err := reopened.Submit(ctx, request)
			if err != nil || again.ID != lease.ID || again.Status != tc.wantStatus || again.CanRetry {
				t.Fatalf("repeated submission status=%s retry=%t err=%v", again.Status, again.CanRetry, err)
			}
			if tc.wantStatus == Uncertain {
				if again.ErrorCode != "provider_result_unknown" || again.ContentID != "" {
					t.Fatal("lost provider uncertainty")
				}
				if _, err := reopened.Retry(ctx, job.Actor, lease.ID); !errors.Is(err, ErrConflict) {
					t.Fatalf("uncertain result became retryable: %v", err)
				}
			} else if again.ContentID != "saved-content-0001" {
				t.Fatal("draft not preserved")
			}
			if worked, err = worker.RunOnce(ctx); err != nil || worked || !slices.Equal(calls.order, tc.calls) {
				t.Fatalf("replayed completed work: %v, %v", calls.order, err)
			}
		})
	}
}
