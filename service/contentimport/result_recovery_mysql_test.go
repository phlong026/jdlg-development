package contentimport

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"service/internal/testmysql"
)

func TestImportRecoveryLostWriteReplyMySQL(t *testing.T) {
	for _, fault := range []string{"COMMIT", "SET status='downloading',resolution_json=?", "resolution_json=CASE WHEN ?='ready'"} {
		t.Run(fault, func(t *testing.T) {
			db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			testmysql.Apply(t, db, "share_tracking_up.sql", "phase3_content_import_up.sql", "phase3_content_import_history_up.sql", "phase3_import_reconciliation_up.sql")
			wrapped := testmysql.LoseReply(t, db, "JDLG_TEST_MYSQL_DSN", fault)
			store, err := NewSQLStore(wrapped, "local")
			if err != nil {
				t.Fatal(err)
			}
			w, m := workerFixture()
			w.Store = store
			request := Request{Tenant: "local", Actor: m.job.Actor, Owner: m.job.Owner, URL: m.job.URL, Platform: m.job.Platform, Rights: "own", Key: "request-001"}
			submitted, err := store.Submit(ctx, request)
			if err != nil {
				t.Fatalf("submission acknowledgement: %v", err)
			}
			if worked, err := w.RunOnce(ctx); !worked || err != nil {
				t.Fatalf("result acknowledgement: %v %v", worked, err)
			}
			reopened, err := NewSQLStore(db, "local")
			if err != nil {
				t.Fatal(err)
			}
			again, err := reopened.Submit(ctx, request)
			if err != nil || again.ID != submitted.ID || again.Status != Ready || again.ContentID != "saved-content-0001" {
				t.Fatalf("recovered result: %+v, %v", again, err)
			}
			w.Store = reopened
			if worked, err := w.RunOnce(ctx); worked || err != nil || !slices.Equal(m.order, []string{"resolve", "media", "draft"}) {
				t.Fatal("duplicate provider/media/draft call", worked, err, m.order)
			}
			request.Owner = "another-owner"
			if _, err := reopened.Submit(ctx, request); !errors.Is(err, ErrConflict) {
				t.Fatal("mismatched request reused result", err)
			}
		})
	}
}

func TestImportRecoveryCancelledAfterProviderReplyUsesSavedDocumentMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	testmysql.Apply(t, db, "share_tracking_up.sql", "phase3_content_import_up.sql", "phase3_content_import_history_up.sql", "phase3_import_reconciliation_up.sql")
	store, err := NewSQLStore(db, "local")
	if err != nil {
		t.Fatal(err)
	}
	w, m := workerFixture()
	w.Store = store
	job, err := store.Submit(ctx, Request{Tenant: "local", Actor: m.job.Actor, Owner: m.job.Owner, URL: m.job.URL, Platform: m.job.Platform, Rights: "own", Key: "request-001"})
	if err != nil {
		t.Fatal(err)
	}
	resolver := w.Resolvers[Douyin]
	w.Resolvers[Douyin] = documentResolverFunc(func(ctx context.Context, link string) (Document, error) {
		doc, err := resolver.ResolveDocument(ctx, link)
		cancel()
		return doc, err
	})
	if worked, err := w.RunOnce(ctx); !worked || err == nil {
		t.Fatal("worker ignored cancellation", worked, err)
	}
	var saved bool
	if err := db.QueryRow("SELECT status='downloading' AND request_sent=TRUE AND resolution_json IS NOT NULL FROM content_import_jobs WHERE import_id=?", job.ID).Scan(&saved); err != nil || !saved {
		t.Fatal("cancelled worker discarded a paid reply", err)
	}
	w.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	store.now = w.Now
	if worked, err := w.RunOnce(context.Background()); !worked || err != nil || !slices.Equal(m.order, []string{"resolve", "media", "draft"}) {
		t.Fatal("failed to resume stored provider reply", worked, err, m.order)
	}
}

func TestImportRecoveryUnclassifiedProviderTimeoutCannotBecomeOrdinaryFailureMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	ctx := context.Background()
	testmysql.Apply(t, db, "share_tracking_up.sql", "phase3_content_import_up.sql", "phase3_content_import_history_up.sql", "phase3_import_reconciliation_up.sql")
	store, err := NewSQLStore(db, "local")
	if err != nil {
		t.Fatal(err)
	}
	w, m := workerFixture()
	w.Store = store
	for i, providerErr := range []error{context.DeadlineExceeded, &ResolveError{Code: "invalid upstream message", Uncertain: true}} {
		req := Request{Tenant: "local", Actor: m.job.Actor, Owner: m.job.Owner, URL: m.job.URL, Platform: m.job.Platform, Rights: "own", Key: []string{"request-one", "request-two"}[i]}
		job, err := store.Submit(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		w.Resolvers[Douyin] = documentResolverFunc(func(context.Context, string) (Document, error) { calls++; return Document{}, providerErr })
		if worked, err := w.RunOnce(ctx); !worked || err != nil {
			t.Fatal(worked, err)
		}
		got, err := store.Get(ctx, m.job.Actor, job.ID)
		if err != nil || got.Status != Uncertain || got.CanRetry || got.ErrorCode != "provider_result_unknown" {
			t.Fatalf("lost ambiguous result: status=%s retry=%t code=%s err=%v", got.Status, got.CanRetry, got.ErrorCode, err)
		}
		if _, err := store.Retry(ctx, m.job.Actor, job.ID); !errors.Is(err, ErrConflict) {
			t.Fatal("allowed another provider call", err)
		}
		if worked, err := w.RunOnce(ctx); worked || err != nil || calls != 1 {
			t.Fatal("duplicate provider submission", worked, err, calls)
		}
	}
}

func TestImportRecoveryLostExplicitRetryCommitKeepsSnapshotMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	ctx := context.Background()
	testmysql.Apply(t, db, "share_tracking_up.sql", "phase3_content_import_up.sql", "phase3_content_import_history_up.sql", "phase3_import_reconciliation_up.sql")
	s, err := NewSQLStore(db, "local")
	if err != nil {
		t.Fatal(err)
	}
	w, m := workerFixture()
	j, err := s.Submit(ctx, Request{Tenant: "local", Actor: m.job.Actor, Owner: m.job.Owner, URL: m.job.URL, Platform: m.job.Platform, Rights: "own", Key: "request-retry"})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := s.Claim(ctx, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BeginResolve(ctx, j.ID, lease.LeaseToken); err != nil {
		t.Fatal(err)
	}
	doc, err := w.Resolvers[Douyin].ResolveDocument(ctx, j.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveResolution(ctx, j.ID, lease.LeaseToken, doc); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(ctx, j.ID, lease.LeaseToken, Failed, "", "draft_save_failed"); err != nil {
		t.Fatal(err)
	}
	s.db = testmysql.LoseReply(t, db, "JDLG_TEST_MYSQL_DSN", "COMMIT")
	retry, err := s.Retry(ctx, m.job.Actor, j.ID)
	if err != nil || retry.Status != Downloading || retry.ID != j.ID {
		t.Fatal("lost explicit retry response", retry.Status, err)
	}
	w.Store = s
	if worked, err := w.RunOnce(ctx); !worked || err != nil || !slices.Equal(m.order, []string{"resolve", "media", "draft"}) {
		t.Fatal("snapshot not reused", worked, err, m.order)
	}
}
