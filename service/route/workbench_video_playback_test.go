package route

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"service/tracking"
)

func TestPrivateWorkbenchVideoPlayback(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	dir := t.TempDir()
	t.Setenv("TRACKING_MEDIA_DIR", dir)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	currentScope := scope
	accountActive := true
	scopeChecks := 0
	registerSharedVideoPlaybackRoutes(router.Group("/api/v1"), svc, func(ctx context.Context, actor int64, kind sharedVideoKind) error {
		if _, ok := ctx.Deadline(); !ok || actor != scope.Actor || kind != sharedVideoWorkbench {
			t.Fatalf("unbound account verification: actor=%d kind=%s", actor, kind)
		}
		if !accountActive {
			return &tracking.Error{Status: http.StatusForbidden, Message: "账号已停用"}
		}
		return nil
	}, func(ctx context.Context, actor int64) (tracking.Scope, error) {
		if _, ok := ctx.Deadline(); !ok || actor != scope.Actor {
			t.Fatalf("unbound scope lookup: actor=%d", actor)
		}
		scopeChecks++
		return currentScope, nil
	})
	video := []byte("0000ftypisom-workbench-video-range")
	videoID := strings.Repeat("v", 32)
	imageID := strings.Repeat("i", 32)
	badMIME := strings.Repeat("m", 32)
	otherID := strings.Repeat("x", 32)
	for _, item := range []struct{ id, kind, mime, owner string }{
		{videoID, "video", "video/mp4", "owner-a"},
		{imageID, "image", "image/jpeg", "owner-a"},
		{badMIME, "video", "video/quicktime", "owner-a"},
		{otherID, "video", "video/mp4", "owner-b"},
	} {
		asset := tracking.Asset{ID: item.id, Kind: item.kind, MIME: item.mime, URL: "/api/v1/miniprogram/tracking/media/" + item.id}
		seedScope := scope
		seedScope.Owners = []string{item.owner}
		if err := svc.AddMedia(t.Context(), seedScope, asset, item.owner); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, videoID), video, 0600); err != nil {
		t.Fatal(err)
	}
	issue := func(id string) *httptest.ResponseRecorder {
		return workbenchRequest(t, router, http.MethodPost, "/workbench/media/"+id+"/playback", map[string]any{})
	}
	for _, id := range []string{imageID, badMIME, otherID, "malformed"} {
		if rec := issue(id); rec.Code != http.StatusNotFound {
			t.Fatalf("issue invalid/foreign=%d %s", rec.Code, rec.Body.String())
		}
	}
	rec := issue(videoID)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("issue private video=%d %s", rec.Code, rec.Body.String())
	}
	playback := playbackURL(t, rec.Body.Bytes())
	if !strings.HasPrefix(playback, "/api/v1/shared-video/") || strings.Contains(playback, videoID) {
		t.Fatalf("unexpected playback URL: %s", playback)
	}

	readRange := func(method, target string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, nil)
		req.Header.Set("Range", "bytes=4-11")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != status || out.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s range=%d want=%d %s", method, out.Code, status, out.Body.String())
		}
		return out
	}
	get := readRange(http.MethodGet, playback, http.StatusPartialContent)
	head := readRange(http.MethodHead, playback, http.StatusPartialContent)
	wantRange := fmt.Sprintf("bytes 4-11/%d", len(video))
	if get.Body.String() != string(video[4:12]) || head.Body.Len() != 0 ||
		get.Header().Get("Content-Range") != wantRange || head.Header().Get("Content-Range") != wantRange ||
		get.Header().Get("Content-Type") != "video/mp4" || scopeChecks != 2 {
		t.Fatalf("range get/head body=%q/%q headers=%v/%v scope checks=%d", get.Body.String(), head.Body.String(), get.Header(), head.Header(), scopeChecks)
	}

	currentScope.Owners = []string{"owner-b"}
	readRange(http.MethodGet, playback, http.StatusNotFound)
	currentScope = scope
	currentScope.Manage, currentScope.View = false, true
	readRange(http.MethodHead, playback, http.StatusNotFound)
	currentScope = scope
	accountActive = false
	readRange(http.MethodGet, playback, http.StatusForbidden)
	if scopeChecks != 4 {
		t.Fatalf("disabled account bypassed authorization order: scope checks=%d", scopeChecks)
	}
	accountActive = true

	for _, mutation := range []struct {
		id     string
		expiry time.Time
		status int
	}{
		{badMIME, time.Now().Add(time.Minute), http.StatusNotFound},
		{imageID, time.Now().Add(time.Minute), http.StatusNotFound},
		{videoID, time.Now().Add(-time.Minute), http.StatusForbidden},
	} {
		path, err := issueSharedVideoPlaybackAt(sharedVideoPlaybackGrant{Kind: sharedVideoWorkbench, Actor: scope.Actor, AssetID: mutation.id}, mutation.expiry)
		if err != nil {
			t.Fatal(err)
		}
		readRange(http.MethodGet, path, mutation.status)
	}
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "false")
	if rec := issue(videoID); rec.Code != http.StatusForbidden {
		t.Fatalf("disabled route signed a workbench video: %d %s", rec.Code, rec.Body.String())
	}
	readRange(http.MethodGet, playback, http.StatusForbidden)
}
