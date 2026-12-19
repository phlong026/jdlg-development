package route

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"service/model"
	"service/tracking"
)

func TestSharePreviewProjectsOnlyPublishedWorkbenchCard(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	profile := model.UserProfilePresentation{UserID: 11, Nickname: " 陈设计师 ", Avatar: "https://cdn.example.com/published.jpg", FollowableDesigner: true}
	resolve := func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		if len(ids) != 1 || ids[0] != scope.Actor {
			t.Fatalf("unexpected author IDs %v", ids)
		}
		return map[int64]model.UserProfilePresentation{scope.Actor: profile}, nil
	}
	registerPublicContentReadHandler(router.Group("/public"), svc, resolve)
	content := publishAccessGateFixture(t, svc, scope, "庭院设计", tracking.ContentOriginWorkbench)
	path := "/public/contents/" + content.ID + "/versions/" + strconv.Itoa(content.Version) + "/share-preview"
	check := func(want map[string]any) {
		t.Helper()
		out := workbenchRequest(t, router, http.MethodGet, path+"?title=forged&author=forged", nil)
		var result struct{ Data map[string]any }
		if out.Code != http.StatusOK || out.Header().Get("Cache-Control") != "no-store" ||
			json.Unmarshal(out.Body.Bytes(), &result) != nil || !reflect.DeepEqual(result.Data, want) {
			t.Fatalf("unexpected preview %d %s", out.Code, out.Body.String())
		}
	}
	want := map[string]any{
		"content_id": content.ID, "version": float64(content.Version), "title": content.Title,
		"author": map[string]any{"display_name": "陈设计师", "avatar": profile.Avatar},
	}
	check(want)
	profile.Avatar = "https://127.0.0.1/private.jpg"
	want["author"] = map[string]any{"display_name": "陈设计师"}
	check(want)
	delete(want, "author")
	profile.FollowableDesigner = false
	check(want)
	profile.FollowableDesigner, profile.Nickname = true, "wx_generated"
	check(want)
	if _, err := svc.Revoke(t.Context(), scope, content.ID, content.Revision, "撤回", "share-preview-revoke"); err != nil {
		t.Fatal(err)
	}
	if out := workbenchRequest(t, router, http.MethodGet, path, nil); out.Code != http.StatusNotFound || strings.Contains(out.Body.String(), content.Title) {
		t.Fatalf("revoked content exposed %d %s", out.Code, out.Body.String())
	}
}

func TestSharePreviewUsesFixedFriendCopyAndRejectsOtherVersions(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	registerPublicContentReadHandler(router.Group("/public"), svc, nil)
	platform := publishAccessGateFixture(t, svc, scope, "平台标题", tracking.ContentOriginPlatform)
	summary := strings.Repeat("庭院", 20)
	draft, err := svc.SaveContent(t.Context(), scope, "", tracking.Draft{
		Owner: "owner-a", ContentOrigin: tracking.ContentOriginWorkbench, Rights: "own",
		Title: "庭院", BodyFormat: "article_v2",
		Body: `{"schema":1,"share_copy":"` + summary + `超长内容","moments_copy":"朋友圈文案","blocks":[{"kind":"paragraph","text":"私密正文"}]}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	get := func(id, version string, status int) string {
		t.Helper()
		out := workbenchRequest(t, router, http.MethodGet, "/public/contents/"+id+"/versions/"+version+"/share-preview", nil)
		if out.Code != status {
			t.Fatalf("preview for version %s = %d %s", version, out.Code, out.Body.String())
		}
		return out.Body.String()
	}
	get(platform.ID, "1", http.StatusNotFound)
	get(draft.ID, "0", http.StatusBadRequest)
	get(draft.ID, "1", http.StatusNotFound)
	preview, err := svc.Preview(t.Context(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Publish(t.Context(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "preview-friend-copy"); err != nil {
		t.Fatal(err)
	}
	get(draft.ID, "2", http.StatusNotFound)
	out := get(draft.ID, "1", http.StatusOK)
	if !strings.Contains(out, `"summary":"`+summary+`"`) || strings.Contains(out, "私密正文") || strings.Contains(out, "朋友圈文案") {
		t.Fatalf("incorrect summary %s", out)
	}
}

func TestSharePreviewRejectsProjectLinkedPublication(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	registerPublicContentReadHandler(router.Group("/public"), svc, nil)
	project, err := svc.ProjectNoteCreateProject(t.Context(), scope, tracking.ProjectNoteProjectInput{Name: "业主项目", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := svc.SaveContent(t.Context(), scope, "", tracking.Draft{
		Owner: "owner-a", ContentOrigin: tracking.ContentOriginWorkbench, Rights: "own", ProjectID: project.ID,
		Title: "私密项目标题", BodyFormat: "plain", Body: "私密正文",
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(t.Context(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Publish(t.Context(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "preview-private-project"); err != nil {
		t.Fatal(err)
	}
	out := workbenchRequest(t, router, http.MethodGet, "/public/contents/"+draft.ID+"/versions/1/share-preview", nil)
	if out.Code != http.StatusNotFound || strings.Contains(out.Body.String(), draft.Title) {
		t.Fatalf("project metadata exposed %d %s", out.Code, out.Body.String())
	}
}

func TestSharePreviewOnlyNamesAuthorAsSenderForTheirVerifiedCard(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	registerPublicContentReadHandler(router.Group("/public"), svc, func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		return map[int64]model.UserProfilePresentation{11: {UserID: 11, Nickname: "陈设计师", FollowableDesigner: true}}, nil
	})
	note := publishAccessGateFixture(t, svc, scope, "设计案例", tracking.ContentOriginWorkbench)
	create := func(actor int64) string {
		client := "preview-client-" + strconv.FormatInt(actor, 10)
		entry, err := svc.EnterMiniprogram(t.Context(), tracking.EntryInput{Route: "pages/contentreader/contentreader", Content: note.ID, Version: note.Version, Client: client, Consent: "v1"}, actor, tracking.MiniprogramProfileAccess{Complete: true})
		if err != nil {
			t.Fatal(err)
		}
		share, err := svc.CreateShare(t.Context(), tracking.ShareInput{Route: entry.Route, Content: entry.Content, Version: entry.Version, Channel: "app_message", Key: client}, entry.Token, actor)
		if err != nil {
			t.Fatal(err)
		}
		return share["share_token"].(string)
	}
	for _, tc := range []struct {
		token string
		want  bool
	}{{"forged-card", false}, {create(23), false}, {create(11), true}} {
		req := httptest.NewRequest(http.MethodGet, "/public/contents/"+note.ID+"/versions/1/share-preview?shared_by_author=true", nil)
		req.Header.Set("X-Share-Token", tc.token)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		var response struct {
			Data struct {
				SharedByAuthor bool `json:"shared_by_author"`
			}
		}
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &response) != nil || response.Data.SharedByAuthor != tc.want || strings.Contains(out.Body.String(), tc.token) {
			t.Fatalf("incorrect verified byline %d %s", out.Code, out.Body.String())
		}
	}
}
