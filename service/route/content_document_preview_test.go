package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/documentpreview"
	"service/tracking"
)

type documentPreviewCall struct {
	asset tracking.Asset
	page  int
}

func TestIdentifiedPublishedDocumentPreviewDoesNotExposeOriginal(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	jpeg := []byte{0xff, 0xd8, 0xff, 0xd9}
	router, svc := newDocumentPreviewFixture(t, &scope, func(_ context.Context, _ *tracking.Service, asset tracking.Asset, page int) ([]byte, int, error) {
		if asset.ID != "document-asset-00000000000000001" || page < 1 {
			t.Fatalf("unexpected render input: %+v page=%d", asset, page)
		}
		return jpeg, 3, nil
	})
	registerPublicContentReadHandler(router.Group("/public"), svc, nil, completeTestContentIdentityPolicy())
	draft := saveDocumentPreviewDraft(t, svc, scope, "庭院预算", "application/pdf")
	preview, err := svc.Preview(context.Background(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(context.Background(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "public-document-preview")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	base := "/public/contents/" + content.ID + "/versions/" + strconv.Itoa(content.Version)

	reader := workbenchRequest(t, router, http.MethodGet, base, nil)
	if reader.Code != http.StatusOK || strings.Contains(reader.Body.String(), "document-asset-00000000000000001") || strings.Contains(reader.Body.String(), "owner-a") {
		t.Fatalf("public reader leaked private document metadata: %d %s", reader.Code, reader.Body.String())
	}
	var readerResponse struct {
		Data struct {
			Type       string `json:"type"`
			BodyFormat string `json:"body_format"`
		} `json:"data"`
	}
	if err := json.Unmarshal(reader.Body.Bytes(), &readerResponse); err != nil || readerResponse.Data.Type != "document" || readerResponse.Data.BodyFormat != "document_v1" {
		t.Fatalf("public document contract = %s err=%v", reader.Body.String(), err)
	}
	metadata := workbenchRequest(t, router, http.MethodGet, base+"/document-preview", nil)
	if metadata.Code != http.StatusOK || !strings.Contains(metadata.Body.String(), `"title":"庭院预算"`) || !strings.Contains(metadata.Body.String(), `"total_pages":3`) || strings.Contains(metadata.Body.String(), "document-asset") {
		t.Fatalf("public metadata = %d %s", metadata.Code, metadata.Body.String())
	}
	page := workbenchRequest(t, router, http.MethodGet, base+"/document-preview/pages/2", nil)
	if page.Code != http.StatusOK || page.Header().Get("Content-Type") != "image/jpeg" || page.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(page.Body.Bytes(), jpeg) {
		t.Fatalf("public page = %d headers=%v body=%x", page.Code, page.Header(), page.Body.Bytes())
	}
	if original, err := svc.Media(context.Background(), nil, "document-asset-00000000000000001"); err == nil {
		t.Fatalf("document original became public: %+v", original)
	}
	svc.Config.Routes = map[string]tracking.Route{}
	if disabled := workbenchRequest(t, router, http.MethodGet, base+"/document-preview", nil); disabled.Code != http.StatusNotFound {
		t.Fatalf("document preview bypassed route availability: %d %s", disabled.Code, disabled.Body.String())
	}
	svc.Config.Routes = map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}}
	renamed, err := svc.SaveContent(context.Background(), scope, content.ID, tracking.Draft{Title: "庭院预算新名称", Body: content.Body, BodyFormat: content.BodyFormat, Rights: content.Rights, Owner: content.Owner, MediaIDs: []string{"document-asset-00000000000000001"}, Revision: content.Revision})
	if err != nil || renamed.Status != "draft" || renamed.Version != content.Version {
		t.Fatalf("rename published document = %+v %v", renamed, err)
	}
	oldCard := workbenchRequest(t, router, http.MethodGet, base, nil)
	oldMetadata := workbenchRequest(t, router, http.MethodGet, base+"/document-preview", nil)
	if oldCard.Code != http.StatusOK || !strings.Contains(oldCard.Body.String(), `"title":"庭院预算"`) || oldMetadata.Code != http.StatusOK || !strings.Contains(oldMetadata.Body.String(), `"title":"庭院预算"`) {
		t.Fatalf("renamed draft changed old card: card=%d %s metadata=%d %s", oldCard.Code, oldCard.Body.String(), oldMetadata.Code, oldMetadata.Body.String())
	}
	if _, err = svc.Revoke(context.Background(), scope, content.ID, renamed.Revision, "撤回分享", "revoke-public-document"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{base, base + "/document-preview", base + "/document-preview/pages/1"} {
		response := workbenchRequest(t, router, http.MethodGet, path, nil)
		if response.Code != http.StatusNotFound {
			t.Fatalf("revoked %s = %d %s", path, response.Code, response.Body.String())
		}
	}
}

func TestWorkbenchPublishedDocumentPagesRequireCompleteIdentity(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	jpeg := []byte{0xff, 0xd8, 0xff, 0xd9}
	_, svc := newDocumentPreviewFixture(t, &scope, func(_ context.Context, _ *tracking.Service, _ tracking.Asset, _ int) ([]byte, int, error) {
		return jpeg, 2, nil
	})
	draft := saveDocumentPreviewDraft(t, svc, scope, "客户文档", "application/pdf")
	draft, err := svc.SaveContent(context.Background(), scope, draft.ID, tracking.Draft{
		Title: draft.Title, Body: draft.Body, BodyFormat: draft.BodyFormat, Rights: draft.Rights, Owner: draft.Owner,
		MediaIDs: []string{draft.DocumentOriginalID()}, Revision: draft.Revision, ContentOrigin: tracking.ContentOriginWorkbench,
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(context.Background(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(context.Background(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "workbench-document-access")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)

	router := gin.New()
	registerPublicContentReadHandler(router.Group("/public"), svc, nil, publicContentIdentityPolicy{
		auth: func(c *gin.Context) {
			if c.GetHeader("token") != "valid" {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未登录"})
				return
			}
			c.Set("user_id", int64(41))
			c.Next()
		},
		load: func(context.Context, int64) (miniprogramProfile, error) {
			return miniprogramProfile{Nickname: "客户", Avatar: "https://cdn.example.com/avatar.png"}, nil
		},
	})
	base := "/public/contents/" + content.ID + "/versions/" + strconv.Itoa(content.Version) + "/document-preview"
	for _, path := range []string{base, base + "/pages/1"} {
		anonymous := workbenchRequest(t, router, http.MethodGet, path, nil)
		if anonymous.Code != http.StatusUnauthorized || anonymous.Header().Get("X-Content-Requires-Login") != "1" {
			t.Fatalf("anonymous %s = %d headers=%v body=%s", path, anonymous.Code, anonymous.Header(), anonymous.Body.String())
		}
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("token", "valid")
		identified := httptest.NewRecorder()
		router.ServeHTTP(identified, request)
		if identified.Code != http.StatusOK {
			t.Fatalf("identified %s = %d %s", path, identified.Code, identified.Body.String())
		}
	}
}

func TestPublishedWorkbenchDocumentPreviewRequiresIdentityOnExactPublicRoutes(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	jpeg := []byte{0xff, 0xd8, 0xff, 0xd9}
	_, svc := newDocumentPreviewFixture(t, &scope, func(_ context.Context, _ *tracking.Service, _ tracking.Asset, _ int) ([]byte, int, error) {
		return jpeg, 2, nil
	})
	draft := saveDocumentPreviewDraft(t, svc, scope, "全局门禁", "application/pdf", tracking.ContentOriginWorkbench)
	preview, err := svc.Preview(context.Background(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(context.Background(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "profile-gate-document-preview")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	base := "/api/v1/miniprogram/tracking/contents/" + content.ID + "/versions/" + strconv.Itoa(content.Version)

	profileReads := 0
	router := gin.New()
	v1 := router.Group("/api/v1")
	auth := func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未登录"})
	}
	load := func(context.Context, int64) (miniprogramProfile, error) {
		profileReads++
		return miniprogramProfile{}, nil
	}
	v1.Use(miniprogramProfileGateMiddlewares(auth, load)...)
	public := v1.Group("/miniprogram/tracking")
	registerPublicContentReadHandler(public, svc, nil, publicContentIdentityPolicy{auth: auth, load: load})
	public.GET("/contents/:id/versions/:version/document-preview/internal", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	for _, path := range []string{base + "/document-preview", base + "/document-preview/pages/1"} {
		response := workbenchRequest(t, router, http.MethodGet, path, nil)
		if response.Code != http.StatusUnauthorized || response.Header().Get("X-Content-Requires-Login") != "1" {
			t.Fatalf("anonymous workbench document %s = %d headers=%v body=%s", path, response.Code, response.Header(), response.Body.String())
		}
	}
	if profileReads != 0 {
		t.Fatalf("public document preview queried profile %d times", profileReads)
	}

	if response := workbenchRequest(t, router, http.MethodGet, base+"/document-preview/internal", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("non-public document path = %d %s", response.Code, response.Body.String())
	}
	if response := workbenchRequest(t, router, http.MethodGet, base+"/document-preview/pages/1/extra", nil); response.Code != http.StatusNotFound {
		t.Fatalf("unregistered document path = %d %s", response.Code, response.Body.String())
	}
	if response := workbenchRequest(t, router, http.MethodGet, "/api/v1/miniprogram/tracking/contents/missing-0001/versions/1/document-preview", nil); response.Code != http.StatusNotFound {
		t.Fatalf("unknown public-shaped document = %d %s", response.Code, response.Body.String())
	}
	if _, err = svc.Revoke(context.Background(), scope, content.ID, content.Revision, "撤回公开文档", "profile-gate-document-revoke"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{base + "/document-preview", base + "/document-preview/pages/1"} {
		response := workbenchRequest(t, router, http.MethodGet, path, nil)
		if response.Code != http.StatusNotFound {
			t.Fatalf("revoked public document %s = %d %s", path, response.Code, response.Body.String())
		}
	}
}

func TestPublicDocumentPreviewLimitsRateConcurrencyAndDuration(t *testing.T) {
	originalLimiter, originalSlots, originalTimeout := publicDocumentPreviewLimiter, publicDocumentPreviewSlots, publicDocumentPreviewTimeout
	defer func() {
		publicDocumentPreviewLimiter, publicDocumentPreviewSlots, publicDocumentPreviewTimeout = originalLimiter, originalSlots, originalTimeout
	}()
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	jpegs := []byte{0xff, 0xd8, 0xff, 0xd9}
	router, svc := newDocumentPreviewFixture(t, &scope, func(_ context.Context, _ *tracking.Service, _ tracking.Asset, _ int) ([]byte, int, error) {
		return jpegs, 300, nil
	})
	registerPublicContentReadHandler(router.Group("/public"), svc, nil, completeTestContentIdentityPolicy())
	draft := saveDocumentPreviewDraft(t, svc, scope, "长文档", "application/pdf")
	preview, err := svc.Preview(context.Background(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(context.Background(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "public-document-limits")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	base := "/public/contents/" + content.ID + "/versions/" + strconv.Itoa(content.Version) + "/document-preview"
	publicDocumentPreviewLimiter = newTrackingPeerLimiter(100, 2, time.Now)
	publicDocumentPreviewSlots = make(chan struct{}, 2)
	for _, path := range []string{base, base + "/pages/1"} {
		if response := workbenchRequest(t, router, http.MethodGet, path, nil); response.Code != http.StatusOK {
			t.Fatalf("allowed document request %s = %d %s", path, response.Code, response.Body.String())
		}
	}
	if limited := workbenchRequest(t, router, http.MethodGet, base+"/pages/2", nil); limited.Code != http.StatusTooManyRequests || limited.Header().Get("Retry-After") != "1" {
		t.Fatalf("rate limit = %d headers=%v", limited.Code, limited.Header())
	}
	publicDocumentPreviewLimiter = newTrackingPeerLimiter(100, 100, time.Now)
	publicDocumentPreviewSlots = make(chan struct{}, 1)
	publicDocumentPreviewSlots <- struct{}{}
	busy := workbenchRequest(t, router, http.MethodGet, base+"/pages/3", nil)
	<-publicDocumentPreviewSlots
	if busy.Code != http.StatusTooManyRequests {
		t.Fatalf("concurrency limit = %d %s", busy.Code, busy.Body.String())
	}
	publicDocumentPreviewSlots = make(chan struct{}, 1)
	publicDocumentPreviewTimeout = 5 * time.Millisecond
	svc.DocumentPreview = testDocumentReader{svc: svc, render: func(ctx context.Context, _ *tracking.Service, _ tracking.Asset, _ int) ([]byte, int, error) {
		<-ctx.Done()
		return nil, 0, ctx.Err()
	}}
	if timedOut := workbenchRequest(t, router, http.MethodGet, base+"/pages/4", nil); timedOut.Code != http.StatusServiceUnavailable {
		t.Fatalf("timeout = %d %s", timedOut.Code, timedOut.Body.String())
	}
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
		Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}},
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

func saveDocumentPreviewDraft(t *testing.T, svc *tracking.Service, scope tracking.Scope, title, mime string, origins ...string) tracking.Content {
	t.Helper()
	asset := tracking.Asset{
		ID: "document-asset-00000000000000001", Kind: "document",
		URL: "/api/v1/miniprogram/tracking/media/document-asset-00000000000000001", MIME: mime, Title: title + ".pdf",
	}
	if err := svc.AddMedia(context.Background(), scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	origin := ""
	if len(origins) == 1 {
		origin = origins[0]
	}
	draft, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{
		Title: title, Body: `{"schema":1,"media_id":"document-asset-00000000000000001"}`, BodyFormat: "document_v1",
		Rights: "own", Owner: "owner-a", MediaIDs: []string{asset.ID}, ContentOrigin: origin,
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

func TestDocumentFirstPageMetadataUsesTheSameAuthorizedRender(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 30, 40)), nil); err != nil {
		t.Fatal(err)
	}
	calls := 0
	router, svc := newDocumentPreviewFixture(t, &scope, func(_ context.Context, _ *tracking.Service, asset tracking.Asset, page int) ([]byte, int, error) {
		calls++
		return buf.Bytes(), 5, nil
	})
	draft := saveDocumentPreviewDraft(t, svc, scope, "庭院 方案", "application/pdf")
	uri := "/workbench/contents/" + draft.ID + "/document-preview/pages/1"
	response := workbenchRequest(t, router, http.MethodGet, uri, nil)
	raw, err := url.PathUnescape(response.Header().Get("X-Document-Preview"))
	var meta map[string]any
	if err != nil || json.Unmarshal([]byte(raw), &meta) != nil || meta["content_id"] != draft.ID || meta["width"] != float64(30) || meta["height"] != float64(40) || meta["total_pages"] != float64(5) || meta["title"] != "庭院 方案" || meta["owner_id"] != "owner-a" || calls != 1 || !bytes.Equal(response.Body.Bytes(), buf.Bytes()) {
		t.Fatalf("bad authorized metadata %+v, %d renders", meta, calls)
	}
	scope.Owners = []string{"owner-b"}
	denied := workbenchRequest(t, router, http.MethodGet, uri, nil)
	if denied.Code == 200 || denied.Header().Get("X-Document-Preview") != "" || calls != 1 {
		t.Fatal("foreign metadata or stale page returned")
	}
}

func TestPrewarmSavedWorkbenchDocumentOnlyRendersFirstPage(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	calls := make(chan documentPreviewCall, 2)
	_, svc := newDocumentPreviewFixture(t, &scope, func(ctx context.Context, _ *tracking.Service, asset tracking.Asset, page int) ([]byte, int, error) {
		calls <- documentPreviewCall{asset, page}
		return []byte("preview"), 5, nil
	})
	draft := saveDocumentPreviewDraft(t, svc, scope, "归档后预热", "application/pdf", tracking.ContentOriginWorkbench)
	prewarmWorkbenchPreviewCover(svc, scope, draft)
	select {
	case call := <-calls:
		if call.asset.ID != draft.DocumentOriginalID() || call.page != 1 {
			t.Fatal(call)
		}
	case <-time.After(time.Second):
		t.Fatal("no preview was prepared")
	}
}
