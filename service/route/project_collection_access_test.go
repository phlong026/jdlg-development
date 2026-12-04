package route

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

func TestWorkbenchCollectionCardsAndNavigationStayPublicWhileBodyRequiresIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	scope := tracking.Scope{Tenant: "workbench-collection-access", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
		Tenant: scope.Tenant, ContentEnabled: true,
		Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}},
	})
	draft, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{
		Title: "设计师方案", Body: "不能匿名读取的正文", BodyFormat: "plain", Rights: "own", Owner: scope.Owners[0],
		ContentOrigin: tracking.ContentOriginWorkbench,
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(context.Background(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(context.Background(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "collection-access-content")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	platformDraft, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{
		Title: "平台公开条目", Body: "平台公开正文", BodyFormat: "plain", Rights: "own", Owner: scope.Owners[0],
	})
	if err != nil {
		t.Fatal(err)
	}
	platformPreview, err := svc.Preview(context.Background(), scope, platformDraft.ID, platformDraft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	platformPublished, err := svc.Publish(context.Background(), scope, platformDraft.ID, platformDraft.Revision, platformPreview["preview_token"].(string), "collection-access-platform-content")
	if err != nil {
		t.Fatal(err)
	}
	platform := platformPublished["content"].(tracking.Content)
	collection, err := svc.SaveProjectCollection(context.Background(), scope, "", tracking.ProjectCollectionDraft{
		Title: "客户方案合集", Owner: scope.Owners[0], IdempotencyKey: "collection-access-create",
		Items: []tracking.ProjectCollectionItemInput{
			{ContentID: content.ID, ContentVersion: content.Version},
			{ContentID: platform.ID, ContentVersion: platform.Version},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	collectionPreview, err := svc.PreviewProjectCollection(context.Background(), scope, collection.ID, collection.Revision)
	if err != nil {
		t.Fatal(err)
	}
	release, err := svc.PublishProjectCollection(context.Background(), scope, collection.ID, collection.Revision, collectionPreview.PreviewToken, "collection-access-publish")
	if err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	registerPublicProjectCollectionHandlers(router.Group("/public"), svc, nil, publicContentIdentityPolicy{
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
	base := "/public/project-collections/" + release.ID + "/versions/" + strconv.Itoa(release.Version)
	for _, path := range []string{base, base + "/items/0", base + "/items/1"} {
		anonymous := httptest.NewRecorder()
		router.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, path, nil))
		if anonymous.Code != http.StatusOK || anonymous.Header().Get("X-Content-Requires-Login") != "" || strings.Contains(anonymous.Body.String(), "不能匿名读取的正文") {
			t.Fatalf("anonymous directory/navigation %s = %d headers=%v body=%s", path, anonymous.Code, anonymous.Header(), anonymous.Body.String())
		}
	}
	for position, want := range []bool{true, false} {
		target := httptest.NewRecorder()
		router.ServeHTTP(target, httptest.NewRequest(http.MethodGet, base+"/items/"+strconv.Itoa(position), nil))
		var response struct {
			Data struct {
				RequiresLogin bool `json:"requires_login"`
			} `json:"data"`
		}
		if target.Code != http.StatusOK || json.Unmarshal(target.Body.Bytes(), &response) != nil || response.Data.RequiresLogin != want {
			t.Fatalf("navigation metadata position=%d want_login=%t: %d %s", position, want, target.Code, target.Body.String())
		}
	}
	contentPath := base + "/items/0/content"
	anonymous := httptest.NewRecorder()
	router.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, contentPath, nil))
	if anonymous.Code != http.StatusUnauthorized || anonymous.Header().Get("X-Content-Requires-Login") != "1" || strings.Contains(anonymous.Body.String(), "不能匿名读取的正文") {
		t.Fatalf("anonymous content = %d headers=%v body=%s", anonymous.Code, anonymous.Header(), anonymous.Body.String())
	}
	platformContentPath := base + "/items/1/content"
	platformAnonymous := httptest.NewRecorder()
	router.ServeHTTP(platformAnonymous, httptest.NewRequest(http.MethodGet, platformContentPath, nil))
	if platformAnonymous.Code != http.StatusOK || !strings.Contains(platformAnonymous.Body.String(), "平台公开正文") || platformAnonymous.Header().Get("X-Content-Requires-Login") != "" {
		t.Fatalf("anonymous platform content = %d headers=%v body=%s", platformAnonymous.Code, platformAnonymous.Header(), platformAnonymous.Body.String())
	}
	for _, path := range []string{base, base + "/items/0", contentPath} {
		identified := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("token", "valid")
		router.ServeHTTP(identified, request)
		if identified.Code != http.StatusOK {
			t.Fatalf("identified %s = %d %s", path, identified.Code, identified.Body.String())
		}
	}
}
