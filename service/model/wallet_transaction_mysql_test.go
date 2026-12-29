package model

import (
	"database/sql"
	"errors"
	"math"
	"testing"

	"service/internal/testmysql"
)

func TestWalletChangesShareCallerTransactionMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	if _, err := db.Exec("CREATE TABLE users(id BIGINT PRIMARY KEY, stones BIGINT UNSIGNED NOT NULL) ENGINE=InnoDB"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO users VALUES (1, 100), (2, 25), (3, ?)", int64(math.MaxInt64)); err != nil {
		t.Fatal(err)
	}
	m := NewUserRedisModel(db, nil)
	check := func(user, want int64) {
		t.Helper()
		if got, err := m.GetStones(user); err != nil || got != want {
			t.Fatalf("wallet %d = %d, want %d, err=%v", user, got, want, err)
		}
	}
	for _, op := range []func(*sql.Tx, int64, int64) error{m.DeductStonesWithTx, m.AddStonesWithTx} {
		if err := op(nil, 1, 5); err == nil {
			t.Fatal("nil transaction wrote funds")
		}
	}
	for _, commit := range []bool{false, true} {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for _, op := range []func(*sql.Tx, int64, int64) error{m.DeductStonesWithTx, m.AddStonesWithTx} {
			if op(tx, 1, -1) == nil || !errors.Is(op(tx, 4, 0), sql.ErrNoRows) || op(tx, 1, 0) != nil {
				t.Fatal("negative or zero amount validation changed")
			}
		}
		if !errors.Is(m.DeductStonesWithTx(tx, 1, 101), ErrInsufficientStones) || m.AddStonesWithTx(tx, 3, 1) == nil {
			t.Fatal("overdraft or overflow accepted")
		}
		if err := m.DeductStonesWithTx(tx, 1, 65); err != nil {
			t.Fatal(err)
		}
		if err := m.AddStonesWithTx(tx, 2, 65); err != nil {
			t.Fatal(err)
		}
		check(1, 100)
		check(2, 25)
		if commit {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			check(1, 35)
			check(2, 90)
		} else {
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			check(1, 100)
			check(2, 25)
		}
		check(3, math.MaxInt64)
		if !errors.Is(m.AddStonesWithTx(tx, 2, 1), sql.ErrTxDone) || !errors.Is(m.DeductStonesWithTx(tx, 1, 1), sql.ErrTxDone) {
			t.Fatal("closed transaction must never write through the pool")
		}
	}
}
