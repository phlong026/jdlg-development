package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

func publishCollectionRouteContent(t *testing.T, svc *tracking.Service, scope tracking.Scope, title, key string) tracking.Content {
	t.Helper()
	ctx := context.Background()
	draft, err := svc.SaveContent(ctx, scope, "", tracking.Draft{Title: title, Body: "已发布正文", BodyFormat: "plain", Rights: "own", Owner: scope.Owners[0]})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.Publish(ctx, scope, draft.ID, draft.Revision, preview["preview_token"].(string), key)
	if err != nil {
		t.Fatal(err)
	}
	return result["content"].(tracking.Content)
}

func newProjectCollectionRouteFixture(t *testing.T, scope *tracking.Scope) (*gin.Engine, *tracking.Service) {
	t.Helper()
	return newProjectCollectionRouteFixtureWithProfiles(t, scope, nil)
}

func newProjectCollectionRouteFixtureWithProfiles(t *testing.T, scope *tracking.Scope, profiles projectNoteProfileResolver) (*gin.Engine, *tracking.Service) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
		Tenant: "workbench", ContentEnabled: true,
		Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}},
	})
	router := gin.New()
	management := router.Group("/workbench", func(c *gin.Context) { c.Set("workbench.scope", *scope); c.Next() })
	registerProjectCollectionHandlers(management, svc, profiles)
	registerPublicProjectCollectionHandlers(router.Group("/public"), svc, profiles, publicContentIdentityPolicy{
		auth: func(c *gin.Context) { c.Set("user_id", int64(41)); c.Next() },
		load: func(context.Context, int64) (miniprogramProfile, error) {
			return miniprogramProfile{Nickname: "测试客户", Avatar: "https://cdn.example.com/avatar.png"}, nil
		},
	})
	return router, svc
}

func projectCollectionRouteData[T any](t *testing.T, recorderBody []byte) T {
	t.Helper()
	var response struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(recorderBody, &response); err != nil {
		t.Fatal(err)
	}
	return response.Data
}

func TestProjectCollectionBindingAcceptsCapacityAndKeepsStrictBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/collections", func(c *gin.Context) {
		var in tracking.ProjectCollectionDraft
		if projectCollectionBind(c, &in) {
			c.JSON(http.StatusOK, gin.H{"count": len(in.Items)})
		}
	})
	in := tracking.ProjectCollectionDraft{Title: strings.Repeat("中", 80), Description: strings.Repeat("文", 500), Owner: "owner-one", IdempotencyKey: "collection-body-limit"}
	for index := 0; index < tracking.MaxProjectCollectionItems; index++ {
		in.Items = append(in.Items, tracking.ProjectCollectionItemInput{ContentID: strings.Repeat("a", 124) + fmt.Sprintf("%04d", index), ContentVersion: 12345})
	}
	body, err := json.Marshal(in)
	if err != nil || len(body) <= 64<<10 || len(body) >= 128<<10 {
		t.Fatalf("fixture payload size=%d err=%v", len(body), err)
	}
	for _, tc := range []struct {
		name   string
		body   []byte
		status int
	}{
		{"capacity", body, http.StatusOK},
		{"unknown field", []byte(`{"title":"合集","unexpected":true}`), http.StatusBadRequest},
		{"trailing document", append(append([]byte{}, body...), []byte(` {}`)...), http.StatusBadRequest},
		{"oversized", []byte(`{"title":"` + strings.Repeat("a", 128<<10) + `"}`), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/collections", bytes.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(recorder, req)
			if recorder.Code != tc.status {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
			if tc.status == http.StatusOK && !strings.Contains(recorder.Body.String(), `"count":500`) {
				t.Fatalf("items were truncated: %s", recorder.Body.String())
			}
		})
	}
}

