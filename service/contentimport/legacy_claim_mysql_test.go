package contentimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"service/internal/testmysql"
	"service/tracking"
)

func legacyClaimStore(t *testing.T) (*SQLStore, time.Time) {
	t.Helper()
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	testmysql.Apply(t, db, "share_tracking_up.sql", "phase3_content_import_up.sql", "phase3_content_import_history_up.sql")
	store, err := NewSQLStore(db, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	return store, now
}

func legacyClaimExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	res, err := db.ExecContext(t.Context(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); n != 1 || err != nil {
		t.Fatalf("affected=%d err=%v", n, err)
	}
}

func legacyClaimRequest(i int) Request {
	actor := int64(7)
	if i == 16 {
		actor++
	}
	return Request{Tenant: "tenant-a", Actor: actor, Owner: "owner-1", Key: fmt.Sprintf("request-%03d", i), Platform: Douyin, URL: "https://v.douyin.com/example", Rights: "authorized"}
}

func legacyClaimReceipt(t *testing.T, db *sql.DB, req Request, id, contentID string) {
	t.Helper()
	legacyClaimExec(t, db, `INSERT INTO tracking_records (tenant_id,kind,record_id,owner_id,content_id,occurred_at,payload)
		VALUES (?,'content_import_result', SHA2(CONCAT('content-import:',?,':',?),256),?,?,UTC_TIMESTAMP(6),
		JSON_OBJECT('content_id',?,'signature',REPEAT('a',64)))`, req.Tenant, req.Actor, id, req.Owner, contentID, contentID)
}

func TestLegacyImportExpiredReceiptsStopBeforeLease(t *testing.T) {
	ctx := t.Context()
	store, now := legacyClaimStore(t)
	db := store.db
	const lease = 3 * time.Minute
	var first string
	for i := 0; i < 31; i++ {
		req := legacyClaimRequest(i)
		job, err := store.Submit(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if i >= 17 {
			legacyClaimExec(t, db, `UPDATE content_import_jobs SET status='uncertain',request_sent=TRUE,error_code='submission_uncertain' WHERE import_id=?`, job.ID)
			continue
		}
		if i == 0 {
			first = job.ID
		}
		prefix := "_"
		if i >= 12 {
			prefix = "-"
		}
		legacyClaimExec(t, db, `UPDATE content_import_jobs SET status='downloading',request_sent=TRUE,resolution_json='{}',
			created_at=?,lease_until=?,lease_token='old-lease' WHERE import_id=?`, now.Add(-time.Hour), now, job.ID)
		legacyClaimReceipt(t, db, req, job.ID, fmt.Sprintf("%s%031d", prefix, i))
	}
	normal, err := store.Submit(ctx, legacyClaimRequest(31))
	if err != nil {
		t.Fatal(err)
	}
	var repeat [2]int
	served := 0
	for cycle := range repeat {
		for {
			job, err := store.Claim(ctx, now.Add(time.Duration(cycle)*lease), lease)
			if errors.Is(err, ErrNoJob) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if job.ID == normal.ID {
				served++
				if err := store.Finish(ctx, job.ID, job.LeaseToken, Ready, "new-content", ""); err != nil {
					t.Fatal(err)
				}
				continue
			}
			repeat[cycle]++
			if repeat[cycle] > 17 {
				t.Fatal("unbounded queue")
			}
		}
	}
	var pending7, pending8, held, uncertain int
	err = db.QueryRowContext(ctx, `SELECT SUM(status IN ('queued','resolving','downloading') AND actor_id=7),
		SUM(status IN ('queued','resolving','downloading') AND actor_id=8),
		SUM(status='review' AND request_sent AND resolution_json='{}' AND lease_token='old-lease' AND lease_until=? AND updated_at=? AND content_id='' AND error_code=''),
		SUM(status='uncertain' AND error_code='submission_uncertain' AND request_sent AND resolution_json IS NULL)
		FROM content_import_jobs`, now, now).Scan(&pending7, &pending8, &held, &uncertain)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("repeat_claims=%v pending=%d+%d held_intact=%d uncertain=%d fresh=%d", repeat, pending7, pending8, held, uncertain, served)
	if repeat != [2]int{} || pending7+pending8 != 0 || held != 17 || uncertain != 14 || served != 1 {
		t.Fatal("historical tasks must be isolated without blocking normal imports")
	}
	if _, err := store.Retry(ctx, 7, first); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry=%v", err)
	}
	if err := store.Finish(ctx, first, "old-lease", Ready, "late-content", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("late finish=%v", err)
	}
	if err := store.Renew(ctx, first, "old-lease", now.Add(-time.Second), lease); !errors.Is(err, ErrConflict) {
		t.Fatalf("late renewal=%v", err)
	}
	replayed, err := store.Submit(ctx, legacyClaimRequest(0))
	if err != nil || replayed.ID != first || replayed.Status != "review" || replayed.CanRetry {
		t.Fatalf("unexpected replay: %+v %v", replayed, err)
	}
	assertPublicJob(t, replayed)
	got, err := store.Get(ctx, 7, first)
	if err != nil || got != replayed {
		t.Fatalf("unexpected get: %+v %v", got, err)
	}
	list, err := store.List(ctx, 7, []string{"owner-1"}, 50)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, job := range list {
		if job.Status == "review" {
			assertPublicJob(t, job)
			if job.CanRetry || job.ContentID != "" {
				t.Fatal("unverified content link or retry")
			}
			seen++
		}
	}
	if seen != 16 {
		t.Fatalf("visible reviews=%d", seen)
	}
	if err := store.DeleteHistory(ctx, 7, []string{"owner-1"}, first); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, 7, first); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hidden job get=%v", err)
	}
	if _, err := store.Submit(ctx, legacyClaimRequest(0)); !errors.Is(err, ErrConflict) {
		t.Fatalf("hidden replay=%v", err)
	}
	// Releasing review cases must restore all slots without lifting the cap.
	for i := range maxPendingPerActor {
		if _, err := store.Submit(ctx, legacyClaimRequest(100+i)); err != nil {
			t.Fatalf("slot %d remains occupied: %v", i+1, err)
		}
	}
	if _, err := store.Submit(ctx, legacyClaimRequest(200)); !errors.Is(err, ErrConflict) {
		t.Fatalf("pending quota exceeded: %v", err)
	}
}

