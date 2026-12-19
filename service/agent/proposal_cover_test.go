package agent

import (
	"bytes"
	"context"
	"image/png"
	"os/exec"
	"testing"

	"service/model"
)

func TestProposalCoverFromPublishedPDF(t *testing.T) {
	tool, err := exec.LookPath("pdftoppm")
	if err != nil {
		t.Skip("PDF runtime unavailable")
	}
	writer := &proposalWriterFake{}
	docs := &proposalDocStoreFake{}
	pub := &ProposalPublisher{Objects: writer, Documents: docs, PDFToPPM: tool}
	in := buildDocInv(t, nil, &taskStateFake{})
	var last string
	for _, title := range []string{"Home Interior", "Floor Plans"} {
		pdf := analysisPDF(title)
		if _, err := pub.Publish(context.Background(), in, pdf, title); err != nil {
			t.Fatal(err)
		}
		cover := writer.objects[docs.input.Cover.ObjectKey]
		im, err := png.Decode(bytes.NewReader(cover))
		if err != nil || im.Bounds().Dx() != 640 || im.Bounds().Dy() < 420 || im.Bounds().Dy() > 430 || docs.input.Cover.SHA256 == last || hashOf(cover) != docs.input.Cover.SHA256 || hashOf(pdf) != docs.input.PDF.SHA256 {
			t.Fatalf("expected distinct cover from the first page of %s, received %d bytes: %v", title, len(cover), err)
		}
		last = docs.input.Cover.SHA256
	}
}

func TestProposalFallbackCoverDoesNotDisplayBlankTile(t *testing.T) {
	doc := model.AgentDocument{DocumentNo: "doc_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", UserID: 1, ConversationID: 1, RunID: 5, VersionNo: 1, Title: "文档", ObjectKey: "report.pdf", CoverObjectKey: "agent/documents/1/1/5/" + hashOf(proposalCoverImage()) + ".png"}
	v, err := documentView(context.Background(), &querySignerFixture{}, 1, 1, doc)
	if err != nil || !v.CoverUnavailable || v.CoverURL != "" || v.DownloadURL == "" {
		t.Fatalf("blank PDF thumbnail exposed: %+v %v", v, err)
	}
}