func TestProjectCollectionRoutesManagePublishAndPublicFixedItem(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	first := publishCollectionRouteContent(t, svc, scope, "案例甲", "route-collection-content-a")
	second := publishCollectionRouteContent(t, svc, scope, "案例乙", "route-collection-content-b")

	candidates := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/candidates?limit=20", nil)
	if candidates.Code != http.StatusOK || !strings.Contains(candidates.Body.String(), first.ID) || !strings.Contains(candidates.Body.String(), second.ID) {
		t.Fatalf("candidates=%d %s", candidates.Code, candidates.Body.String())
	}
	createdRec := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections", tracking.ProjectCollectionDraft{
		Title: "精选合集", Owner: "owner-a", IdempotencyKey: "route-collection-create",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: second.ID, ContentVersion: 1}, {ContentID: first.ID, ContentVersion: 1}},
	})
	if createdRec.Code != http.StatusOK {
		t.Fatal(createdRec.Code, createdRec.Body.String())
	}
	created := projectCollectionRouteData[tracking.ProjectCollection](t, createdRec.Body.Bytes())
	if created.ID == "" || len(created.Items) != 2 || created.Items[0].ContentID != second.ID {
		t.Fatalf("created=%#v", created)
	}
	listed := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections?limit=20", nil)
	opened := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+created.ID, nil)
	if listed.Code != http.StatusOK || opened.Code != http.StatusOK || !strings.Contains(listed.Body.String(), created.ID) {
		t.Fatalf("list=%d %s open=%d %s", listed.Code, listed.Body.String(), opened.Code, opened.Body.String())
	}
	previewRec := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections/"+created.ID+"/preview", map[string]any{"expected_revision": created.Revision})
	if previewRec.Code != http.StatusOK {
		t.Fatal(previewRec.Code, previewRec.Body.String())
	}
	preview := projectCollectionRouteData[tracking.ProjectCollectionPreview](t, previewRec.Body.Bytes())
	publishedRec := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections/"+created.ID+"/publish", map[string]any{
		"expected_revision": created.Revision, "preview_token": preview.PreviewToken, "idempotency_key": "route-collection-publish",
	})
	if publishedRec.Code != http.StatusOK {
		t.Fatal(publishedRec.Code, publishedRec.Body.String())
	}
	published := projectCollectionRouteData[tracking.PublishedProjectCollection](t, publishedRec.Body.Bytes())
	publicPath := "/public/project-collections/" + created.ID + "/versions/" + strconv.Itoa(published.Version)
	publicRec := workbenchRequest(t, router, http.MethodGet, publicPath, nil)
	targetRec := workbenchRequest(t, router, http.MethodGet, publicPath+"/items/0", nil)
	contentRec := workbenchRequest(t, router, http.MethodGet, publicPath+"/items/0/content", nil)
	if publicRec.Code != http.StatusOK || targetRec.Code != http.StatusOK || contentRec.Code != http.StatusOK ||
		!strings.Contains(targetRec.Body.String(), second.ID) || !strings.Contains(targetRec.Body.String(), "collection_id") || strings.Contains(targetRec.Body.String(), "st=") ||
		!strings.Contains(contentRec.Body.String(), "已发布正文") {
		t.Fatalf("public=%d %s target=%d %s content=%d %s", publicRec.Code, publicRec.Body.String(), targetRec.Code, targetRec.Body.String(), contentRec.Code, contentRec.Body.String())
	}
	if invalid := workbenchRequest(t, router, http.MethodGet, publicPath+"/items/not-a-position", nil); invalid.Code != http.StatusNotFound {
		t.Fatalf("invalid position opened first item: %d %s", invalid.Code, invalid.Body.String())
	}

	if _, err := svc.Revoke(context.Background(), scope, second.ID, second.Revision, "撤回来源", "route-collection-source-revoke"); err != nil {
		t.Fatal(err)
	}
	publicRec = workbenchRequest(t, router, http.MethodGet, publicPath, nil)
	targetRec = workbenchRequest(t, router, http.MethodGet, publicPath+"/items/0", nil)
	contentRec = workbenchRequest(t, router, http.MethodGet, publicPath+"/items/0/content", nil)
	if publicRec.Code != http.StatusOK || strings.Contains(publicRec.Body.String(), "案例乙") || targetRec.Code != http.StatusNotFound || contentRec.Code != http.StatusNotFound {
		t.Fatalf("revoked public=%d %s target=%d %s content=%d %s", publicRec.Code, publicRec.Body.String(), targetRec.Code, targetRec.Body.String(), contentRec.Code, contentRec.Body.String())
	}
}

