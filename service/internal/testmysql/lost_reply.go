package testmysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-sql-driver/mysql"
)

// LoseReply runs real statements on an Open-created loopback database, returning
// a transport error after the first matching successful statement or COMMIT.
// The fault is not driver.ErrBadConn: database/sql must not repeat this write.
func LoseReply(t *testing.T, db *sql.DB, env, match string) *sql.DB {
	t.Helper()
	cfg, err := mysql.ParseDSN(os.Getenv(env))
	if err != nil || match == "" {
		t.Fatal("invalid lost-reply fixture")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || cfg.Net != "tcp" || host != "localhost" && !net.ParseIP(host).IsLoopback() {
		t.Fatal("requires a loopback fixture")
	}
	if err := db.QueryRow("SELECT DATABASE()").Scan(&cfg.DBName); err != nil || !strings.HasPrefix(cfg.DBName, "jdlg_p1_test_") {
		t.Fatal("requires a disposable testmysql.Open schema")
	}
	cfg.ParseTime = true
	base, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal("cannot open lost-reply fixture")
	}
	fault := &lostReplyConnector{Connector: base, match: match}
	wrapped := sql.OpenDB(fault)
	t.Cleanup(func() {
		wrapped.Close()
		if !fault.injected.Load() {
			t.Errorf("no response was lost for %q", match)
		}
	})
	return wrapped
}

type lostReplyConnector struct {
	driver.Connector
	match    string
	injected atomic.Bool
}
type lostReplyConn struct {
	driver.Conn
	fault *lostReplyConnector
}
type lostReplyTx struct {
	driver.Tx
	fault *lostReplyConnector
}
type lostReplyStmt struct {
	driver.Stmt
	fault *lostReplyConnector
}

func (c *lostReplyConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &lostReplyConn{Conn: conn, fault: c}, nil
}
func (c *lostReplyConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil || c.fault.match != "COMMIT" {
		return tx, err
	}
	return &lostReplyTx{Tx: tx, fault: c.fault}, nil
}
func (c *lostReplyConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	stmt, err := c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil || c.fault.match == "COMMIT" || !strings.Contains(query, c.fault.match) {
		return stmt, err
	}
	return &lostReplyStmt{Stmt: stmt, fault: c.fault}, nil
}
func (c *lostReplyConnector) after(err error) error {
	if err == nil && c.injected.CompareAndSwap(false, true) {
		return errors.New("testmysql: response lost after successful write")
	}
	return err
}
func (t *lostReplyTx) Commit() error { return t.fault.after(t.Tx.Commit()) }
func (s *lostReplyStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	result, err := s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
	return result, s.fault.after(err)
}
