package route

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"service/documentpreview"
	"service/tracking"
)

type uploadPreviewStore struct {
	*testPrivateObjects
	renders atomic.Int32
}

func (s *uploadPreviewStore) RenderDocumentPage(ctx context.Context, tenant, id, format string, page int) ([]byte, int, error) {
	s.renders.Add(1)
	return []byte{0xff, 0xd8, 0xff, 0xd9}, 1, nil
}

func TestSavedDocumentReusesFinalizedUploadWithoutConversionOnUpload(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	objects := func() *testPrivateObjects {
		return &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	}
	storage := objects()
	svc.MediaObjects = storage
	preview := &uploadPreviewStore{testPrivateObjects: objects()}
	var originals atomic.Int32
	original := []byte("%PDF-1.4\n1 0 obj\n<< >>\nendobj\n%%EOF")
	svc.DocumentPreview = documentpreview.NewLoader(preview, scope.Tenant, func(context.Context, tracking.Asset) ([]byte, error) {
		originals.Add(1)
		return bytes.Clone(original), nil
	})
	var upload bytes.Buffer
	writer := multipart.NewWriter(&upload)
	if err := writer.WriteField("owner_id", "owner-a"); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("rights", "own"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "sample.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(original); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/workbench/media", &upload)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	result := httptest.NewRecorder()
	router.ServeHTTP(result, request)
	var uploaded struct{ Data tracking.Asset }
	if err := json.Unmarshal(result.Body.Bytes(), &uploaded); err != nil || result.Code != 200 || uploaded.Data.ID == "" {
		t.Fatalf("upload %d %v %s", result.Code, err, result.Body.String())
	}
	id := uploaded.Data.ID
	if preview.renders.Load() != 0 || preview.puts != 0 || preview.gets != 0 {
		t.Fatal("an unarchived upload started a conversion")
	}
	input := tracking.Draft{Title: "庭院方案", Body: fmt.Sprintf(`{"schema":1,"media_id":"%s"}`, id), BodyFormat: "document_v1", Rights: "own", Owner: "owner-a", MediaIDs: []string{id}}
	saved := workbenchRequest(t, router, http.MethodPost, "/workbench/contents", input)
	var doc struct{ Data tracking.Content }
	if err := json.Unmarshal(saved.Body.Bytes(), &doc); err != nil || saved.Code != 200 || doc.Data.DocumentOriginalID() != id {
		t.Fatalf("save %d %v %s", saved.Code, err, saved.Body.String())
	}
	url := "/workbench/contents/" + doc.Data.ID + "/document-preview/pages/1"
	res := workbenchRequest(t, router, http.MethodGet, url, nil)
	if res.Code != 200 || preview.renders.Load() != 1 || originals.Load() != 0 {
		t.Fatalf("status=%d renders=%d original reads=%d", res.Code, preview.renders.Load(), originals.Load())
	}
	for _, store := range []*testPrivateObjects{storage, preview.testPrivateObjects} {
		data, mime, err := store.Get(context.Background(), scope.Tenant, id, documentMaxBytes)
		if err != nil || !bytes.Equal(data, original) || mime != "application/pdf" {
			t.Fatalf("stored bytes diverged %v", err)
		}
	}
	scope.Owners = []string{"owner-b"}
	denied := workbenchRequest(t, router, http.MethodGet, url, nil)
	if denied.Code != 404 || denied.Header().Get("X-Document-Preview") != "" || denied.Header().Get("Content-Type") == "image/jpeg" {
		t.Fatal("switched owner saw saved content")
	}
}
