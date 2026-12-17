package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"service/component"
)

// PDFReference is a user-selected, single-page alternative to sending the PDF.
// It neither starts a Run nor sends anything to a model. Only new, unbound
// uploads are eligible. The output follows the ordinary private image lifecycle.
func (s *AttachmentService) PDFReference(ctx context.Context, userID int64, no string, page int, requestID string) (AttachmentView, error) {
	if page < 1 || page > 500 || !runClientRequestID.MatchString(requestID) {
		return AttachmentView{}, ErrInvalidFile
	}
	if !s.ready() {
		return AttachmentView{}, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	a, err := s.owned(ctx, userID, no)
	if err != nil {
		return AttachmentView{}, err
	}
	if a.RunID != nil || a.ConversationID != nil {
		return AttachmentView{}, ErrConflict
	}
	if a.FileKind != "pdf" || a.MIMEType != "application/pdf" || a.ID <= 0 || a.FileSize == 0 || a.FileSize > attachmentPDFLimit {
		return AttachmentView{}, ErrInvalidFile
	}
	// If the successful upload response was lost, the same signed selection
	// reuses the original private attachment. The DB's unique attachment_no
	// also prevents two simultaneous requests on separate nodes from winning.
	key := sha256.Sum256([]byte(fmt.Sprintf("pdf-page-v1:%d:%s:%s:%d:%s", userID, no, a.SHA256, page, requestID)))
	refNo := fmt.Sprintf("att_%x", key[:16])
	if prior, e := s.repo.GetOwned(ctx, userID, refNo); e == nil {
		// Keep the key while another request is uploading. If this attempt
		// was abandoned, let the client choose a fresh idempotency key.
		if prior.ParseStatus == "uploading" {
			return AttachmentView{}, ErrUnavailable
		}
		if prior.ParseStatus != "ready" || prior.DeletedAt != nil || !ownedAttachmentKey(prior.ObjectKey, userID, refNo) {
			return AttachmentView{}, ErrConflict
		}
		if prior.ConversationID != nil || prior.RunID != nil || prior.FileKind != "image" || prior.MIMEType != "image/png" {
			return AttachmentView{}, ErrConflict
		}
		return s.view(ctx, prior)
	} else if !errors.Is(e, ErrNotFound) {
		return AttachmentView{}, attachmentError(e)
	}
	source, err := s.readOwnedData(ctx, a)
	if err != nil {
		return AttachmentView{}, err
	}
	if meta, e := validateAttachment(a.FileName, source.Data); e != nil || meta.kind != "pdf" {
		return AttachmentView{}, ErrInvalidFile
	}
	renderer := component.NewConstrainedPDFRenderer()
	sizes, err := renderer.PageSizes(ctx, source.Data)
	if err != nil {
		return AttachmentView{}, ErrUnavailable
	}
	if page > len(sizes) {
		return AttachmentView{}, ErrInvalidFile
	}
	const edge = 1536
	data, w, h, err := renderer.RenderPage(ctx, source.Data, page, sizes[page-1], edge)
	if err != nil || len(data) > attachmentImageLimit || w > edge+1 || h > edge+1 || ctx.Err() != nil {
		return AttachmentView{}, ErrUnavailable
	}
	return s.upload(ctx, userID, "", fmt.Sprintf("图纸第%d页.png", page), data, a.ID, refNo)
}
