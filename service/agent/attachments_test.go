package agent

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"service/model"
)

type attachmentMemoryRepository struct {
	rows       map[string]*model.AgentAttachmentRecord
	reserveErr error
	readyErr   error
}

func (m *attachmentMemoryRepository) Reserve(ctx context.Context, userID int64, conversation string, a *model.AgentAttachmentRecord, quota uint64) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if m.reserveErr != nil {
		return m.reserveErr
	}
	copy := *a
	copy.ID, copy.OSSFileID, copy.UserID, copy.ParseStatus, copy.CreatedAt = int64(len(m.rows)+1), int64(len(m.rows)+1), userID, "uploading", time.Now()
	m.rows[a.AttachmentNo] = &copy
	a.ID, a.OSSFileID, a.ParseStatus = copy.ID, copy.OSSFileID, copy.ParseStatus
	return nil
}
func (m *attachmentMemoryRepository) GetOwned(ctx context.Context, userID int64, no string) (*model.AgentAttachmentRecord, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	a := m.rows[no]
	if a == nil || a.UserID != userID {
		return nil, ErrNotFound
	}
	copy := *a
	return &copy, nil
}
func (m *attachmentMemoryRepository) MarkReady(ctx context.Context, userID int64, no string) error {
	if m.readyErr != nil {
		return m.readyErr
	}
	a, err := m.GetOwned(ctx, userID, no)
	if err != nil {
		return err
	}
	if a.ParseStatus != "uploading" {
		return ErrConflict
	}
	m.rows[no].ParseStatus = "ready"
	return nil
}
func (m *attachmentMemoryRepository) Abandon(ctx context.Context, userID int64, no string) error {
	a, err := m.GetOwned(ctx, userID, no)
	if err != nil {
		return err
	}
	if a.ParseStatus != "uploading" || a.RunID != nil {
		return ErrConflict
	}
	now := time.Now()
	m.rows[no].DeletedAt = &now
	m.rows[no].ParseStatus = "deleting"
	return nil
}
func (m *attachmentMemoryRepository) BeginDelete(ctx context.Context, userID int64, no string, expired bool) (*model.AgentAttachmentRecord, error) {
	a, err := m.GetOwned(ctx, userID, no)
	if err != nil {
		return nil, err
	}
	if a.RunID != nil {
		return nil, ErrConflict
	}
	if a.ParseStatus == "deleted" || a.ParseStatus == "deleting" {
		return a, nil
	}
	if expired {
		if (a.ParseStatus == "uploading" && time.Since(a.CreatedAt) < time.Hour) || (a.ParseStatus == "ready" && time.Since(a.CreatedAt) < 24*time.Hour) {
			return nil, ErrConflict
		}
	} else if a.ParseStatus != "ready" {
		return nil, ErrConflict
	}
	now := time.Now()
	m.rows[no].DeletedAt = &now
	m.rows[no].ParseStatus = "deleting"
	return m.GetOwned(ctx, userID, no)
}
func (m *attachmentMemoryRepository) FinishDelete(ctx context.Context, userID int64, no string) error {
	a, err := m.GetOwned(ctx, userID, no)
	if err != nil {
		return err
	}
	if a.RunID != nil {
		return ErrConflict
	}
	m.rows[no].ParseStatus = "deleted"
	return nil
}
func (m *attachmentMemoryRepository) CleanupCandidatesAfter(ctx context.Context, afterID int64, limit int) ([]*model.AgentAttachmentRecord, error) {
	var out []*model.AgentAttachmentRecord
	for _, a := range m.rows {
		if a.RunID != nil || a.ID <= afterID {
			continue
		}
		if a.ParseStatus == "deleting" || (a.ParseStatus == "uploading" && time.Since(a.CreatedAt) > time.Hour) || (a.ParseStatus == "ready" && time.Since(a.CreatedAt) > 24*time.Hour) {
			copy := *a
			out = append(out, &copy)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

type attachmentMemoryStorage struct {
	objects                         map[string][]byte
	putErr                          error
	previewErr                      error
	deleteFailures                  int
	putCalls, deleteCalls, getCalls int
	beforePut                       func(string)
}

func (m *attachmentMemoryStorage) Ready() bool { return true }
func (m *attachmentMemoryStorage) ObjectKey(key string) (string, error) {
	return "ai_assets/" + key, nil
}
func (m *attachmentMemoryStorage) Put(ctx context.Context, key, mime string, data []byte) error {
	m.putCalls++
	if m.beforePut != nil {
		m.beforePut(key)
	}
	m.objects[key] = append([]byte{}, data...)
	return m.putErr
}
func (m *attachmentMemoryStorage) Get(ctx context.Context, key string, max int64) ([]byte, error) {
	m.getCalls++
	data, ok := m.objects[key]
	if !ok || int64(len(data)) > max {
		return nil, errors.New("storage unavailable")
	}
	return append([]byte{}, data...), nil
}
func (m *attachmentMemoryStorage) Delete(ctx context.Context, key string) error {
	m.deleteCalls++
	if m.deleteFailures > 0 {
		m.deleteFailures--
		return errors.New("storage unavailable")
	}
	delete(m.objects, key)
	return nil
}
func (m *attachmentMemoryStorage) PreviewURL(ctx context.Context, key string) (string, error) {
	if m.previewErr != nil {
		return "", m.previewErr
	}
	return "https://cos.example.test/" + key + "?short-signature=fixture", nil
}
func attachmentTestService() (*AttachmentService, *attachmentMemoryRepository, *attachmentMemoryStorage) {
	repo := &attachmentMemoryRepository{rows: map[string]*model.AgentAttachmentRecord{}}
	storage := &attachmentMemoryStorage{objects: map[string][]byte{}}
	return &AttachmentService{repo: repo, storage: storage}, repo, storage
}

func TestAgentAttachmentServiceUploadReadAndOwnerIsolation(t *testing.T) {
	s, repo, storage := attachmentTestService()
	storage.beforePut = func(key string) {
		if len(repo.rows) != 1 {
			t.Fatal("COS put occurred before metadata reservation")
		}
		for _, a := range repo.rows {
			if a.ParseStatus != "uploading" || a.ObjectKey != key || a.OSSFileID == 0 {
				t.Fatalf("invalid reserved metadata: %+v", a)
			}
		}
	}
	view, err := s.Upload(context.Background(), 7, "", "设计需求.pdf", attachmentTestPDF)
	if err != nil || !attachmentNoPattern.MatchString(view.AttachmentID) || view.Status != "ready" || view.FileKind != "pdf" || view.PreviewURL == "" {
		t.Fatalf("upload: %+v %v", view, err)
	}
	input, err := s.Read(context.Background(), 7, view.AttachmentID)
	if err != nil || !bytes.Equal(input.Data, attachmentTestPDF) || input.PreviewURL != "" {
		t.Fatalf("read: %+v %v", input, err)
	}
	for _, call := range []func() error{
		func() error { _, err := s.Get(context.Background(), 8, view.AttachmentID); return err },
		func() error { _, err := s.Read(context.Background(), 8, view.AttachmentID); return err },
		func() error { return s.Delete(context.Background(), 8, view.AttachmentID) },
	} {
		if err := call(); !errors.Is(err, ErrNotFound) {
			t.Fatalf("cross-account access: %v", err)
		}
	}
	if storage.deleteCalls != 0 || storage.getCalls != 1 {
		t.Fatal("unauthorized operation reached storage")
	}
	for key := range storage.objects {
		storage.objects[key] = []byte("tampered")
	}
	if _, err := s.Read(context.Background(), 7, view.AttachmentID); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("corrupt bytes accepted: %v", err)
	}
}

func TestAgentAttachmentServiceStorageFailureAndCleanupRetry(t *testing.T) {
	s, repo, storage := attachmentTestService()
	storage.putErr = errors.New("secret-provider-error")
	storage.deleteFailures = 1
	if _, err := s.Upload(context.Background(), 7, "", "需求.pdf", attachmentTestPDF); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "secret-provider-error") {
		t.Fatalf("unsafe upload error: %v", err)
	}
	if len(repo.rows) != 1 || len(storage.objects) != 1 {
		t.Fatal("failed upload must retain cleanup metadata")
	}
	for _, a := range repo.rows {
		if a.ParseStatus != "deleting" || a.DeletedAt == nil {
			t.Fatalf("failed upload lost deletion intent: %+v", a)
		}
	}
	cleaned, err := s.Cleanup(context.Background(), 20)
	if err != nil || cleaned != 1 || len(storage.objects) != 0 {
		t.Fatalf("cleanup retry: cleaned=%d err=%v objects=%d", cleaned, err, len(storage.objects))
	}
	for _, a := range repo.rows {
		if a.ParseStatus != "deleted" {
			t.Fatal("successful cleanup not recorded")
		}
	}
}

func TestAgentAttachmentServiceDeletionProtectsReferencedFiles(t *testing.T) {
	s, repo, storage := attachmentTestService()
	view, err := s.Upload(context.Background(), 7, "", "需求.pdf", attachmentTestPDF)
	if err != nil {
		t.Fatal(err)
	}
	run := int64(42)
	repo.rows[view.AttachmentID].RunID = &run
	if err := s.Delete(context.Background(), 7, view.AttachmentID); !errors.Is(err, ErrConflict) {
		t.Fatalf("referenced deletion: %v", err)
	}
	if storage.deleteCalls != 0 {
		t.Fatal("referenced object deleted")
	}
	repo.rows[view.AttachmentID].RunID = nil
	storage.deleteFailures = 1
	if err := s.Delete(context.Background(), 7, view.AttachmentID); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("delete failure: %v", err)
	}
	if _, err := s.Get(context.Background(), 7, view.AttachmentID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deletion intent still visible: %v", err)
	}
	if err := s.Delete(context.Background(), 7, view.AttachmentID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(context.Background(), 7, view.AttachmentID); err != nil {
		t.Fatalf("repeat delete: %v", err)
	}
	if storage.deleteCalls != 2 {
		t.Fatalf("unexpected repeated storage deletion: %d", storage.deleteCalls)
	}
}

func TestAgentAttachmentServiceFailClosedAndOrphanExpiry(t *testing.T) {
	s, repo, storage := attachmentTestService()
	repo.reserveErr = errors.New("SQL password=secret")
	if _, err := s.Upload(context.Background(), 7, "", "需求.pdf", attachmentTestPDF); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("DB error leaked: %v", err)
	}
	if storage.putCalls != 0 {
		t.Fatal("schema failure still wrote COS")
	}
	repo.reserveErr = nil
	if _, err := s.Upload(context.Background(), 7, "", "a.png", []byte("invalid")); !errors.Is(err, ErrInvalidFile) || len(repo.rows) != 0 {
		t.Fatalf("invalid file reserved: %v", err)
	}
	storage.previewErr = errors.New("signing error")
	if _, err := s.Upload(context.Background(), 7, "", "需求.pdf", attachmentTestPDF); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	for _, a := range repo.rows {
		a.CreatedAt = time.Now().Add(-25 * time.Hour)
	}
	if n, err := s.Cleanup(context.Background(), 20); err != nil || n != 1 || len(storage.objects) != 0 {
		t.Fatalf("orphan expiry: %d %v", n, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Upload(ctx, 7, "", "需求.pdf", attachmentTestPDF); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("canceled upload: %v", err)
	}
}
