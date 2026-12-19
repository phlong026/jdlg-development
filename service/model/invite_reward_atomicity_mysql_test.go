package model

import (
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"service/internal/testmysql"
)

func inviteRewardTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := testmysql.Open(t, "JDLG_REWARD_TEST_MYSQL_DSN")
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS users (
		id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
		stones BIGINT UNSIGNED NOT NULL DEFAULT 0
	) ENGINE=InnoDB`); err != nil {
		t.Fatal(err)
	}
	for _, initTable := range []func() error{
		NewInviteRelationModel(db).InitTable,
		NewStoneRecordModel(db).InitTable,
	} {
		if err := initTable(); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func seedInviteRewardUsers(t *testing.T, db *sql.DB, ids ...int64) {
	t.Helper()
	for _, id := range ids {
		if _, err := db.Exec("INSERT INTO users(id,stones) VALUES (?,0)", id); err != nil {
			t.Fatal(err)
		}
	}
}

func inviteRewardSnapshot(t *testing.T, db *sql.DB, userIDs ...int64) ([]int64, int64, int64) {
	t.Helper()
	balances := make([]int64, 0, len(userIDs))
	for _, id := range userIDs {
		var stones int64
		if err := db.QueryRow("SELECT stones FROM users WHERE id=?", id).Scan(&stones); err != nil {
			t.Fatal(err)
		}
		balances = append(balances, stones)
	}
	var relations, records int64
	if err := db.QueryRow("SELECT COUNT(*) FROM invite_relations").Scan(&relations); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM stone_records").Scan(&records); err != nil {
		t.Fatal(err)
	}
	return balances, relations, records
}

func TestBindWithRewardsCommitsRelationBalancesAndLedgersOnce(t *testing.T) {
	db := inviteRewardTestDB(t)
	seedInviteRewardUsers(t, db, 101, 102)
	model := NewInviteRelationModel(db)

	created, err := model.BindWithRewards(101, 102, 50)
	if err != nil || !created {
		t.Fatalf("first bind: created=%v err=%v", created, err)
	}
	created, err = model.BindWithRewards(101, 102, 50)
	if err != nil || created {
		t.Fatalf("replay: created=%v err=%v", created, err)
	}

	balances, relations, records := inviteRewardSnapshot(t, db, 101, 102)
	if fmt.Sprint(balances) != "[50 50]" || relations != 1 || records != 2 {
		t.Fatalf("partial or duplicate reward: balances=%v relations=%d records=%d", balances, relations, records)
	}
}

func TestBindWithRewardsRollsBackEveryWriteAndCanRetry(t *testing.T) {
	db := inviteRewardTestDB(t)
	seedInviteRewardUsers(t, db, 201, 202)
	model := NewInviteRelationModel(db)
	if _, err := db.Exec(`CREATE TRIGGER reward_test_reject_ledger BEFORE INSERT ON stone_records
		FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ledger rejected'`); err != nil {
		t.Fatal(err)
	}

	if created, err := model.BindWithRewards(201, 202, 50); err == nil || created {
		t.Fatalf("failed ledger accepted: created=%v err=%v", created, err)
	}
	balances, relations, records := inviteRewardSnapshot(t, db, 201, 202)
	if fmt.Sprint(balances) != "[0 0]" || relations != 0 || records != 0 {
		t.Fatalf("failed transaction leaked state: balances=%v relations=%d records=%d", balances, relations, records)
	}
	if _, err := db.Exec("DROP TRIGGER reward_test_reject_ledger"); err != nil {
		t.Fatal(err)
	}
	if created, err := model.BindWithRewards(201, 202, 50); err != nil || !created {
		t.Fatalf("retry: created=%v err=%v", created, err)
	}
}

func TestBindWithRewardsConcurrentAndLegacyRelationsNeverPayTwice(t *testing.T) {
	db := inviteRewardTestDB(t)
	seedInviteRewardUsers(t, db, 301, 302, 303, 304)
	model := NewInviteRelationModel(db)

	var created atomic.Int64
	var failed atomic.Int64
	var wait sync.WaitGroup
	for i := 0; i < 8; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			wasCreated, err := model.BindWithRewards(301, 302, 50)
			if err != nil {
				failed.Add(1)
				return
			}
			if wasCreated {
				created.Add(1)
			}
		}()
	}
	wait.Wait()
	if created.Load() != 1 || failed.Load() != 0 {
		t.Fatalf("concurrent bind created=%d failed=%d", created.Load(), failed.Load())
	}
	if _, err := db.Exec("INSERT INTO invite_relations(inviter_user_id,invitee_user_id,invited_at,first_recharge_done) VALUES (303,304,NOW(),0)"); err != nil {
		t.Fatal(err)
	}
	if wasCreated, err := model.BindWithRewards(303, 304, 50); err != nil || wasCreated {
		t.Fatalf("legacy relation replay: created=%v err=%v", wasCreated, err)
	}
	balances, relations, records := inviteRewardSnapshot(t, db, 301, 302, 303, 304)
	if fmt.Sprint(balances) != "[50 50 0 0]" || relations != 2 || records != 2 {
		t.Fatalf("duplicate or speculative legacy payout: balances=%v relations=%d records=%d", balances, relations, records)
	}
}

