package route

import (
	"context"
	"net/http"
	"testing"
)

func TestMemberVideoPlaybackRechecksMembershipAfterTicketIssue(t *testing.T) {
	svc, scope, actor, router, project, version, _, asset, _ := createSharedVideoFixture(t)
	*actor = 101
	issued := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/member-projects/"+project.ID+"/versions/"+version.ID+"/media/"+asset.ID+"/playback", nil)
	if issued.Code != http.StatusOK {
		t.Fatal(issued.Code, issued.Body.String())
	}
	playback := playbackURL(t, issued.Body.Bytes())
	if err := svc.ProjectNoteRevokeMember(context.Background(), scope, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	denied := projectNoteRequest(t, router, http.MethodGet, playback, nil)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("revoked member streaming: %d %s", denied.Code, denied.Body.String())
	}
}

func TestMemberPlaybackTicketCannotBypassShareRevocation(t *testing.T) {
	svc, scope, actor, router, project, version, share, asset, _ := createSharedVideoFixture(t)
	*actor = 101
	issued := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/member-projects/"+project.ID+"/versions/"+version.ID+"/media/"+asset.ID+"/playback", nil)
	if issued.Code != http.StatusOK {
		t.Fatal(issued.Code, issued.Body.String())
	}
	playback := playbackURL(t, issued.Body.Bytes())
	if err := svc.ProjectNoteRevokeShare(context.Background(), scope, share.ID); err != nil {
		t.Fatal(err)
	}
	denied := projectNoteRequest(t, router, http.MethodGet, playback, nil)
	if denied.Code != http.StatusNotFound {
		t.Fatalf("member ticket bypassed revoked share: %d %s", denied.Code, denied.Body.String())
	}
}

func TestMemberViewMustMatchVisibleAccountAndActiveMembership(t *testing.T) {
	svc, scope, actor, router, project, version, _, _, _ := createSharedVideoFixture(t)
	*actor = 101
	path := "/api/v1/miniprogram/project-notes/member-projects/" + project.ID + "/versions/" + version.ID + "/views"
	check := func(account int64, status int) {
		t.Helper()
		rec := projectNoteRequest(t, router, http.MethodPost, path, map[string]any{"event_id": "view-member-001", "actor_id": account})
		if rec.Code != status {
			t.Fatalf("want %d, got %d %s", status, rec.Code, rec.Body.String())
		}
	}
	check(0, http.StatusBadRequest)
	check(102, http.StatusConflict)
	check(101, http.StatusOK)
	check(101, http.StatusOK)
	if err := svc.ProjectNoteRevokeMember(context.Background(), scope, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	check(101, http.StatusForbidden)
}
