package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"service/model"
)

type cleanupFaultStorage struct {
	*attachmentMemoryStorage
	failed       map[string]bool
	attempts     []string
	beforeDelete func(context.Context, string) error
}

func (s *cleanupFaultStorage) Delete(ctx context.Context, key string) error {
	s.attempts = append(s.attempts, key)
	if s.beforeDelete != nil {
		if err := s.beforeDelete(ctx, key); err != nil {
			return err
		}
	}
	if s.failed[key] {
		return errors.New("fixture persistent deletion failure")
	}
	return s.attachmentMemoryStorage.Delete(ctx, key)
}

func TestAgentAttachmentCleanupMySQLFailedBatchDoesNotStarveLaterOrNewlyExpiredRows(t *testing.T) {
	db := runProcessorMySQLDB(t)
	if err := model.NewOSSFileModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	repo := model.NewAgentAttachmentModel(db)
	storage := &cleanupFaultStorage{attachmentMemoryStorage: &attachmentMemoryStorage{objects: map[string][]byte{}}, failed: map[string]bool{}}
	service := NewAttachmentService(repo, storage)
	ctx := context.Background()
	add := func(expired bool) *model.AgentAttachmentRecord {
		t.Helper()
		view, err := service.Upload(ctx, 1, "", "fixture.pdf", attachmentTestPDF)
		if err != nil {
			t.Fatal(err)
		}
		row, err := repo.GetOwned(ctx, 1, view.AttachmentID)
		if err != nil {
			t.Fatal(err)
		}
		if expired {
			if _, err = db.Exec("UPDATE agent_attachments SET created_at=CURRENT_TIMESTAMP(3)-INTERVAL 25 HOUR WHERE id=?", row.ID); err != nil {
				t.Fatal(err)
			}
		}
		return row
	}
	// This low-ID row becomes eligible only after the scan has passed it.
	recent := add(false)
	var failures []*model.AgentAttachmentRecord
	for i := 0; i < 100; i++ {
		row := add(true)
		failures = append(failures, row)
		storage.failed[row.ObjectKey] = true
	}
	later := add(true)
	bound := add(true)
	if _, err := db.Exec("UPDATE agent_attachments SET run_id=123 WHERE id=?", bound.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := service.Cleanup(ctx, 100); n != 0 || !errors.Is(err, ErrUnavailable) || len(storage.attempts) != 100 {
		t.Fatalf("first failed batch: cleaned=%d attempts=%d err=%v", n, len(storage.attempts), err)
	}
	firstDeleted, err := repo.GetOwned(ctx, 1, failures[0].AttachmentNo)
	if err != nil || firstDeleted.DeletedAt == nil {
		t.Fatalf("missing persisted deletion intent: %v", err)
	}
	if n, err := service.Cleanup(ctx, 100); n != 1 || err != nil || storage.attempts[100] != later.ObjectKey {
		t.Fatalf("later row starved by failures: cleaned=%d err=%v", n, err)
	}
	if _, exists := storage.objects[later.ObjectKey]; exists {
		t.Fatal("later expired object was not deleted")
	}
	if _, err := db.Exec("UPDATE agent_attachments SET created_at=CURRENT_TIMESTAMP(3)-INTERVAL 25 HOUR WHERE id=?", recent.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := service.Cleanup(ctx, 100); n != 1 || !errors.Is(err, ErrUnavailable) || storage.attempts[101] != recent.ObjectKey {
		t.Fatalf("empty tail did not wrap to newly expired low ID: cleaned=%d err=%v", n, err)
	}
	again, err := repo.GetOwned(ctx, 1, failures[0].AttachmentNo)
	if err != nil || again.ParseStatus != "deleting" || again.DeletedAt == nil || !again.DeletedAt.Equal(*firstDeleted.DeletedAt) {
		t.Fatal("retry changed the logical deletion timestamp or lost failure state")
	}
	// Failed rows remain eligible for a later pass after the storage recovers.
	storage.failed = map[string]bool{}
	for i := 0; i < 3; i++ {
		if _, err := service.Cleanup(ctx, 100); err != nil {
			t.Fatal(err)
		}
	}
	var remaining int
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_attachments WHERE run_id IS NULL AND parse_status <> 'deleted'").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("failed objects were not retried after wrap: remaining=%d err=%v", remaining, err)
	}
	if _, exists := storage.objects[bound.ObjectKey]; !exists {
		t.Fatal("referenced object was deleted")
	}
	for _, key := range storage.attempts {
		if key == bound.ObjectKey {
			t.Fatal("referenced object reached storage deletion")
		}
	}
}

func TestAgentAttachmentCleanupMySQLCancellationDoesNotSkipUnattemptedRows(t *testing.T) {
	db := runProcessorMySQLDB(t)
	if err := model.NewOSSFileModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	repo := model.NewAgentAttachmentModel(db)
	storage := &cleanupFaultStorage{attachmentMemoryStorage: &attachmentMemoryStorage{objects: map[string][]byte{}}}
	service := NewAttachmentService(repo, storage)
	for i := 0; i < 3; i++ {
		if _, err := service.Upload(context.Background(), 1, "", "fixture.pdf", attachmentTestPDF); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("UPDATE agent_attachments SET created_at=CURRENT_TIMESTAMP(3)-INTERVAL 25 HOUR"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	storage.beforeDelete = func(context.Context, string) error { cancel(); return context.Canceled }
	if n, err := service.Cleanup(ctx, 100); n != 0 || !errors.Is(err, ErrUnavailable) || len(storage.attempts) != 1 {
		t.Fatalf("cancelled batch: cleaned=%d attempts=%d err=%v", n, len(storage.attempts), err)
	}
	storage.beforeDelete = nil
	if n, err := service.Cleanup(context.Background(), 100); n != 2 || err != nil {
		t.Fatalf("unattempted rows were skipped: cleaned=%d err=%v", n, err)
	}
	if n, err := service.Cleanup(context.Background(), 100); n != 1 || err != nil {
		t.Fatalf("cancelled attempt was not retried on wrap: cleaned=%d err=%v", n, err)
	}
}

func TestAgentAttachmentCleanupConcurrentInvocationDoesNotQueueOrRewindScan(t *testing.T) {
	base, repo, memory := attachmentTestService()
	view, err := base.Upload(context.Background(), 1, "", "fixture.pdf", attachmentTestPDF)
	if err != nil {
		t.Fatal(err)
	}
	repo.rows[view.AttachmentID].CreatedAt = time.Now().Add(-25 * time.Hour)
	entered, release := make(chan struct{}), make(chan struct{})
	storage := &cleanupFaultStorage{attachmentMemoryStorage: memory, beforeDelete: func(ctx context.Context, _ string) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	service := &AttachmentService{repo: repo, storage: storage}
	done := make(chan error, 1)
	go func() { _, err := service.Cleanup(context.Background(), 1); done <- err }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("first cleanup did not start")
	}
	second := make(chan error, 1)
	go func() { _, err := service.Cleanup(context.Background(), 1); second <- err }()
	select {
	case err := <-second:
		if !errors.Is(err, ErrConflict) {
			close(release)
			t.Fatalf("overlapping sweep accepted: %v", err)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("overlapping sweep waited behind a storage request")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(storage.attempts) != 1 {
		t.Fatal("concurrent sweep repeated an object attempt")
	}
}
