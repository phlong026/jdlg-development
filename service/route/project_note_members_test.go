package route

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"service/model"
	"service/tracking"
)

type memberListResponse struct {
	Items      []projectNoteMemberPresentation `json:"items"`
	NextCursor string                          `json:"next_cursor"`
}

func seedMemberListProject(t *testing.T, svc *tracking.Service, scope tracking.Scope, count int) tracking.ProjectNoteProject {
	t.Helper()
	project, err := svc.ProjectNoteCreateProject(context.Background(), scope, tracking.ProjectNoteProjectInput{Name: "成员分页", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	now := svc.Now()
	for index := 0; index < count; index++ {
		now = now.Add(time.Second)
		svc.Now = func() time.Time { return now }
		actor := int64(200 + index)
		if index == 0 {
			actor = 101
		}
		if _, err := svc.ProjectNoteInviteMember(context.Background(), scope, project.ID, actor); err != nil {
			t.Fatal(err)
		}
	}
	return project
}

func TestProjectNoteMemberPagesReachAndManageOldestMember(t *testing.T) {
	router, svc, scope, _ := newProjectNoteHandlerFixture(t)
	project := seedMemberListProject(t, svc, *scope, 53)
	path := "/api/v1/miniprogram/project-notes/projects/" + project.ID + "/members"
	firstResponse := projectNoteRequest(t, router, http.MethodGet, path+"?limit=50", nil)
	if firstResponse.Code != http.StatusOK {
		t.Fatalf("member page = %d %s", firstResponse.Code, firstResponse.Body.String())
	}
	first := projectNoteData[memberListResponse](t, firstResponse)
	if len(first.Items) != 50 || first.NextCursor == "" {
		t.Fatalf("first page = %#v", first)
	}
	second := projectNoteData[memberListResponse](t, projectNoteRequest(t, router, http.MethodGet, path+"?limit=50&cursor="+url.QueryEscape(first.NextCursor), nil))
	if len(second.Items) != 3 || second.Items[2].ActorID != 101 || second.NextCursor != "" {
		t.Fatalf("oldest members missing: %#v", second)
	}
	search := projectNoteData[memberListResponse](t, projectNoteRequest(t, router, http.MethodGet, path+"?q="+url.QueryEscape("张女"), nil))
	if len(search.Items) != 1 || search.Items[0].ActorID != 101 || search.Items[0].DisplayName != "张女士" {
		t.Fatalf("search only inspected recent members: %#v", search)
	}
	confirmed := projectNoteRequest(t, router, http.MethodPut, strings.TrimSuffix(path, "/members")+"/confirmer", map[string]any{"account_id": 101})
	if confirmed.Code != http.StatusOK {
		t.Fatal(confirmed.Code, confirmed.Body.String())
	}
	removed := projectNoteRequest(t, router, http.MethodDelete, path+"/101", nil)
	if removed.Code != http.StatusOK {
		t.Fatal(removed.Code, removed.Body.String())
	}
	after := projectNoteData[memberListResponse](t, projectNoteRequest(t, router, http.MethodGet, path+"?q="+url.QueryEscape("张女"), nil))
	if len(after.Items) != 0 || after.NextCursor != "" {
		t.Fatalf("removed member remained searchable: %#v", after)
	}
}

func TestProjectNoteMemberPagesExcludeRemovedBeforeLimitAndProfileLookup(t *testing.T) {
	lookedUp := map[int64]bool{}
	router, svc, scope, _ := newProjectNoteHandlerFixtureWithProfiles(t, func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		out := map[int64]model.UserProfilePresentation{}
		for _, id := range ids {
			lookedUp[id] = true
			out[id] = model.UserProfilePresentation{UserID: id, Nickname: "仍有效的成员"}
		}
		return out, nil
	})
	project := seedMemberListProject(t, svc, *scope, 51)
	for actor := int64(201); actor <= 250; actor++ {
		if err := svc.ProjectNoteRevokeMember(context.Background(), *scope, project.ID, actor); err != nil {
			t.Fatal(err)
		}
	}
	other, err := svc.ProjectNoteCreateProject(context.Background(), *scope, tracking.ProjectNoteProjectInput{Name: "其他项目", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ProjectNoteInviteMember(context.Background(), *scope, other.ID, 999); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/miniprogram/project-notes/projects/" + project.ID + "/members?q=" + url.QueryEscape("仍有效")
	response := projectNoteRequest(t, router, http.MethodGet, path, nil)
	if response.Code != http.StatusOK {
		t.Fatal(response.Code, response.Body.String())
	}
	page := projectNoteData[memberListResponse](t, response)
	if len(page.Items) != 1 || page.Items[0].ActorID != 101 {
		t.Fatalf("removed rows hid old active member: %#v", page)
	}
	for id := range lookedUp {
		if id != 101 && id != scope.Actor {
			t.Fatalf("profile of unrelated/inactive member read: %d", id)
		}
	}
}

func TestProjectNoteMemberPagesValidateQueryCursorAndManagementScope(t *testing.T) {
	router, svc, scope, _ := newProjectNoteHandlerFixture(t)
	project := seedMemberListProject(t, svc, *scope, 3)
	other := seedMemberListProject(t, svc, *scope, 0)
	base := "/api/v1/miniprogram/project-notes/projects/"
	path := base + project.ID + "/members"
	first := projectNoteRequest(t, router, http.MethodGet, path+"?limit=1", nil)
	if first.Code != http.StatusOK {
		t.Fatal(first.Code, first.Body.String())
	}
	cursor := projectNoteData[memberListResponse](t, first).NextCursor
	for _, invalid := range []string{
		path + "?q=" + url.QueryEscape(strings.Repeat("字", 81)),
		path + "?cursor=not-a-cursor",
		path + "?q=changed&cursor=" + url.QueryEscape(cursor),
		base + other.ID + "/members?cursor=" + url.QueryEscape(cursor),
	} {
		if response := projectNoteRequest(t, router, http.MethodGet, invalid, nil); response.Code != http.StatusBadRequest {
			t.Fatalf("invalid query accepted: %s: %d %s", invalid, response.Code, response.Body.String())
		}
	}
	for _, change := range []func(){func() { scope.Actor = 8 }, func() { scope.Manage = false }, func() { scope.Tenant = "other-tenant" }} {
		original := *scope
		change()
		response := projectNoteRequest(t, router, http.MethodGet, path, nil)
		if response.Code != http.StatusForbidden && response.Code != http.StatusNotFound {
			t.Fatalf("foreign member list exposed: %d %s", response.Code, response.Body.String())
		}
		*scope = original
	}
}

func TestProjectNoteMemberSearchProfileFailureIsNotEmptySuccess(t *testing.T) {
	router, svc, scope, _ := newProjectNoteHandlerFixtureWithProfiles(t, func(context.Context, []int64) (map[int64]model.UserProfilePresentation, error) {
		return nil, fmt.Errorf("profile unavailable")
	})
	project := seedMemberListProject(t, svc, *scope, 1)
	response := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/members?q=test", nil)
	if response.Code != http.StatusServiceUnavailable && response.Code != http.StatusInternalServerError {
		t.Fatalf("profile failure = %d %s", response.Code, response.Body.String())
	}
}
