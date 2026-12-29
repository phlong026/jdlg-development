package main

import (
	"context"
	"database/sql"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

// Only explicit disposable loopback fixtures are accepted. The application's
// MYSQL_DSN is never read, and every test owns a newly generated database.
func agentMigrationTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("AGENT_MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable AGENT_MYSQL_TEST_DSN")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid Agent fixture DSN")
	}
	host, _, addrErr := net.SplitHostPort(cfg.Addr)
	if addrErr != nil || cfg.Net != "tcp" || host != "127.0.0.1" || !strings.HasPrefix(cfg.DBName, "jdlg_agent_test") {
		t.Fatal("unsafe Agent fixture DSN; require loopback and jdlg_agent_test prefix")
	}
	adminCfg := cfg.Clone()
	adminCfg.DBName = ""
	admin, err := sql.Open("mysql", adminCfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	schema := "jdlg_agent_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE `"+schema+"` CHARACTER SET utf8mb4"); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(cleanup, "DROP DATABASE `"+schema+"`"); err != nil {
			t.Errorf("remove disposable Agent database: %v", err)
		}
		_ = admin.Close()
	})
	cfg.DBName = schema
	cfg.ParseTime = true
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func agentMigrationStatements(t *testing.T, name string) []string {
	t.Helper()
	content, err := embeddedMigrations.ReadFile("sql/" + name)
	if err != nil {
		t.Fatal(err)
	}
	statements, err := splitSQLStatements(string(content))
	if err != nil {
		t.Fatal(err)
	}
	return statements
}

func assertAgentSchemaTableCount(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var got int
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND LEFT(table_name, 6) = 'agent_'").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Agent table count = %d, want %d", got, want)
	}
}

func assertAgentMigrationMarker(t *testing.T, db *sql.DB, name string, want int) {
	t.Helper()
	var got int
	if err := db.QueryRow("SELECT COUNT(*) FROM app_data_migrations WHERE name = ?", name).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("completion marker for %s = %d, want %d", name, got, want)
	}
}

func TestAgentSchemaMySQLUpDownUp(t *testing.T) {
	db := agentMigrationTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, "CREATE TABLE existing_business_data (id BIGINT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO existing_business_data (id) VALUES (42)"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name    string
		applied bool
		tables  int
	}{
		{agentSchemaUpFile, true, len(agentTables)},
		{agentSchemaUpFile, false, len(agentTables)},
		{agentSchemaDownFile, true, 0},
		{agentSchemaDownFile, false, 0},
		{agentSchemaUpFile, true, len(agentTables)},
	} {
		applied, err := runEmbeddedDataMigration(ctx, db, step.name)
		if err != nil || applied != step.applied {
			t.Fatalf("%s: applied=%v err=%v, want applied=%v", step.name, applied, err, step.applied)
		}
		assertAgentSchemaTableCount(t, db, step.tables)
		assertAgentMigrationMarker(t, db, step.name, 1)
		opposite := agentSchemaDownFile
		if step.name == agentSchemaDownFile {
			opposite = agentSchemaUpFile
		}
		assertAgentMigrationMarker(t, db, opposite, 0)
	}
	var sentinel int
	if err := db.QueryRowContext(ctx, "SELECT id FROM existing_business_data").Scan(&sentinel); err != nil || sentinel != 42 {
		t.Fatalf("existing business data changed: id=%d err=%v", sentinel, err)
	}
}

func TestAgentSchemaMySQLPartialFailureCanRetry(t *testing.T) {
	db := agentMigrationTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	statements := agentMigrationStatements(t, agentSchemaUpFile)
	broken := append(append([]string{}, statements[:2]...), "INVALID DDL FOR FAILURE TEST")
	if applied, err := runAgentSchemaMigration(ctx, db, agentSchemaUpFile, broken); err == nil || applied {
		t.Fatalf("partial migration unexpectedly succeeded: applied=%v err=%v", applied, err)
	}
	// The first two CREATEs really commit: this catches transaction-only mocks
	// that would hide MySQL's implicit DDL commits.
	assertAgentSchemaTableCount(t, db, 2)
	assertAgentMigrationMarker(t, db, agentSchemaUpFile, 0)
	if applied, err := runEmbeddedDataMigration(ctx, db, agentSchemaUpFile); err != nil || !applied {
		t.Fatalf("retry failed: applied=%v err=%v", applied, err)
	}
	assertAgentSchemaTableCount(t, db, len(agentTables))
	assertAgentMigrationMarker(t, db, agentSchemaUpFile, 1)
}

func TestAgentSchemaMySQLPartialDownCanRepairUp(t *testing.T) {
	db := agentMigrationTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := runEmbeddedDataMigration(ctx, db, agentSchemaUpFile); err != nil {
		t.Fatal(err)
	}
	down := agentMigrationStatements(t, agentSchemaDownFile)
	if applied, err := runAgentSchemaMigration(ctx, db, agentSchemaDownFile, []string{down[0], "INVALID DDL FOR FAILURE TEST"}); err == nil || applied {
		t.Fatalf("partial down unexpectedly succeeded: applied=%v err=%v", applied, err)
	}
	assertAgentSchemaTableCount(t, db, len(agentTables)-1)
	assertAgentMigrationMarker(t, db, agentSchemaUpFile, 0)
	assertAgentMigrationMarker(t, db, agentSchemaDownFile, 0)
	if applied, err := runEmbeddedDataMigration(ctx, db, agentSchemaUpFile); err != nil || !applied {
		t.Fatalf("up repair was skipped or failed: applied=%v err=%v", applied, err)
	}
	assertAgentSchemaTableCount(t, db, len(agentTables))
}