func TestProjectCollectionChapterRoutesKeepScopeAndReportWithdrawal(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	ctx := context.Background()
	work := publishCollectionRouteContent(t, svc, scope, "案例", "book-route-source")
	root, err := svc.SaveProjectCollection(ctx, scope, "", tracking.ProjectCollectionDraft{
		Title: "整册", Owner: scope.Owners[0], IdempotencyKey: "book-route-root",
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := svc.SaveProjectCollection(ctx, scope, "", tracking.ProjectCollectionDraft{
		Title: "第一章", Owner: scope.Owners[0], IdempotencyKey: "book-route-chapter", ParentID: &root.ID,
		Items: []tracking.ProjectCollectionItemInput{{ContentID: work.ID, ContentVersion: work.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	edit := "/workbench/project-collections/" + root.ID
	input := map[string]any{"expected_revision": root.Revision, "chapter_ids": []string{child.ID}}
	scope.Actor++
	foreign := workbenchRequest(t, router, http.MethodPost, edit+"/chapters/preview", input)
	if foreign.Code != http.StatusNotFound || strings.Contains(foreign.Body.String(), "第一章") {
		t.Fatalf("other actor preview: %d %s", foreign.Code, foreign.Body.String())
	}
	scope.Actor--
	previewReply := workbenchRequest(t, router, http.MethodPost, edit+"/chapters/preview", input)
	if previewReply.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", previewReply.Code, previewReply.Body.String())
	}
	preview := projectCollectionRouteData[tracking.ProjectCollectionPreview](t, previewReply.Body.Bytes())
	confirm := map[string]any{"expected_revision": root.Revision, "preview_token": preview.PreviewToken, "idempotency_key": "book-route-confirm"}
	if wrong := workbenchRequest(t, router, http.MethodPost, edit+"/publish", confirm); wrong.Code < 400 {
		t.Fatalf("flat entry accepted chapter token: %s", wrong.Body.String())
	}
	published := workbenchRequest(t, router, http.MethodPost, edit+"/chapters/publish", confirm)
	if published.Code != http.StatusOK {
		t.Fatalf("publication: %d %s", published.Code, published.Body.String())
	}
	book := projectCollectionRouteData[tracking.PublishedProjectCollection](t, published.Body.Bytes())
	public := "/public/project-collections/" + root.ID + "/versions/" + strconv.Itoa(book.Version)
	read := workbenchRequest(t, router, http.MethodGet, public, nil)
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), "第一章") || strings.Contains(read.Body.String(), "chapter_sources") {
		t.Fatalf("public book: %d %s", read.Code, read.Body.String())
	}
	if _, err := svc.RevokeProjectCollection(ctx, scope, root.ID, book.Revision, "确认撤回", "book-route-revoke"); err != nil {
		t.Fatal(err)
	}
	retracted := workbenchRequest(t, router, http.MethodGet, public, nil)
	if retracted.Code != http.StatusNotFound || !strings.Contains(retracted.Body.String(), "project_collection_withdrawn") {
		t.Fatalf("withdrawn book: %d %s", retracted.Code, retracted.Body.String())
	}
}

func TestPublishedProjectCollectionMediaSupportsHeadRangeAndRevocation(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	mediaDir := t.TempDir()
	t.Setenv("TRACKING_MEDIA_DIR", mediaDir)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	video := []byte("0123456789abcdef")
	mediaID := strings.Repeat("c", 32)
	imageID := strings.Repeat("i", 32)
	if err := os.WriteFile(filepath.Join(mediaDir, mediaID), video, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.AddMedia(context.Background(), scope, tracking.Asset{ID: mediaID, Kind: "video", MIME: "video/mp4", Width: 1280, Height: 720, URL: "/api/v1/miniprogram/tracking/media/" + mediaID}, "owner-a"); err != nil {
		t.Fatal(err)
	}
	picture := image.NewGray(image.Rect(0, 0, 2048, 1536))
	rand.New(rand.NewSource(65)).Read(picture.Pix)
	var originalImage bytes.Buffer
	if err := jpeg.Encode(&originalImage, picture, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, imageID), originalImage.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.AddMedia(context.Background(), scope, tracking.Asset{ID: imageID, Kind: "image", MIME: "image/jpeg", Width: 2048, Height: 1536, URL: "/api/v1/miniprogram/tracking/media/" + imageID}, "owner-a"); err != nil {
		t.Fatal(err)
	}
	draft, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{Title: "合集视频", Body: "视频正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a", MediaIDs: []string{mediaID, imageID}})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(context.Background(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	publishedResult, err := svc.Publish(context.Background(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "collection-media-source-publish")
	if err != nil {
		t.Fatal(err)
	}
	source := publishedResult["content"].(tracking.Content)
	collection, err := svc.SaveProjectCollection(context.Background(), scope, "", tracking.ProjectCollectionDraft{
		Title: "视频合集", Owner: "owner-a", IdempotencyKey: "collection-media-create",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: source.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	collectionPreview, err := svc.PreviewProjectCollection(context.Background(), scope, collection.ID, collection.Revision)
	if err != nil {
		t.Fatal(err)
	}
	publishedCollection, err := svc.PublishProjectCollection(context.Background(), scope, collection.ID, collection.Revision, collectionPreview.PreviewToken, "collection-media-publish")
	if err != nil {
		t.Fatal(err)
	}
	mediaPath := "/public/project-collections/" + collection.ID + "/versions/" + strconv.Itoa(publishedCollection.Version) + "/items/0/media/" + mediaID
	imagePath := "/public/project-collections/" + collection.ID + "/versions/" + strconv.Itoa(publishedCollection.Version) + "/items/0/media/" + imageID

	previewImage := httptest.NewRecorder()
	router.ServeHTTP(previewImage, httptest.NewRequest(http.MethodGet, imagePath+"?variant=preview", nil))
	previewConfig, decodeErr := jpeg.DecodeConfig(bytes.NewReader(previewImage.Body.Bytes()))
	if previewImage.Code != http.StatusOK || decodeErr != nil || previewConfig.Width != 1280 || previewConfig.Height != 960 || previewImage.Body.Len() >= originalImage.Len() {
		t.Fatalf("collection preview=%d config=%+v error=%v bytes=%d/%d", previewImage.Code, previewConfig, decodeErr, previewImage.Body.Len(), originalImage.Len())
	}
	t.Logf("collection preview reduced %d-byte 2048x1536 JPEG to %d-byte 1280x960 JPEG", originalImage.Len(), previewImage.Body.Len())
	originalImageResponse := httptest.NewRecorder()
	router.ServeHTTP(originalImageResponse, httptest.NewRequest(http.MethodGet, imagePath, nil))
	if originalImageResponse.Code != http.StatusOK || !bytes.Equal(originalImageResponse.Body.Bytes(), originalImage.Bytes()) {
		t.Fatalf("collection original=%d bytes=%d/%d", originalImageResponse.Code, originalImageResponse.Body.Len(), originalImage.Len())
	}

	headResponse := httptest.NewRecorder()
	router.ServeHTTP(headResponse, httptest.NewRequest(http.MethodHead, mediaPath, nil))
	if headResponse.Code != http.StatusOK || headResponse.Body.Len() != 0 || headResponse.Header().Get("Content-Length") != strconv.Itoa(len(video)) {
		t.Fatalf("anonymous HEAD=%d length=%q body=%q", headResponse.Code, headResponse.Header().Get("Content-Length"), headResponse.Body.String())
	}
	rangeRequest := httptest.NewRequest(http.MethodGet, mediaPath, nil)
	rangeRequest.Header.Set("Range", "bytes=4-7")
	rangeResponse := httptest.NewRecorder()
	router.ServeHTTP(rangeResponse, rangeRequest)
	if rangeResponse.Code != http.StatusPartialContent || !bytes.Equal(rangeResponse.Body.Bytes(), video[4:8]) || rangeResponse.Header().Get("Content-Range") == "" {
		t.Fatalf("anonymous Range=%d headers=%v body=%q", rangeResponse.Code, rangeResponse.Header(), rangeResponse.Body.String())
	}

	if _, err = svc.Revoke(context.Background(), scope, source.ID, source.Revision, "撤回视频", "collection-media-source-revoke"); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(method, mediaPath, nil))
		if response.Code != http.StatusNotFound {
			t.Fatalf("revoked %s=%d body=%q", method, response.Code, response.Body.String())
		}
	}
}

func TestProjectCollectionGeneralDeleteRoute(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	source := publishCollectionRouteContent(t, svc, scope, "删除来源", "route-collection-delete-source")
	createdRec := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections", tracking.ProjectCollectionDraft{Title: "待删除合集", Owner: "owner-a", IdempotencyKey: "route-collection-delete-create", Items: []tracking.ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: 1}}})
	created := projectCollectionRouteData[tracking.ProjectCollection](t, createdRec.Body.Bytes())
	deleted := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections/"+created.ID+"/delete", map[string]any{"expected_revision": created.Revision})
	if deleted.Code != http.StatusOK {
		t.Fatal(deleted.Code, deleted.Body.String())
	}
}

func TestProjectCollectionManagementRoutesKeepActorAndOwnerScope(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	source := publishCollectionRouteContent(t, svc, scope, "隔离案例", "route-collection-isolation-source")
	createdRec := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections", tracking.ProjectCollectionDraft{
		Title: "隔离合集", Owner: "owner-a", IdempotencyKey: "route-collection-isolation-create",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: 1}},
	})
	created := projectCollectionRouteData[tracking.ProjectCollection](t, createdRec.Body.Bytes())

	scope.Actor = 12
	if rec := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+created.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign actor read=%d %s", rec.Code, rec.Body.String())
	}
	scope.Actor = 11
	scope.Owners = []string{"owner-b"}
	if rec := workbenchRequest(t, router, http.MethodPatch, "/workbench/project-collections/"+created.ID, tracking.ProjectCollectionDraft{Title: "越权", Owner: "owner-b", ExpectedRevision: created.Revision, Items: []tracking.ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: 1}}}); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign owner write=%d %s", rec.Code, rec.Body.String())
	}
}

