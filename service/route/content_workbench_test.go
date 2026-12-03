package route

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

func TestWorkbenchUsesSignedMiniAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{Tenant: "workbench"})
	registerContentWorkbenchRoutes(r.Group("/api/v1"), svc, &model.UserModel{}, nil)
	for _, target := range []struct{ method, path string }{
		{"GET", "/api/v1/miniprogram/workbench/context"},
		{"GET", "/api/v1/miniprogram/workbench/contents"},
		{"GET", "/api/v1/miniprogram/workbench/contents/document-one/document-preview"},
		{"GET", "/api/v1/miniprogram/workbench/contents/document-one/document-preview/pages/1"},
		{"POST", "/api/v1/miniprogram/workbench/contents"},
		{"POST", "/api/v1/miniprogram/workbench/reuse-content"},
		{"PATCH", "/api/v1/miniprogram/workbench/contents/other"},
		{"DELETE", "/api/v1/miniprogram/workbench/contents/other"},
		{"POST", "/api/v1/miniprogram/workbench/media"},
		{"POST", "/api/v1/miniprogram/workbench/media/video-fixture/playback"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(target.method, target.path+"?user_id=1&owner=owner-a", nil)
		req.Header.Set("token", "client-asserted-token")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s: %d %s", target.method, target.path, w.Code, w.Body.String())
		}
	}
}

func TestWorkbenchLongBodySaveKeepsStrictBoundedJSON(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, _ := newWorkbenchHandlerFixture(t, &scope)
	draft := tracking.Draft{Title: "长正文末段编辑", Body: strings.Repeat("完整正文🙂", 12000), BodyFormat: "plain", Rights: "own", Owner: "owner-a"}
	created := workbenchRequest(t, router, http.MethodPost, "/workbench/contents", draft)
	if created.Code != http.StatusOK {
		t.Fatalf("large create: %d %s", created.Code, created.Body.String())
	}
	var response struct {
		Data tracking.Content `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Data.Body != draft.Body {
		t.Fatal("created body was truncated")
	}
	draft.Body += "\n最后一段已完整修改。"
	draft.Revision = response.Data.Revision
	updated := workbenchRequest(t, router, http.MethodPatch, "/workbench/contents/"+response.Data.ID, draft)
	if updated.Code != http.StatusOK {
		t.Fatalf("large patch: %d %s", updated.Code, updated.Body.String())
	}
	if err := json.Unmarshal(updated.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Data.Body != draft.Body {
		t.Fatal("updated body lost its tail")
	}
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"oversized", `{"body":"` + strings.Repeat("x", 1<<20) + `"}`, http.StatusRequestEntityTooLarge},
		{"unknown field", `{"unknown":true}`, http.StatusBadRequest},
		{"extra object", `{} {}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/workbench/contents", strings.NewReader(tc.body)))
			if recorder.Code != tc.status {
				t.Fatalf("%d %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func newWorkbenchHandlerFixture(t *testing.T, scope *tracking.Scope) (*gin.Engine, *tracking.Service) {
	return newWorkbenchHandlerFixtureWithProfiles(t, scope, nil)
}

func newWorkbenchHandlerFixtureWithProfiles(t *testing.T, scope *tracking.Scope, profiles projectNoteProfileResolver) (*gin.Engine, *tracking.Service) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{
		Tenant: "workbench", Enabled: true, ContentEnabled: true, DefaultOwner: "owner-a", ConsentVersion: "v1",
		Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}},
	})
	r := gin.New()
	g := r.Group("/workbench", func(c *gin.Context) { c.Set("workbench.scope", *scope); c.Next() })
	registerContentWorkbenchHandlers(g, svc, profiles, nil)
	return r, svc
}