func TestAgentSchemaMySQLConcurrentApply(t *testing.T) {
	db := agentMigrationTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	type result struct {
		applied bool
		err     error
	}
	const workers = 6
	results := make(chan result, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			applied, err := runEmbeddedDataMigration(ctx, db, agentSchemaUpFile)
			results <- result{applied, err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	count := 0
	for result := range results {
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.applied {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("concurrent callers applied migration %d times, want 1", count)
	}
	assertAgentSchemaTableCount(t, db, len(agentTables))
}

func TestAgentSchemaMySQLCancellationReleasesLock(t *testing.T) {
	db := agentMigrationTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	// Simulate a long-running statement after the advisory lock was acquired.
	// Cancellation must not leave that lock on a live pooled connection.
	if applied, err := runAgentSchemaMigration(ctx, db, agentSchemaUpFile, []string{"SELECT SLEEP(2)"}); err == nil || applied {
		t.Fatalf("canceled migration unexpectedly succeeded: applied=%v err=%v", applied, err)
	}
	retry, retryCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer retryCancel()
	// MySQL may notice a closed connection only after the interrupted server
	// statement returns. The bounded retry must still acquire the released lock.
	if applied, err := runEmbeddedDataMigration(retry, db, agentSchemaUpFile); err != nil || !applied {
		t.Fatalf("retry after cancellation failed: applied=%v err=%v", applied, err)
	}
	var database string
	if err := db.QueryRowContext(retry, "SELECT DATABASE()").Scan(&database); err != nil {
		t.Fatal(err)
	}
	var free int
	if err := db.QueryRowContext(retry, "SELECT IS_FREE_LOCK(?)", agentSchemaLockName(database)).Scan(&free); err != nil || free != 1 {
		t.Fatalf("canceled migration retained its lock: free=%d err=%v", free, err)
	}
}

func TestAgentSchemaMySQLIndependentArtifactVersions(t *testing.T) {
	db := agentMigrationTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := runEmbeddedDataMigration(ctx, db, agentSchemaUpFile); err != nil {
		t.Fatal(err)
	}
	var parents []int64
	for _, number := range []string{"artifact_front_v1", "artifact_courtyard_v1"} {
		result, err := db.ExecContext(ctx, `INSERT INTO agent_artifacts
			(artifact_no, conversation_id, run_id, user_id, artifact_type, version_no)
			VALUES (?, 1, 1, 1, 'image', 1)`, number)
		if err != nil {
			t.Fatalf("independent version-1 artifact %s rejected: %v", number, err)
		}
		id, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		parents = append(parents, id)
	}
	for i, number := range []string{"artifact_front_v2", "artifact_courtyard_v2"} {
		if _, err := db.ExecContext(ctx, `INSERT INTO agent_artifacts
			(artifact_no, conversation_id, run_id, user_id, parent_artifact_id, artifact_type, version_no)
			VALUES (?, 1, 2, 1, ?, 'image', 2)`, number, parents[i]); err != nil {
			t.Fatalf("independent revision %s rejected: %v", number, err)
		}
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_artifacts WHERE conversation_id=1 AND artifact_type='image'").Scan(&count); err != nil || count != 4 {
		t.Fatalf("independent artifact chains: count=%d err=%v", count, err)
	}
}

// Exercise the same embedded files and routing as the manual migrate command.
// A rejected down migration must never prevent a later retry or a new up.
func TestAgentPageBookSchemaMySQLRecovery(t *testing.T) {
	for _, tc := range []struct{ table, seed string }{
		{"agent_page_book_editions", "INSERT INTO agent_page_book_editions(edition_key,conversation_id,run_id,user_id,version_no,title,object_key,object_size,object_sha256,manifest_json) VALUES ('e',1,2,3,1,'draft','private',100,'hash','{}')"},
		{"agent_page_book_workspaces", "INSERT INTO agent_page_book_workspaces(run_id,user_id,conversation_id,generation,journal_json,journal_sha256) VALUES (2,3,1,1,'{}','hash')"},
	} {
		t.Run(tc.table, func(t *testing.T) {
			db := agentMigrationTestDB(t)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			up, down := tc.table+"_v1_up.sql", tc.table+"_v1_down.sql"
			apply := func(name string, want bool) {
				t.Helper()
				if applied, err := runEmbeddedDataMigration(ctx, db, name); err != nil || applied != want {
					t.Fatalf("%s: applied=%t err=%v", name, applied, err)
				}
				assertAgentMigrationMarker(t, db, name, 1)
			}
			apply(up, true)
			apply(up, false)
			if _, err := db.ExecContext(ctx, tc.seed); err != nil {
				t.Fatal(err)
			}
			if applied, err := runEmbeddedDataMigration(ctx, db, down); err == nil || applied {
				t.Fatal("nonempty rollback was accepted")
			}
			assertAgentMigrationMarker(t, db, down, 0)
			var rows int
			if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tc.table).Scan(&rows); err != nil || rows != 1 {
				t.Fatalf("protected rows=%d err=%v", rows, err)
			}
			if _, err := db.ExecContext(ctx, "DELETE FROM "+tc.table); err != nil {
				t.Fatal(err)
			}
			apply(down, true)
			assertAgentSchemaTableCount(t, db, 0)
			assertAgentMigrationMarker(t, db, up, 0)
			apply(down, false)
			// Simulate a stale marker left by an older transactional runner.
			if _, err := db.ExecContext(ctx, "INSERT INTO app_data_migrations(name) VALUES (?)", up); err != nil {
				t.Fatal(err)
			}
			apply(up, true)
			assertAgentSchemaTableCount(t, db, 1)
			assertAgentMigrationMarker(t, db, down, 0)
		})
	}
}
