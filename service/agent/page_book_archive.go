package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"service/model"
	"strconv"
	"time"
)

// A page edition is produced after the paid agent run has released its
// lease. Keep its private objects immutable and its receipts separate from
// the run's single original publication.
type bookEditions interface {
	Latest(context.Context, model.AgentQueryRun) (*model.AgentPageBookEdition, error)
	ByKey(context.Context, model.AgentQueryRun, string) (*model.AgentPageBookEdition, error)
	Ensure(context.Context, model.AgentQueryRun, string, string, model.AgentStoredObject, []byte) (*model.AgentPageBookEdition, error)
}
type BookObjects interface {
	proposalObjectWriter
	Get(context.Context, string, int64) ([]byte, error)
}
type bookArchive struct {
	versions bookEditions
	objects  BookObjects
	poppler  string
}

func (s *PageBookService) SetArchive(editions *model.AgentPageBookModel, objects BookObjects, poppler string) {
	s.archive = &bookArchive{editions, objects, poppler}
	if parts, ok := objects.(bookParts); ok {
		s.workspace, s.parts = editions, parts
	}
	go s.sweep()
}
func archivedBook(r model.AgentQueryRun, edition *model.AgentPageBookEdition) (PageBook, error) {
	var v PageBook
	if edition == nil || json.Unmarshal(edition.Manifest, &v) != nil || v.TaskNo != r.TaskNo || v.Status != "completed" || v.Total != v.Done || v.Total < 1 || len(v.Pages) != v.Total || edition.PDF.ObjectKey != proposalObjectPrefix(r.UserID, r.ConversationID, r.ID)+edition.PDF.SHA256+".pdf" {
		return PageBook{}, ErrProposalPDFInvalid
	}
	v.Archived = true
	return v, nil
}
func (a *bookArchive) latest(ctx context.Context, r model.AgentQueryRun) (PageBook, error) {
	rec, e := a.versions.Latest(ctx, r)
	if e != nil {
		return PageBook{}, e
	}
	return archivedBook(r, rec)
}
func (a *bookArchive) fetch(ctx context.Context, rec *model.AgentPageBookEdition) ([]byte, error) {
	pdf, e := a.objects.Get(ctx, rec.PDF.ObjectKey, rec.PDF.Size)
	if e != nil || int64(len(pdf)) != rec.PDF.Size || !bytes.HasPrefix(pdf, []byte("%PDF-")) || bookHash(pdf) != rec.PDF.SHA256 {
		return nil, ErrProposalPDFOutput
	}
	return pdf, nil
}
func (a *bookArchive) file(ctx context.Context, r model.AgentQueryRun, page, version int) ([]byte, error) {
	var rec *model.AgentPageBookEdition
	var e error
	if editions, ok := a.versions.(*model.AgentPageBookModel); ok && page == 0 {
		rec, e = editions.ByRevision(ctx, r, version)
	} else {
		rec, e = a.versions.Latest(ctx, r)
	}
	if e != nil {
		return nil, e
	}
	v, e := archivedBook(r, rec)
	if e != nil || page < 0 || page > v.Total || version <= 0 || page == 0 && version != v.Revision || page > 0 && version != v.Pages[page-1].Version {
		return nil, model.ErrAgentRunConflict
	}
	pdf, e := a.fetch(ctx, rec)
	if e != nil || page == 0 {
		return pdf, e
	}
	n := strconv.Itoa(page)
	child, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	cmd := proposalPoppler(child, a.poppler, "-f", n, "-l", n, "-singlefile", "-scale-to-x", "1100", "-scale-to-y", "-1", "-png", "-")
	cmd.Stdin = bytes.NewReader(pdf)
	png, e := cmd.Output()
	if e != nil || !bytes.HasPrefix(png, []byte(bookPNG)) {
		return nil, ErrProposalPDFOutput
	}
	return png, nil
}
func (a *bookArchive) publish(ctx context.Context, r model.AgentQueryRun, dir string, v PageBook, binding string) (string, error) {
	raw, e := json.Marshal(v)
	if e != nil {
		return "", e
	}
	// An acknowledgement can be lost after the insert. PDF timestamps may
	// change between attempts, so identify the user's exact edition first.
	key := bookHash(append([]byte(binding), raw...))
	rec, e := a.versions.ByKey(ctx, r, key)
	path := filepath.Join(dir, "booklet.pdf")
	if errors.Is(e, model.ErrAgentDocumentNotFound) {
		pdf, err := bookBytes(path, "%PDF-")
		if err != nil {
			return "", err
		}
		sum := bookHash(pdf)
		object := model.AgentStoredObject{ObjectKey: proposalObjectPrefix(r.UserID, r.ConversationID, r.ID) + sum + ".pdf", MIMEType: "application/pdf", SHA256: sum, Size: int64(len(pdf))}
		if err = a.objects.Put(ctx, object.ObjectKey, object.MIMEType, pdf); err != nil {
			return "", err
		}
		title := v.Title
		if v.ReviewNote != "" {
			title = markedDocumentTitle(title, reviewCopySuffix)
		}
		rec, e = a.versions.Ensure(ctx, r, key, title, object, raw)
		if e != nil {
			rec, e = a.versions.ByKey(ctx, r, key)
		}
	}
	if e != nil {
		return "", e
	}
	if _, e = archivedBook(r, rec); e != nil || rec.Key != key {
		return "", ErrProposalPDFOutput
	}
	stored, e := a.fetch(ctx, rec)
	if e != nil {
		return "", e
	}
	if digest, err := bookFileHash(path, "%PDF-"); err != nil || digest != rec.PDF.SHA256 {
		temp := filepath.Join(dir, ".restore.pdf")
		if e = os.WriteFile(temp, stored, 0600); e != nil {
			return "", e
		}
		if e = os.Rename(temp, path); e != nil {
			return "", e
		}
	}
	return rec.PDF.SHA256, nil
}
