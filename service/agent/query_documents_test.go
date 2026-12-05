package agent

import (
	"context"
	"testing"

	"service/model"
)

type queryDocumentsFixture struct {
	docs   []model.AgentDocument
	err    error
	userID int64
	convID int64
}

func (f *queryDocumentsFixture) ListOwned(_ context.Context, userID, conversationID int64) ([]model.AgentDocument, error) {
	f.userID, f.convID = userID, conversationID
	return f.docs, f.err
}

func TestQueryDocumentViewSignsCoverAndHidesObjectKeys(t *testing.T) {
	doc := model.AgentDocument{DocumentNo: "doc_" + repeatHex('a'), ConversationID: 50, RunID: 9, UserID: 41,
		VersionNo: 2, ParentDocumentNo: "doc_" + repeatHex('b'), Title: "黄总私宅 · 设计方案",
		ObjectKey: "agent/documents/41/50/1/secret.pdf", CoverObjectKey: "agent/documents/41/50/1/cover.png"}
	signer := &querySignerFixture{url: "https://private.example.test/signed"}
	view, err := documentView(context.Background(), signer, 41, 50, doc)
	if err != nil {
		t.Fatal(err)
	}
	if view.DocumentNo != doc.DocumentNo || view.RunID != 9 || view.VersionNo != 2 || view.ParentDocumentNo != doc.ParentDocumentNo || view.Title != doc.Title {
		t.Fatalf("document view: %+v", view)
	}
	if view.CoverURL == "" || len(signer.keys) != 1 || signer.keys[0] != doc.CoverObjectKey {
		t.Fatalf("cover not signed from the stored key: %+v keys=%v", view, signer.keys)
	}
	// Only the cover URL crosses the API; the PDF object key stays private and
	// is reached through the authorized download endpoint.
	if view.DownloadURL == "" {
		t.Fatal("document download url missing")
	}
}

func TestDocumentViewRejectsForeignAndUnsigned(t *testing.T) {
	doc := model.AgentDocument{DocumentNo: "doc_" + repeatHex('a'), ConversationID: 51, RunID: 9, UserID: 42, VersionNo: 1, Title: "x", CoverObjectKey: "cover.png"}
	if _, err := documentView(context.Background(), &querySignerFixture{}, 41, 50, doc); err == nil {
		t.Fatal("foreign document accepted")
	}
	doc.UserID, doc.ConversationID = 41, 50
	if _, err := documentView(context.Background(), nil, 41, 50, doc); err == nil {
		t.Fatal("missing signer accepted")
	}
}

func repeatHex(c byte) string {
	out := make([]byte, 32)
	for i := range out {
		out[i] = c
	}
	return string(out)
}
