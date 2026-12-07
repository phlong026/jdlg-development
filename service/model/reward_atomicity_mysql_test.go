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

func rewardTestDB(t *testing.T) *sql.DB {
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
		NewCheckinModel(db).InitTable,
		NewStoneRecordModel(db).InitTable,
	} {
		if err := initTable(); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func seedRewardUsers(t *testing.T, db *sql.DB, ids ...int64) {
	t.Helper()
	for _, id := range ids {
		if _, err := db.Exec("INSERT INTO users(id,stones) VALUES (?,0)", id); err != nil {
			t.Fatal(err)
		}
	}
}

func rewardSnapshot(t *testing.T, db *sql.DB, userIDs ...int64) ([]int64, int64, int64) {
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
	db := rewardTestDB(t)
	seedRewardUsers(t, db, 101, 102)
	model := NewInviteRelationModel(db)

	created, err := model.BindWithRewards(101, 102, 50)
	if err != nil || !created {
		t.Fatalf("first bind: created=%v err=%v", created, err)
	}
	created, err = model.BindWithRewards(101, 102, 50)
	if err != nil || created {
		t.Fatalf("replay: created=%v err=%v", created, err)
	}

	balances, relations, records := rewardSnapshot(t, db, 101, 102)
	if fmt.Sprint(balances) != "[50 50]" || relations != 1 || records != 2 {
		t.Fatalf("partial or duplicate reward: balances=%v relations=%d records=%d", balances, relations, records)
	}
}

func TestBindWithRewardsRollsBackEveryWriteAndCanRetry(t *testing.T) {
	db := rewardTestDB(t)
	seedRewardUsers(t, db, 201, 202)
	model := NewInviteRelationModel(db)
	if _, err := db.Exec(`CREATE TRIGGER reward_test_reject_ledger BEFORE INSERT ON stone_records
		FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ledger rejected'`); err != nil {
		t.Fatal(err)
	}

	if created, err := model.BindWithRewards(201, 202, 50); err == nil || created {
		t.Fatalf("failed ledger accepted: created=%v err=%v", created, err)
	}
	balances, relations, records := rewardSnapshot(t, db, 201, 202)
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
	db := rewardTestDB(t)
	seedRewardUsers(t, db, 301, 302, 303, 304)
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
	balances, relations, records := rewardSnapshot(t, db, 301, 302, 303, 304)
	if fmt.Sprint(balances) != "[50 50 0 0]" || relations != 2 || records != 2 {
		t.Fatalf("duplicate or speculative legacy payout: balances=%v relations=%d records=%d", balances, relations, records)
	}
}

func TestCheckinWithRewardCommitsOnceAndRollsBackLedgerFailure(t *testing.T) {
	db := rewardTestDB(t)
	seedRewardUsers(t, db, 401)
	model := NewCheckinModel(db)

	if _, err := db.Exec(`CREATE TRIGGER reward_test_reject_ledger BEFORE INSERT ON stone_records
		FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ledger rejected'`); err != nil {
		t.Fatal(err)
	}
	if _, created, err := model.CheckinWithReward(401); err == nil || created {
		t.Fatalf("failed ledger accepted: created=%v err=%v", created, err)
	}
	var checkins, records, stones int64
	if err := db.QueryRow("SELECT COUNT(*) FROM checkin_records").Scan(&checkins); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM stone_records").Scan(&records); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT stones FROM users WHERE id=401").Scan(&stones); err != nil {
		t.Fatal(err)
	}
	if checkins != 0 || records != 0 || stones != 0 {
		t.Fatalf("failed checkin leaked state: checkins=%d records=%d stones=%d", checkins, records, stones)
	}
	if _, err := db.Exec("DROP TRIGGER reward_test_reject_ledger"); err != nil {
		t.Fatal(err)
	}

	record, created, err := model.CheckinWithReward(401)
	if err != nil || !created || record.ConsecutiveDays != 1 || record.Reward != 5 {
		t.Fatalf("retry: record=%+v created=%v err=%v", record, created, err)
	}
	record, created, err = model.CheckinWithReward(401)
	if err != nil || created || record.ConsecutiveDays != 1 || record.Reward != 5 {
		t.Fatalf("same-day replay: record=%+v created=%v err=%v", record, created, err)
	}
}

func TestCheckinWithRewardDerivesStreakAndSerializesConcurrentRequests(t *testing.T) {
	db := rewardTestDB(t)
	seedRewardUsers(t, db, 501)
	if _, err := db.Exec(`INSERT INTO checkin_records(user_id,checkin_date,consecutive_days,reward,created_at)
		VALUES (501,DATE_SUB(CURDATE(),INTERVAL 1 DAY),2,10,NOW())`); err != nil {
		t.Fatal(err)
	}
	model := NewCheckinModel(db)
	var created atomic.Int64
	var failed atomic.Int64
	var wait sync.WaitGroup
	for i := 0; i < 8; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			record, wasCreated, err := model.CheckinWithReward(501)
			if err != nil || record == nil {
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
		t.Fatalf("concurrent checkin created=%d failed=%d", created.Load(), failed.Load())
	}
	var days, reward int
	var stones, records int64
	if err := db.QueryRow("SELECT consecutive_days,reward FROM checkin_records WHERE user_id=501 AND checkin_date=CURDATE()").Scan(&days, &reward); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT stones FROM users WHERE id=501").Scan(&stones); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM stone_records WHERE user_id=501 AND type='checkin'").Scan(&records); err != nil {
		t.Fatal(err)
	}
	if days != 3 || reward != 20 || stones != 20 || records != 1 {
		t.Fatalf("wrong streak settlement: days=%d reward=%d stones=%d records=%d", days, reward, stones, records)
	}
}

