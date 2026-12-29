package model

import (
	"database/sql"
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
