package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"service/model"
)

type PageBookService struct {
	archive   *bookArchive
	workspace *model.AgentPageBookModel
	parts     bookParts

	root    string
	ctx     context.Context
	slots   chan struct{}
	owner   func(context.Context, int64, string) (model.AgentQueryRun, error)
	source  func(context.Context, model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error)
	prepare func(context.Context, model.AgentQueryRun, *model.AgentTaskState, string) (map[string]map[string]string, error)
	render  func(context.Context, string, int, int) (bookReceipt, error)
}

// The root is server-selected. A folder cannot be shared across users,
// conversations or runs, even when the client replays an old task number.
func NewPageBookService(ctx context.Context, root string, repo *model.AgentQueryModel, tasks *model.AgentTaskModel, tool *BuildDocumentTool, cfg ProposalPDFConfig) (*PageBookService, error) {
	if ctx == nil || repo == nil || tasks == nil || tool == nil || !filepath.IsAbs(root) || !proposalCommandExecutable(cfg.PythonPath) || !proposalCommandExecutable(cfg.PDFToPPM) {
		return nil, ErrProposalPDFInvalid
	}
	script := filepath.Join(filepath.Dir(cfg.ScriptPath), "page_book.py")
	if info, e := os.Stat(script); e != nil || !info.Mode().IsRegular() {
		return nil, ErrProposalPDFInvalid
	}
	root = filepath.Join(root, "agent-page-books-v1")
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	info, e := os.Lstat(root)
	if e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, ErrProposalPDFIO
	}
	s := &PageBookService{root: root, ctx: ctx, slots: make(chan struct{}, 2), owner: repo.OwnedPageBookRun, prepare: tool.bookAssets, render: pageBookRenderer(cfg, script)}
	s.source = func(ctx context.Context, r model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
		state, e := tasks.Load(ctx, r.UserID, r.ConversationID)
		if e != nil {
			return proposalSnapshot{}, nil, e
		}
		return tool.bookSource(ctx, r, state)
	}
	return s, nil
}

func bookBinding(snapshot proposalSnapshot) string {
	raw, e := json.Marshal(snapshot)
	if e != nil {
		return ""
	}
	return bookHash(raw)
}
func bookHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func (s *PageBookService) resolve(ctx context.Context, uid int64, task string) (model.AgentQueryRun, string, error) {
	r, e := s.owner(ctx, uid, task)
	if e != nil {
		return r, "", e
	}
	if uid <= 0 || uid != r.UserID || r.TaskNo != task || r.ConversationID <= 0 || r.ID <= 0 {
		return r, "", model.ErrAgentRunNotFound
	}
	return r, s.directory(r), nil
}
func (s *PageBookService) directory(r model.AgentQueryRun) string {
	id := bookHash([]byte(fmt.Sprintf("%d/%d/%d/%s", r.UserID, r.ConversationID, r.ID, r.TaskNo)))
	return filepath.Join(s.root, id)
}

// The caller has already authenticated and loaded this run. Do not offer
// an unusable editor, or create any state just from viewing the task.
func (s *PageBookService) statusFor(ctx context.Context, r model.AgentQueryRun) string {
	if s == nil {
		return ""
	}
	if b, e := s.load(ctx, r, s.directory(r)); e == nil {
		return b.View.Status
	} else if !errors.Is(e, os.ErrNotExist) {
		return ""
	}
	if s.archive != nil {
		if !model.AgentRunTerminal(r.Status) {
			return ""
		}
		if v, e := s.archive.latest(ctx, r); e == nil {
			return v.Status
		} else if !errors.Is(e, model.ErrAgentDocumentNotFound) {
			return ""
		}
	}
	snap, _, e := s.editionSource(ctx, r, "")
	if e != nil {
		return ""
	}
	if _, e = bookOutline(r.TaskNo, snap); e != nil {
		return ""
	}
	return "outline"
}

