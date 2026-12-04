package route

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

type publishedCollectionCoverFixture struct {
	collection tracking.PublishedProjectCollection
	content    tracking.Content
	mediaPath  string
	source     []byte
}

func newPublishedCollectionCoverRouter(t *testing.T, scope tracking.Scope) (*gin.Engine, *tracking.Service, *testPrivateObjects) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
		Tenant: scope.Tenant, ContentEnabled: true,
		Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}},
	})
	source := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects = source
	svc.CoverObjects = &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	router := gin.New()
	router.GET("/public/project-collections/:id/versions/:version/items/:position/media/:media/cover", func(c *gin.Context) {
		servePublishedProjectCollectionItemCover(c, svc)
	})
	router.GET("/public/media/:id/cover", func(c *gin.Context) {
		serveWorkbenchCover(c, svc, nil)
	})
	return router, svc, source
}

func publishCollectionCoverFixture(t *testing.T, svc *tracking.Service, objects *testPrivateObjects, scope tracking.Scope, suffix string, kind string, mime string, data []byte, origins ...string) publishedCollectionCoverFixture {
	t.Helper()
	mediaID := strings.Repeat(suffix, 32)
	asset := tracking.Asset{ID: mediaID, Kind: kind, MIME: mime, URL: "/api/v1/miniprogram/tracking/media/" + mediaID}
	if kind == "image" {
		asset.Width, asset.Height = 1400, 1000
	}
	if err := svc.AddMedia(context.Background(), scope, asset, scope.Owners[0]); err != nil {
		t.Fatal(err)
	}
	if err := objects.Put(context.Background(), scope.Tenant, mediaID, data, mime); err != nil {
		t.Fatal(err)
	}
	body := "正文"
	bodyFormat := "plain"
	coverID := ""
	if kind == "image" {
		bodyFormat = "article_v2"
		bodyBytes, _ := json.Marshal(map[string]any{"schema": 1, "presentation": "gallery", "blocks": []map[string]string{{"kind": "image", "media_id": mediaID}}})
		body, coverID = string(bodyBytes), mediaID
	}
	origin := ""
	if len(origins) == 1 {
		origin = origins[0]
	}
	draft, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{Title: "合集封面" + suffix, Body: body, BodyFormat: bodyFormat, Rights: "own", Owner: scope.Owners[0], CoverID: coverID, MediaIDs: []string{mediaID}, ContentOrigin: origin})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(context.Background(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(context.Background(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "cover-source-"+suffix)
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	collection, err := svc.SaveProjectCollection(context.Background(), scope, "", tracking.ProjectCollectionDraft{Title: "封面合集" + suffix, Owner: scope.Owners[0], IdempotencyKey: "cover-collection-create-" + suffix, Items: []tracking.ProjectCollectionItemInput{{ContentID: content.ID, ContentVersion: content.Version}}})
	if err != nil {
		t.Fatal(err)
	}
	collectionPreview, err := svc.PreviewProjectCollection(context.Background(), scope, collection.ID, collection.Revision)
	if err != nil {
		t.Fatal(err)
	}
	publishedCollection, err := svc.PublishProjectCollection(context.Background(), scope, collection.ID, collection.Revision, collectionPreview.PreviewToken, "cover-collection-publish-"+suffix)
	if err != nil {
		t.Fatal(err)
	}
	path := "/public/project-collections/" + collection.ID + "/versions/" + strconv.Itoa(publishedCollection.Version) + "/items/0/media/" + mediaID + "/cover"
	return publishedCollectionCoverFixture{collection: publishedCollection, content: content, mediaPath: path, source: data}
}

func TestWorkbenchCollectionOriginalMediaRequiresIdentityButCoverStaysPublic(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench-cover-access", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc, objects := newPublishedCollectionCoverRouter(t, scope)
	picture := image.NewGray(image.Rect(0, 0, 16, 16))
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, picture, nil); err != nil {
		t.Fatal(err)
	}
	fixture := publishCollectionCoverFixture(t, svc, objects, scope, "z", "image", "image/jpeg", encoded.Bytes(), tracking.ContentOriginWorkbench)
	policy := publicContentIdentityPolicy{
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
	}
	router := gin.New()
	registerPublicProjectCollectionHandlers(router.Group("/public"), svc, nil, policy)
	originalPath := strings.TrimSuffix(fixture.mediaPath, "/cover")

	original := httptest.NewRecorder()
	router.ServeHTTP(original, httptest.NewRequest(http.MethodGet, originalPath, nil))
	if original.Code != http.StatusUnauthorized || original.Header().Get("X-Content-Requires-Login") != "1" || bytes.Contains(original.Body.Bytes(), fixture.source) {
		t.Fatalf("anonymous original = %d headers=%v bytes=%d", original.Code, original.Header(), original.Body.Len())
	}
	cover := httptest.NewRecorder()
	router.ServeHTTP(cover, httptest.NewRequest(http.MethodGet, fixture.mediaPath, nil))
	if cover.Code != http.StatusOK || cover.Header().Get("Content-Type") != "image/jpeg" || cover.Body.Len() == 0 {
		t.Fatalf("public cover = %d headers=%v bytes=%d", cover.Code, cover.Header(), cover.Body.Len())
	}
}

func TestPublishedProjectCollectionCoverReturnsBoundedJPEGAndRechecksRevocation(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc, objects := newPublishedCollectionCoverRouter(t, scope)
	picture := image.NewGray(image.Rect(0, 0, 1400, 1000))
	rand.New(rand.NewSource(47)).Read(picture.Pix)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, picture, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	fixture := publishCollectionCoverFixture(t, svc, objects, scope, "a", "image", "image/jpeg", encoded.Bytes())

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fixture.mediaPath, nil))
	config, err := jpeg.DecodeConfig(bytes.NewReader(response.Body.Bytes()))
	if response.Code != http.StatusOK || err != nil || config.Width != 480 || config.Height != 480 || response.Body.Len() >= len(fixture.source) {
		t.Fatalf("cover status=%d config=%+v decode=%v sizes=%d/%d", response.Code, config, err, response.Body.Len(), len(fixture.source))
	}
	if response.Header().Get("Cache-Control") != "private, no-cache" || response.Header().Get("Content-Type") != "image/jpeg" || response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("cover headers=%v", response.Header())
	}

	etag := response.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected cover ETag")
	}
	req := httptest.NewRequest(http.MethodGet, fixture.mediaPath, nil)
	req.Header.Set("If-None-Match", etag)
	cached := httptest.NewRecorder()
	router.ServeHTTP(cached, req)
	if cached.Code != 304 || cached.Body.Len() != 0 {
		t.Fatalf("unmodified cover status=%d bytes=%d", cached.Code, cached.Body.Len())
	}

	// Compression at the public proxy weakens an otherwise identical ETag.
	req.Header.Set("If-None-Match", "W/"+etag)
	cached = httptest.NewRecorder()
	router.ServeHTTP(cached, req)
	if cached.Code != http.StatusNotModified || cached.Body.Len() != 0 {
		t.Fatalf("proxy-revalidated thumbnail status=%d bytes=%d", cached.Code, cached.Body.Len())
	}

	standalonePath := "/public/media/" + strings.Repeat("a", 32) + "/cover"
	standalone := httptest.NewRecorder()
	router.ServeHTTP(standalone, httptest.NewRequest(http.MethodGet, standalonePath, nil))
	if standalone.Code != 200 || !bytes.Equal(standalone.Body.Bytes(), response.Body.Bytes()) {
		t.Fatalf("public work thumbnail mismatched: %d", standalone.Code)
	}
	if _, err = svc.Revoke(context.Background(), scope, fixture.content.ID, fixture.content.Revision, "撤回来源", "cover-source-revoke-a"); err != nil {
		t.Fatal(err)
	}
	revoked := httptest.NewRecorder()
	router.ServeHTTP(revoked, req)
	if revoked.Code != http.StatusNotFound || revoked.Header().Get("Content-Type") == "image/jpeg" {
		t.Fatalf("revoked source leaked cover status=%d body=%q", revoked.Code, revoked.Body.String())
	}

	standalone = httptest.NewRecorder()
	standaloneReq := httptest.NewRequest(http.MethodGet, standalonePath, nil)
	standaloneReq.Header.Set("If-None-Match", etag)
	router.ServeHTTP(standalone, standaloneReq)
	if standalone.Code != 404 {
		t.Fatalf("revoked public cover status=%d", standalone.Code)
	}

	second := publishCollectionCoverFixture(t, svc, objects, scope, "b", "image", "image/jpeg", encoded.Bytes())
	if _, err = svc.RevokeProjectCollection(context.Background(), scope, second.collection.ID, second.collection.Revision, "撤回合集", "cover-collection-revoke-b"); err != nil {
		t.Fatal(err)
	}
	collectionRevoked := httptest.NewRecorder()
	router.ServeHTTP(collectionRevoked, httptest.NewRequest(http.MethodGet, second.mediaPath, nil))
	if collectionRevoked.Code != http.StatusNotFound || collectionRevoked.Header().Get("Content-Type") == "image/jpeg" {
		t.Fatalf("revoked collection leaked cover status=%d body=%q", collectionRevoked.Code, collectionRevoked.Body.String())
	}
}

func TestPublishedProjectCollectionCoverRejectsDeclaredNonImageWithoutOriginalFallback(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc, objects := newPublishedCollectionCoverRouter(t, scope)
	fixture := publishCollectionCoverFixture(t, svc, objects, scope, "c", "video", "video/mp4", []byte("original-video-bytes"))
	reads := objects.gets
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fixture.mediaPath, nil))
	if response.Code != http.StatusNotFound || response.Body.Len() != 0 || objects.gets != reads {
		t.Fatalf("non-image fallback status=%d body=%q source_reads=%d", response.Code, response.Body.String(), objects.gets-reads)
	}
}
