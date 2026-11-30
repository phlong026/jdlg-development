package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"service/documentpreview"
	"service/tracking"
)

type documentPreviewCall struct {
	asset tracking.Asset
	page  int
}

type documentPageLoader func(context.Context, *tracking.Service, tracking.Asset, int) ([]byte, int, error)
type testDocumentReader struct {
	svc    *tracking.Service
	render documentPageLoader
}

func (r testDocumentReader) Page(ctx context.Context, asset tracking.Asset, page int) ([]byte, int, error) {
	return r.render(ctx, r.svc, asset, page)
}
func (r testDocumentReader) Count(ctx context.Context, asset tracking.Asset) (int, error) {
	_, n, e := r.Page(ctx, asset, 1)
	return n, e
}

func newDocumentPreviewFixture(t *testing.T, currentScope *tracking.Scope, load documentPageLoader) (*gin.Engine, *tracking.Service) {
	t.Helper()
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	gin.SetMode(gin.TestMode)
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
		Tenant: "workbench", Enabled: true, ContentEnabled: true, DefaultOwner: "owner-a",
	})
	if load != nil {
		svc.DocumentPreview = testDocumentReader{svc, load}
	}
	router := gin.New()
	group := router.Group("/workbench", func(c *gin.Context) {
		c.Set("workbench.scope", *currentScope)
		c.Next()
	})
	registerContentDocumentPreviewHandlers(group, svc, func(c *gin.Context) tracking.Scope {
		return c.MustGet("workbench.scope").(tracking.Scope)
	})
	return router, svc
}

