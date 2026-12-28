package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func pageBookTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := agentDrawTestDB(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, name := range []string{"agent_tools_v1_up.sql", "agent_page_book_editions_v1_up.sql"} {
		for _, statement := range agentMigrationFileStatements(t, name) {
			if _, err := conn.ExecContext(ctx, statement); err != nil {
				t.Fatalf("apply %s: %v", name, err)
			}
		}
	}
	return db
}

func pageBookPDF(run AgentQueryRun, seed string) AgentStoredObject {
	data := []byte("%PDF-1.7 " + seed)
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	return AgentStoredObject{
		ObjectKey: fmt.Sprintf("agent/documents/%d/%d/%d/%s.pdf", run.UserID, run.ConversationID, run.ID, digest),
		Size:      int64(len(data)), MIMEType: "application/pdf", SHA256: digest,
	}
}

func pageBookRun(t *testing.T, db *sql.DB, status string) AgentQueryRun {
	t.Helper()
	record := agentRunFixtureCreate(t, NewAgentRunModel(db), agentRunFixtureSpec(1))
	if _, err := db.Exec("UPDATE agent_runs SET status=?,completed_at=CURRENT_TIMESTAMP(3),lease_owner='',lease_until=NULL WHERE id=?", status, record.Run.ID); err != nil {
		t.Fatal(err)
	}
	return AgentQueryRun{ID: record.Run.ID, UserID: 1, ConversationID: record.Run.ConversationID, TaskNo: record.Run.TaskNo, Status: status}
}

func TestAgentPageBookMySQLEditionLifecycle(t *testing.T) {
	db := pageBookTestDB(t)
	ctx := context.Background()
	run := pageBookRun(t, db, AgentRunStatusCompleted)
	m := NewAgentPageBookModel(db)
	manifest := json.RawMessage(`{"task_no":"run","revision":4,"status":"completed","done":1,"total":1,"pages":[{"number":1,"status":"passed","checks":["文本完整"],"version":1,"sections":[]}]}`)
	keyA := fmt.Sprintf("%064x", 1)
	first, err := m.Ensure(ctx, run, keyA, "四层住宅逐页方案册", pageBookPDF(run, "v1"), manifest)
	if err != nil || first.Key != keyA || first.Version != 1 || string(first.Manifest) != string(manifest) || first.PDF.ObjectKey == "" {
		t.Fatalf("first edition: %+v %v", first, err)
	}
	again, err := m.Ensure(ctx, run, keyA, "四层住宅逐页方案册", pageBookPDF(run, "v1"), manifest)
	if err != nil || again.Version != 1 || again.PDF != first.PDF {
		t.Fatalf("idempotent replay: %+v %v", again, err)
	}
	keyB := fmt.Sprintf("%064x", 2)
	second, err := m.Ensure(ctx, run, keyB, "四层住宅逐页方案册 · 修订", pageBookPDF(run, "v2"), json.RawMessage(`{"revision":7,"status":"completed","done":1,"total":1,"pages":[{"number":1,"status":"passed","version":2,"checks":["文本完整"]}]}`))
	if err != nil || second.Version != 2 {
		t.Fatalf("second edition: %+v %v", second, err)
	}
	latest, err := m.Latest(ctx, run)
	if err != nil || latest.Key != keyB || latest.Version != 2 {
		t.Fatalf("latest: %+v %v", latest, err)
	}
	owned, err := m.ByKey(ctx, run, keyA)
	if err != nil || owned.Key != keyA || owned.Version != 1 {
		t.Fatalf("by key: %+v %v", owned, err)
	}
	foreign := run
	foreign.UserID = 2
	if _, err := m.ByKey(ctx, foreign, keyA); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("cross-owner read: %v", err)
	}
	if _, err := m.ByKey(ctx, run, fmt.Sprintf("%064x", 99)); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("missing key: %v", err)
	}
}

