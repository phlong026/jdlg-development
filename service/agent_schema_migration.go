package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
	"time"
)

const (
	agentSchemaUpFile                         = "agent_assistant_v1_up.sql"
	agentSchemaDownFile                       = "agent_assistant_v1_down.sql"
	agentDrawUpFile                           = "agent_draw_v1_up.sql"
	agentDrawDownFile                         = "agent_draw_v1_down.sql"
	legacyDownloadEntitlementsSchemaUpFile    = "legacy_download_entitlements_schema_up.sql"
	legacyDownloadEntitlementsWatermarkUpFile = "legacy_download_entitlements_watermark_up.sql"
	agentToolsUpFile                          = "agent_tools_v1_up.sql"
	agentToolsDownFile                        = "agent_tools_v1_down.sql"
	agentProjectContextUpFile                 = "agent_project_context_v1_up.sql"
	agentProjectContextDownFile               = "agent_project_context_v1_down.sql"
	agentRunSubscriptionsUpFile               = "agent_run_subscriptions_v1_up.sql"
	agentRunSubscriptionsDownFile             = "agent_run_subscriptions_v1_down.sql"
)

// Only these reviewed, reversible pairs use page-book schema tracking.
func pageBookMigration(name string) (table, opposite string) {
	for _, nameBase := range []string{"agent_page_book_editions", "agent_page_book_workspaces"} {
		up, down := nameBase+"_v1_up.sql", nameBase+"_v1_down.sql"
		switch name {
		case up:
			return nameBase, down
		case down:
			return nameBase, up
		}
	}
	return "", ""
}

func agentSchemaLockName(database string) string {
	digest := sha256.Sum256([]byte(database))
	return fmt.Sprintf("jdlg:agent-schema:%x", digest[:16])
}