func createWorkbenchShare(t *testing.T, svc *tracking.Service, scope tracking.Scope) string {
	t.Helper()
	ctx := context.Background()
	content, err := svc.SaveContent(ctx, scope, "", tracking.Draft{Title: "统一分享", Body: "公开正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, scope, content.ID, content.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(ctx, scope, content.ID, content.Revision, preview["preview_token"].(string), "share-entry-publish")
	if err != nil {
		t.Fatal(err)
	}
	version := published["content"].(tracking.Content).Version
	entry, err := svc.Enter(ctx, tracking.EntryInput{Route: "pages/contentreader/contentreader", Content: content.ID, Version: version, Client: "share-entry-client", Consent: "v1"}, scope.Actor)
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateShare(ctx, tracking.ShareInput{Route: entry.Route, Content: entry.Content, Version: entry.Version, Channel: "app_message", Key: "share-entry-create"}, entry.Token, scope.Actor)
	if err != nil {
		t.Fatal(err)
	}
	return created["share_token"].(string)
}

func TestWorkbenchManagedPreviewReadsExactVersionWithinScope(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	ctx := context.Background()
	draft, err := svc.SaveContent(ctx, scope, "", tracking.Draft{Title: "第一版", Body: "第一版正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(ctx, scope, draft.ID, draft.Revision, preview["preview_token"].(string), "managed-preview-v1")
	if err != nil {
		t.Fatal(err)
	}
	version := published["content"].(tracking.Content).Version
	rec := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID+"/versions/"+strconv.Itoa(version), nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "第一版正文") {
		t.Fatalf("managed preview = %d %s", rec.Code, rec.Body.String())
	}

	foreign := tracking.Scope{Tenant: "workbench", Actor: 12, Owners: []string{"owner-b"}, Manage: true}
	if _, err = svc.ReadManagedContent(ctx, foreign, draft.ID, version); err == nil {
		t.Fatal("foreign owner read exact managed version")
	}
	viewer := scope
	viewer.Manage = false
	if _, err = svc.ReadManagedContent(ctx, viewer, draft.ID, version); err == nil {
		t.Fatal("view-only grant entered management preview")
	}
}

func TestShareEntryDestinationUsesFixedOriginAndDoesNotRequireManageGrant(t *testing.T) {
	t.Setenv("SHARE_WEB_ENABLED", "true")
	t.Setenv("PUBLIC_SHARE_ORIGIN", "https://www.jiadilingguang.com")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	token := createWorkbenchShare(t, svc, scope)

	out, err := shareEntryDestination(context.Background(), svc, tracking.Scope{Tenant: "workbench", Actor: 11}, token)
	if err != nil {
		t.Fatal(err)
	}
	if out["web_url"] != "https://www.jiadilingguang.com/share/s/"+token || !strings.Contains(out["native_query"].(string), "st="+token) || out["handoff_ready"] != false {
		t.Fatalf("destination = %#v", out)
	}
	if _, err = shareEntryDestination(context.Background(), svc, tracking.Scope{Tenant: "workbench", Actor: 12}, token); err == nil {
		t.Fatal("foreign actor exchanged another account's share")
	}
	svc.Config.Enabled = false
	disabled, err := shareEntryDestination(context.Background(), svc, tracking.Scope{Tenant: "workbench", Actor: 11}, token)
	if err != nil || disabled["tracking_ready"] != false {
		t.Fatalf("disabled tracking destination=%#v err=%v", disabled, err)
	}
}

func TestShareEntryRoutesRequireSignedMiniProgramAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{Tenant: "workbench"})
	registerMiniProgramShareEntryRoutes(router.Group("/api/v1"), svc, &model.UserModel{}, nil)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/miniprogram/tracking/share-entries", strings.NewReader(`{"share_token":"forged-share-token"}`))
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned request = %d %s", w.Code, w.Body.String())
	}
}

func workbenchRequest(t *testing.T, r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(string(encoded)))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