func TestCollectionCandidatesIntersectRequestedOwnerWithGrantedOwners(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a", "owner-b"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	a := scope
	a.Owners = []string{"owner-a"}
	b := scope
	b.Owners = []string{"owner-b"}
	first := publishCollectionRouteContent(t, svc, a, "个人作品", "owner-candidate-a")
	second := publishCollectionRouteContent(t, svc, b, "公司作品", "owner-candidate-b")
	response := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/candidates?owner=owner-a", nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), first.ID) || strings.Contains(response.Body.String(), second.ID) {
		t.Fatalf("owner filter: %d %s", response.Code, response.Body.String())
	}
	denied := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/candidates?owner=foreign-owner", nil)
	if denied.Code != 403 {
		t.Fatalf("foreign owner: %d %s", denied.Code, denied.Body.String())
	}
}

func TestPublicProjectCollectionContentKeepsStandaloneAuthorAndReadAvailability(t *testing.T) {
	for _, test := range []struct {
		name         string
		profileError error
	}{
		{name: "author available"},
		{name: "profile directory unavailable", profileError: errors.New("profile directory unavailable")},
	} {
		t.Run(test.name, func(t *testing.T) {
			scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
			profiles := func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
				if len(ids) != 1 || ids[0] != scope.Actor {
					t.Fatalf("author profile IDs = %#v", ids)
				}
				return map[int64]model.UserProfilePresentation{11: {UserID: 11, Nickname: "陈设计师", Avatar: "https://cdn.example.com/author.png"}}, test.profileError
			}
			router, svc := newProjectCollectionRouteFixtureWithProfiles(t, &scope, profiles)
			registerPublicContentReadHandler(router.Group("/public"), svc, profiles, completeTestContentIdentityPolicy())
			source := publishCollectionRouteContent(t, svc, scope, "真实作者的作品", "collection-author-content")
			ctx := context.Background()
			collection, err := svc.SaveProjectCollection(ctx, scope, "", tracking.ProjectCollectionDraft{
				Title: "作者合集", Owner: "owner-a", IdempotencyKey: "collection-author-create",
				Items: []tracking.ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: source.Version}},
			})
			if err != nil {
				t.Fatal(err)
			}
			preview, err := svc.PreviewProjectCollection(ctx, scope, collection.ID, collection.Revision)
			if err != nil {
				t.Fatal(err)
			}
			published, err := svc.PublishProjectCollection(ctx, scope, collection.ID, collection.Revision, preview.PreviewToken, "collection-author-publish")
			if err != nil {
				t.Fatal(err)
			}
			paths := []string{
				"/public/contents/" + source.ID + "/versions/" + strconv.Itoa(source.Version),
				"/public/project-collections/" + collection.ID + "/versions/" + strconv.Itoa(published.Version) + "/items/0/content",
			}
			for _, path := range paths {
				response := workbenchRequest(t, router, http.MethodGet, path, nil)
				if response.Code != http.StatusOK {
					t.Fatalf("read %s = %d %s", path, response.Code, response.Body.String())
				}
				content := projectCollectionRouteData[tracking.Content](t, response.Body.Bytes())
				if content.ID != source.ID || content.Body != source.Body {
					t.Fatalf("read %s changed content: %#v", path, content)
				}
				if test.profileError == nil {
					if content.Author == nil || content.Author.DisplayName != "陈设计师" || content.Author.Avatar != "https://cdn.example.com/author.png" {
						t.Fatalf("read %s lost author: %#v", path, content.Author)
					}
				} else if content.Author != nil {
					t.Fatalf("read %s fabricated author after profile failure: %#v", path, content.Author)
				}
				if strings.Contains(response.Body.String(), "creator_id") {
					t.Fatalf("read %s exposed internal creator: %s", path, response.Body.String())
				}
			}
		})
	}
}

