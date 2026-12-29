package model

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"
)

// A client closing its socket need not coincide with MySQL releasing its
// session locks. Force the next request to arrive in this window. Observe
// the actual server wait before ending the old session, without a sleep.
func TestAgentPageBookMySQLPendingHandoff(t *testing.T) {
	db := pageBookTestDB(t)
	db.SetMaxOpenConns(4)
	run := pageBookRun(t, db, AgentRunStatusCompleted)
	repo := NewAgentPageBookModel(db)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	type result struct {
		worker  *AgentPageBookModel
		release func()
		err     error
	}
	for _, cancelWait := range []bool{true, false} {
		t.Run(map[bool]string{true: "cancel", false: "handoff"}[cancelWait], func(t *testing.T) {
			owner, release, err := repo.ClaimWorker(ctx, run)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			wait, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan result, 1)
			go func() {
				w, drop, e := repo.ClaimWorker(wait, run)
				done <- result{w, drop, e}
			}()
			for {
				select {
				case early := <-done:
					if early.release != nil {
						early.release()
					}
					t.Fatalf("claim ended before owner disconnected: %v", early.err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				default:
				}
				var pending bool
				err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM performance_schema.metadata_locks
				WHERE OBJECT_TYPE='USER LEVEL LOCK' AND LOCK_STATUS='PENDING'
				AND OBJECT_NAME=SHA2(CONCAT(DATABASE(),'.agent_page_book.',?),256))`, run.ID).Scan(&pending)
				if err != nil {
					t.Fatal(err)
				}
				if pending {
					break
				}
			}
			if cancelWait {
				cancel()
			} else {
				if err := owner.worker.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
					t.Fatal(err)
				}
			}
			select {
			case r := <-done:
				if r.release != nil {
					defer r.release()
				}
				if cancelWait {
					if !errors.Is(r.err, context.Canceled) || r.worker != nil || r.release != nil {
						t.Fatalf("canceled claim acquired lock: %v", r.err)
					}
					if err := owner.worker.PingContext(ctx); err != nil {
						t.Fatal("original worker lost", err)
					}
					return
				}
				if r.err != nil || r.worker == nil || r.release == nil {
					t.Fatalf("first claim failed after disconnect: %v", r.err)
				}
				if err := owner.worker.PingContext(ctx); !errors.Is(err, sql.ErrConnDone) {
					t.Fatal("stale connection", err)
				}
				var owns bool
				if err := r.worker.worker.QueryRowContext(ctx, `SELECT IS_USED_LOCK(SHA2(CONCAT(DATABASE(),'.agent_page_book.',?),256))=CONNECTION_ID()`, run.ID).Scan(&owns); err != nil || !owns {
					t.Fatal("missing ownership", err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}
