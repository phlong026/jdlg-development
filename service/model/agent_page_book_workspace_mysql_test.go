package model

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestAgentPageBookMySQLWorkspaceLeaseAndRollback(t *testing.T) {
	db := pageBookTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	run := pageBookRun(t, db, AgentRunStatusCompleted)
	migrate := func(direction string) error {
		conn, err := db.Conn(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		for _, q := range agentMigrationFileStatements(t, "agent_page_book_workspaces_v1_"+direction+".sql") {
			if _, err = conn.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}
	for _, dir := range []string{"up", "up", "down", "up"} {
		if err := migrate(dir); err != nil {
			t.Fatal(dir, err)
		}
	}
	repo := NewAgentPageBookModel(db)
	v1 := []byte(`{"status":"running"}`)
	v2 := []byte(`{"status":"paused"}`)
	if err := repo.SaveWorkspace(ctx, run, 0, v1); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveWorkspace(ctx, run, 0, v2); !errors.Is(err, ErrAgentRunConflict) {
		t.Fatal("duplicate creation", err)
	}
	for _, kind := range []string{"owner", "task", "conversation"} {
		wrong := run
		switch kind {
		case "owner":
			wrong.UserID++
		case "task":
			wrong.TaskNo = "run_" + run.TaskNo
		case "conversation":
			wrong.ConversationID++
		}
		if raw, _, err := repo.Workspace(ctx, wrong); err == nil || len(raw) > 0 {
			t.Fatal("foreign read", kind)
		}
		if err := repo.SaveWorkspace(ctx, wrong, 1, v2); err == nil {
			t.Fatal("foreign write", kind)
		}
	}
	worker, release, err := repo.ClaimWorker(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, dup, err := repo.ClaimWorker(ctx, run); !errors.Is(err, ErrAgentRunConflict) {
		if dup != nil {
			dup()
		}
		t.Fatal("two concurrent workers", err)
	}
	if err = repo.SaveWorkspace(ctx, run, 1, v2); err != nil {
		t.Fatal("pause while rendering", err)
	}
	if err = worker.SaveWorkspace(ctx, run, 1, v1); !errors.Is(err, ErrAgentRunConflict) {
		t.Fatal("worker lost pause", err)
	}
	// Force a real transport close. The old owner must not get a new
	// connection from the pool to save either a checkpoint or a publication.
	_ = worker.worker.Raw(func(any) error { return driver.ErrBadConn })
	next, done, err := repo.ClaimWorker(ctx, run)
	if err != nil {
		t.Fatal("worker not reclaimed", err)
	}
	defer done()
	if err = worker.SaveWorkspace(ctx, run, 2, v1); !errors.Is(err, sql.ErrConnDone) {
		t.Fatal("stale save", err)
	}
	manifest := []byte(`{"revision":4,"status":"completed","done":1,"total":1,"pages":[{"number":1,"status":"passed","version":1,"checks":["文本完整"]}]}`)
	if _, err = worker.Ensure(ctx, run, fmt.Sprintf("%064x", 29), "断线后禁止发布", pageBookPDF(run, "stale"), manifest); !errors.Is(err, sql.ErrConnDone) {
		t.Fatal("stale publication", err)
	}
	if err = migrate("down"); err == nil {
		t.Fatal("rollback dropped draft")
	}
	// A runner may continue after an error. The destructive statement must
	// itself be gated on an empty table, even with that execution policy.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var refused bool
	for _, q := range agentMigrationFileStatements(t, "agent_page_book_workspaces_v1_down.sql") {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			refused = true
		}
	}
	if err := conn.Close(); err != nil || !refused {
		t.Fatalf("nonempty rollback was not refused: %v", err)
	}
	data, gen, err := next.Workspace(ctx, run)
	if err != nil || gen != 2 || string(data) != string(v2) {
		t.Fatalf("lost checkpoint after rollback: gen=%d err=%v", gen, err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE agent_page_book_workspaces SET journal_json=? WHERE run_id=?", v1, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = next.Workspace(ctx, run); !errors.Is(err, ErrAgentDocumentInvalid) {
		t.Fatal("corrupt journal accepted", err)
	}
}
