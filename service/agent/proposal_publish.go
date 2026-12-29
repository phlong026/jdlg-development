package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"os/exec"
	"time"

	"service/model"
)

// proposalObjectWriter stores private document objects at server-derived keys.
// It is intentionally narrow so publishing can be tested without COS.
type proposalObjectWriter interface {
	Put(ctx context.Context, key, mime string, data []byte) error
}

// proposalDocumentStore registers the versioned document record.
type proposalDocumentStore interface {
	Ensure(context.Context, model.AgentDocumentInput) (*model.AgentDocument, error)
}

// ProposalPublisher stores the checked document and a private first-page preview.
type ProposalPublisher struct {
	Objects   proposalObjectWriter
	Documents proposalDocumentStore
	PDFToPPM  string
}

// Older records require a cover object even when a thumbnail is unavailable.
// Never present that placeholder as the actual first page.
var placeholderCoverName = fmt.Sprintf("%x.png", sha256.Sum256(proposalCoverImage()))

func (p *ProposalPublisher) firstPage(ctx context.Context, pdf []byte) []byte {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Some Poppler builds spend the entire cover budget initializing fonts,
	// even for a tiny one-page PDF. Prefer the already installed proposal
	// Python runtime when it includes PyMuPDF; this is an optional capability,
	// not a new deployment dependency. Both paths consume the same deadline.
	python := os.Getenv("AGENT_PROPOSAL_PYTHON")
	if python == "" {
		python, _ = exec.LookPath("python3")
	}
	if proposalCommandExecutable(python) {
		const script = `import sys,fitz
data=sys.stdin.buffer.read()
doc=fitz.open(stream=data,filetype="pdf")
page=doc.load_page(0)
rect=page.rect
scale=640/max(rect.width,rect.height)
pix=page.get_pixmap(matrix=fitz.Matrix(scale,scale),colorspace=fitz.csRGB,alpha=False)
sys.stdout.buffer.write(pix.tobytes("png"))`
		cmd := newProposalCommand(ctx, python, "-c", script)
		cmd.Stdin = bytes.NewReader(pdf)
		if cover, err := cmd.Output(); err == nil && validProposalCover(cover) {
			return cover
		}
	}
	if proposalCommandExecutable(p.PDFToPPM) {
		// Use the already checked PDF. No signed URL or intermediate file is needed.
		cmd := proposalPoppler(ctx, p.PDFToPPM, "-f", "1", "-l", "1", "-singlefile", "-scale-to", "640", "-png", "-")
		cmd.Stdin = bytes.NewReader(pdf)
		if cover, err := cmd.Output(); err == nil && validProposalCover(cover) {
			return cover
		}
	}
	log.Print("[agent] document_cover=unavailable")
	return proposalCoverImage()
}

func validProposalCover(cover []byte) bool {
	if len(cover) == 0 || len(cover) > 2<<20 {
		return false
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(cover))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || max(cfg.Width, cfg.Height) != 640 {
		return false
	}
	_, err = png.Decode(bytes.NewReader(cover))
	return err == nil
}

func proposalCoverImage() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: 0xA8, G: 0x79, B: 0x43, A: 0xff})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func proposalObjectPrefix(userID, conversationID, runID int64) string {
	return fmt.Sprintf("agent/documents/%d/%d/%d/", userID, conversationID, runID)
}

func (p *ProposalPublisher) Publish(ctx context.Context, in ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error) {
	if p == nil || p.Objects == nil || p.Documents == nil || len(pdf) == 0 || len(pdf) > model.AgentDocumentMaxPDFBytes {
		return nil, ErrUnavailable
	}
	run := in.Claim.Run
	if run.UserID <= 0 || run.ConversationID <= 0 || run.ID <= 0 || run.LeaseOwner == "" || title == "" {
		return nil, ErrImageToolInvalid
	}
	base := proposalObjectPrefix(run.UserID, run.ConversationID, run.ID)
	store := func(data []byte, ext, mime string) (model.AgentStoredObject, error) {
		sum := sha256.Sum256(data)
		hash := hex.EncodeToString(sum[:])
		key := base + hash + "." + ext
		if err := p.Objects.Put(ctx, key, mime, data); err != nil {
			return model.AgentStoredObject{}, err
		}
		return model.AgentStoredObject{ObjectKey: key, Size: int64(len(data)), MIMEType: mime, SHA256: hash}, nil
	}
	pdfObject, err := store(pdf, "pdf", "application/pdf")
	if err != nil {
		return nil, err
	}
	cover := p.firstPage(ctx, pdf)
	coverObject, err := store(cover, "png", "image/png")
	if err != nil {
		return nil, err
	}
	return p.Documents.Ensure(ctx, model.AgentDocumentInput{
		UserID: run.UserID, RunID: run.ID, ConversationID: run.ConversationID, LeaseOwner: run.LeaseOwner,
		ParentDocumentNo: in.SpatialParent, Title: title, PDF: pdfObject, Cover: coverObject,
	})
}