func TestLegacyImportWorkerKeepsActiveLeaseAndValidatesReady(t *testing.T) {
	store, now := legacyClaimStore(t)
	ctx := t.Context()
	req := legacyClaimRequest(1)
	job, err := store.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	worker, _ := workerFixture()
	worker.Store = store
	worker.SaveDraft = func(_ context.Context, _ Job, _ Document, _ []tracking.Asset) (string, error) {
		id := "-" + strings.Repeat("a", 31)
		legacyClaimReceipt(t, store.db, req, job.ID, id)
		return id, nil
	}
	// Renew must advance the lease even when the test clock would stand still.
	store.now = func() time.Time { now = now.Add(time.Millisecond); return now }
	worker.Now = store.now
	worked, err := worker.RunOnce(ctx)
	if !worked || !errors.Is(err, errInvalidRequest) {
		t.Fatalf("terminal write bypassed ID validation: worked=%v, %v", worked, err)
	}
	if next, err := store.Claim(ctx, now, worker.LeaseDuration); !errors.Is(err, ErrNoJob) {
		t.Fatalf("active task reclaimed: %s %v", next.ID, err)
	}
	if active, err := store.Get(ctx, req.Actor, job.ID); err != nil || active.Status != Downloading {
		t.Fatalf("active task changed: %s %v", active.Status, err)
	}
	worker.Now = func() time.Time { return now.Add(2 * time.Minute) }
	worker.Authorize = func(context.Context, Job) error {
		t.Fatal("replayed worker started")
		return nil
	}
	if worked, err := worker.RunOnce(ctx); worked || err != nil {
		t.Fatalf("expired receipt reached worker: worked=%v, %v", worked, err)
	}
	if held, err := store.Get(ctx, req.Actor, job.ID); err != nil || held.Status != "review" {
		t.Fatalf("not quarantined: %s %v", held.Status, err)
	}
}

