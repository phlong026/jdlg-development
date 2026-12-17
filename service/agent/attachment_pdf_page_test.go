package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"strings"
	"testing"

	"service/model"
)

func twoPageDrawing() []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := []int{}
	for i, obj := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 2 /Kids [3 0 R 4 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 800] /Resources << >> /Contents 5 0 R >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 800] /CropBox [0 0 600 300] /Resources << >> /Contents 6 0 R >>",
		"<< /Length 17 >>\nstream\n0 0 600 800 re f\nendstream",
		"<< /Length 26 >>\nstream\n1 0 0 rg 0 0 600 300 re f\nendstream",
	} {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, n := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return b.Bytes()
}

func TestAgentPDFReferenceRejectsUnavailableSourceBeforeDecode(t *testing.T) {
	ctx := context.Background()
	s, repo, store := attachmentTestService()
	a, err := s.Upload(ctx, 7, "", "图纸.pdf", twoPageDrawing())
	if err != nil {
		t.Fatal(err)
	}
	no := a.AttachmentID
	for _, page := range []int{-1, 0, 501} {
		if _, err := s.PDFReference(ctx, 7, no, page, "page_try_01"); !errors.Is(err, ErrInvalidFile) {
			t.Fatalf("bad page %d: %v", page, err)
		}
	}
	if _, err := s.PDFReference(ctx, 8, no, 2, "page_try_01"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign: %v", err)
	}
	row := repo.rows[no]
	id := int64(7)
	row.ConversationID = &id
	if _, err := s.PDFReference(ctx, 7, no, 2, "page_try_01"); !errors.Is(err, ErrConflict) {
		t.Fatalf("bound: %v", err)
	}
	row.ConversationID = nil
	row.RunID = &id
	if _, err := s.PDFReference(ctx, 7, no, 2, "page_try_01"); !errors.Is(err, ErrConflict) {
		t.Fatalf("claimed: %v", err)
	}
	row.RunID = nil
	row.FileKind = "image"
	if _, err := s.PDFReference(ctx, 7, no, 2, "page_try_01"); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("not PDF: %v", err)
	}
	row.FileKind = "pdf"
	if store.getCalls != 0 {
		t.Fatal("unauthorized or invalid request read bytes")
	}
	row.SHA256 = strings.Repeat("0", 64)
	if _, err := s.PDFReference(ctx, 7, no, 2, "page_try_01"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("checksum: %v", err)
	}
	if store.putCalls != 1 || len(repo.rows) != 1 {
		t.Fatal("invalid operation created an image")
	}
}

