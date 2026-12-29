package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/model"
)

// Draft images and per-page PDFs must never become downloadable documents.
// Keys are derived here, never taken from the journal or the requesting user.
type bookParts interface {
	putBookPart(context.Context, model.AgentQueryRun, string, []byte) error
	getBookPart(context.Context, model.AgentQueryRun, string) ([]byte, error)
}

func bookDigest(sum string) bool {
	if len(sum) != 64 || strings.ToLower(sum) != sum {
		return false
	}
	_, err := hex.DecodeString(sum)
	return err == nil
}

func bookPartKey(r model.AgentQueryRun, sum string) string {
	if r.ID <= 0 || r.UserID <= 0 || r.ConversationID <= 0 || !bookDigest(sum) {
		return ""
	}
	return fmt.Sprintf("agent/page-books/%d/%d/%d/%s.bin", r.UserID, r.ConversationID, r.ID, sum)
}

func (s *COSProposalStorage) putBookPart(ctx context.Context, r model.AgentQueryRun, sum string, data []byte) error {
	key := bookPartKey(r, sum)
	if !s.Ready() || key == "" || len(data) == 0 || len(data) > 64<<20 || bookHash(data) != sum {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	_, err := s.base.client.Object.Put(ctx, key, bytes.NewReader(data), &cos.ObjectPutOptions{
		ACLHeaderOptions: &cos.ACLHeaderOptions{XCosACL: "private"},
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{
			ContentType: "application/octet-stream", ContentLength: int64(len(data)), CacheControl: "private, no-store",
		},
	})
	if err != nil {
		return ErrUnavailable
	}
	return nil
}

func (s *COSProposalStorage) getBookPart(ctx context.Context, r model.AgentQueryRun, sum string) ([]byte, error) {
	key := bookPartKey(r, sum)
	if !s.Ready() || key == "" {
		return nil, ErrUnavailable
	}
	return s.base.readPrivateObject(ctx, key, 64<<20)
}

func (s *PageBookService) part(ctx context.Context, r model.AgentQueryRun, sum, sig string) ([]byte, error) {
	if !bookDigest(sum) {
		return nil, ErrProposalPDFInvalid
	}
	data, e := s.parts.getBookPart(ctx, r, sum)
	if e != nil || len(data) == 0 || len(data) > 64<<20 || !bytes.HasPrefix(data, []byte(sig)) || bookHash(data) != sum {
		return nil, ErrProposalPDFOutput
	}
	return data, nil
}

// A checkpoint becomes visible only after every new object can be read back.
func (s *PageBookService) persistPart(ctx context.Context, r model.AgentQueryRun, path, sum, sig string) error {
	data, e := bookBytes(path, sig)
	if e != nil || len(data) == 0 || bookHash(data) != sum {
		return ErrProposalPDFOutput
	}
	if e = s.parts.putBookPart(ctx, r, sum, data); e != nil {
		return e
	}
	_, e = s.part(ctx, r, sum, sig)
	return e
}

func (s *PageBookService) restorePart(ctx context.Context, r model.AgentQueryRun, path, sum, sig string) error {
	if actual, e := bookFileHash(path, sig); e == nil && actual == sum {
		return nil
	}
	data, e := s.part(ctx, r, sum, sig)
	if e != nil {
		return e
	}
	return bookWriteBytes(filepath.Dir(path), filepath.Base(path), data)
}

// Each Python receipt binds the exact outline/layout version, the source text
// and the original image bytes used on that page to its PDF, PNG and links.
// Keep it private. Finish revalidates the full receipt and every rendered pixel.
func (s *PageBookService) persistPage(ctx context.Context, r model.AgentQueryRun, dir string, n, total int, proof bookProof, checks []string) (json.RawMessage, error) {
	base := filepath.Join(dir, fmt.Sprintf("page-%d", n))
	raw, e := bookBytes(base+".json", "{")
	var rec struct {
		bookReceipt
		PageHash    string `json:"page_hash"`
		OutlineHash string `json:"outline_hash"`
		PDF         string `json:"pdf_sha256"`
		PNG         string `json:"png_sha256"`
	}
	if e != nil || len(raw) > 256<<10 || json.Unmarshal(raw, &rec) != nil || rec.Page != n || rec.Total != total ||
		rec.Attempts < 1 || rec.Attempts > 3 || len(checks) == 0 || !slices.Equal(rec.Checks, checks) ||
		!bookDigest(rec.PageHash) || !bookDigest(rec.OutlineHash) || rec.PDF != proof.PDF || rec.PNG != proof.PNG {
		return nil, ErrProposalPDFInvalid
	}
	if e = s.persistPart(ctx, r, base+".pdf", proof.PDF, "%PDF-"); e != nil {
		return nil, e
	}
	if e = s.persistPart(ctx, r, base+".png", proof.PNG, bookPNG); e != nil {
		return nil, e
	}
	return raw, nil
}

func (s *PageBookService) restorePages(ctx context.Context, r model.AgentQueryRun, dir string, b bookState) error {
	for i, p := range b.View.Pages {
		n := i + 1
		if p.Status != "passed" || len(b.Receipts[n]) == 0 {
			return ErrProposalPDFInvalid
		}
		base := filepath.Join(dir, fmt.Sprintf("page-%d", n))
		if e := s.restorePart(ctx, r, base+".pdf", b.Proofs[i].PDF, "%PDF-"); e != nil {
			return e
		}
		if e := s.restorePart(ctx, r, base+".png", b.Proofs[i].PNG, bookPNG); e != nil {
			return e
		}
		if e := bookWrite(dir, fmt.Sprintf("page-%d.json", n), b.Receipts[n]); e != nil {
			return e
		}
	}
	return nil
}

func (s *PageBookService) load(ctx context.Context, r model.AgentQueryRun, dir string) (bookState, error) {
	if s.workspace == nil {
		return bookLoad(dir)
	}
	data, gen, e := s.workspace.Workspace(ctx, r)
	if errors.Is(e, model.ErrAgentDocumentNotFound) {
		// An existing local draft may predate shared journals. It is imported
		// under journal.lock on first access, never over a newer shared copy.
		b, err := bookLoad(dir)
		if err == nil && (b.Shared || b.Owner != r.UserID || b.View.TaskNo != r.TaskNo) {
			return bookState{}, ErrProposalPDFInvalid
		}
		return b, err
	}
	if e != nil {
		return bookState{}, e
	}
	b, e := decodeBook(data)
	if e != nil || b.Owner != r.UserID || b.View.TaskNo != r.TaskNo || !bookDigest(b.Binding) {
		return bookState{}, ErrProposalPDFInvalid
	}
	b.generation = gen
	if len(b.Assets) > 0 {
		b.Snapshot.Assets = make(map[string]map[string]string, len(b.Assets))
		for key, sum := range b.Assets {
			if !proposalAssetKey.MatchString(key) || !bookDigest(sum) {
				return bookState{}, ErrProposalPDFInvalid
			}
			b.Snapshot.Assets[key] = map[string]string{"path": filepath.Join(dir, "assets", sum)}
		}
	}
	return b, nil
}

func (s *PageBookService) save(ctx context.Context, r model.AgentQueryRun, dir string, b *bookState) error {
	if s.workspace != nil {
		state := *b
		state.Snapshot.Assets = nil // no absolute paths in a portable journal
		raw, e := json.Marshal(state)
		if e != nil {
			return e
		}
		if e = s.workspace.SaveWorkspace(ctx, r, b.generation, raw); e != nil {
			return e
		}
		b.generation++
		b.Shared = true
	}
	return bookWrite(dir, "state.json", b)
}

func (s *PageBookService) importLocal(ctx context.Context, r model.AgentQueryRun, dir string, b *bookState) error {
	if s.archive != nil && b.Published == 0 {
		rec, err := s.archive.latest(ctx, r)
		if err == nil {
			b.Published = rec.Revision
		} else if !errors.Is(err, model.ErrAgentDocumentNotFound) {
			return err
		}
	}
	for key, sum := range b.Assets {
		path := b.Snapshot.Assets[key]["path"]
		if filepath.Dir(path) != filepath.Join(dir, "assets") || !proposalAssetKey.MatchString(key) {
			return ErrProposalPDFInvalid
		}
		if err := s.persistPart(ctx, r, path, sum, ""); err != nil {
			return err
		}
	}
	b.Receipts = make(map[int]json.RawMessage)
	for i, p := range b.View.Pages {
		if p.Status != "passed" || b.View.Archived {
			continue
		}
		rec, err := s.persistPage(ctx, r, dir, i+1, b.View.Total, b.Proofs[i], p.Checks)
		if err != nil {
			return err
		}
		b.Receipts[i+1] = rec
	}
	return s.save(ctx, r, dir, b)
}
