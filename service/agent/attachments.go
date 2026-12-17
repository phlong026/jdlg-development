package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"service/model"
)

var (
	ErrNotFound    = model.ErrAgentAttachmentNotFound
	ErrConflict    = model.ErrAgentAttachmentConflict
	ErrQuota       = model.ErrAgentAttachmentQuota
	ErrUnavailable = errors.New("附件服务暂不可用，请稍后重试")
	ErrInvalidFile = errors.New("文件格式或内容不符合要求")
)

const AttachmentPendingQuotaBytes uint64 = 200 << 20

type AttachmentView struct {
	AttachmentID string `json:"attachment_id"`
	FileName     string `json:"file_name"`
	MIMEType     string `json:"mime_type"`
	FileSize     int64  `json:"file_size"`
	PreviewURL   string `json:"preview_url"`
	Status       string `json:"status"`
	FileKind     string `json:"file_kind"`
}

type AttachmentInput struct {
	AttachmentView
	Data []byte `json:"-"`
}

type AttachmentStorage interface {
	Ready() bool
	ObjectKey(string) (string, error)
	Put(context.Context, string, string, []byte) error
	Get(context.Context, string, int64) ([]byte, error)
	Delete(context.Context, string) error
	PreviewURL(context.Context, string) (string, error)
}

type attachmentRepository interface {
	Reserve(context.Context, int64, string, *model.AgentAttachmentRecord, uint64) error
	GetOwned(context.Context, int64, string) (*model.AgentAttachmentRecord, error)
	MarkReady(context.Context, int64, string) error
	Abandon(context.Context, int64, string) error
	BeginDelete(context.Context, int64, string, bool) (*model.AgentAttachmentRecord, error)
	FinishDelete(context.Context, int64, string) error
	CleanupCandidatesAfter(context.Context, int64, int) ([]*model.AgentAttachmentRecord, error)
}

type AttachmentService struct {
	repo    attachmentRepository
	storage AttachmentStorage
	// This cursor is scheduling state, not deletion state. It may safely reset
	// on restart; ownership, references and deletion remain authoritative in SQL.
	cleanupMu      sync.Mutex
	cleanupAfterID int64
}

func NewAttachmentService(repo *model.AgentAttachmentModel, storage AttachmentStorage) *AttachmentService {
	if repo == nil || repo.DB == nil {
		return &AttachmentService{storage: storage}
	}
	return &AttachmentService{repo: repo, storage: storage}
}

var attachmentNoPattern = regexp.MustCompile(`^att_[0-9a-f]{32}$`)
var attachmentKeyPattern = regexp.MustCompile(`^([A-Za-z0-9_-]+/)*agent/attachments/[1-9][0-9]*/att_[0-9a-f]{32}\.(pdf|jpg|jpeg|png|webp|txt|md)$`)

func ownedAttachmentKey(key string, userID int64, no string) bool {
	if len(key) > 512 || !attachmentKeyPattern.MatchString(key) {
		return false
	}
	suffix := "agent/attachments/" + strconv.FormatInt(userID, 10) + "/" + no + path.Ext(key)
	return key == suffix || strings.HasSuffix(key, "/"+suffix)
}

func attachmentError(err error) error {
	for _, known := range []error{ErrNotFound, ErrConflict, ErrQuota} {
		if errors.Is(err, known) {
			return known
		}
	}
	return ErrUnavailable
}

func (s *AttachmentService) ready() bool {
	return s != nil && s.repo != nil && s.storage != nil && s.storage.Ready()
}

func (s *AttachmentService) Upload(ctx context.Context, userID int64, conversationNo, fileName string, data []byte) (AttachmentView, error) {
	return s.upload(ctx, userID, conversationNo, fileName, data, 0, "")
}