func TestCollectionCandidateSearchKeepsOwnerAndPublishedVersion(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a", "owner-b"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	first := publishCollectionRouteContent(t, svc, tracking.Scope{Tenant: scope.Tenant, Actor: scope.Actor, Owners: []string{"owner-a"}, Manage: true}, "Roof Design", "collection-search-a")
	_ = publishCollectionRouteContent(t, svc, tracking.Scope{Tenant: scope.Tenant, Actor: scope.Actor, Owners: []string{"owner-b"}, Manage: true}, "Roof Plan", "collection-search-b")
	_ = publishCollectionRouteContent(t, svc, tracking.Scope{Tenant: scope.Tenant, Actor: scope.Actor, Owners: []string{"owner-a"}, Manage: true}, "Garden Plan", "collection-search-c")
	get := func(query string) *httptest.ResponseRecorder {
		return workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/candidates?"+query, nil)
	}
	response := get("q=Roof&owner=owner-a&limit=20")
	page := projectCollectionRouteData[tracking.NativeReferenceCandidatePage](t, response.Body.Bytes())
	if response.Code != 200 || len(page.Items) != 1 || page.Items[0].ContentID != first.ID || page.Items[0].ContentVersion != first.Version {
		t.Fatalf("incorrect search page: %d %s", response.Code, response.Body)
	}
	if got := get("q=Roof&owner=owner-foreign"); got.Code != 403 {
		t.Fatalf("foreign owner query returned %d", got.Code)
	}
	if got := get("q=" + strings.Repeat("x", 101) + "&owner=owner-a"); got.Code != 400 {
		t.Fatalf("oversized query returned %d", got.Code)
	}
}