// Run in the dedicated Ghostscript job, separate from the generic Go job.
func TestPDFReferenceRealGhostscriptToImageResolver(t *testing.T) {
	if _, err := os.Stat("/usr/bin/gs"); err != nil && os.Getenv("AGENT_PDF_REQUIRE_GS") != "1" {
		t.Skip("requires Ghostscript")
	}
	t.Run("same_filename_distinct_pages_after_preview_retry", checkDistinctPDFPageReferences)
	ctx := context.Background()
	s, repo, store := attachmentTestService()
	source, err := s.Upload(ctx, 7, "", "图纸.pdf", twoPageDrawing())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PDFReference(ctx, 7, source.AttachmentID, 3, "page_try_01"); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("missing page: %v", err)
	}
	ref, err := s.PDFReference(ctx, 7, source.AttachmentID, 2, "page_try_01")
	if err != nil || ref.FileKind != "image" || ref.MIMEType != "image/png" || ref.Status != "ready" || ref.AttachmentID == source.AttachmentID || !strings.Contains(ref.FileName, "2") || len(repo.rows) != 2 || store.putCalls != 2 {
		t.Fatalf("reference: %+v %v", ref, err)
	}
	retry, err := s.PDFReference(ctx, 7, source.AttachmentID, 2, "page_try_01")
	if err != nil || retry.AttachmentID != ref.AttachmentID || store.putCalls != 2 || len(repo.rows) != 2 {
		t.Fatalf("retry duplicated reference: %+v %v", retry, err)
	}
	for _, tc := range []struct {
		status string
		want   error
	}{{"uploading", ErrUnavailable}, {"deleted", ErrConflict}} {
		repo.rows[ref.AttachmentID].ParseStatus = tc.status
		if _, e := s.PDFReference(ctx, 7, source.AttachmentID, 2, "page_try_01"); !errors.Is(e, tc.want) || store.putCalls != 2 {
			t.Fatalf("duplicate %s reservation: %v", tc.status, e)
		}
	}
	repo.rows[ref.AttachmentID].ParseStatus = "ready"
	first, err := s.PDFReference(ctx, 7, source.AttachmentID, 1, "page_try_01")
	if err != nil || first.AttachmentID == ref.AttachmentID {
		t.Fatalf("page selection alias: %+v %v", first, err)
	}
	originalFirst, err := s.Read(ctx, 7, first.AttachmentID)
	if err != nil {
		t.Fatal(err)
	}
	firstImage, _, err := image.Decode(bytes.NewReader(originalFirst.Data))
	if err != nil || firstImage.Bounds().Dx()*4 != firstImage.Bounds().Dy()*3 {
		t.Fatalf("page 1 orientation: %v", err)
	}
	fr, fg, fb, _ := firstImage.At(firstImage.Bounds().Dx()/2, firstImage.Bounds().Dy()/2).RGBA()
	if fr > 0x1111 || fg > 0x1111 || fb > 0x1111 {
		t.Fatal("wrong first page")
	}
	if _, err := s.Read(ctx, 8, ref.AttachmentID); !errors.Is(err, ErrNotFound) {
		t.Fatal("cross-user reference")
	}
	plan := &model.AgentDrawReferencePlan{UserID: 7, ConversationID: 11, RunID: 12, AttachmentIDs: []string{ref.AttachmentID}}
	images, err := NewDrawReferenceResolver(imagePlanFake{plan: plan}, s, nil, nil, nil).Resolve(ctx, "fixture", 7)
	if err != nil || len(images) != 1 {
		t.Fatalf("resolver: %v", err)
	}
	img, _, err := image.Decode(bytes.NewReader(images[0].Data))
	if err != nil || img.Bounds().Dx() != 2*img.Bounds().Dy() {
		t.Fatalf("crop mismatch: %v", err)
	}
	r, g, b, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
	if r < 0xeeee || g > 0x1111 || b > 0x1111 {
		t.Fatalf("not the selected red second page: %x/%x/%x", r, g, b)
	}
	original, err := s.Read(ctx, 7, source.AttachmentID)
	if err != nil || !bytes.Equal(original.Data, twoPageDrawing()) {
		t.Fatalf("lost original: %v", err)
	}
	msg, err := BuildResponsesUserMessage("原 PDF", []AttachmentInput{original})
	if err != nil || !bytes.Contains(msg, []byte("input_file")) {
		t.Fatalf("lost native PDF: %v", err)
	}
}

func checkDistinctPDFPageReferences(t *testing.T) {
	ctx := context.Background()
	s, repo, storage := attachmentTestService()
	one, err := s.Upload(ctx, 7, "", "建筑图纸.pdf", twoPageDrawing())
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Replace(twoPageDrawing(), []byte("1 0 0 rg"), []byte("0 0 1 rg"), 1)
	two, err := s.Upload(ctx, 7, "", "建筑图纸.pdf", other)
	if err != nil {
		t.Fatal(err)
	}
	if one.AttachmentID == two.AttachmentID {
		t.Fatal("source collision")
	}
	var refs []string
	for i, src := range []string{one.AttachmentID, two.AttachmentID} {
		storage.previewErr = errors.New("preview unavailable")
		if _, e := s.PDFReference(ctx, 7, src, 2, "same_req_01"); !errors.Is(e, ErrUnavailable) {
			t.Fatalf("lost preview: %v", e)
		}
		storage.previewErr = nil
		ref, e := s.PDFReference(ctx, 7, src, 2, "same_req_01")
		if e != nil {
			t.Fatal(e)
		}
		refs = append(refs, ref.AttachmentID)
		data, e := s.Read(ctx, 7, ref.AttachmentID)
		if e != nil {
			t.Fatal(e)
		}
		img, _, e := image.Decode(bytes.NewReader(data.Data))
		if e != nil {
			t.Fatal(e)
		}
		r, _, b, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
		if (i == 0 && (r < 0xeeee || b > 0x1111)) || (i == 1 && (r > 0x1111 || b < 0xeeee)) {
			t.Fatal("page crossed sources")
		}
	}
	if len(repo.rows) != 4 || storage.putCalls != 4 || refs[0] == refs[1] {
		t.Fatalf("dedup failed: %d / %d", len(repo.rows), storage.putCalls)
	}
}
