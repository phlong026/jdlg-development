package model

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/go-sql-driver/mysql"
)

type reactionFaults struct {
	begin, commit, rollback    error
	begins, commits, rollbacks int
}
type reactionConnection struct {
	driver.Conn
	state *reactionFaults
}
type reactionTx struct{ state *reactionFaults }

func (s *reactionFaults) Connect(context.Context) (driver.Conn, error) {
	return &reactionConnection{state: s}, nil
}
func (s *reactionFaults) Driver() driver.Driver { return nil }
func (c *reactionConnection) Close() error      { return nil }
func (c *reactionConnection) Begin() (driver.Tx, error) {
	c.state.begins++
	if c.state.begin != nil {
		return nil, c.state.begin
	}
	return reactionTx{c.state}, nil
}
func (tx reactionTx) Commit() error   { tx.state.commits++; return tx.state.commit }
func (tx reactionTx) Rollback() error { tx.state.rollbacks++; return tx.state.rollback }

// A toggle is not idempotent. Nothing after calling Commit may cause a
// second transaction, including a response bearing the deadlock number.
func TestNineReactionCommitBoundary(t *testing.T) {
	deadlock := &mysql.MySQLError{Number: 1213, SQLState: [5]byte{'4', '0', '0', '0', '1'}}
	network := errors.New("lost acknowledgement")
	for _, tc := range []struct {
		faults                    reactionFaults
		write, want               error
		calls, commits, rollbacks int
	}{
		{reactionFaults{begin: deadlock}, nil, deadlock, 0, 0, 0},
		{reactionFaults{commit: deadlock}, nil, deadlock, 1, 1, 0},
		{reactionFaults{commit: network}, nil, network, 1, 1, 0},
		{reactionFaults{rollback: network}, deadlock, network, 1, 0, 1},
		{reactionFaults{}, network, network, 1, 0, 1},
		{reactionFaults{}, errors.Join(deadlock, network), network, 1, 0, 1},
		{reactionFaults{}, ErrTemplateNotPublic, ErrTemplateNotPublic, 1, 0, 1},
	} {
		db := sql.OpenDB(&tc.faults)
		calls := 0
		liked, count, receipt, err := runTemplateReaction(t.Context(), db, func(*sql.Tx) (bool, int64, *UserFavorite, error) {
			calls++
			return true, 77, &UserFavorite{ID: 1}, tc.write
		})
		if liked || count != 0 || receipt != nil || !errors.Is(err, tc.want) || tc.faults.begins != 1 || calls != tc.calls || tc.faults.commits != tc.commits || tc.faults.rollbacks != tc.rollbacks {
			t.Fatalf("unsafe retry or leaked receipt: calls=%d state=%+v result=%v %d %v %v", calls, tc.faults, liked, count, receipt, err)
		}
		if closeErr := db.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
	}
	state := &reactionFaults{}
	db := sql.OpenDB(state)
	defer db.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	_, _, _, err := runTemplateReaction(ctx, db, func(*sql.Tx) (bool, int64, *UserFavorite, error) {
		calls++
		cancel()
		return false, 0, nil, deadlock
	})
	if calls != 1 || state.begins != 1 || (!errors.Is(err, context.Canceled) && !errors.Is(err, deadlock)) {
		t.Fatal(calls, err)
	}
}