func TestOnePairOfAccountsReceivesOnlyOneRegistrationReward(t *testing.T) {
	db := rewardTestDB(t)
	seedRewardUsers(t, db, 601, 602)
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
	balances, relations, records := rewardSnapshot(t, db, 601, 602)
	if granted != 1 || alreadyInvited != 1 || relations != 1 || records != 2 || fmt.Sprint(balances) != "[50 50]" {
		t.Fatalf("one registration should award two people once: relations=%d records=%d balances=%v", relations, records, balances)
	}
}

func TestCheckinReturnsTheStoredBusinessDateAndTime(t *testing.T) {
	db := rewardTestDB(t)
	db.SetMaxOpenConns(1)
	seedRewardUsers(t, db, 701)
	if _, err := db.Exec(`SET timestamp=UNIX_TIMESTAMP('2024-02-29 12:34:56')`); err != nil {
		t.Fatal(err)
	}
	m := NewCheckinModel(db)
	first, granted, err := m.CheckinWithReward(701)
	if err != nil || !granted {
		t.Fatalf("first checkin: granted=%v err=%v", granted, err)
	}
	replay, granted, err := m.CheckinWithReward(701)
	if err != nil || granted {
		t.Fatalf("replay: granted=%v err=%v", granted, err)
	}
	days, err := m.GetConsecutiveDays(701)
	if err != nil || days != 1 {
		t.Fatalf("streak on stored business date: days=%d err=%v", days, err)
	}
	if first.CheckinDate.Format("2006-01-02") != "2024-02-29" || !first.CheckinDate.Equal(replay.CheckinDate) || !first.CreatedAt.Equal(replay.CreatedAt) {
		t.Fatalf("first response and stored checkin must use the same business time: first=%+v replay=%+v", first, replay)
	}
}

// Two newcomers registering at once fall in the same index gap of the
// relationship table. A locking read of a row that does not exist yet must not
// deadlock them: under the default REPEATABLE READ both took the same gap lock
// and one registration was rolled back.
func TestBindWithRewardsLetsDifferentNewcomersRegisterAtOnce(t *testing.T) {
	db := rewardTestDB(t)
	model := NewInviteRelationModel(db)
	for round := int64(1); round <= 30; round++ {
		inviterA, newcomerQ, inviterB, newcomerS := round*10+1, round*10+2, round*10+3, round*10+4
		seedRewardUsers(t, db, inviterA, newcomerQ, inviterB, newcomerS)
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
	balances, relations, records := rewardSnapshot(t, db, 301, 302, 303, 304)
	if fmt.Sprint(balances) != "[50 50 50 50]" || relations != 60 || records != 120 {
		t.Fatalf("simultaneous registrations paid wrong: balances=%v relations=%d records=%d", balances, relations, records)
	}
}

// The same holds for two users checking in for the first time at once.
func TestCheckinWithRewardLetsDifferentUsersCheckInAtOnce(t *testing.T) {
	db := rewardTestDB(t)
	model := NewCheckinModel(db)
	for round := int64(1); round <= 30; round++ {
		first, second := round*10+1, round*10+2
		seedRewardUsers(t, db, first, second)
		release := make(chan struct{})
		errs := make(chan error, 2)
		for _, userID := range []int64{first, second} {
			go func(id int64) {
				<-release
				_, _, err := model.CheckinWithReward(id)
				errs <- err
			}(userID)
		}
		close(release)
		for i := 0; i < 2; i++ {
			if err := <-errs; err != nil {
				t.Fatalf("round %d: a simultaneous first check-in failed: %v", round, err)
			}
		}
	}
}

// An invite code can outlive the account that created it. The newcomer must
// still get in: the code is unusable, not the login.
func TestBindWithRewardsReportsAMissingInviter(t *testing.T) {
	db := rewardTestDB(t)
	seedRewardUsers(t, db, 102)

	created, err := NewInviteRelationModel(db).BindWithRewards(101, 102, 50)
	if created || !errors.Is(err, ErrInviteAccountMissing) {
		t.Fatalf("missing inviter: created=%v err=%v", created, err)
	}
	balances, relations, records := rewardSnapshot(t, db, 102)
	if balances[0] != 0 || relations != 0 || records != 0 {
		t.Fatalf("unusable code paid something: balances=%v relations=%d records=%d", balances, relations, records)
	}
}
