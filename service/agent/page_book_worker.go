package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"service/model"
)

var errBookOverflow = errors.New("page content overflow")

const bookPNG = "\x89PNG\r\n\x1a\n"

type bookReceipt struct {
	Page     int      `json:"page"`
	Total    int      `json:"total"`
	Checks   []string `json:"checks"`
	Attempts int      `json:"attempts"`
}

func pageBookRenderer(cfg ProposalPDFConfig, script string) func(context.Context, string, int, int) (bookReceipt, error) {
	return func(ctx context.Context, dir string, n, total int) (bookReceipt, error) {
		mode := "page"
		if n == 0 {
			mode = "finish"
		}
		args := []string{script, mode, "--input", filepath.Join(dir, "input.json"), "--asset-root", filepath.Join(dir, "assets"), "--output-dir", dir, "--pdftoppm", cfg.PDFToPPM}
		if cfg.FontDir != "" {
			args = append(args, "--font-dir", cfg.FontDir)
		}
		if n > 0 {
			args = append(args, "--page", strconv.Itoa(n))
		}
		cmd := newProposalCommand(ctx, cfg.PythonPath, args...)
		cmd.Dir = dir
		data, e := cmd.Output()
		if e != nil {
			class := "renderer"
			if exit, ok := e.(*exec.ExitError); ok {
				class = bookFailureClass(string(exit.Stderr))
				if exit.ExitCode() == 124 {
					class = "timeout"
				}
			}
			if ctx.Err() != nil {
				class = "timeout"
			}
			log.Printf("[甲第助手] 逐页排版检查未通过 page=%d class=%s", n, class)
			if class == "timeout" {
				return bookReceipt{}, ErrProposalPDFTimeout
			}
			if class == "layout" {
				return bookReceipt{}, errBookOverflow
			}
		}
		var receipt bookReceipt
		if e != nil || len(data) > 16<<10 || json.Unmarshal(data, &receipt) != nil || receipt.Page != n || receipt.Total != total || len(receipt.Checks) == 0 || receipt.Attempts < 1 || receipt.Attempts > 3 {
			return receipt, ErrProposalPDFProcess
		}
		return receipt, nil
	}
}

