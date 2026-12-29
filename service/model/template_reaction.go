package model

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

func (t *Template) IsPublicSquare() bool {
	return t != nil && t.Status == "published" && strings.TrimSpace(t.PublishScope) == "square"
}

var ErrTemplateNotPublic = errors.New("模板不存在")

// ToggleLike changes only the legacy like. A separately saved favorite survives
// this toggle. The public count and the user's relationship commit together.
func (m *TemplateModel) ToggleLike(ctx context.Context, likes *TemplateLikeModel, userID, id int64) (bool, int64, error) {
	liked, count, _, err := m.changeReaction(ctx, likes, nil, userID, id, nil)
	return liked, count, err
}

// SetTemplateFavorite is idempotent. A legacy like may already exist without a
// favorite receipt, or a previous toggle may have removed just the like.
func (m *TemplateModel) SetTemplateFavorite(ctx context.Context, likes *TemplateLikeModel, favorites *UserFavoriteModel, userID, id int64, active bool) (*UserFavorite, error) {
	_, _, receipt, err := m.changeReaction(ctx, likes, favorites, userID, id, &active)
	return receipt, err
}

const (
	// Preserve the detail reader's NULL and signed-integer checks without
	// transferring private prompts, descriptions and media under the lock.
	templateCheck = `SELECT status,publish_scope,like_count,
	      main_tab IS NOT NULL AND sub_tab IS NOT NULL AND third_tab IS NOT NULL
	      AND description IS NOT NULL AND thumbnail IS NOT NULL AND preview_url IS NOT NULL
	      AND images IS NOT NULL AND price <= 9223372036854775807 AND download_count <= 9223372036854775807
	      AND (creator_user_id IS NULL OR creator_user_id <= 9223372036854775807)
	      AND (original_task_id IS NULL OR original_task_id <= 9223372036854775807)
	      AS valid`
	lockTemplate = templateCheck + " FROM templates WHERE id=? FOR UPDATE"
	// Correlate membership with the template being locked. A toggle still
	// has to insert or delete exactly one row, then verify the stored count.
	// Probing with DELETE instead would lock gaps on first-time likes.
	lockAndReadLike = templateCheck + `,
	      EXISTS(SELECT 1 FROM template_likes l WHERE l.user_id=? AND l.template_id=templates.id)
	      FROM templates WHERE id=? FOR UPDATE`
	lockCounter = "SELECT like_count FROM templates WHERE id=? FOR UPDATE"
	hasLike     = "SELECT EXISTS(SELECT 1 FROM template_likes WHERE user_id=? AND template_id=?)"
	addLike     = "INSERT INTO template_likes (user_id, template_id, created_at) VALUES (?, ?, NOW())"
	removeLike  = "DELETE FROM template_likes WHERE user_id=? AND template_id=?"
)

