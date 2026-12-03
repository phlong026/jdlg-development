package model

import (
	"database/sql"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func rewardTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("JDLG_REWARD_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable JDLG_REWARD_TEST_MYSQL_DSN")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err = db.Exec(`CREATE TABLE IF NOT EXISTS users (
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
		if err = initTable(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec("DROP TRIGGER IF EXISTS reward_test_reject_ledger"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"stone_records", "checkin_records", "invite_relations", "users"} {
		if _, err = db.Exec("DELETE FROM " + table); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DROP TRIGGER IF EXISTS reward_test_reject_ledger")
		for _, table := range []string{"stone_records", "checkin_records", "invite_relations", "users"} {
			_, _ = db.Exec("DELETE FROM " + table)
		}
	})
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
