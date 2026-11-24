package route

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"service/tracking"
)

func TestProjectInvitationBulkHTTPRevokesAllScopedLinksInOneAction(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	project, err := svc.ProjectNoteCreateProject(t.Context(), *scope, tracking.ProjectNoteProjectInput{Name: "批量邀请契约", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	var tokens []string
	for i := 0; i < 101; i++ {
		invitation, err := svc.ProjectNoteCreateInvitation(t.Context(), *scope, project.ID, svc.Now().Add(time.Hour), fmt.Sprintf("bulk-http-invite-%03d", i))
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, invitation.Token)
	}
	endpoint := "/api/v1/miniprogram/project-notes/projects/" + project.ID + "/member-invitations/revoke-all"
	unknown := projectNoteRequest(t, router, http.MethodPost, endpoint, map[string]any{"project_id": "another-project"})
	if unknown.Code != http.StatusBadRequest {
		t.Fatalf("bulk action accepted untrusted body fields: %d %s", unknown.Code, unknown.Body.String())
	}
	oldActor := scope.Actor
	scope.Actor = 8
	denied := projectNoteRequest(t, router, http.MethodPost, endpoint, map[string]any{})
	if denied.Code != http.StatusForbidden && denied.Code != http.StatusNotFound {
		t.Fatalf("other designer bulk action = %d %s", denied.Code, denied.Body.String())
	}
	scope.Actor = oldActor
	for _, want := range []float64{101, 0} {
		response := projectNoteRequest(t, router, http.MethodPost, endpoint, map[string]any{})
		if response.Code != http.StatusOK {
			t.Fatalf("bulk HTTP = %d %s", response.Code, response.Body.String())
		}
		data := projectNoteData[map[string]any](t, response)
		if data["revoked_count"] != want {
			t.Fatalf("bulk count = %v; want %v", data["revoked_count"], want)
		}
	}
	*actor = 101
	for _, token := range []string{tokens[0], tokens[100]} {
		response := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/member-invitations/"+token, nil)
		if response.Code != http.StatusNotFound {
			t.Fatalf("bulk HTTP left a live invitation: %d %s", response.Code, response.Body.String())
		}
	}
}