func (s *AttachmentService) upload(ctx context.Context, userID int64, conversationNo, fileName string, data []byte, pdfSourceID int64, no string) (AttachmentView, error) {
	if !s.ready() {
		return AttachmentView{}, ErrUnavailable
	}
	if userID <= 0 {
		return AttachmentView{}, ErrNotFound
	}
	if len(conversationNo) > 40 {
		return AttachmentView{}, ErrNotFound
	}
	meta, err := validateAttachment(fileName, data)
	if err != nil {
		return AttachmentView{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if no == "" {
		no = "att_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	key, err := s.storage.ObjectKey("agent/attachments/" + strconv.FormatInt(userID, 10) + "/" + no + meta.extension)
	if err != nil || !ownedAttachmentKey(key, userID, no) {
		return AttachmentView{}, ErrUnavailable
	}
	digest := sha256.Sum256(data)
	a := &model.AgentAttachmentRecord{
		AgentAttachment: model.AgentAttachment{AttachmentNo: no, UserID: userID, FileName: meta.name, MIMEType: meta.mime, FileSize: uint64(len(data)), SHA256: fmt.Sprintf("%x", digest), FileKind: meta.kind},
		ObjectKey:       key,
		PendingPDFID:    pdfSourceID,
	}
	if err := s.repo.Reserve(ctx, userID, conversationNo, a, AttachmentPendingQuotaBytes); err != nil {
		return AttachmentView{}, attachmentError(err)
	}
	if err := s.storage.Put(ctx, a.ObjectKey, a.MIMEType, data); err != nil {
		s.abandon(ctx, a)
		return AttachmentView{}, ErrUnavailable
	}
	if err := s.repo.MarkReady(ctx, userID, no); err != nil {
		s.abandon(ctx, a)
		return AttachmentView{}, attachmentError(err)
	}
	a.ParseStatus = "ready"
	return s.view(ctx, a)
}

func (s *AttachmentService) abandon(ctx context.Context, a *model.AgentAttachmentRecord) {
	// Cancellation can leave uploading metadata for the expiry worker. Never
	// delete an object without first recording the intent in the database.
	if err := s.repo.Abandon(ctx, a.UserID, a.AttachmentNo); err == nil {
		if err := s.storage.Delete(ctx, a.ObjectKey); err == nil {
			_ = s.repo.FinishDelete(ctx, a.UserID, a.AttachmentNo)
		}
	}
}

func (s *AttachmentService) owned(ctx context.Context, userID int64, no string) (*model.AgentAttachmentRecord, error) {
	if userID <= 0 || !attachmentNoPattern.MatchString(no) {
		return nil, ErrNotFound
	}
	a, err := s.repo.GetOwned(ctx, userID, no)
	if err != nil {
		return nil, attachmentError(err)
	}
	if a.DeletedAt != nil || a.ParseStatus == "deleted" || a.ParseStatus == "deleting" {
		return nil, ErrNotFound
	}
	if a.ParseStatus != "ready" {
		return nil, ErrConflict
	}
	if !ownedAttachmentKey(a.ObjectKey, userID, no) {
		return nil, ErrUnavailable
	}
	return a, nil
}

func (s *AttachmentService) Get(ctx context.Context, userID int64, no string) (AttachmentView, error) {
	if !s.ready() {
		return AttachmentView{}, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	a, err := s.owned(ctx, userID, no)
	if err != nil {
		return AttachmentView{}, err
	}
	return s.view(ctx, a)
}

func (s *AttachmentService) view(ctx context.Context, a *model.AgentAttachmentRecord) (AttachmentView, error) {
	url, err := s.storage.PreviewURL(ctx, a.ObjectKey)
	if err != nil {
		return AttachmentView{}, ErrUnavailable
	}
	return AttachmentView{AttachmentID: a.AttachmentNo, FileName: a.FileName, MIMEType: a.MIMEType, FileSize: int64(a.FileSize), PreviewURL: url, Status: a.ParseStatus, FileKind: a.FileKind}, nil
}

func (s *AttachmentService) Read(ctx context.Context, userID int64, no string) (AttachmentInput, error) {
	if !s.ready() {
		return AttachmentInput{}, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	a, err := s.owned(ctx, userID, no)
	if err != nil {
		return AttachmentInput{}, err
	}
	return s.readOwnedData(ctx, a)
}

func (s *AttachmentService) readOwnedData(ctx context.Context, a *model.AgentAttachmentRecord) (AttachmentInput, error) {
	if a.FileSize == 0 || a.FileSize > 20<<20 {
		return AttachmentInput{}, ErrUnavailable
	}
	data, err := s.storage.Get(ctx, a.ObjectKey, int64(a.FileSize))
	if err != nil {
		return AttachmentInput{}, ErrUnavailable
	}
	digest := sha256.Sum256(data)
	if uint64(len(data)) != a.FileSize || fmt.Sprintf("%x", digest) != a.SHA256 {
		return AttachmentInput{}, ErrUnavailable
	}
	// Model input needs bytes, never a signed URL in its persisted context.
	return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: a.AttachmentNo, FileName: a.FileName, MIMEType: a.MIMEType, FileSize: int64(a.FileSize), Status: a.ParseStatus, FileKind: a.FileKind}, Data: data}, nil
}

func (s *AttachmentService) Delete(ctx context.Context, userID int64, no string) error {
	if !s.ready() {
		return ErrUnavailable
	}
	if userID <= 0 || !attachmentNoPattern.MatchString(no) {
		return ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	a, err := s.repo.BeginDelete(ctx, userID, no, false)
	if err != nil {
		return attachmentError(err)
	}
	return s.deleteObject(ctx, a)
}

func (s *AttachmentService) deleteObject(ctx context.Context, a *model.AgentAttachmentRecord) error {
	if a.ParseStatus == "deleted" {
		return nil
	}
	if !ownedAttachmentKey(a.ObjectKey, a.UserID, a.AttachmentNo) {
		return ErrUnavailable
	}
	if err := s.storage.Delete(ctx, a.ObjectKey); err != nil {
		return ErrUnavailable
	}
	if err := s.repo.FinishDelete(ctx, a.UserID, a.AttachmentNo); err != nil {
		return attachmentError(err)
	}
	return nil
}

func (s *AttachmentService) Cleanup(ctx context.Context, limit int) (int, error) {
	if !s.ready() {
		return 0, ErrUnavailable
	}
	if !s.cleanupMu.TryLock() {
		return 0, ErrConflict
	}
	defer s.cleanupMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	items, err := s.repo.CleanupCandidatesAfter(ctx, s.cleanupAfterID, limit)
	if err != nil {
		return 0, attachmentError(err)
	}
	if len(items) == 0 && s.cleanupAfterID > 0 {
		s.cleanupAfterID = 0
		items, err = s.repo.CleanupCandidatesAfter(ctx, 0, limit)
		if err != nil {
			return 0, attachmentError(err)
		}
	}
	cleaned := 0
	var cleanupErr error
	for _, candidate := range items {
		if ctx.Err() != nil {
			return cleaned, ErrUnavailable
		}
		if candidate == nil || candidate.ID <= s.cleanupAfterID {
			return cleaned, ErrUnavailable
		}
		// A failed object must not occupy the head of every future batch. Advance
		// for each attempt, including database/COS failures, and retry on wrap.
		s.cleanupAfterID = candidate.ID
		a, err := s.repo.BeginDelete(ctx, candidate.UserID, candidate.AttachmentNo, true)
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			cleanupErr = ErrUnavailable
			continue
		}
		if err := s.deleteObject(ctx, a); err != nil {
			cleanupErr = err
			continue
		}
		cleaned++
	}
	return cleaned, cleanupErr
}
