package route

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

func registerProjectPackageTestHandlers(router *gin.Engine, svc *tracking.Service, scope *tracking.Scope, actor *int64) {
	manage := router.Group("/api/v1/miniprogram/project-notes", func(c *gin.Context) {
		c.Set(projectNoteScopeKey, *scope)
		c.Next()
	})
	shared := router.Group("/api/v1/miniprogram/project-packages", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Next()
	})
	registerProjectPackageHandlers(manage, shared, svc, func(*gin.Context) int64 { return *actor })
}

func createProjectPackage(t *testing.T, router *gin.Engine, project tracking.ProjectNoteProject, version tracking.ProjectNoteVersion) tracking.ProjectPackageDelivery {
	t.Helper()
	draftRec := projectNoteRequest(t, router, http.MethodPut, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/packages/draft", map[string]any{
		"version_ids": []string{version.ID}, "recipient_ids": []int64{101}, "idempotency_key": "package-route-draft-1",
	})
	if draftRec.Code != http.StatusOK {
		t.Fatal(draftRec.Code, draftRec.Body.String())
	}
	draft := projectNoteData[tracking.ProjectPackageDraft](t, draftRec)
	previewRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/packages/"+draft.ID+"/preview", nil)
	if previewRec.Code != http.StatusOK {
		t.Fatal(previewRec.Code, previewRec.Body.String())
	}
	preview := projectNoteData[tracking.ProjectPackagePreview](t, previewRec)
	publishRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/packages/"+draft.ID+"/publish", map[string]any{
		"expected_revision": draft.Revision, "preview_signature": preview.Signature,
		"expires_at": time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC), "idempotency_key": "package-route-publish-1",
	})
	if publishRec.Code != http.StatusOK {
		t.Fatal(publishRec.Code, publishRec.Body.String())
	}
	return projectNoteData[tracking.ProjectPackageDelivery](t, publishRec)
}

func TestProjectPackageRoutesKeepManagerScopeAndInvitedActorSeparate(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	registerProjectPackageTestHandlers(router, svc, scope, actor)
	project, _, version, _ := createProjectNoteShare(t, svc, router)
	delivery := createProjectPackage(t, router, project, version)
	if delivery.Token == "" {
		t.Fatal("publish did not return the one-time package token")
	}

	*actor = 101
	sharedRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-packages/shared/"+delivery.Token, nil)
	if sharedRec.Code != http.StatusOK {
		t.Fatal(sharedRec.Code, sharedRec.Body.String())
	}
	view := projectNoteData[tracking.ProjectPackageView](t, sharedRec)
	if len(view.Items) != 1 || view.Items[0].VersionID != version.ID || len(view.Delivery.RecipientIDs) != 0 {
		t.Fatalf("unexpected invited directory: %#v", view)
	}

	*actor = 102
	denied := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-packages/shared/"+delivery.Token, nil)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("unselected member status = %d, want 403: %s", denied.Code, denied.Body.String())
	}
}

