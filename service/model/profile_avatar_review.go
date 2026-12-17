package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type ProfileAvatarReviewModel struct{ DB *sql.DB }

type ProfileAvatarReview struct {
	URL       string
	RequestID string
	TraceID   string
	Status    string
}

const profileAvatarReviewColumns = `avatar_url, request_id, COALESCE(trace_id, ''),
	CASE WHEN status='pending' AND expires_at <= UTC_TIMESTAMP(3) THEN 'expired' ELSE status END`

func (m *ProfileAvatarReviewModel) InitTable() error {
	_, err := m.DB.Exec(`CREATE TABLE IF NOT EXISTS profile_avatar_reviews (
		user_id BIGINT UNSIGNED PRIMARY KEY,
		avatar_url VARCHAR(512) NOT NULL DEFAULT '',
		request_id VARCHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		trace_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin DEFAULT NULL,
		status VARCHAR(16) NOT NULL DEFAULT 'failed',
		expires_at DATETIME(3) NOT NULL,
		UNIQUE KEY idx_profile_avatar_review_trace (trace_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("initialize profile avatar reviews: %w", err)
	}
	return nil
}

// Start reserves the latest review for this user. Only the caller that created
// the reservation sends it to WeChat.
func (m *ProfileAvatarReviewModel) Start(ctx context.Context, userID int64, avatarURL, requestID string) (ProfileAvatarReview, bool, error) {
	if userID <= 0 || avatarURL == "" || requestID == "" {
		return ProfileAvatarReview{}, false, errors.New("invalid avatar review reservation")
	}
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return ProfileAvatarReview{}, false, err
	}
	defer tx.Rollback()

	// The primary key serializes the first submission and later retries alike.
	if _, err := tx.ExecContext(ctx, `INSERT INTO profile_avatar_reviews (user_id, expires_at)
		VALUES (?, UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE user_id=user_id`, userID); err != nil {
		return ProfileAvatarReview{}, false, fmt.Errorf("reserve profile avatar review: %w", err)
	}
	current, err := scanProfileAvatarReview(tx.QueryRowContext(ctx, `SELECT `+profileAvatarReviewColumns+
		` FROM profile_avatar_reviews WHERE user_id=? FOR UPDATE`, userID))
	if err != nil {
		return ProfileAvatarReview{}, false, fmt.Errorf("lock profile avatar review: %w", err)
	}
	submit := current.URL != avatarURL || current.Status == "expired" || current.Status == "failed"
	if submit {
		// An interrupted submitter can be retried quickly. Once WeChat accepts
		// the image, Bind extends the deadline for the asynchronous result.
		if _, err := tx.ExecContext(ctx, `UPDATE profile_avatar_reviews
			SET avatar_url=?, request_id=?, trace_id=NULL, status='pending',
			    expires_at=DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 1 MINUTE)
			WHERE user_id=?`, avatarURL, requestID, userID); err != nil {
			return ProfileAvatarReview{}, false, fmt.Errorf("write profile avatar review: %w", err)
		}
		current = ProfileAvatarReview{URL: avatarURL, RequestID: requestID, Status: "pending"}
	}
	if err := tx.Commit(); err != nil {
		return ProfileAvatarReview{}, false, fmt.Errorf("commit profile avatar reservation: %w", err)
	}
	return current, submit, nil
}

func (m *ProfileAvatarReviewModel) Latest(ctx context.Context, userID int64) (ProfileAvatarReview, error) {
	return scanProfileAvatarReview(m.DB.QueryRowContext(ctx, `SELECT `+profileAvatarReviewColumns+
		` FROM profile_avatar_reviews WHERE user_id=?`, userID))
}

func (m *ProfileAvatarReviewModel) Current(ctx context.Context, userID int64, avatarURL string) (ProfileAvatarReview, error) {
	review, err := m.Latest(ctx, userID)
	if err != nil {
		return ProfileAvatarReview{}, err
	}
	if review.URL != avatarURL {
		return ProfileAvatarReview{}, sql.ErrNoRows
	}
	return review, nil
}

func (m *ProfileAvatarReviewModel) Bind(ctx context.Context, userID int64, requestID, traceID string) (bool, error) {
	if traceID == "" {
		return false, errors.New("missing avatar review trace")
	}
	result, err := m.DB.ExecContext(ctx, `UPDATE profile_avatar_reviews
		SET trace_id=?, expires_at=DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 35 MINUTE)
		WHERE user_id=? AND request_id=? AND status='pending' AND trace_id IS NULL AND expires_at>UTC_TIMESTAMP(3)`, traceID, userID, requestID)
	if err != nil {
		return false, fmt.Errorf("bind profile avatar review trace: %w", err)
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}

func (m *ProfileAvatarReviewModel) Fail(ctx context.Context, userID int64, requestID string) error {
	_, err := m.DB.ExecContext(ctx, `UPDATE profile_avatar_reviews SET status='failed'
		WHERE user_id=? AND request_id=? AND status='pending' AND trace_id IS NULL`, userID, requestID)
	if err != nil {
		return fmt.Errorf("mark profile avatar submission failed: %w", err)
	}
	return nil
}

// Complete is called for an authenticated WeChat callback. The review and the
// saved avatar move together so a failed profile write can be retried.
func (m *ProfileAvatarReviewModel) Complete(ctx context.Context, traceID, status string) (bool, error) {
	if traceID == "" || (status != "approved" && status != "rejected" && status != "failed") {
		return false, errors.New("invalid avatar review completion")
	}
	var userID int64
	// Find the owner before locking by its primary key. This matches Start's
	// lock order even when the callback races with a replacement.
	err := m.DB.QueryRowContext(ctx, `SELECT user_id FROM profile_avatar_reviews WHERE trace_id=?`, traceID).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find profile avatar trace owner: %w", err)
	}
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	review, err := scanProfileAvatarReview(tx.QueryRowContext(ctx, `SELECT `+profileAvatarReviewColumns+
		` FROM profile_avatar_reviews WHERE user_id=? FOR UPDATE`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock profile avatar result: %w", err)
	}
	if review.TraceID != traceID {
		return false, nil
	}
	if review.Status != "pending" {
		return true, nil
	}
	result, err := tx.ExecContext(ctx, `UPDATE profile_avatar_reviews SET status=?
		WHERE user_id=? AND expires_at>UTC_TIMESTAMP(3)`, status, userID)
	if err != nil {
		return false, fmt.Errorf("save profile avatar verdict: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("verify profile avatar verdict: %w", err)
	}
	if changed == 0 {
		return true, nil
	}
	if status == "approved" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_profiles (user_id, avatar) VALUES (?, ?)
			ON DUPLICATE KEY UPDATE avatar=VALUES(avatar), updated_at=NOW()`, userID, review.URL); err != nil {
			return false, fmt.Errorf("save approved profile avatar: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit profile avatar verdict: %w", err)
	}
	return true, nil
}

func scanProfileAvatarReview(row *sql.Row) (ProfileAvatarReview, error) {
	var review ProfileAvatarReview
	err := row.Scan(&review.URL, &review.RequestID, &review.TraceID, &review.Status)
	return review, err
}
