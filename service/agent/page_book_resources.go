package agent

import (
	"context"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"service/model"
)

// Keep a reserve for the ordinary proposal renderer and database. A space
// failure leaves the last page receipt intact and never starts paid work.
func bookSpaceAvailable(dir string) bool {
	var x syscall.Statfs_t
	if syscall.Statfs(dir, &x) != nil {
		return false
	}
	return uint64(x.Bavail)*uint64(x.Bsize) >= 1<<30
}

// Only a class is logged. Renderer diagnostics can contain paths, titles
// or client text, so neither stderr nor its arbitrary fragments are emitted.
func bookFailureClass(s string) string {
	message := strings.ToLower(s)
	for _, entry := range [][2]string{{"no space", "disk"}, {"font", "font"}, {"exceeds fixed page", "layout"}, {"layout", "layout"}, {"pdftoppm", "pixels"}, {"pixel", "pixels"}, {"source", "source"}, {"asset", "image"}, {"missing checked page", "checkpoint"}, {"publication limit", "size"}} {
		if strings.Contains(message, entry[0]) {
			return entry[1]
		}
	}
	return "renderer"
}

func (s *PageBookService) sweep() {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		dirs, e := os.ReadDir(s.root)
		if e == nil {
			for _, entry := range dirs {
				if s.ctx.Err() != nil {
					return
				}
				if !entry.IsDir() || len(entry.Name()) != 64 {
					continue
				}
				if _, e := hex.DecodeString(entry.Name()); e != nil {
					continue
				}
				dir := filepath.Join(s.root, entry.Name())
				if s.workspace != nil {
					s.adoptLegacy(dir)
				}
				s.expire(dir, time.Now().Add(-30*24*time.Hour))
			}
		}
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Only compact a completed cache once the corresponding remote version
// can be read back with its expected hash. No draft, in-flight or unsaved
// files can be collected. Keep the tiny manifest as an archived view.
func (s *PageBookService) expire(dir string, cutoff time.Time) {
	st, e := os.Stat(filepath.Join(dir, "state.json"))
	if e != nil || !st.ModTime().Before(cutoff) {
		return
	}
	ctx, stop := context.WithTimeout(s.ctx, time.Minute)
	defer stop()
	lease, e := bookLock(ctx, filepath.Join(dir, "worker.lock"), false)
	if e != nil {
		return
	}
	defer lease.Close()
	b, e := bookLoad(dir)
	if e != nil || s.workspace != nil && !b.Shared || b.Owner <= 0 || b.View.Status != "completed" || b.View.Archived || b.PDF == "" || s.archive == nil {
		return
	}
	r, e := s.owner(ctx, b.Owner, b.View.TaskNo)
	if e != nil || s.directory(r) != dir {
		return
	}
	rec, e := s.archive.versions.Latest(ctx, r)
	if e != nil || rec == nil || rec.PDF.SHA256 != b.PDF {
		return
	}
	if _, e = archivedBook(r, rec); e != nil {
		return
	}
	if _, e = s.archive.fetch(ctx, rec); e != nil {
		return
	}
	lock, e := bookLock(ctx, filepath.Join(dir, "journal.lock"), false)
	if e != nil {
		return
	}
	defer lock.Close()
	cur, e := s.load(ctx, r, dir)
	if e != nil || cur.View.Status != "completed" || cur.View.Revision != b.View.Revision || cur.PDF != b.PDF {
		return
	}
	cur.View.Archived = true
	cur.Snapshot = proposalSnapshot{}
	cur.Assets, cur.Receipts, cur.Source = nil, nil, nil
	if e = s.save(ctx, r, dir, &cur); e != nil {
		return
	}
	// This folder is service-private. Only remove names the renderer creates.
	entries, e := os.ReadDir(dir)
	if e != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "assets" || name == "input.json" || name == "booklet.pdf" || name == "booklet.json" || strings.HasPrefix(name, "page-") || strings.HasPrefix(name, "tmp") {
			if e = os.RemoveAll(filepath.Join(dir, name)); e != nil && !errors.Is(e, os.ErrNotExist) {
				log.Print("[甲第助手] 已归档方案册的排版缓存清理失败")
			}
		}
	}
}

// Migrate on the old node before enabling another host. Recover large drafts
// in the background without depending on a 15-second HTTP request. Never
// start a renderer, overwrite another generation or remove the old directory.
func (s *PageBookService) adoptLegacy(dir string) {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Minute)
	defer cancel()
	// Do not defer the first short-lived lock conflict or read failure
	// until tomorrow. Release both locks before waiting and start over.
	for i := 0; ctx.Err() == nil; i++ {
		if !s.retryLegacyScan(ctx, dir) {
			return
		}
		if i == 4 {
			log.Print("[甲第助手] 旧版逐页进度首扫仍受阻，保留本机目录")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After((10 * time.Millisecond) << i):
		}
	}
}

func transientBookRead(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) ||
		errors.Is(err, driver.ErrBadConn) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ETIMEDOUT)
}

// Only pre-import reads can ask for another scan. A write can have an
// unknown outcome, so never replay importLocal, even on a connection error.
func (s *PageBookService) retryLegacyScan(ctx context.Context, dir string) bool {
	lease, e := bookLock(ctx, filepath.Join(dir, "worker.lock"), false)
	if e != nil {
		return transientBookRead(e)
	}
	defer lease.Close()
	journal, e := bookLock(ctx, filepath.Join(dir, "journal.lock"), false)
	if e != nil {
		return transientBookRead(e)
	}
	defer journal.Close()
	b, e := bookLoad(dir)
	if e != nil || b.Shared || b.View.Archived || b.Owner <= 0 || !bookDigest(b.Binding) {
		return transientBookRead(e)
	}
	r, e := s.owner(ctx, b.Owner, b.View.TaskNo)
	if e != nil || r.UserID != b.Owner || r.TaskNo != b.View.TaskNo || s.directory(r) != dir {
		return transientBookRead(e)
	}
	_, _, e = s.workspace.Workspace(ctx, r)
	if !errors.Is(e, model.ErrAgentDocumentNotFound) {
		return transientBookRead(e)
	}
	if e = s.verifyLegacy(ctx, r, dir, b); e != nil {
		if transientBookRead(e) {
			return true
		}
		if ctx.Err() == nil {
			log.Print("[甲第助手] 旧版逐页来源核对未通过，保留本机目录")
		}
		return false
	}
	if e = s.importLocal(ctx, r, dir, &b); e != nil && ctx.Err() == nil {
		log.Print("[甲第助手] 旧版逐页进度同步未完成，保留本机目录")
	}
	return false
}
