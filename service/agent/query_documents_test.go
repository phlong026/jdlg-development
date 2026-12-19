package agent

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"service/model"
)

type queryDocumentsFixture struct {
	docs     []model.AgentDocument
	runDoc   *model.AgentDocument
	err      error
	findErr  error
	userID   int64
	convID   int64
	findUser int64
	findConv int64
	findRun  int64
}

func (f *queryDocumentsFixture) ListOwned(_ context.Context, userID, conversationID int64) ([]model.AgentDocument, error) {
	f.userID, f.convID = userID, conversationID
	return f.docs, f.err
}

func (f *queryDocumentsFixture) ListOwnedBooklets(ctx context.Context, userID, conversationID int64) ([]model.AgentDocument, error) {
	return f.ListOwned(ctx, userID, conversationID)
}

func (f *queryDocumentsFixture) FindByRun(_ context.Context, userID, conversationID, runID int64) (*model.AgentDocument, error) {
	f.findUser, f.findConv, f.findRun = userID, conversationID, runID
	return f.runDoc, f.findErr
}

func TestQueryDocumentViewSignsCoverAndHidesObjectKeys(t *testing.T) {
	doc := model.AgentDocument{DocumentNo: "doc_" + repeatHex('a'), ConversationID: 50, RunID: 9, UserID: 41,
		VersionNo: 2, ParentDocumentNo: "doc_" + repeatHex('b'), Title: "黄总私宅 · 设计方案",
		ObjectKey: "agent/documents/41/50/9/secret.pdf", CoverObjectKey: "agent/documents/41/50/9/" + strings.Repeat("a", 64) + ".png"}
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

func TestDocumentViewsKeepRequestedOldRunWithinSixOwnedDocuments(t *testing.T) {
	docs := make([]model.AgentDocument, 0, 7)
	for version := 7; version >= 1; version-- {
		docs = append(docs, model.AgentDocument{DocumentNo: "doc_" + repeatHex(byte('a'+version)), ConversationID: 50,
			RunID: int64(version), UserID: 41, VersionNo: uint32(version), Title: "方案册",
			ObjectKey: "private.pdf", CoverObjectKey: "private.png"})
	}
	old := docs[len(docs)-1]
	store := &queryDocumentsFixture{docs: docs, runDoc: &old}
	signer := &querySignerFixture{url: "https://private.example.test/signed"}
	svc := NewQueryService(nil, nil, signer, nil)
	svc.SetDocuments(store)
	views := svc.documentViews(context.Background(), 41, 50, old.RunID)
	if len(views) != 6 || views[0].DocumentNo != old.DocumentNo {
		t.Fatalf("old run not retained in bounded list: %+v", views)
	}
	seen := map[string]bool{}
	for _, view := range views {
		if seen[view.DocumentNo] || view.DownloadURL == "" {
			t.Fatalf("duplicate or undownloadable document: %+v", view)
		}
		seen[view.DocumentNo] = true
	}
	if store.userID != 41 || store.convID != 50 || store.findUser != 41 || store.findConv != 50 || store.findRun != old.RunID {
		t.Fatalf("ownership filters lost: %+v", store)
	}
}

func TestDocumentViewsNeverExposeForeignRequestedRun(t *testing.T) {
	recent := model.AgentDocument{DocumentNo: "doc_" + repeatHex('a'), ConversationID: 50, RunID: 7, UserID: 41,
		VersionNo: 7, Title: "新版", ObjectKey: "private.pdf", CoverObjectKey: "private.png"}
	foreign := recent
	foreign.DocumentNo, foreign.UserID, foreign.RunID = "doc_"+repeatHex('b'), 99, 1
	store := &queryDocumentsFixture{docs: []model.AgentDocument{recent, recent, recent, recent, recent, recent}, runDoc: &foreign}
	svc := NewQueryService(nil, nil, &querySignerFixture{url: "https://private.example.test/signed"}, nil)
	svc.SetDocuments(store)
	views := svc.documentViews(context.Background(), 41, 50, 1)
	if len(views) != 1 || views[0].DocumentNo != recent.DocumentNo || store.findRun != 1 {
		t.Fatalf("foreign requested run affected owned list: %+v", views)
	}
}

func TestDocumentViewsRetainOriginalWhenRecentListIsUnavailable(t *testing.T) {
	doc := model.AgentDocument{DocumentNo: "doc_" + repeatHex('a'), ConversationID: 50, RunID: 1, UserID: 41,
		VersionNo: 1, Title: "原稿", ObjectKey: "private.pdf", CoverObjectKey: "private.png"}
	store := &queryDocumentsFixture{err: ErrQueryUnavailable, runDoc: &doc}
	svc := NewQueryService(nil, nil, &querySignerFixture{url: "https://private.example.test/signed"}, nil)
	svc.SetDocuments(store)
	if views := svc.documentViews(context.Background(), 41, 50, 1); len(views) != 1 || views[0].DocumentNo != doc.DocumentNo {
		t.Fatalf("lost original during recent list failure: %+v", views)
	}
	if views := svc.documentViews(context.Background(), 41, 50, 2); len(views) != 0 {
		t.Fatalf("another run was mistaken for the original: %+v", views)
	}
}

func repeatHex(c byte) string {
	out := make([]byte, 32)
	for i := range out {
		out[i] = c
	}
	return string(out)
}

func TestDocumentViewsMarkOnlyTheRequestedPublication(t *testing.T) {
	docs := []model.AgentDocument{}
	for _, run := range []int64{7, 6} {
		docs = append(docs, model.AgentDocument{DocumentNo: "doc_" + repeatHex(byte('a'+run-6)), RunID: run, ConversationID: 50, UserID: 41, Title: "私宅方案", VersionNo: 1, ObjectKey: "file.pdf", CoverObjectKey: "file.png"})
	}
	service := NewQueryService(nil, nil, &querySignerFixture{url: "https://private.example.test/cover"}, nil)
	service.SetDocuments(&queryDocumentsFixture{docs: docs})
	for _, run := range []int64{6, 8, 0} {
		views := service.documentViews(context.Background(), 41, 50, run)
		if len(views) != 2 {
			t.Fatal("lost version history")
		}
		for _, view := range views {
			raw, err := json.Marshal(view)
			var result struct {
				Current bool `json:"current_run"`
			}
			if err != nil || json.Unmarshal(raw, &result) != nil || result.Current != (view.RunID == run) {
				t.Fatalf("run %d, wrong marker on %d", run, view.RunID)
			}
		}
	}
}

func TestDocumentCoverUsesPrivateCOSPreviewOnlyForItsRun(t *testing.T) {
	base, cfg := newAgentCOSFixture(t, "ai_assets/", nil)
	signer := NewCOSArtifactStorage(base.client, cfg)
	key := "agent/documents/41/50/9/" + strings.Repeat("a", 64)
	doc := model.AgentDocument{UserID: 41, ConversationID: 50, RunID: 9, VersionNo: 1, Title: "方案",
		ObjectKey: key + ".pdf", CoverObjectKey: key + ".png"}
	ctx := context.Background()
	v, err := documentView(ctx, signer, 41, 50, doc)
	u, parseErr := url.Parse(v.CoverURL)
	if err != nil || parseErr != nil || v.CoverUnavailable || u.Scheme != "https" || u.Path != "/"+doc.CoverObjectKey || u.Query().Get("q-signature") == "" || u.Query().Get("x-cos-security-token") == "" {
		t.Error("document card is missing its signed cover")
	}
	if raw, err := signer.PreviewURL(ctx, doc.ObjectKey); err == nil || raw != "" {
		t.Error("PDF must stay behind the download endpoint")
	}
	for _, wrong := range []string{doc.ObjectKey, "agent/documents/41/50/9/broken.png",
		strings.Replace(key, "/41/", "/42/", 1) + ".png", strings.Replace(key, "/50/", "/51/", 1) + ".png",
		strings.Replace(key, "/9/", "/8/", 1) + ".png", "other/" + key + ".png", key + ".png/../other.png"} {
		doc.CoverObjectKey = wrong
		sign := &querySignerFixture{url: "https://private.example.test/cover"}
		v, err := documentView(ctx, sign, 41, 50, doc)
		if err != nil || v.CoverURL != "" || !v.CoverUnavailable || len(sign.keys) != 0 || v.DownloadURL == "" {
			t.Errorf("invalid cover did not fall back safely: %s", wrong)
		}
	}
}