// All writers take the template lock first. Resolve pool-owned plans before
// BeginTx so even a single-connection pool can finish the request.
func (m *TemplateModel) changeReaction(ctx context.Context, likes *TemplateLikeModel, favorites *UserFavoriteModel, userID, id int64, desired *bool) (bool, int64, *UserFavorite, error) {
	if m == nil || likes == nil || likes.DB != m.DB || favorites != nil && favorites.DB != m.DB || userID <= 0 || id <= 0 {
		return false, 0, nil, errors.New("invalid template reaction or database")
	}
	lock, lookup := lockTemplate, hasLike
	if desired == nil {
		lock, lookup = lockAndReadLike, ""
	} else if !*desired {
		lock = lockCounter
		// A deleted template has no row to serialize concurrent removals.
		// Lock the unique like itself and read its current state, not a snapshot.
		lookup = "SELECT EXISTS(SELECT 1 FROM template_likes WHERE user_id=? AND template_id=? FOR UPDATE)"
	}
	plans := make(map[string]*sql.Stmt, 7)
	for _, q := range []string{lock, lockCounter, lookup, addLike, removeLike, incrementTemplateLikes, decrementTemplateLikes} {
		if q == "" || plans[q] != nil {
			continue
		}
		stmt, err := m.squareStmt(ctx, m.DB, q)
		if err != nil {
			return false, 0, nil, err
		}
		plans[q] = stmt
	}
	return runTemplateReaction(ctx, m.DB, func(tx *sql.Tx) (bool, int64, *UserFavorite, error) {
		var err error
		stmt := func(query string) *sql.Stmt { return tx.StmtContext(ctx, plans[query]) }
		var count int64
		var liked bool
		present := true
		if lock == lockCounter {
			// A withdrawn, deleted or legacy template with malformed media remains removable.
			err = stmt(lockCounter).QueryRowContext(ctx, id).Scan(&count)
			if errors.Is(err, sql.ErrNoRows) {
				present = false
			} else if err != nil {
				return false, 0, nil, err
			}
		} else {
			var item Template
			var valid bool
			if desired == nil {
				err = stmt(lock).QueryRowContext(ctx, userID, id).Scan(&item.Status, &item.PublishScope, &count, &valid, &liked)
			} else {
				err = stmt(lock).QueryRowContext(ctx, id).Scan(&item.Status, &item.PublishScope, &count, &valid)
			}
			if errors.Is(err, sql.ErrNoRows) {
				return false, 0, nil, ErrTemplateNotPublic
			}
			if err != nil {
				return false, 0, nil, err
			}
			if !valid {
				return false, 0, nil, errors.New("invalid template fields")
			}
			if !item.IsPublicSquare() {
				return false, 0, nil, ErrTemplateNotPublic
			}
		}
		active := !liked
		if desired != nil {
			if err = stmt(lookup).QueryRowContext(ctx, userID, id).Scan(&liked); err != nil {
				return false, 0, nil, err
			}
			active = *desired
		}
		var receipt *UserFavorite
		if favorites != nil {
			if active {
				receipt, err = addFavoriteReceipt(ctx, tx, userID, FavoriteTargetTemplate, id)
			} else {
				_, err = tx.ExecContext(ctx, "DELETE FROM user_favorites WHERE user_id=? AND target_type=? AND target_id=?", userID, FavoriteTargetTemplate, id)
			}
			if err != nil {
				return false, 0, nil, err
			}
		}
		if liked != active {
			relation, counter := removeLike, decrementTemplateLikes
			if active {
				relation, counter = addLike, incrementTemplateLikes
			}
			result, err := stmt(relation).ExecContext(ctx, userID, id)
			if err != nil {
				return false, 0, nil, err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return false, 0, nil, err
			}
			if n != 1 {
				return false, 0, nil, errors.New("template like changed during update")
			}
			if present {
				if _, err = stmt(counter).ExecContext(ctx, id); err != nil {
					return false, 0, nil, err
				}
				if active {
					count++
				} else if count > 0 {
					count--
				}
				var stored int64
				if err = stmt(lockCounter).QueryRowContext(ctx, id).Scan(&stored); err != nil {
					return false, 0, nil, err
				}
				if stored != count {
					return false, 0, nil, errors.New("template counter verification failed")
				}
			}
		}
		return active, count, receipt, nil
	})
}

// Deleting and reinserting different user/template pairs can still deadlock
// in the same unique-index gap. Retry only a confirmed, pre-commit victim.
// Each attempt re-reads visibility, membership and counters under fresh locks.
func runTemplateReaction(ctx context.Context, db *sql.DB, apply func(*sql.Tx) (bool, int64, *UserFavorite, error)) (bool, int64, *UserFavorite, error) {
	const maxAttempts = 8
	for attempt := 1; ; attempt++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return false, 0, nil, err
		}
		// Also roll back on panic. Normal paths close the transaction below
		// before any backoff or next attempt, so this is then a no-op.
		defer tx.Rollback()
		active, count, receipt, err := apply(tx)
		if err == nil {
			// A toggle is not idempotent. A lost commit acknowledgement,
			// even one reporting a deadlock, must never cause a second toggle.
			if err := tx.Commit(); err != nil {
				return false, 0, nil, err
			}
			return active, count, receipt, nil
		}
		if rb := tx.Rollback(); rb != nil {
			return false, 0, nil, errors.Join(err, rb)
		}
		victim, ok := err.(*mysql.MySQLError)
		if !ok || victim.Number != 1213 || string(victim.SQLState[:]) != "40001" || attempt >= maxAttempts {
			return false, 0, nil, err
		}
		// No transaction or connection is held during the jittered wait.
		delay := time.Millisecond * time.Duration(1+rand.IntN(1<<(attempt-1)))
		select {
		case <-ctx.Done():
			return false, 0, nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}