func TestWorkbenchDraftPreviewPublishAndOwnerIsolation(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	r, svc := newWorkbenchHandlerFixture(t, &scope)
	w := workbenchRequest(t, r, "POST", "/workbench/contents", tracking.Draft{Title: "三期图文", Body: "项目说明", Rights: "own", Owner: "owner-a"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var saved struct {
		Data tracking.Content `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Data.ID == "" || saved.Data.Status != "draft" {
		t.Fatal(w.Body.String())
	}
	id := saved.Data.ID
	// Another grant cannot read or overwrite this owner's draft, even by known ID.
	scope.Owners = []string{"owner-b"}
	if denied := workbenchRequest(t, r, "GET", "/workbench/contents/"+id, nil); denied.Code != 404 || strings.Contains(denied.Body.String(), "项目说明") {
		t.Fatal(denied.Code, denied.Body.String())
	}
	scope.Owners = []string{"owner-a"}
	stale := workbenchRequest(t, r, "PATCH", "/workbench/contents/"+id, tracking.Draft{Title: "误覆盖", Body: "新正文", Rights: "own", Owner: "owner-a", Revision: 999})
	if stale.Code != 409 {
		t.Fatal(stale.Code, stale.Body.String())
	}
	pv := workbenchRequest(t, r, "POST", "/workbench/contents/"+id+"/preview", map[string]any{"expected_revision": saved.Data.Revision})
	var preview struct {
		Data struct {
			Token string `json:"preview_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(pv.Body.Bytes(), &preview); err != nil || pv.Code != 200 || preview.Data.Token == "" {
		t.Fatal(pv.Code, pv.Body.String(), err)
	}
	published := workbenchRequest(t, r, "POST", "/workbench/contents/"+id+"/publish", map[string]any{"expected_revision": saved.Data.Revision, "preview_token": preview.Data.Token, "idempotency_key": "workbench-publish-one"})
	if published.Code != 200 {
		t.Fatal(published.Code, published.Body.String())
	}
	content, err := svc.ReadContent(context.Background(), id, 1)
	if err != nil || content.Title != "三期图文" {
		t.Fatal(content, err)
	}
}

func TestWorkbenchContentReadsExposeAuthorWithoutCreatorID(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"company"}, Manage: true}
	r, svc := newWorkbenchHandlerFixtureWithProfiles(t, &scope, func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		if len(ids) != 1 || ids[0] != scope.Actor {
			t.Fatalf("profile ids = %#v", ids)
		}
		return map[int64]model.UserProfilePresentation{11: {UserID: 11, Nickname: "陈设计师", Avatar: "https://cdn.example.com/avatar.png"}}, nil
	})
	tampered := workbenchRequest(t, r, http.MethodPost, "/workbench/contents", map[string]any{
		"title": "真实作者", "body": "正文", "body_format": "plain", "rights": "own", "owner_id": "company",
		"creator_id": 999, "author": map[string]any{"display_name": "伪造作者"},
	})
	if tampered.Code != http.StatusBadRequest {
		t.Fatalf("client author fields accepted: %d %s", tampered.Code, tampered.Body.String())
	}
	created := workbenchRequest(t, r, http.MethodPost, "/workbench/contents", map[string]any{
		"title": "真实作者", "body": "正文", "body_format": "plain", "rights": "own", "owner_id": "company",
	})
	if created.Code != http.StatusOK {
		t.Fatal(created.Code, created.Body.String())
	}
	var saved struct {
		Data tracking.Content `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Data.CreatorID != 0 || strings.Contains(created.Body.String(), "creator_id") || strings.Contains(created.Body.String(), "伪造作者") {
		t.Fatalf("write response leaked client/internal author: %s", created.Body.String())
	}

	read := workbenchRequest(t, r, http.MethodGet, "/workbench/contents/"+saved.Data.ID, nil)
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"display_name":"陈设计师"`) || !strings.Contains(read.Body.String(), `"avatar":"https://cdn.example.com/avatar.png"`) {
		t.Fatalf("managed content author = %d %s", read.Code, read.Body.String())
	}
	if strings.Contains(read.Body.String(), "creator_id") || strings.Contains(read.Body.String(), "伪造作者") {
		t.Fatalf("managed read leaked internal/client author: %s", read.Body.String())
	}
	stored, err := svc.Contents(context.Background(), scope, tracking.Filter{}, saved.Data.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := stored.Items.([]tracking.Content)[0].CreatorID; got != scope.Actor {
		t.Fatalf("stored creator = %d, want %d", got, scope.Actor)
	}
}