func TestAgentPageBookMySQLConcurrentEnsure(t *testing.T) {
	db := pageBookTestDB(t)
	run := pageBookRun(t, db, AgentRunStatusFailed)
	m := NewAgentPageBookModel(db)
	key := fmt.Sprintf("%064x", 11)
	manifest := json.RawMessage(`{"revision":2,"status":"completed","done":1,"total":1,"pages":[{"number":1,"status":"passed","version":1,"checks":["文本完整"]}]}`)
	var wg sync.WaitGroup
	versions := make(chan int, 8)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			edition, err := m.Ensure(context.Background(), run, key, "失败任务恢复方案册", pageBookPDF(run, "same"), manifest)
			if err != nil {
				errs <- err
				return
			}
			versions <- edition.Version
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	close(versions)
	for version := range versions {
		if version != 1 {
			t.Fatalf("concurrent replay version %d", version)
		}
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_page_book_editions").Scan(&count); err != nil || count != 1 {
		t.Fatalf("edition rows=%d err=%v", count, err)
	}
}

func TestAgentPageBookMySQLRejectsUnsafeInputAndState(t *testing.T) {
	db := pageBookTestDB(t)
	ctx := context.Background()
	m := NewAgentPageBookModel(db)
	run := pageBookRun(t, db, AgentRunStatusCompleted)
	validKey := fmt.Sprintf("%064x", 7)
	validManifest := json.RawMessage(`{"revision":1,"status":"completed","done":1,"total":1,"pages":[{"number":1,"status":"passed","version":1,"checks":["文本完整"]}]}`)
	for name, mutate := range map[string]func(*AgentQueryRun, *string, *string, *AgentStoredObject, *[]byte){
		"bad_key":     func(_ *AgentQueryRun, key, _ *string, _ *AgentStoredObject, _ *[]byte) { *key = "../key" },
		"empty_title": func(_ *AgentQueryRun, _, title *string, _ *AgentStoredObject, _ *[]byte) { *title = "" },
		"wrong_conversation": func(_ *AgentQueryRun, _, _ *string, pdf *AgentStoredObject, _ *[]byte) {
			pdf.ObjectKey = strings.Replace(pdf.ObjectKey, "/"+strconv.FormatInt(run.ConversationID, 10)+"/", "/999/", 1)
		},
		"invalid_manifest": func(_ *AgentQueryRun, _, _ *string, _ *AgentStoredObject, manifest *[]byte) {
			*manifest = []byte(`{"pages":`)
		},
		"private_manifest": func(_ *AgentQueryRun, _, _ *string, _ *AgentStoredObject, manifest *[]byte) {
			*manifest = []byte(`{"object_key":"secret"}`)
		},
		"oversize_manifest": func(_ *AgentQueryRun, _, _ *string, _ *AgentStoredObject, manifest *[]byte) {
			*manifest = append([]byte(`{"value":"`), append(make([]byte, (2<<20)+1), []byte(`"}`)...)...)
		},
		"cancelled": func(r *AgentQueryRun, _, _ *string, _ *AgentStoredObject, _ *[]byte) {
			r.Status = AgentRunStatusCancelled
		},
	} {
		t.Run(name, func(t *testing.T) {
			copyRun, key, title, pdf, manifest := run, validKey, "方案册", pageBookPDF(run, name), []byte(validManifest)
			mutate(&copyRun, &key, &title, &pdf, &manifest)
			if _, err := m.Ensure(ctx, copyRun, key, title, pdf, manifest); !errors.Is(err, ErrAgentDocumentInvalid) {
				t.Fatalf("accepted invalid input: %v", err)
			}
		})
	}
	queued := run
	queued.Status = AgentRunStatusQueued
	if _, err := m.Ensure(ctx, queued, validKey, "方案册", pageBookPDF(run, "queued"), validManifest); !errors.Is(err, ErrAgentDocumentInvalid) {
		t.Fatalf("accepted nonterminal run: %v", err)
	}
	forged := run
	forged.ConversationID++
	if _, err := m.Ensure(ctx, forged, validKey, "方案册", pageBookPDF(forged, "foreign"), validManifest); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("accepted foreign run: %v", err)
	}
}

