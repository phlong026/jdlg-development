package route

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

func completeTestContentIdentityPolicy() publicContentIdentityPolicy {
	return publicContentIdentityPolicy{
		auth: func(c *gin.Context) { c.Set("user_id", int64(41)); c.Next() },
		load: func(context.Context, int64) (miniprogramProfile, error) {
			return miniprogramProfile{Nickname: "测试客户", Avatar: "https://cdn.example.com/avatar.png"}, nil
		},
	}
}

func publishAccessGateFixture(t *testing.T, svc *tracking.Service, scope tracking.Scope, title string, origin string) tracking.Content {
	t.Helper()
	draft, err := svc.SaveContent(t.Context(), scope, "", tracking.Draft{
		Title: title, Body: "不可匿名泄露的正文", BodyFormat: "plain", Rights: "own", Owner: scope.Owners[0],
		ContentOrigin: origin,
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(t.Context(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(t.Context(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "access-gate-publish")
	if err != nil {
		t.Fatal(err)
	}
	return published["content"].(tracking.Content)
}

func TestPublicWorkbenchContentRequiresSignedCompleteIdentity(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	currentProfile := ""
	policy := publicContentIdentityPolicy{
		auth: func(c *gin.Context) {
			if c.GetHeader("token") == "" {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未登录"})
				return
			}
			c.Set("user_id", int64(91))
			c.Next()
		},
		load: func(_ context.Context, _ int64) (miniprogramProfile, error) {
			if currentProfile == "incomplete" {
				return miniprogramProfile{Nickname: "客户"}, nil
			}
			return miniprogramProfile{Nickname: "客户", Avatar: "https://cdn.example.com/customer.png"}, nil
		},
		verify: func(context.Context, int64) error {
			if currentProfile == "inactive" {
				return &tracking.Error{Status: http.StatusUnauthorized, Message: "账号登录状态无效"}
			}
			return nil
		},
	}
	registerPublicContentReadHandler(router.Group("/public"), svc, nil, policy)
	protected := publishAccessGateFixture(t, svc, scope, "受保护", tracking.ContentOriginWorkbench)
	path := func(content tracking.Content) string {
		return "/public/contents/" + content.ID + "/versions/" + strconv.Itoa(content.Version)
	}
	request := func(content tracking.Content, token, profile string) *httptest.ResponseRecorder {
		currentProfile = profile
		req := httptest.NewRequest(http.MethodGet, path(content), nil)
		if token != "" {
			req.Header.Set("token", token)
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}

	if out := request(protected, "", ""); out.Code != http.StatusUnauthorized || out.Header().Get("X-Content-Requires-Login") != "1" || strings.Contains(out.Body.String(), "不可匿名泄露") {
		t.Fatalf("anonymous protected content = %d headers=%v body=%s", out.Code, out.Header(), out.Body.String())
	}
	if out := request(protected, "signed", "incomplete"); out.Code != http.StatusPreconditionRequired || out.Header().Get("X-Content-Requires-Login") != "1" || !strings.Contains(out.Body.String(), `"requires_login":true`) {
		t.Fatalf("incomplete protected content = %d headers=%v body=%s", out.Code, out.Header(), out.Body.String())
	}
	if out := request(protected, "signed", "inactive"); out.Code != http.StatusUnauthorized || out.Header().Get("X-Content-Requires-Login") != "1" || strings.Contains(out.Body.String(), "不可匿名泄露") {
		t.Fatalf("inactive protected content = %d headers=%v body=%s", out.Code, out.Header(), out.Body.String())
	}
	if out := request(protected, "signed", "complete"); out.Code != http.StatusOK || !strings.Contains(out.Body.String(), `"requires_login":true`) || !strings.Contains(out.Body.String(), "不可匿名泄露") {
		t.Fatalf("complete protected content = %d %s", out.Code, out.Body.String())
	}
}

func TestBareWorkbenchMediaRequiresIdentityWhilePlatformMediaStaysPublic(t *testing.T) {
	scope := tracking.Scope{Tenant: "media-access", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
		Tenant: scope.Tenant, ContentEnabled: true,
		Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}},
	})
	protectedID := strings.Repeat("p", 32)
	platformID := strings.Repeat("o", 32)
	sharedID := strings.Repeat("s", 32)
	sharedVideoID := strings.Repeat("v", 32)
	for _, id := range []string{protectedID, platformID, sharedID, sharedVideoID} {
		kind, mime := "image", "image/jpeg"
		if id == sharedVideoID {
			kind, mime = "video", "video/mp4"
		}
		if err := svc.AddMedia(t.Context(), scope, tracking.Asset{ID: id, Kind: kind, MIME: mime, Width: 2, Height: 2, URL: "/api/v1/miniprogram/tracking/media/" + id}, scope.Owners[0]); err != nil {
			t.Fatal(err)
		}
	}
	publish := func(title, key, origin string, mediaIDs ...string) tracking.Content {
		draft, err := svc.SaveContent(t.Context(), scope, "", tracking.Draft{Title: title, Body: "正文", BodyFormat: "plain", Rights: "own", Owner: scope.Owners[0], MediaIDs: mediaIDs, ContentOrigin: origin})
		if err != nil {
			t.Fatal(err)
		}
		preview, err := svc.Preview(t.Context(), scope, draft.ID, draft.Revision)
		if err != nil {
			t.Fatal(err)
		}
		published, err := svc.Publish(t.Context(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), key)
		if err != nil {
			t.Fatal(err)
		}
		return published["content"].(tracking.Content)
	}
	publish("设计师图片", "media-access-protected", tracking.ContentOriginWorkbench, protectedID)
	publish("平台图片", "media-access-platform", "", platformID)
	platformShared := publish("平台共享素材", "media-access-platform-shared", tracking.ContentOriginPlatform, sharedID, sharedVideoID)
	publish("工作台复用素材", "media-access-workbench-shared", tracking.ContentOriginWorkbench, sharedID, sharedVideoID)
	if required, err := svc.PublicMediaRequiresLogin(t.Context(), platformID); err != nil || required {
		t.Fatalf("platform media access marker required=%v err=%v", required, err)
	}
	if required, err := svc.PublicMediaRequiresLogin(t.Context(), protectedID); err != nil || !required {
		t.Fatalf("protected media access marker required=%v err=%v", required, err)
	}
	for _, id := range []string{sharedID, sharedVideoID} {
		if required, err := svc.PublicMediaRequiresLogin(t.Context(), id); err != nil || required {
			t.Fatalf("active public publication must keep shared media public: id=%s required=%v err=%v", id, required, err)
		}
	}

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
	router.GET("/media/:id", func(c *gin.Context) {
		if requirePublicMediaIdentity(c, svc, policy) {
			c.Status(http.StatusNoContent)
		}
	})

	request := func(id, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/media/"+id, nil)
		req.Header.Set("token", token)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}
	if out := request(platformID, ""); out.Code != http.StatusNoContent {
		t.Fatalf("platform media = %d %s", out.Code, out.Body.String())
	}
	for _, id := range []string{sharedID, sharedVideoID} {
		if out := request(id, ""); out.Code != http.StatusNoContent {
			t.Fatalf("shared media with active platform publication = %d %s", out.Code, out.Body.String())
		}
	}
	if out := request(protectedID, ""); out.Code != http.StatusUnauthorized || out.Header().Get("X-Content-Requires-Login") != "1" {
		t.Fatalf("anonymous protected media = %d headers=%v body=%s", out.Code, out.Header(), out.Body.String())
	}
	if out := request(protectedID, "valid"); out.Code != http.StatusNoContent {
		t.Fatalf("identified protected media = %d %s", out.Code, out.Body.String())
	}
	if _, err := svc.Revoke(t.Context(), scope, platformShared.ID, platformShared.Revision, "平台内容撤回", "media-access-platform-shared-revoke"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{sharedID, sharedVideoID} {
		if required, err := svc.PublicMediaRequiresLogin(t.Context(), id); err != nil || !required {
			t.Fatalf("workbench-only media after platform revoke id=%s required=%v err=%v", id, required, err)
		}
		if out := request(id, ""); out.Code != http.StatusUnauthorized || out.Header().Get("X-Content-Requires-Login") != "1" {
			t.Fatalf("shared media after public revoke = %d headers=%v body=%s", out.Code, out.Header(), out.Body.String())
		}
	}
}