func TestOnePairOfAccountsReceivesOnlyOneRegistrationReward(t *testing.T) {
	db := inviteRewardTestDB(t)
	seedInviteRewardUsers(t, db, 601, 602)
	invites := NewInviteRelationModel(db)
	start := make(chan struct{})
	type result struct {
		created bool
		err     error
	}
	out := make(chan result, 2)
	for _, pair := range [][2]int64{{601, 602}, {602, 601}} {
		go func(pair [2]int64) {
			<-start
			created, err := invites.BindWithRewards(pair[0], pair[1], 50)
			out <- result{created, err}
		}(pair)
	}
	close(start)
	var granted, alreadyInvited int
	for i := 0; i < 2; i++ {
		res := <-out
		switch {
		case res.created && res.err == nil:
			granted++
		case !res.created && errors.Is(res.err, ErrReciprocalInvitation):
			alreadyInvited++
		default:
			t.Fatalf("unexpected bind result: %+v", res)
		}
	}
	balances, relations, records := inviteRewardSnapshot(t, db, 601, 602)
	if granted != 1 || alreadyInvited != 1 || relations != 1 || records != 2 || fmt.Sprint(balances) != "[50 50]" {
		t.Fatalf("one registration should award two people once: relations=%d records=%d balances=%v", relations, records, balances)
	}
}

func TestBindWithRewardsLetsDifferentNewcomersRegisterAtOnce(t *testing.T) {
	db := inviteRewardTestDB(t)
	model := NewInviteRelationModel(db)
	for round := int64(1); round <= 30; round++ {
		inviterA, newcomerQ, inviterB, newcomerS := round*10+1, round*10+2, round*10+3, round*10+4
		seedInviteRewardUsers(t, db, inviterA, newcomerQ, inviterB, newcomerS)
		release := make(chan struct{})
		errs := make(chan error, 2)
		for _, pair := range [][2]int64{{inviterA, newcomerQ}, {inviterB, newcomerS}} {
			go func(inviter, invitee int64) {
				<-release
				_, err := model.BindWithRewards(inviter, invitee, 50)
				errs <- err
			}(pair[0], pair[1])
		}
		close(release)
		for i := 0; i < 2; i++ {
			if err := <-errs; err != nil {
				t.Fatalf("round %d: a simultaneous registration failed: %v", round, err)
			}
		}
	}
	balances, relations, records := inviteRewardSnapshot(t, db, 301, 302, 303, 304)
	if fmt.Sprint(balances) != "[50 50 50 50]" || relations != 60 || records != 120 {
		t.Fatalf("simultaneous registrations paid wrong: balances=%v relations=%d records=%d", balances, relations, records)
	}
}

func TestBindWithRewardsReportsAMissingInviter(t *testing.T) {
	db := inviteRewardTestDB(t)
	seedInviteRewardUsers(t, db, 102)

	created, err := NewInviteRelationModel(db).BindWithRewards(101, 102, 50)
	if created || !errors.Is(err, ErrInviteAccountMissing) {
		t.Fatalf("missing inviter: created=%v err=%v", created, err)
	}
	balances, relations, records := inviteRewardSnapshot(t, db, 102)
	if balances[0] != 0 || relations != 0 || records != 0 {
		t.Fatalf("unusable code paid something: balances=%v relations=%d records=%d", balances, relations, records)
	}
}

func TestBindWithRewardsValidatesInputBeforeWriting(t *testing.T) {
	db := &sql.DB{}
	model := NewInviteRelationModel(db)
	for _, args := range [][3]int64{{0, 2, 50}, {1, 0, 50}, {1, 1, 50}, {1, 2, 0}, {1, 2, -1}} {
		if created, err := model.BindWithRewards(args[0], args[1], args[2]); err == nil || created {
			t.Fatal("invalid request should fail before a transaction starts")
		}
	}
}