func TestAgentPageBookMySQLRollbackRefusesPublishedRows(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		db := pageBookTestDB(t)
		ctx := context.Background()
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		for _, statement := range agentMigrationFileStatements(t, "agent_page_book_editions_v1_down.sql") {
			if _, err := conn.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
		var exists int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_page_book_editions'").Scan(&exists); err != nil || exists != 0 {
			t.Fatalf("table remains=%d err=%v", exists, err)
		}
	})
	t.Run("published", func(t *testing.T) {
		db := pageBookTestDB(t)
		run := pageBookRun(t, db, AgentRunStatusCompleted)
		manifest := json.RawMessage(`{"status":"completed","done":1,"total":1,"pages":[{"number":1,"status":"passed","version":1,"checks":["文本完整"]}]}`)
		if _, err := NewAgentPageBookModel(db).Ensure(context.Background(), run, fmt.Sprintf("%064x", 19), "已发布方案册", pageBookPDF(run, "kept"), manifest); err != nil {
			t.Fatal(err)
		}
		conn, err := db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		var stopped bool
		for _, statement := range agentMigrationFileStatements(t, "agent_page_book_editions_v1_down.sql") {
			if _, err := conn.ExecContext(context.Background(), statement); err != nil {
				stopped = true
				break
			}
		}
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM agent_page_book_editions").Scan(&count); !stopped || err != nil || count != 1 {
			t.Fatalf("rollback stopped=%t rows=%d err=%v", stopped, count, err)
		}
		// A SQL runner may continue after a failed CHECK. The destructive
		// statement must remain unreachable even with that execution policy.
		var refused bool
		for _, statement := range agentMigrationFileStatements(t, "agent_page_book_editions_v1_down.sql") {
			if _, err := conn.ExecContext(context.Background(), statement); err != nil {
				refused = true
			}
		}
		if err := conn.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM agent_page_book_editions").Scan(&count); !refused || err != nil || count != 1 {
			t.Fatalf("continuing rollback refused=%t rows=%d err=%v", refused, count, err)
		}
	})
}

func TestAgentPageBookMySQLReadyRequiresBothTransactionalTablesAndUniqueKeys(t *testing.T) {
	db := pageBookTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	repo := NewAgentPageBookModel(db)
	if err := repo.Ready(ctx); err == nil {
		t.Fatal("missing workspace enabled registration")
	}
	for _, statement := range agentMigrationFileStatements(t, "agent_page_book_workspaces_v1_up.sql") {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.Ready(ctx); err != nil {
		t.Fatalf("complete schema refused: %v", err)
	}
	for _, test := range []struct{ damage, restore string }{
		{"ALTER TABLE agent_page_book_editions DROP INDEX uk_agent_page_book_key, ADD UNIQUE KEY uk_agent_page_book_key(run_id,edition_key(12))",
			"ALTER TABLE agent_page_book_editions DROP INDEX uk_agent_page_book_key, ADD UNIQUE KEY uk_agent_page_book_key(run_id,edition_key)"},
		{"ALTER TABLE agent_page_book_editions DROP INDEX uk_agent_page_book_version", "ALTER TABLE agent_page_book_editions ADD UNIQUE KEY uk_agent_page_book_version(run_id,version_no)"},
		{"ALTER TABLE agent_page_book_workspaces ENGINE=MyISAM", "ALTER TABLE agent_page_book_workspaces ENGINE=InnoDB"},
		{"ALTER TABLE agent_page_book_workspaces DROP PRIMARY KEY", "ALTER TABLE agent_page_book_workspaces ADD PRIMARY KEY(run_id)"},
		{"ALTER TABLE agent_page_book_workspaces DROP COLUMN journal_sha256", "ALTER TABLE agent_page_book_workspaces ADD journal_sha256 CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL"},
	} {
		if _, err := db.ExecContext(ctx, test.damage); err != nil {
			t.Fatal(err)
		}
		if err := repo.Ready(ctx); err == nil {
			t.Fatal("unsafe schema accepted", test.damage)
		}
		if _, err := db.ExecContext(ctx, test.restore); err != nil {
			t.Fatal(err)
		}
		if err := repo.Ready(ctx); err != nil {
			t.Fatalf("repaired schema refused: %v", err)
		}
	}
}
