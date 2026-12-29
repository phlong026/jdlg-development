package route

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-sql-driver/mysql"
)

// Exercise both possible outcomes of an ambiguous commit using real MySQL.
// The wrapped driver loses only the acknowledgement, not any statement.
type lostCommitConnector struct {
	driver.Connector
	commit   bool
	injected atomic.Bool
}

type lostCommitConn struct {
	driver.Conn
	fault *lostCommitConnector
}

type lostCommitTx struct {
	driver.Tx
	fault *lostCommitConnector
}

func (c *lostCommitConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &lostCommitConn{Conn: conn, fault: c}, nil
}

func (c *lostCommitConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &lostCommitTx{Tx: tx, fault: c.fault}, nil
}

func (t *lostCommitTx) Commit() error {
	var err error
	if t.fault.commit {
		err = t.Tx.Commit()
	} else {
		err = t.Tx.Rollback()
	}
	if err != nil {
		return err
	}
	t.fault.injected.Store(true)
	return driver.ErrBadConn
}

func dbWithLostCommit(t *testing.T, db *sql.DB, env string) *sql.DB {
	t.Helper()
	return dbWithAmbiguousCommit(t, db, env, true)
}

func dbWithFailedCommit(t *testing.T, db *sql.DB, env string) *sql.DB {
	t.Helper()
	return dbWithAmbiguousCommit(t, db, env, false)
}

func dbWithAmbiguousCommit(t *testing.T, db *sql.DB, env string, commit bool) *sql.DB {
	t.Helper()
	cfg, err := mysql.ParseDSN(os.Getenv(env))
	if err != nil {
		t.Fatal("invalid fixture DSN")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || cfg.Net != "tcp" || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
		t.Fatal("requires a loopback fixture")
	}
	if err := db.QueryRow("SELECT DATABASE()").Scan(&cfg.DBName); err != nil || !strings.HasPrefix(cfg.DBName, "jdlg_p1_test_") {
		t.Fatal("requires a disposable testmysql.Open schema")
	}
	cfg.ParseTime = true
	base, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal("cannot create fixture connector")
	}
	fault := &lostCommitConnector{Connector: base, commit: commit}
	wrapped := sql.OpenDB(fault)
	t.Cleanup(func() {
		wrapped.Close()
		if !fault.injected.Load() {
			t.Error("expected the real transaction to reach the injected commit error")
		}
	})
	return wrapped
}