func TestProjectPackageRoutesBindChildActionsToExactVersion(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	registerProjectPackageTestHandlers(router, svc, scope, actor)
	project, _, version, _ := createProjectNoteShare(t, svc, router)
	if rec := projectNoteRequest(t, router, http.MethodPut, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/confirmer", map[string]any{"account_id": 101}); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	delivery := createProjectPackage(t, router, project, version)
	*actor = 101

	versionPath := "/api/v1/miniprogram/project-packages/shared/" + delivery.Token + "/versions/" + version.ID
	if rec := projectNoteRequest(t, router, http.MethodGet, versionPath, nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	feedbackRec := projectNoteRequest(t, router, http.MethodPost, versionPath+"/feedback", map[string]any{
		"text": "调整门厅", "satisfaction": tracking.ProjectNoteSatisfactionNeedsAdjustment, "idempotency_key": "package-route-feedback-1",
	})
	if feedbackRec.Code != http.StatusOK {
		t.Fatal(feedbackRec.Code, feedbackRec.Body.String())
	}
	confirmRec := projectNoteRequest(t, router, http.MethodPost, versionPath+"/confirm", map[string]any{"idempotency_key": "package-route-confirm-1"})
	if confirmRec.Code != http.StatusOK {
		t.Fatal(confirmRec.Code, confirmRec.Body.String())
	}

	missingAck := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-packages/shared/"+delivery.Token+"/receipts", map[string]any{"event_id": "package-route-receipt-1", "version_id": version.ID})
	if missingAck.Code != http.StatusBadRequest {
		t.Fatalf("implicit receipt status = %d, want 400", missingAck.Code)
	}
	ack := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-packages/shared/"+delivery.Token+"/receipts", map[string]any{"event_id": "package-route-receipt-1", "version_id": version.ID, "acknowledged": true})
	if ack.Code != http.StatusOK {
		t.Fatal(ack.Code, ack.Body.String())
	}

	outside := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-packages/shared/"+delivery.Token+"/versions/not-in-manifest", nil)
	if outside.Code != http.StatusNotFound {
		t.Fatalf("outside manifest status = %d, want 404", outside.Code)
	}
}

func TestProjectPackageRoutesRecordDirectoryAndExactVersionViews(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	registerProjectPackageTestHandlers(router, svc, scope, actor)
	project, _, version, _ := createProjectNoteShare(t, svc, router)
	delivery := createProjectPackage(t, router, project, version)
	*actor = 101
	root := "/api/v1/miniprogram/project-packages/shared/" + delivery.Token

	directoryRec := projectNoteRequest(t, router, http.MethodPost, root+"/views", map[string]any{"event_id": "package-route-directory-view-1", "profile_confirmed": true})
	if directoryRec.Code != http.StatusOK {
		t.Fatal(directoryRec.Code, directoryRec.Body.String())
	}
	directory := projectNoteData[tracking.ProjectNoteViewFact](t, directoryRec)
	if !directory.Recorded || directory.VersionID != "" || directory.NoteID != "" || directory.Title != project.Name+" · 分享资料" {
		t.Fatalf("directory view = %#v", directory)
	}

	versionRec := projectNoteRequest(t, router, http.MethodPost, root+"/versions/"+version.ID+"/views", map[string]any{"event_id": "package-route-version-view-1", "profile_confirmed": true})
	if versionRec.Code != http.StatusOK {
		t.Fatal(versionRec.Code, versionRec.Body.String())
	}
	versionView := projectNoteData[tracking.ProjectNoteViewFact](t, versionRec)
	if !versionView.Recorded || versionView.VersionID != version.ID || versionView.NoteID != version.NoteID || versionView.Title != version.Title || versionView.Revision != version.Revision {
		t.Fatalf("version view = %#v", versionView)
	}

	missingProfile := projectNoteRequest(t, router, http.MethodPost, root+"/views", map[string]any{"event_id": "package-route-directory-view-2"})
	if missingProfile.Code != http.StatusBadRequest {
		t.Fatalf("missing profile status = %d, want 400", missingProfile.Code)
	}
}

func TestProjectPackageRoutesRejectPathBodyIdentityMismatch(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	registerProjectPackageTestHandlers(router, svc, scope, actor)
	project, _, version, _ := createProjectNoteShare(t, svc, router)
	rec := projectNoteRequest(t, router, http.MethodPut, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/packages/draft", map[string]any{
		"project_id": "another-project", "version_ids": []string{version.ID}, "recipient_ids": []int64{101}, "idempotency_key": "package-route-mismatch-1",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("path/body mismatch status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestProjectPackageRoutesPreviewAndFreezeSavedNote(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	registerProjectPackageTestHandlers(router, svc, scope, actor)
	project, note, _, _ := createProjectNoteShare(t, svc, router)
	draftRec := projectNoteRequest(t, router, http.MethodPut, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/packages/draft", map[string]any{
		"note_selections": []map[string]any{{"note_id": note.ID, "revision": note.Revision}},
		"recipient_ids":   []int64{101}, "idempotency_key": "package-route-note-draft-1",
	})
	if draftRec.Code != http.StatusOK {
		t.Fatal(draftRec.Code, draftRec.Body.String())
	}
	draft := projectNoteData[tracking.ProjectPackageDraft](t, draftRec)
	previewRec := projectNoteRequest(t, router, http.MethodGet, "/api/v1/miniprogram/project-notes/packages/"+draft.ID+"/preview", nil)
	preview := projectNoteData[tracking.ProjectPackagePreview](t, previewRec)
	if previewRec.Code != http.StatusOK || len(preview.Items) != 1 || !preview.Items[0].PendingFreeze {
		t.Fatalf("preview = %#v, status=%d", preview, previewRec.Code)
	}
	publishRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/packages/"+draft.ID+"/publish", map[string]any{
		"expected_revision": draft.Revision, "preview_signature": preview.Signature,
		"expires_at": time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC), "idempotency_key": "package-route-note-publish-1",
	})
	delivery := projectNoteData[tracking.ProjectPackageDelivery](t, publishRec)
	if publishRec.Code != http.StatusOK || len(delivery.Items) != 1 || delivery.Items[0].VersionID == "" || delivery.Items[0].PendingFreeze {
		t.Fatalf("delivery = %#v, status=%d", delivery, publishRec.Code)
	}
}