func TestLegacyImportReceiptBoundaries(t *testing.T) {
	store, now := legacyClaimStore(t)
	ctx := t.Context()
	var want []string
	for i, scenario := range []string{"wrong-owner", "mismatch", "broken-snapshot", "hidden", "valid", "other-tenant", "other-actor", "absent"} {
		req := legacyClaimRequest(i)
		job, err := store.Submit(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		legacyClaimExec(t, store.db, `UPDATE content_import_jobs SET status='downloading',request_sent=TRUE,
			resolution_json='{}',lease_until=?,created_at=? WHERE import_id=?`, now, now.Add(time.Duration(i)*time.Second), job.ID)
		id := "_" + strings.Repeat("a", 31)
		switch scenario {
		case "wrong-owner":
			req.Owner = "owner-2"
			id = "valid-format"
		case "mismatch":
			legacyClaimReceipt(t, store.db, req, job.ID, "valid-format")
			legacyClaimExec(t, store.db, `UPDATE tracking_records SET content_id='different' WHERE content_id='valid-format' AND owner_id=?`, req.Owner)
			continue
		case "broken-snapshot":
			legacyClaimExec(t, store.db, `UPDATE content_import_jobs SET resolution_json='{' WHERE import_id=?`, job.ID)
		case "hidden":
			if err := store.DeleteHistory(ctx, req.Actor, []string{req.Owner}, job.ID); err != nil {
				t.Fatal(err)
			}
		case "valid":
			id = "valid-content"
			want = append(want, job.ID)
		case "other-tenant":
			req.Tenant = "tenant-b"
			want = append(want, job.ID)
		case "other-actor":
			req.Actor++
			want = append(want, job.ID)
		case "absent":
			want = append(want, job.ID)
			continue
		}
		legacyClaimReceipt(t, store.db, req, job.ID, id)
	}
	for _, id := range want {
		job, err := store.Claim(ctx, now, time.Minute)
		if err != nil || job.ID != id || job.Status != Downloading || !job.RequestSent || job.Document == nil {
			t.Fatalf("expected resumable job %s, got %s err=%v", id, job.ID, err)
		}
	}
	if _, err := store.Claim(ctx, now, time.Minute); !errors.Is(err, ErrNoJob) {
		t.Fatalf("unexpected extra claim: %v", err)
	}
	req := legacyClaimRequest(2)
	held, err := store.Submit(ctx, req)
	if err != nil || held.Status != Review || held.Document != nil || held.CanRetry || held.ContentID != "" {
		t.Errorf("damaged snapshot replay: %q %v", held.Status, err)
	}
	if _, err := store.Retry(ctx, req.Actor, held.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("damaged snapshot retry: %v", err)
	}
	if visible, err := store.Get(ctx, req.Actor, held.ID); err != nil || visible.Status != Review {
		t.Errorf("damaged snapshot lookup: %v", err)
	}
	var n int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM content_import_jobs WHERE status='review'`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("isolated=%d err=%v", n, err)
	}
}

func TestLegacyImportConcurrentClaims(t *testing.T) {
	store, now := legacyClaimStore(t)
	ctx := t.Context()
	req := legacyClaimRequest(0)
	old, err := store.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	legacyClaimExec(t, store.db, `UPDATE content_import_jobs SET status='downloading',request_sent=TRUE,resolution_json='{}',
		created_at=?,lease_until=?,lease_token='expired' WHERE import_id=?`, now.Add(-time.Hour), now, old.ID)
	legacyClaimReceipt(t, store.db, req, old.ID, "_"+strings.Repeat("a", 31))
	next, err := store.Submit(ctx, legacyClaimRequest(1))
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		job Job
		err error
	}
	const workers = 8
	claims := make(chan result, workers)
	start := make(chan struct{})
	for range workers {
		go func() {
			<-start
			job, err := store.Claim(ctx, now, time.Minute)
			claims <- result{job, err}
		}()
	}
	close(start)
	served := 0
	for range workers {
		r := <-claims
		switch {
		case errors.Is(r.err, ErrNoJob):
		case r.err == nil && r.job.ID == next.ID && r.job.Status == Resolving:
			served++
		default:
			t.Errorf("unexpected claim %s err=%v", r.job.ID, r.err)
		}
	}
	if served != 1 {
		t.Fatalf("valid job claimed %d times", served)
	}
	if held, err := store.Get(ctx, req.Actor, old.ID); err != nil || held.Status != "review" {
		t.Fatalf("held status=%s err=%v", held.Status, err)
	}
}
