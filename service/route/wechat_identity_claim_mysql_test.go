package route

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"service/model"
	"service/tracking"
)

func TestWechatIdentityClaimMySQLLocksAccountAndRollsBackOnCancel(t *testing.T) {
	db := openPhase3MySQLLiveDB(t)
	defer db.Close()
	applyPhase3MySQLMigrations(t, db)
	users := &model.UserModel{DB: db}
	ctx := context.Background()
	const tenant, openID, account = "mysql-claim-final-lock", "fixture-openid-final-lock", int64(90981)
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS users (
		id BIGINT PRIMARY KEY, user_type VARCHAR(24) NOT NULL, status VARCHAR(24),
		merge_status VARCHAR(24) NOT NULL DEFAULT 'normal', openid VARCHAR(128)
	) ENGINE=InnoDB`); err != nil {
		t.Fatal(err)
	}
	// The share-scope suite can create a smaller users fixture first.
	var hasOpenID int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema=DATABASE() AND table_name='users' AND column_name='openid'`).Scan(&hasOpenID); err != nil {
		t.Fatal(err)
	}
	if hasOpenID == 0 {
		if _, err := db.ExecContext(ctx, "ALTER TABLE users ADD COLUMN openid VARCHAR(128)"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO users (id,user_type,status,openid) VALUES (?,'miniprogram','active',?)", account, openID); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, cleanup := range []struct {
			query string
			value any
		}{
			{"DELETE FROM users WHERE id=?", account},
			{"DELETE FROM tracking_records WHERE tenant_id=?", tenant},
			{"DELETE FROM tracking_tenant_lock WHERE tenant_id=?", tenant},
		} {
			if _, err := db.ExecContext(ctx, cleanup.query, cleanup.value); err != nil {
				t.Errorf("cleanup fixture: %v", err)
			}
		}
	}()
	svc := tracking.New(tracking.NewSQLStore(db, 4, 4), tracking.Config{
		Tenant: tenant, Enabled: true, WechatIdentityEnabled: true, WechatIdentityVersion: "fixture-v1",
		ConsentVersion: "fixture-analytics", DefaultOwner: "fixture-owner",
		Routes: map[string]tracking.Route{"pages/index/index": {Public: true}},
	})
	svc.WechatIdentityKey = []byte("fixture-only-mysql-claim-signing-key-1234")
	svc.Code2Session = func(context.Context, string) (string, error) { return openID, nil }
	const client, token = "client-0000001", "fixture-token"
	enabled := true
	prepared, err := svc.PrepareWechatIdentityConsent(ctx, openID, account, client)
	if err != nil {
		t.Fatal(err)
	}
	consent, err := svc.SetWechatIdentityConsent(ctx, openID, account, tracking.WechatIdentityChoice{
		Enabled: &enabled, Client: client, Terms: svc.WechatIdentityTerms(), Revision: prepared.Revision, Recovery: prepared.Recovery,
	})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := svc.IssueWechatIdentity(ctx, tracking.WechatIdentityInput{Code: "fixture-code", Client: client, Consent: "fixture-analytics", Permit: consent.Permit})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := svc.Enter(ctx, tracking.EntryInput{Route: "pages/index/index", Client: client, Consent: "fixture-analytics", WechatIdentity: handle.Identity}, 0)
	if err != nil {
		t.Fatal(err)
	}
	event := tracking.Event{Schema: 1, ID: "mysql-fixture-view", Type: "page_view", Session: entry.Session, View: "mysql-fixture-page", Route: entry.Route, Occurred: svc.Now(), AppState: "foreground", PageState: "visible"}
	if out, err := svc.Accept(ctx, entry.Token, []tracking.Event{event}); err != nil || len(out) != 1 || out[0].Status != "accepted" {
		t.Fatalf("view fixture: %+v %v", out, err)
	}
	proof, err := svc.WechatIdentityClaimProof(ctx, openID, account, token)
	if err != nil || proof == "" {
		t.Fatalf("claim proof: %v", err)
	}

	verify := func(ctx context.Context) (string, error) { return trackingWechatAccount(ctx, users, account) }
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	if err = svc.CompleteWechatIdentityClaim(cancelled, proof, openID, account, token, func(finalCtx context.Context) (string, error) {
		tx, ok := tracking.SourceReadDB(finalCtx, db).(*sql.Tx)
		if !ok || tx == nil {
			t.Error("final account check did not receive the claim transaction")
		}
		current, err := verify(finalCtx)
		if err != nil {
			return "", err
		}
		competing, closeCompeting := context.WithTimeout(ctx, 200*time.Millisecond)
		defer closeCompeting()
		competingTx, err := db.BeginTx(competing, nil)
		if err != nil {
			return "", err
		}
		defer competingTx.Rollback()
		if _, err := competingTx.ExecContext(competing, "UPDATE users SET status='banned' WHERE id=?", account); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("competing writer did not wait on the account row: %v", err)
		}
		cancel()
		return current, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("claim cancellation: %v", err)
	}
	var count int
	linkQuery := "SELECT COUNT(*) FROM tracking_records WHERE tenant_id=? AND kind='identity' AND record_id=?"
	if err = db.QueryRowContext(ctx, linkQuery, tenant, entry.Session).Scan(&count); err != nil || count != 0 {
		t.Fatalf("cancelled claim left %d links: %v", count, err)
	}
	if err = svc.CompleteWechatIdentityClaim(ctx, proof, openID, account, token, verify); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, linkQuery, tenant, entry.Session).Scan(&count); err != nil || count != 1 {
		t.Fatalf("eligible claim saved %d links: %v", count, err)
	}
	if out, err := svc.GetWechatIdentityOutcome(ctx, prepared.Recovery, client); err != nil || out.Status != "enabled" || out.Revision != consent.Revision {
		t.Fatalf("read back committed consent: %+v %v", out, err)
	}
	if out, err := svc.WithdrawWechatIdentityOutcome(ctx, prepared.Recovery, client); err != nil || out.Status != "withdrawn" || out.Revision != consent.Revision {
		t.Fatalf("scoped withdrawal: %+v %v", out, err)
	}
	if active, err := svc.CheckWechatIdentityPermit(ctx, consent.Permit, client); err != nil || active {
		t.Fatalf("withdrawn permit active=%v: %v", active, err)
	}
}
