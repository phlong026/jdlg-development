package route

import (
	"context"
	"net/http"
	"testing"
	"time"

	"service/tracking"
)

// 阅读器按读者实际看到的冻结版本登记具名查看：live 链接在渲染期间前进到
// V2 时，仍在看 V1 的读者登记 V1；固定分享只接受被钉住的版本。
func TestProjectNoteViewRouteRecordsDisplayedLiveVersionAfterPublish(t *testing.T) {
	ctx := context.Background()
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	svc.Config.ProjectNoteLiveSharing = tracking.ProjectNoteLiveSharingValue(true)
	_, note, v1, fixed := createProjectNoteShare(t, svc, router)
	live, err := svc.ProjectNoteCreateLiveShare(ctx, *scope, v1.ID, svc.Now().Add(time.Hour), "view-live-share-key")
	if err != nil {
		t.Fatal(err)
	}
	*actor = 101
	sharePath := "/api/v1/miniprogram/project-notes/shared/" + live.Token
	shown := projectNoteData[tracking.ProjectNoteShareView](t, projectNoteRequest(t, router, http.MethodGet, sharePath, nil))
	if shown.Version.ID != v1.ID {
		t.Fatal("reader did not receive V1")
	}
	updated, err := svc.ProjectNoteSaveNote(ctx, *scope, note.ID, tracking.ProjectNoteDraft{Title: "第二版", Body: "第二版正文", BodyFormat: "plain"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	latest := projectNoteData[tracking.ProjectNoteShareView](t, projectNoteRequest(t, router, http.MethodGet, sharePath, nil))
	if latest.Version.ID == v1.ID {
		t.Fatal("live link did not advance to V2")
	}
	body := map[string]any{"event_id": "live-view-displayed-version", "profile_confirmed": true, "version_id": shown.Version.ID, "actor_id": 101}
	for i := 0; i < 2; i++ {
		rec := projectNoteRequest(t, router, http.MethodPost, sharePath+"/views", body)
		fact := projectNoteData[tracking.ProjectNoteViewFact](t, rec)
		if rec.Code != http.StatusOK || fact.VersionID != v1.ID || fact.Title != v1.Title {
			t.Fatalf("expected displayed V1, got HTTP %d %s", rec.Code, rec.Body.String())
		}
	}
	wrong := map[string]any{"event_id": "fixed-view-wrong-version", "profile_confirmed": true, "version_id": latest.Version.ID, "actor_id": 101}
	if rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+fixed.Token+"/views", wrong); rec.Code < 400 {
		t.Fatal("fixed share accepted another version")
	}
	*actor = 102
	if rec := projectNoteRequest(t, router, http.MethodPost, sharePath+"/views", body); rec.Code < 400 {
		t.Fatal("switched account accepted an earlier account's display")
	}
	*actor = 101
	if err = svc.ProjectNoteRevokeShare(ctx, *scope, live.ID); err != nil {
		t.Fatal(err)
	}
	if rec := projectNoteRequest(t, router, http.MethodPost, sharePath+"/views", body); rec.Code != http.StatusNotFound {
		t.Fatalf("revoked view = %d", rec.Code)
	}
	if _, err = svc.ProjectNoteDelete(ctx, *scope, note.ID, updated.Revision); err != nil {
		t.Fatal(err)
	}
	fixedPath := "/api/v1/miniprogram/project-notes/shared/" + fixed.Token
	archived := projectNoteData[tracking.ProjectNoteShareView](t, projectNoteRequest(t, router, http.MethodGet, fixedPath, nil))
	if archived.Version.ID != v1.ID {
		t.Fatal("retiring a draft changed its fixed archive")
	}
	body["event_id"] = "historical-fixed-view-event"
	if rec := projectNoteRequest(t, router, http.MethodPost, fixedPath+"/views", body); rec.Code != http.StatusOK {
		t.Fatalf("readable archival view = %d %s", rec.Code, rec.Body.String())
	}
}