// runAgentSchemaMigration retains its historical name but is deliberately
// limited by the switch below to reviewed manual, idempotent schema scripts.
// MySQL DDL cannot be rolled back, so a failed attempt must remain retryable.
// Existing DML migrations keep their transaction semantics elsewhere.
func runAgentSchemaMigration(ctx context.Context, db *sql.DB, name string, statements []string) (bool, error) {
	bookTable, bookOpposite := pageBookMigration(name)
	opposite := agentSchemaDownFile
	switch name {
	case agentSchemaUpFile:
	case agentSchemaDownFile:
		opposite = agentSchemaUpFile
	case agentDrawUpFile:
		opposite = agentDrawDownFile
	case agentDrawDownFile:
		opposite = agentDrawUpFile
	case legacyDownloadEntitlementsSchemaUpFile, legacyDownloadEntitlementsWatermarkUpFile:
		opposite = ""
	case agentToolsUpFile:
		opposite = agentToolsDownFile
	case agentToolsDownFile:
		opposite = agentToolsUpFile
	case agentProjectContextUpFile:
		opposite = agentProjectContextDownFile
	case agentProjectContextDownFile:
		opposite = agentProjectContextUpFile
	case agentRunSubscriptionsUpFile:
		opposite = agentRunSubscriptionsDownFile
	case agentRunSubscriptionsDownFile:
		opposite = agentRunSubscriptionsUpFile
	default:
		opposite = bookOpposite
		if opposite == "" {
			opposite = oppositeTemplateRank(name)
		}
		if opposite == "" {
			return false, fmt.Errorf("unsupported Agent schema migration: %s", name)
		}
	}
	if len(statements) == 0 {
		return false, fmt.Errorf("empty Agent schema migration: %s", name)
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return false, fmt.Errorf("open Agent migration connection: %w", err)
	}
	defer conn.Close()

	var database sql.NullString
	if err := conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&database); err != nil {
		return false, fmt.Errorf("read Agent migration database: %w", err)
	}
	if !database.Valid || strings.TrimSpace(database.String) == "" {
		return false, fmt.Errorf("Agent migration requires a selected database")
	}
	lockName := agentSchemaLockName(database.String)
	var acquired sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 10)", lockName).Scan(&acquired); err != nil {
		// A canceled/network-failed request may have acquired the lock without
		// delivering its response. Never return that session to the pool.
		discardAgentMigrationConnection(conn)
		return false, fmt.Errorf("acquire Agent migration lock: %w", err)
	}
	if !acquired.Valid || acquired.Int64 != 1 {
		return false, fmt.Errorf("Agent schema migration is already running")
	}
	defer releaseAgentSchemaLock(conn, lockName)

	// Keep tracking and all DDL on the same connection that owns the lock.
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS app_data_migrations (
		name VARCHAR(255) NOT NULL PRIMARY KEY,
		executed_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`); err != nil {
		return false, fmt.Errorf("create Agent migration tracking table: %w", err)
	}
	var applied int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM app_data_migrations WHERE name = ?", name).Scan(&applied); err != nil {
		return false, fmt.Errorf("read Agent migration completion: %w", err)
	}
	// The old transactional runner could leave both markers after a failed
	// rollback or a prior up/down cycle. Never skip solely on a stale marker.
	if bookTable != "" && applied != 0 {
		var present bool
		if err := conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?)", bookTable).Scan(&present); err != nil {
			return false, fmt.Errorf("inspect page-book table: %w", err)
		}
		if present != strings.HasSuffix(name, "_up.sql") {
			if _, err = conn.ExecContext(ctx, "DELETE FROM app_data_migrations WHERE name = ?", name); err != nil {
				return false, err
			}
			applied = 0
		}
	}
	if oppositeTemplateRank(name) != "" {
		ready, err := templateRankReady(ctx, conn, name)
		if err != nil {
			return false, err
		}
		if ready {
			statements = nil // DDL completed before the marker, or a current fresh install.
		} else if applied != 0 {
			// Repair an older runner's prematurely committed marker.
			if _, err = conn.ExecContext(ctx, "DELETE FROM app_data_migrations WHERE name = ?", name); err != nil {
				return false, err
			}
			applied = 0
		}
	}
	if applied != 0 {
		return false, nil
	}

	// Invalidate the opposite state BEFORE DDL. If down stops after dropping
	// one table, both a down retry and an up repair must be allowed to run.
	if opposite != "" {
		if _, err := conn.ExecContext(ctx, "DELETE FROM app_data_migrations WHERE name = ?", opposite); err != nil {
			return false, fmt.Errorf("reset opposite Agent migration completion: %w", err)
		}
	}
	for i, statement := range statements {
		if name == legacyDownloadEntitlementsWatermarkUpFile && strings.Contains(statement, "ADD COLUMN max_order_id") {
			var exists int
			if err := conn.QueryRowContext(ctx, `
				SELECT COUNT(*)
				FROM information_schema.columns
				WHERE table_schema = ? AND table_name = 'legacy_download_entitlement_snapshots' AND column_name = 'max_order_id'
			`, database.String).Scan(&exists); err != nil {
				return false, fmt.Errorf("inspect legacy watermark column: %w", err)
			}
			if exists > 0 {
				continue
			}
		}
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			return false, fmt.Errorf("execute Agent migration %s statement %d: %w", name, i+1, err)
		}
	}
	if oppositeTemplateRank(name) != "" {
		ready, err := templateRankReady(ctx, conn, name)
		if err != nil {
			return false, err
		}
		if !ready {
			return false, fmt.Errorf("template index migration did not reach expected state: %s", name)
		}
	}
	if _, err := conn.ExecContext(ctx, "INSERT INTO app_data_migrations (name) VALUES (?)", name); err != nil {
		return false, fmt.Errorf("record Agent migration completion %s: %w", name, err)
	}
	return true, nil
}

func releaseAgentSchemaLock(conn *sql.Conn, lockName string) {
	// The caller's context may already be canceled. A separate short timeout
	// ensures a live pooled session never retains the advisory lock.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var released sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT RELEASE_LOCK(?)", lockName).Scan(&released); err != nil || !released.Valid || released.Int64 != 1 {
		discardAgentMigrationConnection(conn)
	}
}

func discardAgentMigrationConnection(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
}
