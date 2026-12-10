package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"

	"service/internal/testmysql"
)

func newProfileAvatarReviewFixture(t *testing.T) *ProfileAvatarReviewModel {
	t.Helper()
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	if err := NewUserProfileModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	reviews := &ProfileAvatarReviewModel{DB: db}
	if err := reviews.InitTable(); err != nil {
		t.Fatal(err)
	}
	return reviews
}

func TestProfileAvatarReviewOnlyLatestApprovalChangesAvatar(t *testing.T) {
	ctx := context.Background()
	reviews := newProfileAvatarReviewFixture(t)
	const userID int64 = 11
	if _, err := reviews.DB.Exec(`INSERT INTO user_profiles (user_id, nickname, avatar) VALUES (?, 'Existing name', 'old')`, userID); err != nil {
		t.Fatal(err)
	}
	if _, start, err := reviews.Start(ctx, userID, "first", "request-1"); err != nil || !start {
		t.Fatalf("start first: %v, %v", start, err)
	}
	if bound, err := reviews.Bind(ctx, userID, "request-1", "trace-1"); err != nil || !bound {
		t.Fatalf("bind first: %v, %v", bound, err)
	}
	if _, start, err := reviews.Start(ctx, userID, "second", "request-2"); err != nil || !start {
		t.Fatalf("start second: %v, %v", start, err)
	}
	if _, err := reviews.Current(ctx, userID, "first"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("superseded status: %v", err)
	}
	if matched, err := reviews.Complete(ctx, "trace-1", "approved"); err != nil || matched {
		t.Fatalf("late first callback: %v, %v", matched, err)
	}
	assertProfileAvatar(t, reviews.DB, userID, "old")
	if bound, err := reviews.Bind(ctx, userID, "request-2", "trace-2"); err != nil || !bound {
		t.Fatalf("bind second: %v, %v", bound, err)
	}
	if matched, err := reviews.Complete(ctx, "trace-2", "approved"); err != nil || !matched {
		t.Fatalf("approve second: %v, %v", matched, err)
	}
	if matched, err := reviews.Complete(ctx, "trace-2", "rejected"); err != nil || !matched {
		t.Fatalf("duplicate callback: %v, %v", matched, err)
	}
	review, start, err := reviews.Start(ctx, userID, "second", "request-3")
	if err != nil || start || review.Status != "approved" || review.RequestID != "request-2" {
		t.Fatalf("reuse approved: %+v, %v, %v", review, start, err)
	}
	profile, err := NewUserProfileModel(reviews.DB).GetByUserID(userID)
	if err != nil || profile.Avatar != "second" || profile.Nickname != "Existing name" {
		t.Fatalf("profile after approval: %+v, %v", profile, err)
	}
}

func TestProfileAvatarReviewRejectTimeoutAndRetry(t *testing.T) {
	ctx := context.Background()
	reviews := newProfileAvatarReviewFixture(t)
	const userID int64 = 12
	if _, err := reviews.DB.Exec(`INSERT INTO user_profiles (user_id, avatar) VALUES (?, 'old')`, userID); err != nil {
		t.Fatal(err)
	}
	if _, start, err := reviews.Start(ctx, userID, "rejected-url", "reject"); err != nil || !start {
		t.Fatalf("start rejected: %v, %v", start, err)
	}
	if bound, err := reviews.Bind(ctx, userID, "reject", "trace-reject"); err != nil || !bound {
		t.Fatalf("bind rejected: %v, %v", bound, err)
	}
	if matched, err := reviews.Complete(ctx, "trace-reject", "rejected"); err != nil || !matched {
		t.Fatalf("reject callback: %v, %v", matched, err)
	}
	review, start, err := reviews.Start(ctx, userID, "rejected-url", "try-again")
	if err != nil || start || review.Status != "rejected" {
		t.Fatalf("reuse rejected: %+v, %v, %v", review, start, err)
	}
	if _, start, err := reviews.Start(ctx, userID, "timeout-url", "timeout"); err != nil || !start {
		t.Fatalf("start timeout: %v, %v", start, err)
	}
	if bound, err := reviews.Bind(ctx, userID, "timeout", "trace-timeout"); err != nil || !bound {
		t.Fatalf("bind timeout: %v, %v", bound, err)
	}
	if _, err := reviews.DB.Exec(`UPDATE profile_avatar_reviews SET expires_at=DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 1 MINUTE) WHERE user_id=?`, userID); err != nil {
		t.Fatal(err)
	}
	if matched, err := reviews.Complete(ctx, "trace-timeout", "approved"); err != nil || !matched {
		t.Fatalf("expired callback: %v, %v", matched, err)
	}
	review, err = reviews.Current(ctx, userID, "timeout-url")
	if err != nil || review.Status != "expired" {
		t.Fatalf("expired status: %+v, %v", review, err)
	}
	assertProfileAvatar(t, reviews.DB, userID, "old")
	if _, start, err := reviews.Start(ctx, userID, "timeout-url", "retry"); err != nil || !start {
		t.Fatalf("retry timeout: %v, %v", start, err)
	}
	if err := reviews.Fail(ctx, userID, "timeout"); err != nil {
		t.Fatal(err)
	}
	review, err = reviews.Current(ctx, userID, "timeout-url")
	if err != nil || review.Status != "pending" || review.RequestID != "retry" {
		t.Fatalf("stale submit failure: %+v, %v", review, err)
	}
	if err := reviews.Fail(ctx, userID, "retry"); err != nil {
		t.Fatal(err)
	}
	review, err = reviews.Current(ctx, userID, "timeout-url")
	if err != nil || review.Status != "failed" {
		t.Fatalf("submit failure: %+v, %v", review, err)
	}
	if _, start, err := reviews.Start(ctx, userID, "timeout-url", "retry-failure"); err != nil || !start {
		t.Fatalf("retry failed attempt: %v, %v", start, err)
	}
}