func TestWorkbenchContentReadDegradesWhenOptionalAuthorResolverFails(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"company"}, Manage: true}
	router, svc := newWorkbenchHandlerFixtureWithProfiles(t, &scope, func(context.Context, []int64) (map[int64]model.UserProfilePresentation, error) {
		return nil, errors.New("profile directory unavailable")
	})
	draft, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{Title: "管理内容", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "company"})
	if err != nil {
		t.Fatal(err)
	}
	read := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+draft.ID, nil)
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), "管理内容") || strings.Contains(read.Body.String(), `"author"`) {
		t.Fatalf("managed degraded response = %d %s", read.Code, read.Body.String())
	}
}

func TestWorkbenchReadinessDoesNotPretendMediaAndURLLinkAreEnabled(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	r, _ := newWorkbenchHandlerFixture(t, &scope)
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "false")
	t.Setenv("TRACKING_MEDIA_DIR", "")
	t.Setenv("TRACKING_WECHAT_URLLINK_ENABLED", "")
	w := workbenchRequest(t, r, "POST", "/workbench/contents", tracking.Draft{Title: "不应保存", Body: "正文", Rights: "own", Owner: "owner-a"})
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = workbenchRequest(t, r, "GET", "/workbench/context", nil)
	var ctx struct {
		Data struct {
			Media   bool `json:"media_upload_configured"`
			URLLink bool `json:"url_link_configured"`
			Enabled bool `json:"enabled"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ctx); err != nil || w.Code != 200 || ctx.Data.Media || ctx.Data.URLLink || ctx.Data.Enabled {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	privateDir := filepath.Join(t.TempDir(), "private-media")
	if err := os.Mkdir(privateDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", privateDir)
	w = workbenchRequest(t, r, "GET", "/workbench/context", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &ctx); err != nil || !ctx.Data.Media || !ctx.Data.Enabled || ctx.Data.URLLink {
		t.Fatal(w.Body.String(), err)
	}
	if strings.Contains(w.Body.String(), privateDir) {
		t.Fatal("readiness must not expose server storage paths")
	}
}

func TestWorkbenchContextSeparatesOwnerIDsFromDisplayNames(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"designer-11", "company"}, Manage: true}
	r, _ := newWorkbenchHandlerFixtureWithProfiles(t, &scope, func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		if len(ids) != 1 || ids[0] != 11 {
			t.Fatalf("profile batch = %#v", ids)
		}
		return map[int64]model.UserProfilePresentation{11: {UserID: 11, Nickname: " 陈设计师 "}}, nil
	})
	w := workbenchRequest(t, r, "GET", "/workbench/context", nil)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct {
		Data struct {
			Owners       []string               `json:"owners"`
			OwnerChoices []workbenchOwnerChoice `json:"owner_choices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if strings.Join(result.Data.Owners, ",") != "designer-11,company" {
		t.Fatalf("owners = %#v", result.Data.Owners)
	}
	if len(result.Data.OwnerChoices) != 2 || result.Data.OwnerChoices[0].OwnerID != "designer-11" || result.Data.OwnerChoices[0].DisplayName != "陈设计师" || result.Data.OwnerChoices[1].OwnerID != "company" || result.Data.OwnerChoices[1].DisplayName != "团队内容空间" {
		t.Fatalf("owner choices = %#v", result.Data.OwnerChoices)
	}

	// B19 角色位：自选身份作为展示前缀（设计师·昵称），无身份保持纯昵称
	roleR, _ := newWorkbenchHandlerFixtureWithProfiles(t, &tracking.Scope{Actor: 11, Manage: true, Owners: []string{"designer-11", "company"}}, func(ctx context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		return map[int64]model.UserProfilePresentation{11: {UserID: 11, Nickname: "李销售", IdentityType: "建材商"}}, nil
	})
	roleW := workbenchRequest(t, roleR, "GET", "/workbench/context", nil)
	var roleResult struct {
		Data struct {
			OwnerChoices []workbenchOwnerChoice `json:"owner_choices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(roleW.Body.Bytes(), &roleResult); err != nil {
		t.Fatal(err)
	}
	if len(roleResult.Data.OwnerChoices) == 0 || roleResult.Data.OwnerChoices[0].DisplayName != "建材商·李销售" {
		t.Fatalf("identity prefix missing: %#v", roleResult.Data.OwnerChoices)
	}
}

func TestWorkbenchContextKeepsAuthorizedOwnersWhenProfilesFail(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"designer-11", "company"}, Manage: true}
	r, _ := newWorkbenchHandlerFixtureWithProfiles(t, &scope, func(context.Context, []int64) (map[int64]model.UserProfilePresentation, error) {
		return nil, errors.New("profile store unavailable")
	})
	w := workbenchRequest(t, r, "GET", "/workbench/context", nil)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct {
		Data struct {
			Owners       []string               `json:"owners"`
			OwnerChoices []workbenchOwnerChoice `json:"owner_choices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if strings.Join(result.Data.Owners, ",") != "designer-11,company" || len(result.Data.OwnerChoices) != 2 || result.Data.OwnerChoices[0].DisplayName != "个人创作空间" || result.Data.OwnerChoices[1].DisplayName != "团队内容空间" {
		t.Fatalf("degraded context = %s", w.Body.String())
	}
}

func TestWorkbenchDraftMediaRequiresAuthorizedOwnerAndIsNotPublic(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	dir := t.TempDir()
	t.Setenv("TRACKING_MEDIA_DIR", dir)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	r, svc := newWorkbenchHandlerFixture(t, &scope)
	id := strings.Repeat("m", 32)
	asset := tracking.Asset{ID: id, Kind: "image", MIME: "image/png", Width: 2, Height: 2, URL: "/api/v1/miniprogram/tracking/media/" + id}
	if err := svc.AddMedia(context.Background(), scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id), []byte("draft-image-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Media(context.Background(), nil, id); err == nil {
		t.Fatal("unpublished media must remain private")
	}
	w := workbenchRequest(t, r, "GET", "/workbench/media/"+id, nil)
	if w.Code != 200 || w.Body.String() != "draft-image-bytes" || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(w.Code, w.Body.String())
	}
	scope.Owners = []string{"owner-b"}
	denied := workbenchRequest(t, r, "GET", "/workbench/media/"+id, nil)
	if denied.Code != 404 || strings.Contains(denied.Body.String(), "draft-image-bytes") {
		t.Fatal(denied.Code, denied.Body.String())
	}
}

