package model

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestAgentReconcileValidationAndSafeReadOnlyTransaction(t *testing.T) {
	for _, in := range []AgentReconcileOptions{
		{UserID: -1}, {AfterRunID: -1}, {ThroughRunID: -1}, {Limit: 101}, {Limit: -1},
		{AfterRunID: 3, ThroughRunID: 2}, {TaskNo: "private-secret"},
		{TaskNo: "run_" + strings.Repeat("a", 32), Limit: 1},
	} {
		if _, err := NewAgentReconcileModel(nil).Inspect(context.Background(), in); !errors.Is(err, ErrAgentReconcileInvalid) {
			t.Fatalf("invalid query was not rejected before database access: %v", err)
		}
	}
	state := &reconcileDriverState{}
	db := sql.OpenDB(reconcileConnector{state})
	defer db.Close()
	page, err := NewAgentReconcileModel(db).Inspect(context.Background(), AgentReconcileOptions{})
	if err != nil || !state.begin.ReadOnly || state.begin.Isolation != driver.IsolationLevel(sql.LevelRepeatableRead) || state.commits != 1 || state.writes != 0 || state.reads != 3 {
		t.Fatalf("report violated read-only transaction contract: page=%+v state=%+v err=%v", page, state, err)
	}
	want := time.Date(2026, 11, 26, 12, 34, 56, 123000000, time.UTC)
	if !page.ObservedAt.Equal(want) || page.ObservedAt.Location() != time.UTC || page.ThroughRunID != "0" || page.NextAfterRunID != "0" || page.HasMore || len(page.Runs) != 0 || !page.ReadOnly {
		t.Fatalf("empty snapshot or UTC interpretation incorrect: %+v", page)
	}
	state.rawError = errors.New("driver-password private-object-key")
	if _, err := NewAgentReconcileModel(db).Inspect(context.Background(), AgentReconcileOptions{}); !errors.Is(err, ErrAgentReconcileUnavailable) || strings.Contains(err.Error(), "password") {
		t.Fatalf("raw SQL error escaped: %v", err)
	}
}

// This driver is intentionally read-only. It checks the database/sql contract
// without requiring a server and rejects any preparation or execution path.
type reconcileDriverState struct {
	begin                  driver.TxOptions
	reads, writes, commits int
	rawError               error
}

type reconcileConnector struct{ state *reconcileDriverState }
type reconcileDriver struct{ state *reconcileDriverState }
type reconcileConnection struct{ state *reconcileDriverState }
type reconcileTransaction struct{ state *reconcileDriverState }

func (c reconcileConnector) Connect(context.Context) (driver.Conn, error) {
	return &reconcileConnection{c.state}, nil
}
func (c reconcileConnector) Driver() driver.Driver         { return reconcileDriver{c.state} }
func (d reconcileDriver) Open(string) (driver.Conn, error) { return &reconcileConnection{d.state}, nil }
func (c *reconcileConnection) Prepare(string) (driver.Stmt, error) {
	c.state.writes++
	return nil, errors.New("unexpected statement preparation")
}
func (c *reconcileConnection) Close() error { return nil }
func (c *reconcileConnection) Begin() (driver.Tx, error) {
	return nil, errors.New("missing transaction options")
}
func (c *reconcileConnection) BeginTx(_ context.Context, options driver.TxOptions) (driver.Tx, error) {
	c.state.begin = options
	return reconcileTransaction{c.state}, nil
}
func (c *reconcileConnection) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	c.state.writes++
	return nil, errors.New("unexpected mutation")
}
func (c *reconcileConnection) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.state.reads++
	if c.state.rawError != nil {
		return nil, c.state.rawError
	}
	if !strings.HasPrefix(strings.TrimSpace(query), "SELECT ") {
		c.state.writes++
		return nil, errors.New("unexpected non-read query")
	}
	if strings.Contains(query, "UTC_TIMESTAMP") {
		return &reconcileRows{columns: []string{"observed_at"}, data: [][]driver.Value{{"2026-11-26T12:34:56.123000Z"}}}, nil
	}
	if strings.Contains(query, "MAX(id)") {
		return &reconcileRows{columns: []string{"anchor"}, data: [][]driver.Value{{int64(0)}}}, nil
	}
	return &reconcileRows{columns: []string{"id", "task_no", "user_id", "status", "cancel_requested", "input_tokens", "output_tokens", "estimated_cost_microusd"}}, nil
}
func (tx reconcileTransaction) Commit() error   { tx.state.commits++; return nil }
func (tx reconcileTransaction) Rollback() error { return nil }

type reconcileRows struct {
	columns []string
	data    [][]driver.Value
}

func (r *reconcileRows) Columns() []string { return r.columns }
func (r *reconcileRows) Close() error      { return nil }
func (r *reconcileRows) Next(dest []driver.Value) error {
	if len(r.data) == 0 {
		return io.EOF
	}
	copy(dest, r.data[0])
	r.data = r.data[1:]
	return nil
}