func bookFileHash(path, signature string) (string, error) {
	data, e := bookBytes(path, signature)
	if e != nil {
		return "", e
	}
	return bookHash(data), nil
}
func bookPageProof(dir string, n int) (bookProof, error) {
	base := filepath.Join(dir, fmt.Sprintf("page-%d", n))
	pdf, e := bookFileHash(base+".pdf", "%PDF-")
	if e != nil {
		return bookProof{}, e
	}
	png, e := bookFileHash(base+".png", bookPNG)
	return bookProof{pdf, png}, e
}
func (s *PageBookService) runWorker(r model.AgentQueryRun, dir string) error {
	if s.workspace == nil {
		return s.drive(r, dir)
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	owner, release, e := s.workspace.ClaimWorker(ctx, r)
	cancel()
	if errors.Is(e, model.ErrAgentRunConflict) {
		return nil
	}
	if e != nil {
		return e
	}
	defer release()
	worker, archive := *s, *s.archive
	archive.versions = owner
	worker.workspace, worker.archive = owner, &archive
	return worker.drive(r, dir)
}

func (s *PageBookService) journal(ctx context.Context, r model.AgentQueryRun, dir string, fn func(*bookState) error) error {
	lock, e := bookLock(ctx, filepath.Join(dir, "journal.lock"), true)
	if e != nil {
		return e
	}
	defer lock.Close()
	// A pause or lock from a different host can race a page receipt. Merge
	// it into the current journal, never repeat rendering or an upload here.
	for attempt := 0; attempt < 4; attempt++ {
		b, err := s.load(ctx, r, dir)
		if err != nil {
			return err
		}
		if err = fn(&b); err != nil {
			return err
		}
		err = s.save(ctx, r, dir, &b)
		if !errors.Is(err, model.ErrAgentRunConflict) {
			return err
		}
	}
	return model.ErrAgentRunConflict
}

func (s *PageBookService) stage(ctx context.Context, r model.AgentQueryRun, dir string, b bookState) error {
	if s.source != nil && b.Binding != "" {
		now, _, e := s.editionSource(ctx, r, b.Binding)

		if e != nil {
			return e
		}
		if bookBinding(now) != b.Binding {
			return model.ErrAgentRunConflict
		}
	}
	if b.Source != nil {
		assets, e := s.prepare(ctx, r, b.Source, filepath.Join(dir, "assets"))
		if e != nil {
			return e
		}
		sums := map[string]string{}
		for key, a := range assets {
			sum, e := bookFileHash(a["path"], "")
			if e != nil {
				return e
			}
			if s.parts != nil {
				if filepath.Dir(a["path"]) != filepath.Join(dir, "assets") || !proposalAssetKey.MatchString(key) {
					return ErrProposalPDFInvalid
				}
				if e = s.persistPart(ctx, r, a["path"], sum, ""); e != nil {
					return e
				}
				canonical := filepath.Join(dir, "assets", sum)
				if e = os.Rename(a["path"], canonical); e != nil {
					return e
				}
				a["path"] = canonical
			}
			sums[key] = sum
		}
		return s.journal(ctx, r, dir, func(state *bookState) error {
			state.Snapshot.Assets, state.Assets, state.Source = assets, sums, nil
			return nil
		})
	}
	if s.parts != nil {
		if e := os.MkdirAll(filepath.Join(dir, "assets"), 0700); e != nil {
			return e
		}
	}
	for key, sum := range b.Assets {
		if s.parts != nil {
			if e := s.restorePart(ctx, r, b.Snapshot.Assets[key]["path"], sum, ""); e != nil {
				return e
			}
		}
		actual, e := bookFileHash(b.Snapshot.Assets[key]["path"], "")
		if e != nil || sum != actual {
			return ErrProposalPDFInvalid
		}
	}
	return nil
}

func (s *PageBookService) drive(r model.AgentQueryRun, dir string) error {
	ctx := s.ctx
	b, e := s.load(ctx, r, dir)
	if e != nil {
		return e
	}
	if b.View.Status != "running" && b.View.Status != "merging" {
		return nil
	}
	if !bookSpaceAvailable(dir) {
		return s.journal(ctx, r, dir, func(b *bookState) error {
			b.View.Status, b.View.Error = "failed", "排版空间暂时不足，已保留生成进度，请稍后重试"
			return nil
		})
	}
	// No provider/credit operations here. Work survives the originating HTTP
	// request and always resumes from an atomic, per-page checkpoint.
	stageCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	e = s.stage(stageCtx, r, dir, b)
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e != nil {
		msg := "图纸或图片校验未通过，请核对原始资料后重试"
		if errors.Is(e, errPlanGeometryReview) {
			msg = e.Error()
		} else if errors.Is(e, model.ErrAgentRunConflict) {
			msg = "原图、文字或审核版本已更新，请从最新任务重新打开方案册"
		}
		return s.journal(ctx, r, dir, func(b *bookState) error { b.View.Status, b.View.Error = "failed", msg; return nil })
	}
	for ctx.Err() == nil {
		b, e = s.load(ctx, r, dir)
		if e != nil {
			return e
		}
		switch b.View.Status {
		case "merging":
			return s.merge(r, dir, b)
		case "running":
		default:
			return nil
		}
		n := 0
		for i, p := range b.View.Pages {
			if p.Status != "passed" {
				n = i + 1
				break
			}
		}
		if b.Single > 0 {
			n = b.Single
		}
		if n == 0 {
			return s.journal(ctx, r, dir, func(cur *bookState) error {
				if cur.View.Done == cur.View.Total && cur.View.Status == "running" {
					cur.View.Status, cur.View.Current = "ready", 0
				}
				return nil
			})
		}
		var snap proposalSnapshot
		if e = s.journal(ctx, r, dir, func(cur *bookState) error {
			snap = proposalSnapshot{} // a concurrent pause can cause a journal retry
			if cur.View.Status != "running" || cur.Single != b.Single {
				return nil
			}
			p := &cur.View.Pages[n-1]
			if p.Locked || p.Status == "passed" {
				return model.ErrAgentRunConflict
			}
			// Only an explicit reflow discards its cached receipt. When an
			// interrupted worker is reclaimed, a fully written page is reusable.
			if p.Version > 0 && p.Status == "pending" {
				if e := os.Remove(filepath.Join(dir, fmt.Sprintf("page-%d.json", n))); e != nil && !errors.Is(e, os.ErrNotExist) {
					return e
				}
			}
			cur.View.Current = n
			p.Status, p.Error = "running", ""
			p.Attempts++
			snap = cur.Snapshot
			return nil
		}); e != nil {
			return e
		}
		if snap.Title == "" {
			return nil
		}
		if e = bookWrite(dir, "input.json", snap); e != nil {
			return e
		}
		pageCtx, stop := context.WithTimeout(ctx, 2*time.Minute)
		receipt, err := s.render(pageCtx, dir, n, b.View.Total)
		stop()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		proof, check := bookPageProof(dir, n)
		var record json.RawMessage
		if s.parts != nil && err == nil && check == nil {
			saveCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			record, check = s.persistPage(saveCtx, r, dir, n, b.View.Total, proof, receipt.Checks)
			cancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if e = s.journal(ctx, r, dir, func(cur *bookState) error {
			p := &cur.View.Pages[n-1]
			if err != nil || check != nil {
				p.Status, p.Error = "failed", fmt.Sprintf("第 %d 页未通过排版或内容检查，请核对图文后重试", n)
				if errors.Is(err, errBookOverflow) {
					p.Error = fmt.Sprintf("第 %d 页文字超出一页，已保留原文，请缩短后重排", n)
				}
				cur.View.Status, cur.View.Error = "failed", p.Error
				return nil
			}
			if record != nil {
				if cur.Receipts == nil {
					cur.Receipts = make(map[int]json.RawMessage)
				}
				cur.Receipts[n] = record
			}
			cur.Proofs[n-1] = proof
			p.Status, p.Checks = "passed", receipt.Checks
			p.Version++
			p.Attempts += receipt.Attempts - 1
			cur.View.Done++
			if cur.Single > 0 {
				cur.Single = 0
				cur.View.Status, cur.View.Current = "paused", 0
				for _, page := range cur.View.Pages {
					if page.Status == "failed" {
						cur.View.Status, cur.View.Current, cur.View.Error = "failed", page.Number, page.Error
						break
					}
				}
			}
			if cur.View.Done == cur.View.Total {
				cur.View.Status, cur.View.Current = "ready", 0
			}
			return nil
		}); e != nil {
			return e
		}
	}
	return ctx.Err()
}

func (s *PageBookService) merge(r model.AgentQueryRun, dir string, b bookState) error {
	if s.parts != nil {
		ctx, cancel := context.WithTimeout(s.ctx, 5*time.Minute)
		e := s.restorePages(ctx, r, dir, b)
		cancel()
		if e != nil {
			if s.ctx.Err() != nil {
				return s.ctx.Err()
			}
			return s.journal(s.ctx, r, dir, func(cur *bookState) error {
				cur.View.Status, cur.View.Error = "failed", "单页文件回读校验未通过，已保留各页，可重试合并"
				return nil
			})
		}
	}
	for i, p := range b.View.Pages {
		proof, e := bookPageProof(dir, i+1)
		if e != nil || proof != b.Proofs[i] || p.Status != "passed" {
			return s.journal(s.ctx, r, dir, func(cur *bookState) error {
				broken := &cur.View.Pages[i]
				if broken.Status == "passed" {
					cur.View.Done--
				}
				broken.Status, broken.Locked = "failed", false
				broken.Error = fmt.Sprintf("第 %d 页校验记录与文件不符，请重新生成该页", i+1)
				cur.View.Status, cur.View.Error, cur.View.Current = "failed", broken.Error, i+1
				return nil
			})
		}
	}
	if e := bookWrite(dir, "input.json", b.Snapshot); e != nil {
		return e
	}
	ctx, stop := context.WithTimeout(s.ctx, 5*time.Minute)
	_, renderErr := s.render(ctx, dir, 0, b.View.Total)
	stop()
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	digest, err := bookFileHash(filepath.Join(dir, "booklet.pdf"), "%PDF-")
	if s.archive != nil && renderErr == nil && err == nil {
		saveCtx, done := context.WithTimeout(s.ctx, 90*time.Second)
		proposed := b.View
		proposed.Status = "completed"
		proposed.Revision++
		digest, err = s.archive.publish(saveCtx, r, dir, proposed, b.Binding)
		done()
		if err != nil {
			return s.journal(s.ctx, r, dir, func(cur *bookState) error {
				cur.View.Status, cur.View.Error = "failed", "整册已通过检查，私有版本尚未保存，请重试合并"
				return nil
			})
		}
	}
	return s.journal(s.ctx, r, dir, func(cur *bookState) error {
		if renderErr != nil || err != nil {
			cur.View.Status, cur.View.Error = "failed", "整册校验未通过，已保留各页，可重新合并"
			return nil
		}
		cur.PDF = digest
		cur.View.Revision++
		cur.View.Status = "completed"
		if s.archive != nil {
			cur.Published = cur.View.Revision
		}
		return nil
	})
}
