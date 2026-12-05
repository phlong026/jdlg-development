package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/png"
	"strconv"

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

// proposalPublisher stores the PDF and its cover as private objects and
// registers a versioned document for the run that holds the lease. All object
// keys come from server data; none come from the model.
// ProposalPublisher stores documents and registers them.
type ProposalPublisher struct {
	Objects   proposalObjectWriter
	Documents proposalDocumentStore
	covers    [][]byte // optional injected cover renderings, one per publish
}

// proposalCoverImage is the cover the renderer produces; callers may inject a
// real cover through covers. A plain colour image is a safe last resort.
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

func (p *ProposalPublisher) Publish(ctx context.Context, in ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error) {
	if p == nil || p.Objects == nil || p.Documents == nil || len(pdf) == 0 || len(pdf) > model.AgentDocumentMaxPDFBytes {
		return nil, ErrUnavailable
	}
	run := in.Claim.Run
	if run.UserID <= 0 || run.ConversationID <= 0 || run.ID <= 0 || run.LeaseOwner == "" || title == "" {
		return nil, ErrImageToolInvalid
	}
	base := "agent/documents/" + strconv.FormatInt(run.UserID, 10) + "/" + strconv.FormatInt(run.ConversationID, 10) + "/" + strconv.FormatInt(run.ID, 10) + "/"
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
	cover := proposalCoverImage()
	if len(p.covers) > 0 {
		cover, p.covers = p.covers[0], p.covers[1:]
	}
	coverObject, err := store(cover, "png", "image/png")
	if err != nil {
		return nil, err
	}
	return p.Documents.Ensure(ctx, model.AgentDocumentInput{
		UserID: run.UserID, RunID: run.ID, ConversationID: run.ConversationID, LeaseOwner: run.LeaseOwner,
		Title: title, PDF: pdfObject, Cover: coverObject,
	})
}
