package route

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

func contentInteractionRouteFixture(t *testing.T) (*gin.Engine, *tracking.Service, tracking.Content) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	scope := tracking.Scope{Tenant: "interaction-route", Actor: 7, Owners: []string{"owner-a"}, Manage: true}
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
		Tenant: "interaction-route", Enabled: true, ContentEnabled: true, DefaultOwner: "owner-a", ConsentVersion: "v1",
		Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}},
	})
	ctx := context.Background()
	draft, err := svc.SaveContent(ctx, scope, "", tracking.Draft{Title: "公开笔记", Body: "正文", Rights: "own", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(ctx, scope, draft.ID, draft.Revision, preview["preview_token"].(string), "interaction-route-publish")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	profiles := projectNoteProfileResolver(func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		out := map[int64]model.UserProfilePresentation{}
		for _, id := range ids {
			out[id] = model.UserProfilePresentation{UserID: id, Nickname: "用户甲", Avatar: "https://example.com/avatar.png", IdentityType: "设计师"}
		}
		return out, nil
	})
	h := contentInteractionHandler{service: svc, profiles: profiles}
	router := gin.New()
	base := router.Group("/api/v1/miniprogram/tracking/contents/:id/versions/:version/interactions", func(c *gin.Context) {
		if value := c.GetHeader("test-user"); value == "11" {
			c.Set("user_id", int64(11))
		}
		c.Next()
	})
	base.GET("", h.get)
	base.POST("/comments", h.addComment)
	base.POST("/like", h.setLike)
	base.POST("/favorite", h.setFavorite)
	base.DELETE("/comments/:comment_id", h.deleteComment)
	return router, svc, content
}

func TestContentCommentProfilesSanitizeAvatarAndDegradeNonCriticalLookup(t *testing.T) {
	comment := tracking.ContentComment{ID: "comment-001", Text: "评论正文", ActorID: 11}
	for _, avatar := range []string{"wxfile://private-avatar", "http://127.0.0.1/private.png"} {
		h := contentInteractionHandler{profiles: func(context.Context, []int64) (map[int64]model.UserProfilePresentation, error) {
			return map[int64]model.UserProfilePresentation{11: {Nickname: "公开昵称", Avatar: avatar}}, nil
		}}
		got := h.presentComments(context.Background(), []tracking.ContentComment{comment})
		if len(got) != 1 || got[0].Author.Nickname != "公开昵称" || got[0].Author.Avatar != "" {
			t.Fatalf("unsafe avatar %q escaped: %#v", avatar, got)
		}
	}

	h := contentInteractionHandler{profiles: func(context.Context, []int64) (map[int64]model.UserProfilePresentation, error) {
		return nil, errors.New("profile projection unavailable")
	}}
	got := h.presentComments(context.Background(), []tracking.ContentComment{comment})
	if len(got) != 1 || got[0].Text != comment.Text || got[0].Author.Nickname != "微信用户" || got[0].Author.Avatar != "" {
		t.Fatalf("non-critical profile failure hid the interaction: %#v", got)
	}
}

func TestContentInteractionRoutesProjectOnlyPublicProfile(t *testing.T) {
	router, _, content := contentInteractionRouteFixture(t)
	path := "/api/v1/miniprogram/tracking/contents/" + content.ID + "/versions/1/interactions"

	comment := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path+"/comments", strings.NewReader(`{"text":"这套设计很实用"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("test-user", "11")
	router.ServeHTTP(comment, req)
	if comment.Code != http.StatusOK {
		t.Fatal(comment.Code, comment.Body.String())
	}
	if strings.Contains(comment.Body.String(), "actor_id") || strings.Contains(comment.Body.String(), "user_id") || !strings.Contains(comment.Body.String(), "用户甲") || !strings.Contains(comment.Body.String(), "avatar.png") {
		t.Fatalf("comment presentation leaked or omitted profile: %s", comment.Body.String())
	}

	get := httptest.NewRecorder()
	router.ServeHTTP(get, httptest.NewRequest(http.MethodGet, path+"?limit=20", nil))
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), `"comment_count":1`) || !strings.Contains(get.Body.String(), `"liked":false`) {
		t.Fatalf("anonymous GET = %d %s", get.Code, get.Body.String())
	}
	if strings.Contains(get.Body.String(), "identity_type") || strings.Contains(get.Body.String(), "actor_id") || strings.Contains(get.Body.String(), "user_id") {
		t.Fatalf("private profile fields leaked: %s", get.Body.String())
	}
}

func TestContentInteractionRoutesUseExplicitIdempotentState(t *testing.T) {
	router, _, content := contentInteractionRouteFixture(t)
	path := "/api/v1/miniprogram/tracking/contents/" + content.ID + "/versions/1/interactions"
	for _, endpoint := range []string{"like", "favorite"} {
		for i := 0; i < 2; i++ {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path+"/"+endpoint, strings.NewReader(`{"active":true}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("test-user", "11")
			router.ServeHTTP(w, req)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"active":true`) || !strings.Contains(w.Body.String(), `"count":1`) {
				t.Fatalf("%s replay = %d %s", endpoint, w.Code, w.Body.String())
			}
		}
		missing := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path+"/"+endpoint, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("test-user", "11")
		router.ServeHTTP(missing, req)
		if missing.Code != http.StatusBadRequest {
			t.Fatalf("%s accepted missing active: %d %s", endpoint, missing.Code, missing.Body.String())
		}
	}
}

func TestContentInteractionProductionRoutesRequireAuthenticationForWrites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{Tenant: "route-auth", ContentEnabled: true})
	registerContentInteractionRoutes(router.Group("/api/v1/miniprogram/tracking"), svc, &model.UserModel{}, nil, nil)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/miniprogram/tracking/contents/content-001/versions/1/interactions/like", strings.NewReader(`{"active":true}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned write = %d %s", w.Code, w.Body.String())
	}

	registered := false
	for _, route := range router.Routes() {
		if route.Method == http.MethodDelete && strings.HasSuffix(route.Path, "/interactions/comments/:comment_id") {
			registered = true
		}
	}
	if !registered {
		encoded, _ := json.Marshal(router.Routes())
		t.Fatalf("comment deletion route missing: %s", encoded)
	}
}