func saveDocumentPreviewDraft(t *testing.T, svc *tracking.Service, scope tracking.Scope, title, mime string) tracking.Content {
	t.Helper()
	asset := tracking.Asset{
		ID: "document-asset-00000000000000001", Kind: "document",
		URL: "/api/v1/miniprogram/tracking/media/document-asset-00000000000000001", MIME: mime, Title: title + ".pdf",
	}
	if err := svc.AddMedia(context.Background(), scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	draft, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{
		Title: title, Body: `{"schema":1,"media_id":"document-asset-00000000000000001"}`, BodyFormat: "document_v1",
		Rights: "own", Owner: "owner-a", MediaIDs: []string{asset.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	return draft
}

func TestDocumentPreviewMetadataAndPagesRemainPrivate(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	calls := []documentPreviewCall{}
	jpeg := []byte{0xff, 0xd8, 0xff, 0xd9}
	router, svc := newDocumentPreviewFixture(t, &scope, func(_ context.Context, _ *tracking.Service, asset tracking.Asset, page int) ([]byte, int, error) {
		calls = append(calls, documentPreviewCall{asset: asset, page: page})
		return jpeg, 3, nil
	})
	draft := saveDocumentPreviewDraft(t, svc, scope, "庭院方案", "application/pdf")

	metadata := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID+"/document-preview", nil)
	if metadata.Code != http.StatusOK {
		t.Fatalf("metadata = %d %s", metadata.Code, metadata.Body.String())
	}
	var response struct {
		Data struct {
			Title      string `json:"title"`
			TotalPages int    `json:"total_pages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(metadata.Body.Bytes(), &response); err != nil || response.Data.Title != "庭院方案" || response.Data.TotalPages != 3 {
		t.Fatalf("metadata = %s err=%v", metadata.Body.String(), err)
	}
	if len(calls) != 1 || calls[0].page != 1 || calls[0].asset.ID != "document-asset-00000000000000001" {
		t.Fatalf("metadata did not prepare page one: %#v", calls)
	}

	page := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID+"/document-preview/pages/2", nil)
	if page.Code != http.StatusOK || page.Header().Get("Content-Type") != "image/jpeg" || page.Header().Get("Cache-Control") != "private, no-store" || !bytes.Equal(page.Body.Bytes(), jpeg) {
		t.Fatalf("page = %d headers=%v body=%x", page.Code, page.Header(), page.Body.Bytes())
	}
	if len(calls) != 2 || calls[1].page != 2 {
		t.Fatalf("page calls = %#v", calls)
	}

	// Revalidate the content scope for every page request. Knowing the content ID
	// cannot reuse a render obtained under a previous owner's grant.
	scope.Owners = []string{"owner-b"}
	denied := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID+"/document-preview/pages/1", nil)
	if denied.Code != http.StatusNotFound || len(calls) != 2 || bytes.Contains(denied.Body.Bytes(), jpeg) {
		t.Fatalf("foreign page = %d %s calls=%#v", denied.Code, denied.Body.String(), calls)
	}

	scope.Owners = []string{"owner-a"}
	scope.Manage = false
	viewOnly := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID+"/document-preview", nil)
	if viewOnly.Code != http.StatusForbidden || len(calls) != 2 {
		t.Fatalf("view-only metadata = %d %s calls=%#v", viewOnly.Code, viewOnly.Body.String(), calls)
	}

	scope.Manage = true
	if _, err := svc.DeleteContentDraft(context.Background(), scope, draft.ID, draft.Revision); err != nil {
		t.Fatal(err)
	}
	deleted := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID+"/document-preview/pages/1", nil)
	if deleted.Code != http.StatusNotFound || len(calls) != 2 {
		t.Fatalf("deleted page = %d %s calls=%#v", deleted.Code, deleted.Body.String(), calls)
	}
}

func TestDocumentPreviewRejectsInvalidContentAndPageBeforeRendering(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	calls := 0
	router, svc := newDocumentPreviewFixture(t, &scope, func(context.Context, *tracking.Service, tracking.Asset, int) ([]byte, int, error) {
		calls++
		return []byte{0xff, 0xd8, 0xff, 0xd9}, 1, nil
	})
	document := saveDocumentPreviewDraft(t, svc, scope, "验收手册", "application/pdf")
	article, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{Title: "普通文章", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct {
		path string
		code int
	}{
		{"/workbench/contents/" + article.ID + "/document-preview", http.StatusBadRequest},
		{"/workbench/contents/" + document.ID + "/document-preview/pages/0", http.StatusBadRequest},
		{"/workbench/contents/" + document.ID + "/document-preview/pages/5001", http.StatusBadRequest},
		{"/workbench/contents/not-a-content-id/document-preview", http.StatusNotFound},
	} {
		response := workbenchRequest(t, router, http.MethodGet, target.path, nil)
		if response.Code != target.code {
			t.Fatalf("%s = %d %s", target.path, response.Code, response.Body.String())
		}
	}
	if calls != 0 {
		t.Fatalf("invalid request rendered %d pages", calls)
	}
}

func TestDocumentPreviewMapsRendererErrorsWithoutLeakingInternals(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	currentError := documentpreview.ErrUnavailable
	router, svc := newDocumentPreviewFixture(t, &scope, func(context.Context, *tracking.Service, tracking.Asset, int) ([]byte, int, error) {
		return nil, 0, currentError
	})
	draft := saveDocumentPreviewDraft(t, svc, scope, "设计资料", "application/pdf")
	for _, target := range []struct {
		err     error
		status  int
		message string
	}{
		{documentpreview.ErrUnavailable, http.StatusServiceUnavailable, "文档预览服务暂不可用"},
		{documentpreview.ErrPageOutOfRange, http.StatusBadRequest, "文档预览页码无效"},
		{documentpreview.ErrRender, http.StatusUnprocessableEntity, "文档暂时无法生成预览，请打开原文件"},
		{errors.New("secret upstream response"), http.StatusServiceUnavailable, "文档预览服务暂不可用"},
	} {
		currentError = target.err
		response := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID+"/document-preview", nil)
		if response.Code != target.status || !bytes.Contains(response.Body.Bytes(), []byte(target.message)) || bytes.Contains(response.Body.Bytes(), []byte("secret upstream")) {
			t.Fatalf("error %v = %d %s", target.err, response.Code, response.Body.String())
		}
	}
}

func TestDocumentPreviewRequiresEnabledWorkbenchBeforeRendering(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	calls := 0
	router, svc := newDocumentPreviewFixture(t, &scope, func(context.Context, *tracking.Service, tracking.Asset, int) ([]byte, int, error) {
		calls++
		return []byte{0xff, 0xd8, 0xff, 0xd9}, 1, nil
	})
	draft := saveDocumentPreviewDraft(t, svc, scope, "未开放资料", "application/pdf")
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "false")
	response := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID+"/document-preview", nil)
	if response.Code != http.StatusForbidden || calls != 0 || !bytes.Contains(response.Body.Bytes(), []byte("手机内容制作暂未开通")) {
		t.Fatalf("disabled workbench = %d %s calls=%d", response.Code, response.Body.String(), calls)
	}
}

func TestDocumentPreviewReportsUnavailableWhenRendererIsNotConfigured(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newDocumentPreviewFixture(t, &scope, nil)
	draft := saveDocumentPreviewDraft(t, svc, scope, "待转换资料", "application/pdf")
	response := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID+"/document-preview", nil)
	if response.Code != http.StatusServiceUnavailable || !bytes.Contains(response.Body.Bytes(), []byte("文档预览服务暂不可用")) {
		t.Fatalf("missing renderer = %d %s", response.Code, response.Body.String())
	}
}

func TestDocumentCardThumbReusesRenditionAndRechecksGrant(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	var original bytes.Buffer
	if err := jpeg.Encode(&original, image.NewRGBA(image.Rect(0, 0, 1400, 2000)), nil); err != nil {
		t.Fatal(err)
	}
	calls := 0
	router, svc := newDocumentPreviewFixture(t, &scope, func(context.Context, *tracking.Service, tracking.Asset, int) ([]byte, int, error) {
		calls++
		return original.Bytes(), 1, nil
	})
	svc.CoverObjects = &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	doc := saveDocumentPreviewDraft(t, svc, scope, "方案", "application/pdf")
	path := "/workbench/contents/" + doc.ID + "/document-preview/pages/1?variant=thumb"
	for i := 0; i < 2; i++ {
		resp := workbenchRequest(t, router, http.MethodGet, path, nil)
		cfg, _, err := image.DecodeConfig(bytes.NewReader(resp.Body.Bytes()))
		if resp.Code != 200 || err != nil || cfg.Width > 480 || cfg.Height > 480 || calls != 1 {
			t.Fatalf("thumb status=%d dims=%+v calls=%d err=%v", resp.Code, cfg, calls, err)
		}
	}
	scope.Owners = []string{"other"}
	if resp := workbenchRequest(t, router, http.MethodGet, path, nil); resp.Code != 404 || calls != 1 {
		t.Fatalf("cross-owner status=%d calls=%d", resp.Code, calls)
	}
}
