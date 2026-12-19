package route

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	base.POST("/comments/:comment_id/like", h.setCommentLike)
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

func TestInteractionRoutesAllowModerationOnlyForNewComments(t *testing.T) {
	_, svc, _ := contentInteractionRouteFixture(t)
	router := gin.New()
	var deadline time.Time
	router.Use(func(c *gin.Context) {
		c.Next()
		deadline, _ = c.Request.Context().Deadline()
	})
	registerContentInteractionRoutes(router.Group("/public"), svc, nil, nil, nil)
	registerTeamNoteInteractionHandlers(router.Group("/workbench"), svc, nil, func(*gin.Context) tracking.Scope { return tracking.Scope{} })
	for _, base := range []string{
		"/public/contents/content-001/versions/1/interactions",
		"/workbench/collection-001/team/folders/folder-001/items/content-001/versions/1/interactions",
	} {
		for _, tc := range []struct {
			method, suffix string
			timeout        time.Duration
		}{
			{http.MethodPost, "/comments", 30 * time.Second},
			{http.MethodGet, "", 8 * time.Second},
			{http.MethodPost, "/comments/comment-001/like", 8 * time.Second},
			{http.MethodDelete, "/comments/comment-001", 8 * time.Second},
			{http.MethodPost, "/like", 8 * time.Second},
			{http.MethodPost, "/favorite", 8 * time.Second},
		} {
			req := httptest.NewRequest(tc.method, base+tc.suffix, strings.NewReader("{}"))
			start := time.Now()
			router.ServeHTTP(httptest.NewRecorder(), req)
			if deadline.Before(start.Add(tc.timeout)) || deadline.After(time.Now().Add(tc.timeout)) {
				t.Errorf("%s %s timeout %s, want %s", tc.method, req.URL.Path, deadline.Sub(start), tc.timeout)
			}
		}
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
	for _, endpoint := range []string{"/comments", "/comments/comment-001/like", "/like", "/favorite"} {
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

func TestPublicInteractionsRespectWorkbenchReaderIdentity(t *testing.T) {
	_, svc, public := contentInteractionRouteFixture(t)
	scope := tracking.Scope{Tenant: svc.Config.Tenant, Actor: 7, Owners: []string{"owner-a"}, Manage: true}
	protected := publishAccessGateFixture(t, svc, scope, "仅登录可见的笔记", tracking.ContentOriginWorkbench)
	parent, err := svc.AddContentComment(t.Context(), protected.ID, protected.Version, scope.Actor, "受保护的原作者回复")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddContentReply(t.Context(), protected.ID, protected.Version, scope.Actor, parent.ID, "受保护的楼中楼"); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	v1 := router.Group("/api/v1")
	v1.Use(miniprogramProfileGateMiddlewares(TokenAuthRequired(nil), func(context.Context, int64) (miniprogramProfile, error) {
		t.Fatal("public tracking GET must defer to the stored origin")
		return miniprogramProfile{}, nil
	})...)
	resolutions := 0
	profiles := func(context.Context, []int64) (map[int64]model.UserProfilePresentation, error) {
		resolutions++
		return map[int64]model.UserProfilePresentation{7: {Nickname: "仅登录可见的成员", Avatar: "https://cdn.example.com/guarded.png"}}, nil
	}
	authCalls := 0
	access := publicContentIdentityPolicy{
		auth: func(c *gin.Context) {
			authCalls++
			actor := map[string]int64{"active": 11, "incomplete": 12, "inactive": 13}[c.GetHeader("token")]
			if actor == 0 {
				c.AbortWithStatus(http.StatusUnauthorized)
				return
			}
			c.Set("user_id", actor)
			c.Next()
		},
		verify: func(_ context.Context, actor int64) error {
			if actor == 13 {
				return &tracking.Error{Status: 401, Message: "账号登录状态无效"}
			}
			return nil
		},
		load: func(_ context.Context, actor int64) (miniprogramProfile, error) {
			if actor == 12 {
				return miniprogramProfile{Nickname: "未补全用户"}, nil
			}
			return miniprogramProfile{Nickname: "已登录用户", Avatar: "https://cdn.example.com/viewer.png"}, nil
		},
	}
	registerContentInteractionRoutes(v1.Group("/miniprogram/tracking"), svc, nil, nil, profiles, access)
	get := func(id, token string) *httptest.ResponseRecorder {
		return profileGateRequest(router, http.MethodGet, "/api/v1/miniprogram/tracking/contents/"+id+"/versions/1/interactions?limit=20", token)
	}
	if got := get(public.ID, ""); got.Code != http.StatusOK || got.Header().Get("X-Content-Requires-Login") != "" {
		t.Fatalf("public note should still be anonymous: %d %s", got.Code, got.Body.String())
	}
	if got := get(protected.ID, ""); got.Code != http.StatusUnauthorized || got.Header().Get("X-Content-Requires-Login") != "1" || resolutions != 0 || strings.Contains(got.Body.String(), "受保护的原作者回复") {
		t.Fatalf("protected comments were available before login: %d %s", got.Code, got.Body.String())
	}
	for token, want := range map[string]int{"invalid": 401, "incomplete": 428, "inactive": 401} {
		got := get(protected.ID, token)
		if got.Code != want || resolutions != 0 || strings.Contains(got.Body.String(), "受保护的原作者回复") {
			t.Fatalf("protected comments visible to %s: %d %s", token, got.Code, got.Body.String())
		}
	}
	for token, want := range map[string]int{"": 401, "incomplete": 428} {
		got := profileGateRequest(router, http.MethodGet, "/api/v1/miniprogram/tracking/contents/"+protected.ID+"/versions/1/interactions?comment_threads=1", token)
		if got.Code != want || resolutions != 0 || strings.Contains(got.Body.String(), "受保护的原作者回复") {
			t.Fatalf("threaded view bypassed login or profile: %d %s", got.Code, got.Body.String())
		}
	}
	authCalls = 0
	if got := get(protected.ID, "active"); got.Code != http.StatusOK || authCalls != 1 || resolutions != 1 || !strings.Contains(got.Body.String(), "受保护的原作者回复") || !strings.Contains(got.Body.String(), "guarded.png") {
		t.Fatalf("authorized reader denied or authenticated twice: auth=%d %d %s", authCalls, got.Code, got.Body.String())
	} else if strings.Contains(got.Body.String(), "受保护的楼中楼") {
		t.Fatal("legacy reader received protected replies")
	}
	threaded := profileGateRequest(router, http.MethodGet, "/api/v1/miniprogram/tracking/contents/"+protected.ID+"/versions/1/interactions?comment_threads=1", "active")
	if threaded.Code != http.StatusOK || authCalls != 2 || resolutions != 2 || !strings.Contains(threaded.Body.String(), "受保护的楼中楼") {
		t.Fatalf("authorized threaded reader missing replies: %d %s", threaded.Code, threaded.Body.String())
	}
}

func TestContentCommentThreadPresentation(t *testing.T) {
	router, svc, content := contentInteractionRouteFixture(t)
	path := "/api/v1/miniprogram/tracking/contents/" + content.ID + "/versions/1/interactions"
	parent, err := svc.AddContentComment(t.Context(), content.ID, 1, content.CreatorID, "图纸在这里")
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, suffix, body string, status int) []byte {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path+suffix, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("test-user", "11")
		router.ServeHTTP(rec, req)
		if rec.Code != status || strings.Contains(rec.Body.String(), "actor_id") || strings.Contains(rec.Body.String(), "creator_id") {
			t.Fatalf("%s %s => %d %s", method, suffix, rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	get := call(http.MethodGet, "?comment_threads=1", "", http.StatusOK)
	if !strings.Contains(string(get), `"comment_threads":true`) || !strings.Contains(string(get), `"is_author":true`) {
		t.Fatalf("missing comment capabilities or author badge: %s", get)
	}
	post := call(http.MethodPost, "/comments", `{"text":"有二楼吗？","parent_id":"`+parent.ID+`"}`, http.StatusOK)
	if !strings.Contains(string(post), `"parent_id":"`+parent.ID+`"`) || !strings.Contains(string(post), `"is_author":false`) {
		t.Fatalf("reply was not linked to its parent: %s", post)
	}
	like := "/comments/" + parent.ID + "/like"
	call(http.MethodPost, like, "{}", http.StatusBadRequest)
	for range 2 {
		res := call(http.MethodPost, like, `{"active":true}`, http.StatusOK)
		if !strings.Contains(string(res), `"active":true`) || !strings.Contains(string(res), `"count":1`) {
			t.Fatalf("expected exactly one reaction: %s", res)
		}
	}
	get = call(http.MethodGet, "?comment_threads=1", "", http.StatusOK)
	if !strings.Contains(string(get), `"like_count":1`) || !strings.Contains(string(get), `"liked":true`) || !strings.Contains(string(get), `"comment_count":2`) {
		t.Fatalf("missing comment like or reply: %s", get)
	}
	call(http.MethodPost, "/comments/nonexistent/like", `{"active":true}`, http.StatusNotFound)
	call(http.MethodPost, "/comments", `{"text":"失效回复","parent_id":"nonexistent"}`, http.StatusNotFound)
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
	saved, err := svc.ContentInteractions(t.Context(), content.ID, 1, 11, tracking.CommentPage{Limit: 20})
	if err != nil || saved.CommentCount != 1 || len(saved.Comments) != 1 || saved.Comments[0].Text != "允许发布" {
		t.Fatalf("unchecked comments reached storage: %+v %v", saved, err)
	}
}

func TestCommentThreadOptInProtectsLegacyCountsAndCursors(t *testing.T) {
	router, svc, c := contentInteractionRouteFixture(t)
	ctx := t.Context()
	path := "/api/v1/miniprogram/tracking/contents/" + c.ID + "/versions/1/interactions"
	now := time.Now()
	svc.Now = func() time.Time { now = now.Add(time.Second); return now }
	add := func(parent, text string) string {
		t.Helper()
		row, err := svc.AddContentReply(ctx, c.ID, 1, 11, parent, text)
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	read := func(suffix string) contentInteractionPresentation {
		t.Helper()
		r := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path+suffix, nil)
		req.Header.Set("test-user", "11")
		router.ServeHTTP(r, req)
		if r.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", suffix, r.Code)
		}
		return projectCollectionRouteData[contentInteractionPresentation](t, r.Body.Bytes())
	}
	oldest := add("", "第一条")
	newest := add("", "第二条")
	before := read("?limit=1")
	reply := add(newest, "楼内回复")
	add(reply, "再回复")
	add(oldest, "第一条下的回复")
	if _, err := svc.SetContentCommentLike(ctx, c.ID, 1, 11, reply, true); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"?limit=1", "?limit=1&comment_threads=0", "?limit=1&comment_threads=unknown", "?limit=1&comment_threads=1&comment_threads=0"} {
		got := read(query)
		if got.CommentThreads || got.CommentCount != 2 || got.CommentCount != before.CommentCount || got.NextCursor != newest || len(got.Comments) != 1 || got.Comments[0].ID != newest {
			t.Fatalf("legacy page %s contains replies or counts them: %+v", query, got)
		}
	}
	last := read("?limit=1&cursor=" + before.NextCursor)
	if last.CommentCount != 2 || len(last.Comments) != 1 || last.Comments[0].ID != oldest || last.NextCursor != "" {
		t.Fatalf("old cursor: %+v", last)
	}
	threaded := read("?limit=20&comment_threads=1")
	if !threaded.CommentThreads || threaded.CommentCount != 5 || len(threaded.Comments) != 5 || threaded.Comments[1].ParentID != newest || !threaded.Comments[1].Liked {
		t.Fatalf("threaded page: %+v", threaded)
	}
	badCursor := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path+"?limit=1&cursor="+reply, nil)
	req.Header.Set("test-user", "11")
	router.ServeHTTP(badCursor, req)
	if badCursor.Code != http.StatusBadRequest {
		t.Fatalf("legacy accepted a reply cursor: %d", badCursor.Code)
	}
	for i, id := range []string{newest, oldest} {
		if err := svc.DeleteContentComment(ctx, c.ID, 1, 11, id); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			afterDelete := read("?limit=1&cursor=" + before.NextCursor)
			if afterDelete.CommentCount != 1 || len(afterDelete.Comments) != 1 || afterDelete.Comments[0].ID != oldest {
				t.Fatalf("legacy cursor lost after deletion: %+v", afterDelete)
			}
		}
		got := read("?limit=20")
		if got.CommentCount != 1-i || len(got.Comments) != 1-i || got.NextCursor != "" {
			t.Fatalf("orphan reply shown on legacy: %+v", got)
		}
	}
	if got := read("?limit=20&comment_threads=1"); got.CommentCount != 3 || len(got.Comments) != 3 {
		t.Fatalf("surviving replies lost: %+v", got)
	}
}