func TestProfileAvatarReviewConcurrentIdenticalSubmissionHasOneOwner(t *testing.T) {
	ctx := context.Background()
	reviews := newProfileAvatarReviewFixture(t)
	const userID int64 = 13
	const count = 12
	type attempt struct {
		review ProfileAvatarReview
		start  bool
		err    error
	}
	results := make(chan attempt, count)
	var wait sync.WaitGroup
	begin := make(chan struct{})
	for i := range count {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-begin
			review, start, err := reviews.Start(ctx, userID, "same-url", fmt.Sprintf("same-%d", i))
			results <- attempt{review, start, err}
		}()
	}
	close(begin)
	wait.Wait()
	close(results)

	var requestID string
	var starts int
	for result := range results {
		if result.err != nil || result.review.Status != "pending" {
			t.Fatalf("concurrent result: %+v", result)
		}
		if requestID == "" {
			requestID = result.review.RequestID
		}
		if result.review.RequestID != requestID {
			t.Fatalf("concurrent result has different owner: %+v", result.review)
		}
		if result.start {
			starts++
		}
	}
	if starts != 1 {
		t.Fatalf("submits=%d, want 1", starts)
	}
	if bound, err := reviews.Bind(ctx, userID, requestID, "new-profile-trace"); err != nil || !bound {
		t.Fatalf("bind new profile: %v, %v", bound, err)
	}
	if matched, err := reviews.Complete(ctx, "new-profile-trace", "approved"); err != nil || !matched {
		t.Fatalf("approve new profile: %v, %v", matched, err)
	}
	assertProfileAvatar(t, reviews.DB, userID, "same-url")
}

func TestProfileAvatarReviewApprovalRollsBackWhenProfileWriteFails(t *testing.T) {
	ctx := context.Background()
	reviews := newProfileAvatarReviewFixture(t)
	const userID int64 = 14
	if _, start, err := reviews.Start(ctx, userID, "unwritten-url", "write-fail"); err != nil || !start {
		t.Fatalf("start: %v, %v", start, err)
	}
	if bound, err := reviews.Bind(ctx, userID, "write-fail", "trace-write-fail"); err != nil || !bound {
		t.Fatalf("bind: %v, %v", bound, err)
	}
	if _, err := reviews.DB.Exec(`RENAME TABLE user_profiles TO saved_user_profiles`); err != nil {
		t.Fatal(err)
	}
	if _, err := reviews.Complete(ctx, "trace-write-fail", "approved"); err == nil {
		t.Fatal("expected profile write failure")
	}
	review, err := reviews.Current(ctx, userID, "unwritten-url")
	if err != nil || review.Status != "pending" {
		t.Fatalf("approval was not rolled back: %+v, %v", review, err)
	}
	if _, err := reviews.DB.Exec(`RENAME TABLE saved_user_profiles TO user_profiles`); err != nil {
		t.Fatal(err)
	}
	if matched, err := reviews.Complete(ctx, "trace-write-fail", "approved"); err != nil || !matched {
		t.Fatalf("retry approval: %v, %v", matched, err)
	}
	assertProfileAvatar(t, reviews.DB, userID, "unwritten-url")
}

func assertProfileAvatar(t *testing.T, db *sql.DB, userID int64, want string) {
	t.Helper()
	var got string
	if err := db.QueryRow(`SELECT avatar FROM user_profiles WHERE user_id=?`, userID).Scan(&got); err != nil || got != want {
		t.Fatalf("stored avatar = %q, %v, want %q", got, err, want)
	}
}