func TestCollectionCandidateSearchMatchesPublishedTitleAfterDraftRename(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	ctx := context.Background()
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	first := publishCollectionRouteContent(t, svc, scope, "Roof First", "collection-published-title-a")
	second := publishCollectionRouteContent(t, svc, scope, "Roof Second", "collection-published-title-b")
	draft, err := svc.SaveContent(ctx, scope, first.ID, tracking.Draft{
		Title: "Unpublished Patio", Body: "原作品的新草稿", BodyFormat: "plain",
		Owner: "owner-a", Rights: "own", Revision: first.Revision,
	})
	if err != nil || draft.Title == first.Title {
		t.Fatalf("could not change the draft title: %v", err)
	}

	get := func(q, cursor string) tracking.NativeReferenceCandidatePage {
		query := "/workbench/project-collections/candidates?limit=1&owner=owner-a&q=" + q
		if cursor != "" {
			query += "&cursor=" + cursor
		}
		response := workbenchRequest(t, router, http.MethodGet, query, nil)
		if response.Code != 200 {
			t.Fatalf("search: %d %s", response.Code, response.Body)
		}
		return projectCollectionRouteData[tracking.NativeReferenceCandidatePage](t, response.Body.Bytes())
	}
	found := make(map[string]tracking.NativeReferenceTarget)
	for cursor, pageIndex := "", 0; pageIndex < 2; pageIndex++ {
		page := get("Roof", cursor)
		if len(page.Items) != 1 {
			t.Fatalf("published title search page %d: %+v", pageIndex, page)
		}
		found[page.Items[0].ContentID] = page.Items[0]
		cursor = page.NextCursor
		if pageIndex == 0 && cursor == "" {
			t.Fatal("lost cursor to the remaining candidate")
		}
	}
	if found[first.ID].Title != first.Title || found[first.ID].ContentVersion != first.Version ||
		found[second.ID].Title != second.Title || found[second.ID].ContentVersion != second.Version {
		t.Fatalf("search returned mutable draft data: %+v", found)
	}
	if result := get("Patio", ""); len(result.Items) != 0 || result.NextCursor != "" {
		t.Fatalf("private draft appeared in published search: %+v", result)
	}
}