// Advisory locks are released by the OS on process death. A worker lease
// covers rendering. Journal access uses a separate, short critical section.
func bookLock(ctx context.Context, path string, wait bool) (*os.File, error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	for {
		e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if e == nil {
			return f, nil
		}
		if !wait || !errors.Is(e, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, e
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func bookWrite(dir, name string, value any) error {
	data, e := json.Marshal(value)
	if e != nil {
		return e
	}
	return bookWriteBytes(dir, name, data)
}
func bookWriteBytes(dir, name string, data []byte) error {
	f, e := os.CreateTemp(dir, ".save-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
func bookLoad(dir string) (bookState, error) {
	var b bookState
	data, e := os.ReadFile(filepath.Join(dir, "state.json"))
	if e != nil {
		return b, e
	}
	return decodeBook(data)
}
func decodeBook(data []byte) (bookState, error) {
	var b bookState
	if json.Unmarshal(data, &b) != nil || b.View.Total < 1 || b.View.Total != len(b.View.Pages) || len(b.Proofs) != b.View.Total {
		return bookState{}, ErrProposalPDFInvalid
	}
	return b, nil
}
func (s *PageBookService) Read(ctx context.Context, uid int64, task string) (PageBook, error) {
	return s.access(ctx, uid, task, nil)
}
func (s *PageBookService) Change(ctx context.Context, uid int64, task string, cmd BookCommand) (PageBook, error) {
	return s.access(ctx, uid, task, &cmd)
}

func (s *PageBookService) access(ctx context.Context, uid int64, task string, cmd *BookCommand) (PageBook, error) {
	r, dir, e := s.resolve(ctx, uid, task)
	if e != nil {
		return PageBook{}, e
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return PageBook{}, e
	}
	lock, e := bookLock(ctx, filepath.Join(dir, "journal.lock"), true)
	if e != nil {
		return PageBook{}, e
	}
	defer lock.Close()
	b, e := s.load(ctx, r, dir)
	if errors.Is(e, os.ErrNotExist) {
		if cmd != nil {
			return PageBook{}, model.ErrAgentRunConflict
		}
		if s.archive != nil {
			if !model.AgentRunTerminal(r.Status) {
				return PageBook{}, model.ErrAgentRunConflict
			}
			archived, err := s.archive.latest(ctx, r)
			if err == nil {
				return archived, nil
			}
			if !errors.Is(err, model.ErrAgentDocumentNotFound) {
				return PageBook{}, err
			}
		}
		b.Snapshot, b.Source, e = s.editionSource(ctx, r, "")
		if e != nil {
			return PageBook{}, e
		}
		b.View, e = bookOutline(task, b.Snapshot)
		if e != nil {
			return PageBook{}, e
		}
		b.Owner = uid
		b.Binding = bookBinding(b.Snapshot)
		b.Proofs = make([]bookProof, b.View.Total)
		e = s.save(ctx, r, dir, &b)
	} else if e == nil && s.workspace != nil && b.generation == 0 && !b.View.Archived {
		if e = s.verifyLegacy(ctx, r, dir, b); e != nil {
			return PageBook{}, e
		}
		e = s.importLocal(ctx, r, dir, &b)
	}
	if errors.Is(e, model.ErrAgentRunConflict) && cmd == nil {
		b, e = s.load(ctx, r, dir)
	}
	if e != nil {
		return PageBook{}, e
	}
	if cmd != nil {
		if e = b.change(*cmd); e != nil {
			return PageBook{}, e
		}
		if e = s.save(ctx, r, dir, &b); e != nil {
			return PageBook{}, e
		}
	}
	if b.View.Status == "running" || b.View.Status == "merging" {
		// Re-opening a task after a server restart also reclaims unfinished work.
		if lease, err := bookLock(ctx, filepath.Join(dir, "worker.lock"), false); err == nil {
			go func() {
				defer lease.Close()
				select {
				case s.slots <- struct{}{}:
					defer func() { <-s.slots }()
				case <-s.ctx.Done():
					return
				}
				if err := s.runWorker(r, dir); err != nil && s.ctx.Err() == nil {
					log.Print("[甲第助手] 逐页方案册检查点写入失败，保留上一版本")
				}
			}()
		} else if !errors.Is(err, syscall.EWOULDBLOCK) {
			return PageBook{}, err
		}
	}
	if b.View.Status == "failed" && b.Published > 0 && b.Published < b.View.Revision {
		b.View.PreviousRevision = b.Published
	}
	return b.View, nil
}

func bookBytes(path, signature string) ([]byte, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, (64<<20)+1))
	if e != nil || len(data) > 64<<20 || !bytes.HasPrefix(data, []byte(signature)) {
		return nil, ErrProposalPDFOutput
	}
	return data, nil
}

func (s *PageBookService) File(ctx context.Context, uid int64, task string, page, version int) ([]byte, error) {
	r, dir, e := s.resolve(ctx, uid, task)
	if e != nil {
		return nil, e
	}
	b, e := s.load(ctx, r, dir)
	if s.archive != nil && (errors.Is(e, os.ErrNotExist) || page == 0 && version > 0 && (e != nil || b.View.Status != "completed" || version != b.View.Revision)) {
		return s.archive.file(ctx, r, page, version)
	}
	if e == nil && s.workspace != nil && b.generation == 0 {
		// Local-only files cannot stand in for a verified shared checkpoint.
		if s.archive != nil {
			return s.archive.file(ctx, r, page, version)
		}
		return nil, model.ErrAgentRunConflict
	}
	if e != nil || page < 0 || page > b.View.Total || version <= 0 {
		return nil, model.ErrAgentRunConflict
	}
	name, want, sig := "booklet.pdf", b.PDF, "%PDF-"
	if page == 0 {
		if b.View.Status != "completed" || version != b.View.Revision {
			return nil, model.ErrAgentRunConflict
		}
	} else {
		p := b.View.Pages[page-1]
		if p.Status != "passed" || p.Version != version {
			return nil, model.ErrAgentRunConflict
		}
		name, want, sig = fmt.Sprintf("page-%d.png", page), b.Proofs[page-1].PNG, bookPNG
	}
	data, e := bookBytes(filepath.Join(dir, name), sig)
	if (e != nil || bookHash(data) != want) && s.parts != nil && page > 0 && !b.View.Archived {
		data, e = s.part(ctx, r, want, sig)
	}
	if (e != nil || bookHash(data) != want) && s.archive != nil && b.View.Status == "completed" {
		// A post-publication lock changes only the working revision.
		if page == 0 && b.Published > 0 {
			version = b.Published
		}
		return s.archive.file(ctx, r, page, version)
	}
	if e != nil || bookHash(data) != want {
		return nil, ErrProposalPDFOutput
	}
	return data, nil
}