func TestProjectNoteRouteRegistrationIncludesIndependentPackageRecipientRoot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{Tenant: "project-notes", Enabled: true})
	registerProjectNoteRoutes(router.Group("/api/v1"), svc, &model.UserModel{}, nil)
	routes := map[string]bool{}
	for _, route := range router.Routes() {
		routes[route.Method+" "+route.Path] = true
	}
	for _, want := range []string{
		"PUT /api/v1/miniprogram/project-notes/projects/:id/packages/draft",
		"POST /api/v1/miniprogram/project-notes/shared/:token/media/:id/playback",
		"GET /api/v1/miniprogram/project-packages/shared/:token",
		"POST /api/v1/miniprogram/project-packages/shared/:token/views",
		"GET /api/v1/miniprogram/project-packages/shared/:token/versions/:version",
		"GET /api/v1/miniprogram/project-packages/shared/:token/versions/:version/media/:media/reader-preview",
		"POST /api/v1/miniprogram/project-packages/shared/:token/versions/:version/views",
		"POST /api/v1/miniprogram/project-packages/shared/:token/versions/:version/media/:id/playback",
		"GET /api/v1/shared-video/:ticket",
	} {
		if !routes[want] {
			t.Fatalf("missing registered package route %s", want)
		}
	}
}

func TestProjectPackageReaderPreviewOnlyReadsPreparedPrivateImage(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	registerProjectPackageTestHandlers(router, svc, scope, actor)
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	originals := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	previews := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = originals, previews
	const projects = "/api/v1/miniprogram/project-notes/projects"
	projectRec := projectNoteRequest(t, router, http.MethodPost, projects, map[string]any{"name": "合成交付项目", "owner_id": "owner-a"})
	if projectRec.Code != http.StatusOK {
		t.Fatalf("create project status=%d: %s", projectRec.Code, projectRec.Body)
	}
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)
	if added := projectNoteRequest(t, router, http.MethodPost, projects+"/"+project.ID+"/members/101", nil); added.Code != http.StatusOK {
		t.Fatalf("add invited actor status=%d: %s", added.Code, added.Body)
	}
	asset := tracking.Asset{
		ID: strings.Repeat("1d", 16), Kind: "image", MIME: "image/png", Width: 1200, Height: 900,
		URL: projects + "/" + project.ID + "/media/" + strings.Repeat("1d", 16),
	}
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 1200, 900))); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(original.Bytes())
	op, _, err := svc.ProjectNotePrepareMedia(t.Context(), *scope, project.ID, asset, hex.EncodeToString(digest[:]), "upload")
	if err != nil {
		t.Fatal(err)
	}
	if err := originals.Put(t.Context(), svc.Config.Tenant, asset.ID, original.Bytes(), asset.MIME); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ProjectNoteFinalizeMedia(t.Context(), *scope, project.ID, asset.ID, op); err != nil {
		t.Fatal(err)
	}
	noteRec := projectNoteRequest(t, router, http.MethodPost, projects+"/"+project.ID+"/notes", map[string]any{
		"title": "交付首版", "body": "固定正文", "body_format": "plain", "media_ids": []string{asset.ID},
	})
	if noteRec.Code != http.StatusOK {
		t.Fatalf("create package fixture note status=%d: %s", noteRec.Code, noteRec.Body)
	}
	note := projectNoteData[tracking.ProjectNote](t, noteRec)
	versionRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/notes/"+note.ID+"/versions", map[string]any{"expected_revision": note.Revision})
	if versionRec.Code != http.StatusOK {
		t.Fatalf("freeze package fixture status=%d: %s", versionRec.Code, versionRec.Body)
	}
	version := projectNoteData[tracking.ProjectNoteVersion](t, versionRec)
	delivery := createProjectPackage(t, router, project, version)
	root := "/api/v1/miniprogram/project-packages/shared/" + delivery.Token + "/versions/"
	uri := root + version.ID + "/media/" + asset.ID
	read := func(path string) *httptest.ResponseRecorder {
		response := newMediaDeadlineRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.RemoteAddr = "192.0.2.201:57000"
		router.ServeHTTP(response, request)
		return response.ResponseRecorder
	}
	*actor = 101
	missing := read(uri + "/reader-preview")
	if missing.Code != http.StatusNoContent || missing.Body.Len() != 0 || missing.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("authorized preview cache miss: status=%d bytes=%d", missing.Code, missing.Body.Len())
	}
	if reads, writes := previewStoreCount(previews); reads != 1 || writes != 0 {
		t.Fatalf("cache-miss visit must not warm the cache: reads=%d writes=%d", reads, writes)
	}

	key := readerPreviewKey(svc, uploadedProjectThumbSpec, asset.ID)
	small, err := buildReaderPreview(original.Bytes(), uploadedProjectThumbSpec)
	if err != nil || len(small.data) > 96<<10 {
		t.Fatalf("fixture thumbnail not prepared, mime=%s size=%d err=%v", small.mime, len(small.data), err)
	}
	if err = previews.Put(t.Context(), svc.Config.Tenant, key, small.data, small.mime); err != nil {
		t.Fatal(err)
	}
	ready := read(uri + "/reader-preview")
	if ready.Code != http.StatusOK || !bytes.Equal(ready.Body.Bytes(), small.data) || ready.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("prepared first screen status=%d bytes=%d", ready.Code, ready.Body.Len())
	}
	gets, puts := previewStoreCount(previews)
	for _, tc := range []struct {
		actor int64
		path  string
		want  int
	}{
		{0, uri + "/reader-preview", http.StatusUnauthorized},
		{102, uri + "/reader-preview", http.StatusForbidden},
		{101, root + "unshared-version/media/" + asset.ID + "/reader-preview", http.StatusNotFound},
		{101, root + version.ID + "/media/unshared-material/reader-preview", http.StatusNotFound},
	} {
		*actor = tc.actor
		got := read(tc.path)
		if got.Code != tc.want || bytes.Equal(got.Body.Bytes(), small.data) {
			t.Fatalf("out-of-scope preview status=%d want=%d", got.Code, tc.want)
		}
	}
	if after, afterPuts := previewStoreCount(previews); after != gets || afterPuts != puts {
		t.Fatalf("denied or wrong fixed version probed private cache: %d/%d -> %d/%d", gets, puts, after, afterPuts)
	}
	if sourceReads, sourceWrites := previewStoreCount(originals); sourceReads != 0 || sourceWrites != 1 {
		t.Fatalf("read-only previews touched originals read=%d write=%d", sourceReads, sourceWrites)
	}
	full := read(uri)
	if full.Code != http.StatusOK || !bytes.Equal(full.Body.Bytes(), original.Bytes()) {
		t.Fatalf("explicit raw image changed: status=%d bytes=%d", full.Code, full.Body.Len())
	}
	rangeRequest := httptest.NewRequest(http.MethodGet, uri, nil)
	rangeRequest.Header.Set("Range", "bytes=0-31")
	rangeRequest.RemoteAddr = "192.0.2.201:57000"
	ranged := newMediaDeadlineRecorder()
	router.ServeHTTP(ranged, rangeRequest)
	if ranged.Code != http.StatusPartialContent || !bytes.Equal(ranged.Body.Bytes(), original.Bytes()[:32]) {
		t.Fatalf("explicit protected raw range changed: status=%d bytes=%d", ranged.Code, ranged.Body.Len())
	}
	if result := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/package-deliveries/"+delivery.ID+"/revoke", nil); result.Code != http.StatusOK {
		t.Fatalf("fixture revocation status=%d: %s", result.Code, result.Body)
	}
	if result := read(uri + "/reader-preview"); result.Code != http.StatusNotFound || bytes.Equal(result.Body.Bytes(), small.data) {
		t.Fatalf("revocation served thumbnail status=%d", result.Code)
	}
	if after, _ := previewStoreCount(previews); after != gets {
		t.Fatalf("revoked lookup touched cover store: %d -> %d", gets, after)
	}
}

func TestProjectPackageViewsRejectChangedDisplayedAccount(t *testing.T) {
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	registerProjectPackageTestHandlers(router, svc, scope, actor)
	project, _, version, _ := createProjectNoteShare(t, svc, router)
	delivery := createProjectPackage(t, router, project, version)
	*actor = 101
	root := "/api/v1/miniprogram/project-packages/shared/" + delivery.Token
	for kind, path := range map[string]string{"directory": root + "/views", "version": root + "/versions/" + version.ID + "/views"} {
		for _, check := range []struct{ account, status int }{{102, http.StatusConflict}, {0, http.StatusBadRequest}, {101, http.StatusOK}} {
			rec := projectNoteRequest(t, router, http.MethodPost, path, map[string]any{"event_id": "account-view-" + kind, "actor_id": check.account, "profile_confirmed": true})
			if rec.Code != check.status {
				t.Errorf("%s actor=%d: got %d, want %d", kind, check.account, rec.Code, check.status)
			}
		}
	}
}
