package agent

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"service/model"
)

// Object bytes live outside both workers' private directories. Use the
// production MySQL tables, owner lookup and archive, with no cloud traffic.
type bookTestObjects struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (o *bookTestObjects) Put(_ context.Context, key, mime string, data []byte) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.data[key] = bytes.Clone(data)
	return nil
}
func (o *bookTestObjects) Get(_ context.Context, key string, limit int64) ([]byte, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if data, ok := o.data[key]; ok && int64(len(data)) <= limit {
		return bytes.Clone(data), nil
	}
	return nil, os.ErrNotExist
}
func (o *bookTestObjects) putBookPart(ctx context.Context, r model.AgentQueryRun, sum string, data []byte) error {
	return o.Put(ctx, bookPartKey(r, sum), "application/octet-stream", data)
}
func (o *bookTestObjects) getBookPart(ctx context.Context, r model.AgentQueryRun, sum string) ([]byte, error) {
	return o.Get(ctx, bookPartKey(r, sum), 64<<20)
}
func TestPageBookMySQLCrossNodeRecovery(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	db, _, _, _, receipt := runMySQLV2Fixture(t, nil)
	applyAgentMigrationFile(t, ctx, db, "agent_page_book_editions_v1_up.sql")
	applyAgentMigrationFile(t, ctx, db, "agent_page_book_workspaces_v1_up.sql")
	if _, err := db.Exec("UPDATE agent_runs SET status='completed',completed_at=CURRENT_TIMESTAMP(3) WHERE task_no=?", receipt.TaskNo); err != nil {
		t.Fatal(err)
	}
	objects := &bookTestObjects{data: make(map[string][]byte)}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	poppler, err := exec.LookPath("pdftoppm")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../designproposalpdf/page_book.py")
	if err != nil {
		t.Fatal(err)
	}
	renderer := pageBookRenderer(ProposalPDFConfig{PythonPath: python, PDFToPPM: poppler, FontDir: os.Getenv("JDLG_TEST_FONT_DIR")}, script)
	first, continuePage, merge := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var count [6]int
	var prepared int
	node := func() (*PageBookService, context.CancelFunc) {
		child, cancel := context.WithCancel(ctx)
		s := &PageBookService{root: t.TempDir(), ctx: child, slots: make(chan struct{}, 1), owner: model.NewAgentQueryModel(db).OwnedPageBookRun}
		s.source = func(context.Context, model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
			snap := bookExample()
			snap.Subtitle = "新宋式"
			snap.Date = "2026.12"
			snap.Sections[3].Content = "| 材料 | 使用位置 |\n| --- | --- |\n| 木饰面 | 接待区 |"
			return snap, &model.AgentTaskState{}, nil
		}
		s.prepare = func(_ context.Context, _ model.AgentQueryRun, _ *model.AgentTaskState, dir string) (map[string]map[string]string, error) {
			mu.Lock()
			prepared++
			mu.Unlock()
			if err := os.MkdirAll(dir, 0700); err != nil {
				return nil, err
			}
			assets := map[string]map[string]string{}
			for i, key := range []string{"plan", "room"} {
				im := image.NewRGBA(image.Rect(0, 0, 1200, 800))
				fill := color.RGBA{uint8(230 - i*80), uint8(226 - i*120), uint8(218 - i*135), 255}
				draw.Draw(im, im.Bounds(), image.NewUniform(fill), image.Point{}, draw.Src)
				draw.Draw(im, image.Rect(80, 80, 1120, 720), image.Black, image.Point{}, draw.Src)
				draw.Draw(im, image.Rect(95, 95, 1105, 705), image.NewUniform(fill), image.Point{}, draw.Src)
				var raw bytes.Buffer
				if err := png.Encode(&raw, im); err != nil {
					return nil, err
				}
				name := filepath.Join(dir, key+".png")
				if err := os.WriteFile(name, raw.Bytes(), 0600); err != nil {
					return nil, err
				}
				assets[key] = map[string]string{"path": name}
			}
			return assets, nil
		}
		s.render = func(ctx context.Context, dir string, n, total int) (bookReceipt, error) {
			mu.Lock()
			count[n]++
			attempt := count[n]
			mu.Unlock()
			if n == 1 && attempt == 1 {
				close(first)
				select {
				case <-continuePage:
				case <-ctx.Done():
					return bookReceipt{}, ctx.Err()
				}
			}
			if n == 0 && attempt == 1 {
				close(merge)
				<-ctx.Done()
				return bookReceipt{}, ctx.Err()
			}
			return renderer(ctx, dir, n, total)
		}
		s.SetArchive(model.NewAgentPageBookModel(db), objects, poppler)
		return s, cancel
	}
	a, stopA := node()
	defer stopA()
	b, stopB := node()
	defer stopB()
	read := func(s *PageBookService) PageBook {
		t.Helper()
		v, err := s.Read(ctx, 1, receipt.TaskNo)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := read(a)
	idx := 2
	cmd := BookCommand{Action: "edit", Page: 4, Section: &idx, Text: "接待区改为圆桌", Revision: v.Revision}
	edited, err := a.Change(ctx, 1, receipt.TaskNo, cmd)
	if err != nil {
		t.Fatal(err)
	}
	if got := read(b); got.Revision != edited.Revision || got.Pages[3].Sections[0].Content != cmd.Text {
		t.Fatalf("second node lost edit: revision=%d, want %d", got.Revision, edited.Revision)
	}

	if _, err := b.Change(ctx, 1, receipt.TaskNo, cmd); !errors.Is(err, model.ErrAgentRunConflict) {
		t.Fatal("stale command", err)
	}
	if _, err := b.Read(ctx, 2, receipt.TaskNo); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("foreign read", err)
	}
	run, dir, err := a.resolve(ctx, 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	change := func(s *PageBookService, action string) PageBook {
		t.Helper()
		v, err := s.Change(ctx, 1, receipt.TaskNo, BookCommand{Action: action, Revision: read(s).Revision})
		if err != nil {
			t.Fatal(action, err)
		}
		return v
	}
	wait := func(s *PageBookService, status string, done int) PageBook {
		t.Helper()
		for ctx.Err() == nil {
			v := read(s)
			if v.Status == status && v.Done == done {
				return v
			}
			if v.Status == "failed" && status != "failed" {
				t.Fatalf("failed at page %d: %s", v.Current, v.Error)
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatal("missing status", status)
		return PageBook{}
	}
	change(a, "start")
	select {
	case <-first:
	case <-ctx.Done():
		t.Fatal("first not started")
	}
	if b.statusFor(ctx, run) != "running" {
		t.Fatal("second node cannot see running worker")
	}
	change(b, "pause")
	close(continuePage)
	paused := wait(b, "paused", 1)
	preview, err := b.File(ctx, 1, receipt.TaskNo, 1, paused.Pages[0].Version)
	if err != nil || !bytes.HasPrefix(preview, []byte(bookPNG)) {
		t.Fatal("paused preview", err)
	}
	if _, err := b.File(ctx, 2, receipt.TaskNo, 1, 1); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("foreign preview", err)
	}
	change(b, "resume")
	wait(b, "ready", 5)
	change(a, "finish")
	select {
	case <-merge:
	case <-ctx.Done():
		t.Fatal("merge not started")
	}
	stopA()
	lock, err := bookLock(ctx, filepath.Join(dir, "worker.lock"), true)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	c, stopC := node()
	defer stopC()
	published := wait(c, "completed", 5)
	old, err := c.File(ctx, 1, receipt.TaskNo, 0, published.Revision)
	if err != nil || !bytes.HasPrefix(old, []byte("%PDF-")) {
		t.Fatal("first publication", err)
	}
	cmd.Revision = published.Revision
	cmd.Text = "新稿保留接待区长桌"
	if _, err := b.Change(ctx, 1, receipt.TaskNo, cmd); err != nil {
		t.Fatal(err)
	}
	latest := wait(b, "ready", 5)
	if latest.Pages[3].Version != 2 || latest.Pages[3].Sections[0].Content != cmd.Text {
		t.Fatal("lost revision")
	}
	if _, err := c.File(ctx, 1, receipt.TaskNo, 4, 1); !errors.Is(err, model.ErrAgentRunConflict) {
		t.Fatal("stale image", err)
	}
	raw, _, err := b.workspace.Workspace(ctx, run)
	if err != nil || bytes.Contains(raw, []byte(a.root)) || bytes.Contains(raw, []byte(b.root)) {
		t.Fatal("private paths not portable", err)
	}
	state, err := decodeBook(raw)
	if err != nil {
		t.Fatal(err)
	}
	key := bookPartKey(run, state.Proofs[3].PNG)
	objects.mu.Lock()
	correct := objects.data[key]
	objects.data[key] = []byte(bookPNG + "corrupt")
	objects.mu.Unlock()
	change(c, "finish")
	broken := wait(c, "failed", 5)
	if broken.PreviousRevision != published.Revision {
		t.Fatal("failed revision lost previous publication")
	}
	if !strings.Contains(broken.Error, "回读") {
		t.Fatal("corrupt object accepted", broken.Error)
	}
	prior := func() {
		t.Helper()
		pdf, err := c.File(ctx, 1, receipt.TaskNo, 0, published.Revision)
		if err != nil || !bytes.Equal(pdf, old) {
			t.Fatal("old revision not recoverable", err)
		}
	}
	prior()
	objects.mu.Lock()
	objects.data[key] = correct
	objects.mu.Unlock()
	change(c, "finish")
	final := wait(c, "completed", 5)
	newPDF, err := b.File(ctx, 1, receipt.TaskNo, 0, final.Revision)
	if err != nil || bytes.Equal(newPDF, old) {
		t.Fatal("new publication missing", err)
	}
	prior()
	currentDir := c.directory(run)
	lease, err := bookLock(ctx, filepath.Join(currentDir, "worker.lock"), true)
	if err != nil {
		t.Fatal(err)
	}
	lease.Close()
	// Garbage collection may discard only a cache with a verified archive.
	badKey := proposalObjectPrefix(run.UserID, run.ConversationID, run.ID) + bookHash(newPDF) + ".pdf"
	objects.mu.Lock()
	objects.data[badKey] = []byte("%PDF-broken")
	objects.mu.Unlock()
	c.expire(currentDir, time.Now().Add(time.Hour))
	if read(b).Archived {
		t.Fatal("compacted before verifying the published PDF")
	}
	if _, err := os.Stat(filepath.Join(currentDir, "page-4.png")); err != nil {
		t.Fatal("cache removed before archive verification", err)
	}
	objects.mu.Lock()
	objects.data[badKey] = newPDF
	objects.mu.Unlock()
	c.expire(currentDir, time.Now().Add(time.Hour))
	if !read(b).Archived {
		t.Fatal("another node reopened an archived working copy")
	}
	if _, err := os.Stat(filepath.Join(currentDir, "page-4.png")); !os.IsNotExist(err) {
		t.Fatal("cache not compacted", err)
	}
	if pdf, err := c.File(ctx, 1, receipt.TaskNo, 0, final.Revision); err != nil || !bytes.Equal(pdf, newPDF) {
		t.Fatal("archive not readable", err)
	}
	if png, err := c.File(ctx, 1, receipt.TaskNo, 4, 2); err != nil || !bytes.HasPrefix(png, []byte(bookPNG)) {
		t.Fatal("archived page not readable", err)
	}
	prior()
	mu.Lock()
	defer mu.Unlock()
	if prepared != 1 || count != [6]int{3, 1, 1, 1, 2, 1} {
		t.Fatalf("unexpected regeneration: prepare=%d page counts=%v", prepared, count)
	}
}

func TestPageBookMySQLAdoptsLegacyDraftBeforeFailover(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	db, _, _, _, receipt := runMySQLV2Fixture(t, nil)
	for _, file := range []string{"agent_page_book_editions_v1_up.sql", "agent_page_book_workspaces_v1_up.sql"} {
		applyAgentMigrationFile(t, ctx, db, file)
	}
	if _, err := db.Exec("UPDATE agent_runs SET status='completed',completed_at=CURRENT_TIMESTAMP(3) WHERE task_no=?", receipt.TaskNo); err != nil {
		t.Fatal(err)
	}
	s := &PageBookService{ctx: ctx, root: t.TempDir(), owner: model.NewAgentQueryModel(db).OwnedPageBookRun}
	s.source = func(context.Context, model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
		return bookExample(), &model.AgentTaskState{}, nil
	}
	v, err := s.Read(ctx, 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	idx := 2
	cmd := BookCommand{Revision: v.Revision, Page: 4, Section: &idx, Action: "edit", Text: "原节点已确认的改稿"}
	if _, err = s.Change(ctx, 1, receipt.TaskNo, cmd); err != nil {
		t.Fatal(err)
	}
	run, dir, err := s.resolve(ctx, 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	repo := model.NewAgentPageBookModel(db)
	objects := &bookTestObjects{data: make(map[string][]byte)}
	s.SetArchive(repo, objects, "")
	for i := 0; i < 100; i++ {
		if _, _, err = repo.Workspace(ctx, run); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal("initial scan did not adopt local state", err)
	}
	if _, err = os.Stat(filepath.Join(dir, "state.json")); err != nil {
		t.Fatal("legacy directory lost", err)
	}
	other := &PageBookService{ctx: ctx, root: t.TempDir(), owner: s.owner}
	other.SetArchive(repo, objects, "")
	got, err := other.Read(ctx, 1, receipt.TaskNo)
	if err != nil || got.Revision != v.Revision+1 || got.Pages[3].Sections[0].Content != cmd.Text {
		t.Fatal("legacy text or user revision lost", err)
	}
}