func TestContentInteractionRegistrationDoesNotCachePersonalStateAndRequiresLogin(t *testing.T) {
	_, svc, content := contentInteractionRouteFixture(t)
	router := gin.New()
	t.Setenv("MINIPROGRAM_PROFILE_GATE", "")
	v1 := router.Group("/api/v1")
	v1.Use(miniprogramProfileGateMiddlewares(TokenAuthRequired(nil), func(context.Context, int64) (miniprogramProfile, error) {
		t.Fatal("reading published comments must not require a profile")
		return miniprogramProfile{}, nil
	})...)
	registerContentInteractionRoutes(v1.Group("/miniprogram/tracking"), svc, nil, nil, nil)
	path := "/api/v1/miniprogram/tracking/contents/" + content.ID + "/versions/1/interactions"
	if _, err := svc.AddContentComment(t.Context(), content.ID, content.Version, 11, "公开评论"); err != nil {
		t.Fatal(err)
	}
	get := profileGateRequest(router, http.MethodGet, path+"?limit=20", "")
	if get.Code != http.StatusOK || get.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("personal interaction response must not be cached: %d %v", get.Code, get.Header())
	}
	if !strings.Contains(get.Body.String(), "公开评论") || !strings.Contains(get.Body.String(), `"mine":false`) {
		t.Fatalf("anonymous reader did not receive the published comment: %s", get.Body.String())
	}
	if got := profileGateRequest(router, http.MethodGet, path, "invalid"); got.Code != http.StatusUnauthorized {
		t.Fatalf("invalid session read = %d", got.Code)
	}
	stale := strings.Replace(path, "/versions/1/", "/versions/2/", 1)
	if got := profileGateRequest(router, http.MethodGet, stale, ""); got.Code != http.StatusNotFound {
		t.Fatalf("unpublished version read = %d", got.Code)
	}
	for _, endpoint := range []string{"/comments", "/like", "/favorite"} {
		write := httptest.NewRecorder()
		router.ServeHTTP(write, httptest.NewRequest(http.MethodPost, path+endpoint, strings.NewReader(`{}`)))
		if write.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s = %d", endpoint, write.Code)
		}
	}
	if got := profileGateRequest(router, http.MethodDelete, path+"/comments/comment-001", ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous deletion = %d", got.Code)
	}
}

func TestContentCommentModerationPrecedesPersistence(t *testing.T) {
	router, svc, content := contentInteractionRouteFixture(t)
	path := "/api/v1/miniprogram/tracking/contents/" + content.ID + "/versions/1/interactions/comments"
	var moderationErr error
	var inspected []string
	svc.ModerateComment = func(_ context.Context, actor int64, text string) error {
		if actor != 11 {
			t.Fatalf("evaluated the wrong actor: %d", actor)
		}
		inspected = append(inspected, text)
		return moderationErr
	}
	post := func(path, body string, want int) {
		t.Helper()
		response := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("test-user", "11")
		router.ServeHTTP(response, req)
		if response.Code != want {
			t.Fatalf("comment: HTTP %d, want %d, %s", response.Code, want, response.Body.String())
		}
	}
	post(strings.Replace(path, "/versions/1/", "/versions/2/", 1), `{"text":"未发布版本"}`, http.StatusNotFound)
	post(path, `{"text":"    "}`, http.StatusBadRequest)
	moderationErr = &tracking.Error{Status: http.StatusUnprocessableEntity, Message: "内容含违规信息，请修改后重试"}
	post(path, `{"text":"  审核未通过  "}`, http.StatusUnprocessableEntity)
	moderationErr = &tracking.Error{Status: http.StatusServiceUnavailable, Message: "内容审核暂不可用，请稍后重试"}
	post(path, `{"text":"  服务异常  "}`, http.StatusServiceUnavailable)
	moderationErr = nil
	post(path, `{"text":"  允许发布  "}`, http.StatusOK)
	if got := strings.Join(inspected, "/"); got != "审核未通过/服务异常/允许发布" {
		t.Fatalf("unexpected moderation inputs: %q", got)
	}
	saved, err := svc.ContentInteractions(t.Context(), content.ID, 1, 11, "", 20)
	if err != nil || saved.CommentCount != 1 || len(saved.Comments) != 1 || saved.Comments[0].Text != "允许发布" {
		t.Fatalf("unchecked comments reached storage: %+v %v", saved, err)
	}
}
