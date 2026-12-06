package route

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

func createSharedImageFixture(t *testing.T) (*tracking.Service, tracking.Scope, *int64, *gin.Engine, tracking.ProjectNoteVersion, tracking.ProjectNoteShare, tracking.Asset, []byte) {
	t.Helper()
	router, svc, scope, actor := newProjectNoteHandlerFixture(t)
	mediaDir := t.TempDir()
	t.Setenv("TRACKING_MEDIA_DIR", mediaDir)
	projectRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects", map[string]any{"name": "图片方案", "owner_id": "owner-a"})
	if projectRec.Code != http.StatusOK {
		t.Fatal(projectRec.Code, projectRec.Body.String())
	}
	project := projectNoteData[tracking.ProjectNoteProject](t, projectRec)
	if rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/members/101", nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(2, 0, 5, 3))); err != nil {
		t.Fatal(err)
	}
	pictureBytes := picture.Bytes()
	digest := sha256.Sum256(pictureBytes)
	asset := tracking.Asset{ID: strings.Repeat("c", 32), Kind: "image", MIME: "image/png", URL: "/api/v1/miniprogram/project-notes/projects/" + project.ID + "/media/" + strings.Repeat("c", 32), Width: 3, Height: 3}
	operation, _, err := svc.ProjectNotePrepareMedia(context.Background(), *scope, project.ID, asset, hex.EncodeToString(digest[:]), "upload")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(mediaDir, asset.ID), pictureBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ProjectNoteFinalizeMedia(context.Background(), *scope, project.ID, asset.ID, operation); err != nil {
		t.Fatal(err)
	}
	noteRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/projects/"+project.ID+"/notes", map[string]any{"title": "图片首版", "body": "方案图片", "body_format": "plain", "media_ids": []string{asset.ID}})
	if noteRec.Code != http.StatusOK {
		t.Fatal(noteRec.Code, noteRec.Body.String())
	}
	note := projectNoteData[tracking.ProjectNote](t, noteRec)
	versionRec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/notes/"+note.ID+"/versions", map[string]any{"expected_revision": note.Revision})
	if versionRec.Code != http.StatusOK {
		t.Fatal(versionRec.Code, versionRec.Body.String())
	}
	version := projectNoteData[tracking.ProjectNoteVersion](t, versionRec)
	liveShare, err := svc.ProjectNoteCreateLiveShare(context.Background(), *scope, version.ID, svc.Now().Add(time.Hour), "shared-original-image")
	if err != nil {
		t.Fatal(err)
	}
	return svc, *scope, actor, router, version, liveShare, asset, pictureBytes
}

func TestProjectNoteLiveOriginalImageAuthorizesInvitedAccountAndVersion(t *testing.T) {
	t.Setenv("TRACKING_PROJECT_NOTE_LIVE_ENABLED", "true")
	svc, scope, actor, router, version, share, asset, picture := createSharedImageFixture(t)
	*actor = 101
	path := "/api/v1/miniprogram/project-notes/shared/" + share.Token + "/media/" + asset.ID + "?actor_id=101&operation_id=save-original-attempt&version_id=" + url.QueryEscape(version.ID)
	rec := projectNoteRequest(t, router, http.MethodGet, path, nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), picture) || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("authorized original=%d cache=%q body=%q", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
	}
	if _, err := svc.ProjectNoteSaveNote(context.Background(), scope, version.NoteID, tracking.ProjectNoteDraft{
		Title: "图片第二版", Body: "图片新版", BodyFormat: "plain", MediaIDs: []string{asset.ID},
	}, version.Revision); err != nil {
		t.Fatal(err)
	}
	moved := projectNoteRequest(t, router, http.MethodGet, path, nil)
	if moved.Code != http.StatusConflict || strings.Contains(moved.Body.String(), string(picture)) {
		t.Fatalf("moved version=%d body=%q", moved.Code, moved.Body.String())
	}
}
