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

// 升级窗口里还在用旧版小程序的读者不上报展示版本与账号。服务端先上线时，
// 这些查看必须照修复前的做法按链接当前版本登记，不能变成 400 记不上。
func TestProjectNoteViewRouteKeepsAcceptingClientsThatDoNotReportTheDisplayedVersion(t *testing.T) {
	ctx := context.Background()
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	svc.Config.ProjectNoteLiveSharing = tracking.ProjectNoteLiveSharingValue(true)
	_, note, v1, _ := createProjectNoteShare(t, svc, router)
	live, err := svc.ProjectNoteCreateLiveShare(ctx, *scope, v1.ID, svc.Now().Add(time.Hour), "legacy-live-share-key")
	if err != nil {
		t.Fatal(err)
	}
	*actor = 101
	sharePath := "/api/v1/miniprogram/project-notes/shared/" + live.Token
	if _, err = svc.ProjectNoteSaveNote(ctx, *scope, note.ID, tracking.ProjectNoteDraft{Title: "第二版", Body: "第二版正文", BodyFormat: "plain"}, note.Revision); err != nil {
		t.Fatal(err)
	}
	latest := projectNoteData[tracking.ProjectNoteShareView](t, projectNoteRequest(t, router, http.MethodGet, sharePath, nil))

	legacy := map[string]any{"event_id": "legacy-view-event", "profile_confirmed": true}
	rec := projectNoteRequest(t, router, http.MethodPost, sharePath+"/views", legacy)
	fact := projectNoteData[tracking.ProjectNoteViewFact](t, rec)
	if rec.Code != http.StatusOK || fact.VersionID != latest.Version.ID || fact.ActorID != 101 {
		t.Fatalf("legacy client view = %d %s, want the link's current version %s", rec.Code, rec.Body.String(), latest.Version.ID)
	}
	// 只报其中一半既不是旧版小程序的形态，也不是新版小程序的形态：明确拒绝，不猜。
	for _, body := range []map[string]any{
		{"event_id": "half-reported-version", "profile_confirmed": true, "version_id": latest.Version.ID},
		{"event_id": "half-reported-actor", "profile_confirmed": true, "actor_id": 101},
	} {
		if rec := projectNoteRequest(t, router, http.MethodPost, sharePath+"/views", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("half-reported view %v = %d %s, want 400", body["event_id"], rec.Code, rec.Body.String())
		}
	}
	// 旧版小程序也仍然受「先确认头像和昵称」约束。
	legacy["event_id"] = "legacy-view-without-profile"
	legacy["profile_confirmed"] = false
	if rec := projectNoteRequest(t, router, http.MethodPost, sharePath+"/views", legacy); rec.Code != http.StatusBadRequest {
		t.Fatalf("legacy view without profile confirmation = %d %s, want 400", rec.Code, rec.Body.String())
	}
}

func TestProjectViewTimeUsesAuthorizedDisplayAndPreservesFirstReceipt(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	registerProjectPackageTestHandlers(router, svc, scope, actor)
	project, _, version, share := createProjectNoteShare(t, svc, router)
	delivery := createProjectPackage(t, router, project, version)
	*actor = 101
	created := svc.Now()
	now := created.Add(30 * time.Second)
	svc.Now = func() time.Time { return now }
	const base = "/api/v1/miniprogram/"
	pkg := base + "project-packages/shared/" + delivery.Token
	paths := map[string]string{
		"project":   base + "project-notes/member-projects/" + project.ID + "/versions/" + version.ID + "/views",
		"share":     base + "project-notes/shared/" + share.Token + "/views",
		"directory": pkg + "/views",
		"version":   pkg + "/versions/" + version.ID + "/views",
	}
	for kind, path := range paths {
		t.Run(kind, func(t *testing.T) {
			now = created.Add(30 * time.Second)
			withoutActor := map[string]any{"event_id": kind + "-no-account", "displayed_at": created}
			if kind != "project" {
				withoutActor["profile_confirmed"] = true
			}
			if rec := projectNoteRequest(t, router, http.MethodPost, path, withoutActor); rec.Code != http.StatusBadRequest {
				t.Fatalf("timestamp without displayed account: HTTP %d", rec.Code)
			}
			read := func(key string, displayed, wantView, wantReceived time.Time) {
				t.Helper()
				body := map[string]any{"event_id": kind + "-view-" + key, "actor_id": 101, "displayed_at": displayed}
				if kind != "project" {
					body["profile_confirmed"] = true
				}
				if kind == "share" {
					body["version_id"] = version.ID
				}
				rec := projectNoteRequest(t, router, http.MethodPost, path, body)
				if rec.Code != http.StatusOK {
					t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
				}
				fact := projectNoteData[struct {
					ViewedAt   time.Time `json:"viewed_at"`
					ReceivedAt time.Time `json:"received_at"`
				}](t, rec)
				if !fact.ViewedAt.Equal(wantView) || !fact.ReceivedAt.Equal(wantReceived) {
					t.Errorf("%s: view=%v received=%v, want %v %v", key, fact.ViewedAt, fact.ReceivedAt, wantView, wantReceived)
				}
			}
			displayed, first := created.Add(3*time.Second), now
			read("delayed", displayed, displayed, first)
			now = now.Add(10 * time.Second)
			read("delayed", now, displayed, first)
			read("future", now.Add(time.Second), now, now)
			read("before-grant", created.Add(-time.Second), now, now)
			now = displayed.Add(90 * time.Second)
			read("stale", displayed, now, now)
		})
	}
}