func TestWorkbenchAdvertisesVideoDocumentFieldsIndependentlyOfUploadStorage(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, _ := newWorkbenchHandlerFixture(t, &scope)
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	t.Setenv("TRACKING_MEDIA_DIR", "")
	t.Setenv("CONTENT_VIDEO_UPLOAD_DIR", "")
	w := workbenchRequest(t, router, "GET", "/workbench/context", nil)
	var result struct {
		Data struct {
			Fields bool `json:"video_editor_fields"`
			Upload bool `json:"video_resumable_upload"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || !result.Data.Fields || result.Data.Upload {
		t.Fatalf("video document editing must remain available without local upload storage: status=%d response=%s err=%v", w.Code, w.Body.String(), err)
	}
}

func TestWorkbenchContentListDefaultsToCreationTimeAndPages(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	firstAt := time.Date(2026, time.November, 18, 0, 0, 0, 0, time.UTC)
	svc.Now = func() time.Time { return firstAt }
	first, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{Title: "庭院甲", Body: "甲", Rights: "own", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	svc.Now = func() time.Time { return firstAt.Add(time.Hour) }
	second, err := svc.SaveContent(context.Background(), scope, "", tracking.Draft{Title: "庭院乙", Body: "乙", Rights: "own", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/workbench/contents?limit=1"
	getPage := func(path string) (items []tracking.Content, nextCursor, snapshot string) {
		t.Helper()
		rec := workbenchRequest(t, router, http.MethodGet, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d response=%s", rec.Code, rec.Body.String())
		}
		var result struct {
			Data struct {
				Items      []tracking.Content `json:"items"`
				NextCursor string             `json:"next_cursor"`
				AsOf       string             `json:"as_of"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data.Items, result.Data.NextCursor, result.Data.AsOf
	}
	items, cursor, asOf := getPage(path)
	if len(items) != 1 || items[0].ID != second.ID || cursor == "" || asOf == "" {
		t.Fatalf("first page items=%+v cursor=%q as_of=%q", items, cursor, asOf)
	}
	items, cursor, _ = getPage(path + "&sort=created_at&cursor=" + cursor + "&as_of=" + asOf)
	if len(items) != 1 || items[0].ID != first.ID || cursor != "" {
		t.Fatalf("second page items=%+v cursor=%q", items, cursor)
	}

	t.Setenv("CONTENT_WORKBENCH_ENABLED", "false")
	if rec := workbenchRequest(t, router, http.MethodGet, path+"&sort=collection", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("disabled collections status=%d response=%s", rec.Code, rec.Body.String())
	}
}

func TestWorkbenchCollectionAndTagFiltersPageResultsWithMatchingFlags(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	ctx := context.Background()
	create := func(title string) tracking.Content {
		t.Helper()
		c, err := svc.SaveContent(ctx, scope, "", tracking.Draft{Title: title, Body: title, Rights: "own", Owner: "owner-a"})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	free := create("待整理")
	grouped := create("已整理")
	_ = create("无标签")
	col, err := svc.SaveProjectCollection(ctx, scope, "", tracking.ProjectCollectionDraft{Title: "案例", Owner: "owner-a", IdempotencyKey: "filtered-folder-create"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.OrganizeProjectCollections(ctx, scope, tracking.ProjectCollectionOrganizeRequest{
		Items:   []tracking.ProjectCollectionItemInput{{ContentID: grouped.ID}},
		Changes: []tracking.ProjectCollectionChange{{CollectionID: col.ID, ExpectedRevision: col.Revision, Operation: "add"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tag, err := svc.SaveContentTag(ctx, scope, "", "建筑", "filtered-tag-create", 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.BatchContentTags(ctx, scope, []string{grouped.ID, free.ID}, []string{tag.ID}, "add")
	if err != nil {
		t.Fatal(err)
	}
	path := "/workbench/contents?limit=1&unassigned_only=true&tag_id=" + tag.ID
	res := workbenchRequest(t, router, http.MethodGet, path, nil)
	var decoded struct {
		Data struct {
			Items          []tracking.Content `json:"items"`
			UnassignedOnly bool               `json:"unassigned_only"`
			TagID          string             `json:"tag_id"`
			NextCursor     string             `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	got := decoded.Data
	if res.Code != http.StatusOK || !got.UnassignedOnly || got.TagID != tag.ID || got.NextCursor != "" || len(got.Items) != 1 || got.Items[0].ID != free.ID {
		t.Fatalf("incorrect filtered page: %d %s", res.Code, res.Body.String())
	}
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "false")
	if disabled := workbenchRequest(t, router, http.MethodGet, path, nil); disabled.Code != http.StatusForbidden {
		t.Fatalf("disabled filter status %d", disabled.Code)
	}
}
