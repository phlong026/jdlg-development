package materialhistoryreview

import (
	"database/sql"
	_ "embed"
	"fmt"
	_ "github.com/go-sql-driver/mysql"
	"os"
	"strings"
	"testing"
	"time"
)

//go:embed testdata/review.sql
var ddl string

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func run(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	_, err := db.Exec(q, args...)
	must(t, err)
}
func reviewDB(t *testing.T) *sql.DB {
	t.Helper()
	const branch = "refs/heads/review/agent-material-history-mysql-20261217"
	if os.Getenv("MH_REVIEW") != "ephemeral-runner" {
		t.Skip("only run inside the isolated review job")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("GITHUB_REF") != branch || os.Getenv("GITHUB_EVENT_NAME") != "push" || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
		t.Fatal("hosted review job only")
	}
	// No user config, external DSN, database URL or persistent instance.
	const dsn = "root@tcp(127.0.0.1:3306)/"
	const opts = "?timeout=2s&readTimeout=4s&writeTimeout=4s&parseTime=true"
	sys, e := sql.Open("mysql", dsn+"jdlg_mh_review_fake"+opts)
	must(t, e)
	defer sys.Close()
	var dbname, version string
	must(t, sys.QueryRow("SELECT DATABASE(),VERSION()").Scan(&dbname, &version))
	if dbname != "jdlg_mh_review_fake" || !strings.HasPrefix(version, "8.4.") {
		t.Fatal("fresh isolated MySQL 8.4 required")
	}
	t.Logf("ephemeral MySQL %s; private objects local only", version)
	schema := fmt.Sprintf("review_%d", time.Now().UnixNano())
	run(t, sys, "CREATE DATABASE "+schema)
	db, e := sql.Open("mysql", dsn+schema+opts)
	must(t, e)
	db.SetMaxOpenConns(10)
	t.Cleanup(func() { db.Close() })
	for _, q := range strings.Split(ddl, ";") {
		if strings.TrimSpace(q) != "" {
			run(t, db, q)
		}
	}
	return db
}
func TestReviewSchema(t *testing.T) {
	db := reviewDB(t)
	var n int
	must(t, db.QueryRow("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND engine='InnoDB'").Scan(&n))
	if n != 5 {
		t.Fatalf("expected five isolated InnoDB review tables got %d", n)
	}
}
