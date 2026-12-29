package route

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"service/model"
)

type documentStoreFake struct {
	doc *model.AgentDocument
	err error
}

func (f *documentStoreFake) GetOwnedByUser(_ context.Context, userID int64, no string) (*model.AgentDocument, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.doc == nil || f.doc.UserID != userID || f.doc.DocumentNo != no {
		return nil, model.ErrAgentDocumentNotFound
	}
	return f.doc, nil
}

type documentFileFake struct {
	data []byte
	err  error
	key  string
}

func (f *documentFileFake) Get(_ context.Context, key string, _ int64) ([]byte, error) {
	f.key = key
	return f.data, f.err
}

func documentRouter(store documentDownloadStore, files *documentFileFake, profiles *model.UserProfileModel, withSession bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	// The real group has TokenAuthRequired; in tests we inject the session
	// directly so the handler's own authorization can be exercised.
	r.Use(func(c *gin.Context) {
		if withSession {
			c.Set("code_session", &model.CodeSession{UserID: 41, SessionID: "s"})
		}
		c.Next()
	})
	g := r.Group("/api/v1/miniprogram/agent")
	registerAgentDocumentDownloadRoutes(g, store, profiles, files)
	return r
}

func TestAgentDocumentDownloadRequiresLoginAndOwnership(t *testing.T) {
	doc := &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("a", 32), UserID: 41, ConversationID: 50, RunID: 9,
		VersionNo: 1, Title: "方案", ObjectKey: "agent/documents/41/50/9/" + strings.Repeat("a", 64) + ".pdf", CoverObjectKey: "cover.png"}
	files := documentFileFake{data: []byte("%PDF-1.4 document")}
	// No session: both endpoints refuse.
	r := documentRouter(&documentStoreFake{doc: doc}, &files, nil, false)
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/miniprogram/agent/task/download-document"},
		{http.MethodGet, "/api/v1/miniprogram/agent/task/download-document-file?document_no=" + doc.DocumentNo},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("no session on %s %s returned %d", tc.method, tc.path, w.Code)
		}
	}
	// Foreign document from another user is not disclosed.
	r = documentRouter(&documentStoreFake{doc: &model.AgentDocument{DocumentNo: doc.DocumentNo, UserID: 99}}, &files, nil, true)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/agent/task/download-document-file?document_no="+doc.DocumentNo, nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "agent/documents/") {
		t.Fatalf("foreign document disclosed: %d %s", w.Code, w.Body.String())
	}
}

func TestAgentDocumentDownloadStreamsOwnedPDF(t *testing.T) {
	doc := &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("a", 32), UserID: 41, ConversationID: 50, RunID: 9,
		VersionNo: 2, Title: "方案", ObjectKey: "agent/documents/41/50/9/" + strings.Repeat("a", 64) + ".pdf", CoverObjectKey: "cover.png"}
	store := &documentStoreFake{doc: doc}
	files := documentFileFake{data: []byte("%PDF-1.4 document")}
	r := documentRouter(store, &files, nil, true)
	// POST returns only a handle, never a public file URL or object key.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/miniprogram/agent/task/download-document", strings.NewReader(`{"document_no":"`+doc.DocumentNo+`"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "agent/documents/") || !strings.Contains(w.Body.String(), doc.DocumentNo) {
		t.Fatalf("authorize: %d %s", w.Code, w.Body.String())
	}
	// GET streams bytes from the private object, no object key in the body.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/agent/task/download-document-file?document_no="+doc.DocumentNo, nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "%PDF-1.4 document" || files.key != doc.ObjectKey || strings.Contains(w.Body.String(), "object_key") {
		t.Fatalf("download: %d %s key=%s", w.Code, w.Body.String(), files.key)
	}
	// Storage failure is a clear 404, never partial data.
	files.err = errors.New("storage down")
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/agent/task/download-document-file?document_no="+doc.DocumentNo, nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("storage failure returned %d", w.Code)
	}
}

func TestAgentDocumentDownloadRejectsMismatchedObjectOwner(t *testing.T) {
	doc := &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("a", 32), UserID: 41, ConversationID: 50, RunID: 9, VersionNo: 2, Title: "方案", ObjectKey: "agent/documents/42/50/9/" + strings.Repeat("1", 64) + ".pdf"}
	files := &documentFileFake{data: []byte("%PDF-1.4 document")}
	r := documentRouter(&documentStoreFake{doc: doc}, files, nil, true)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/agent/task/download-document-file?document_no="+doc.DocumentNo, nil))
	if w.Code != 404 || files.key != "" {
		t.Fatal("wrong owner reached private file store")
	}
}
