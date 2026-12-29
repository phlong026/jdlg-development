package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

type pageBookSession interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (m *AgentPageBookModel) session() pageBookSession {
	if m.worker != nil {
		return m.worker
	}
	return m.DB
}

// Named locks are session-scoped. The worker uses this same dedicated
// connection for checkpoints AND edition registration. If the connection
// dies, an old worker can no longer publish after another host takes over.
// Reads/commands use the normal pool and can still pause a running worker.
func (m *AgentPageBookModel) ClaimWorker(ctx context.Context, run AgentQueryRun) (*AgentPageBookModel, func(), error) {
	if !validPageBookLookup(m, ctx, run) || m.worker != nil {
		return nil, nil, ErrAgentRunInvalid
	}
	conn, err := m.DB.Conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	// A pooled connection must never retain an orphaned or recursive lock.
	discard := func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }); _ = conn.Close() }
	const name = "SHA2(CONCAT(DATABASE(),'.agent_page_book.',?),256)"
	// The prior client may have closed its socket while MySQL still owns
	// its session lock. Queue once on the server for at most one second.
	// Only a grant on this connection permits work. A live owner retains
	// the lock, and caller cancellation can still terminate the wait.
	var got int
	if err = conn.QueryRowContext(ctx, "SELECT GET_LOCK("+name+",1)", run.ID).Scan(&got); err != nil {
		discard()
		return nil, nil, err
	}
	if got != 1 {
		conn.Close()
		return nil, nil, ErrAgentRunConflict
	}
	release := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var released int
		if err := conn.QueryRowContext(ctx, "SELECT RELEASE_LOCK("+name+")", run.ID).Scan(&released); err != nil || released != 1 {
			discard()
			return
		}
		conn.Close()
	}
	return &AgentPageBookModel{DB: m.DB, worker: conn, workerRun: run.ID}, release, nil
}

func journalDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (m *AgentPageBookModel) Workspace(ctx context.Context, run AgentQueryRun) ([]byte, uint64, error) {
	if !validPageBookLookup(m, ctx, run) {
		return nil, 0, ErrAgentRunInvalid
	}
	var data []byte
	var generation uint64
	var digest string
	err := m.session().QueryRowContext(ctx, `SELECT w.journal_json,w.generation,w.journal_sha256
        FROM agent_page_book_workspaces w JOIN agent_runs r ON r.id=w.run_id
        WHERE w.run_id=? AND w.user_id=? AND w.conversation_id=? AND
        r.user_id=w.user_id AND r.conversation_id=w.conversation_id AND r.task_no=?`, run.ID, run.UserID, run.ConversationID, run.TaskNo).Scan(&data, &generation, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrAgentDocumentNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	if generation == 0 || journalDigest(data) != digest {
		return nil, 0, ErrAgentDocumentInvalid
	}
	return data, generation, nil
}

// Generation advances on every durable write, including automatic page
// checkpoints that intentionally do not change the client-facing revision.
func (m *AgentPageBookModel) SaveWorkspace(ctx context.Context, run AgentQueryRun, expected uint64, data []byte) error {
	if !validPageBookLookup(m, ctx, run) || !json.Valid(data) || len(data) > 0xffffff {
		return ErrAgentRunInvalid
	}
	tx, err := m.session().BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	if err = tx.QueryRowContext(ctx, `SELECT status FROM agent_runs WHERE id=? AND user_id=? AND conversation_id=? AND task_no=? FOR UPDATE`, run.ID, run.UserID, run.ConversationID, run.TaskNo).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAgentRunNotFound
		}
		return err
	}
	if status != run.Status || (status != AgentRunStatusCompleted && status != AgentRunStatusFailed) {
		return ErrAgentRunConflict
	}
	if expected == 0 {
		var exists bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM agent_page_book_workspaces WHERE run_id=?)", run.ID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrAgentRunConflict
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_page_book_workspaces
            (run_id,user_id,conversation_id,generation,journal_json,journal_sha256) VALUES(?,?,?,1,?,?)`, run.ID, run.UserID, run.ConversationID, data, journalDigest(data))
	} else {
		var res sql.Result
		res, err = tx.ExecContext(ctx, `UPDATE agent_page_book_workspaces SET generation=generation+1,journal_json=?,journal_sha256=?
            WHERE run_id=? AND user_id=? AND conversation_id=? AND generation=?`, data, journalDigest(data), run.ID, run.UserID, run.ConversationID, expected)
		if err == nil {
			n, e := res.RowsAffected()
			if e != nil {
				return e
			}
			if n != 1 {
				return ErrAgentRunConflict
			}
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (m *AgentPageBookModel) ByRevision(ctx context.Context, run AgentQueryRun, revision int) (*AgentPageBookEdition, error) {
	if !validPageBookLookup(m, ctx, run) || revision <= 0 {
		return nil, ErrAgentDocumentNotFound
	}
	return scanAgentPageBook(m.session().QueryRowContext(ctx, "SELECT "+agentPageBookColumns+` FROM agent_page_book_editions
        WHERE run_id=? AND user_id=? AND conversation_id=? AND JSON_EXTRACT(manifest_json,'$.revision')=?
        ORDER BY version_no DESC LIMIT 1`, run.ID, run.UserID, run.ConversationID, revision))
}
