package route

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"service/tracking"
)

func TestProjectNoteImageVariantResizesWithoutChangingAspectRatio(t *testing.T) {
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 1600, 800))); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{384, 1280} {
		variant, mime := renderProjectNoteImage(original.Bytes(), size)
		cfg, _, err := image.DecodeConfig(bytes.NewReader(variant))
		if err != nil || mime != "image/png" || cfg.Width != size || cfg.Height != size/2 {
			t.Fatalf("size %d, variant %s %+v, err=%v", size, mime, cfg, err)
		}
	}
}

func TestProjectNoteImageVariantsKeepProjectAuthorizationAfterRenditionIsCached(t *testing.T) {
	router, _, scope, _ := newProjectNoteHandlerFixture(t)
	mediaDir := t.TempDir()
	if err := os.Chmod(mediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", mediaDir)
	const projects = "/api/v1/miniprogram/project-notes/projects"
	created := projectNoteRequest(t, router, http.MethodPost, projects, map[string]any{"name": "大图测试", "owner_id": "owner-a"})
	project := projectNoteData[tracking.ProjectNoteProject](t, created)
	mediaPath := projects + "/" + project.ID + "/media"
	uploaded := projectNoteMediaUploadSize(t, router, mediaPath, 1600, 800)
	media := projectNoteData[tracking.ProjectNoteMedia](t, uploaded)
	if uploaded.Code != http.StatusOK || media.Asset.ID == "" {
		t.Fatal(uploaded.Code, uploaded.Body.String())
	}
	original := projectNoteRequest(t, router, http.MethodGet, mediaPath+"/"+media.Asset.ID, nil)
	thumbnail := projectNoteRequest(t, router, http.MethodGet, mediaPath+"/"+media.Asset.ID+"?variant=thumb", nil)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(thumbnail.Body.Bytes()))
	if original.Code != http.StatusOK || thumbnail.Code != http.StatusOK || err != nil || cfg.Width != 384 || thumbnail.Body.Len() >= original.Body.Len() || thumbnail.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("status original=%d, thumb=%d, cfg=%+v, err=%v", original.Code, thumbnail.Code, cfg, err)
	}
	scope.Actor = 8
	crossDesigner := projectNoteRequest(t, router, http.MethodGet, mediaPath+"/"+media.Asset.ID+"?variant=thumb", nil)
	if crossDesigner.Code != http.StatusNotFound {
		t.Fatal(crossDesigner.Code, crossDesigner.Body.String())
	}
}

func TestProjectNoteImageVariantReturnsRetryableResponseWhenSlotsAreBusy(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	mediaDir := t.TempDir()
	if err := os.Chmod(mediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", mediaDir)
	const projects = "/api/v1/miniprogram/project-notes/projects"
	created := projectNoteRequest(t, router, http.MethodPost, projects, map[string]any{"name": "大图排队", "owner_id": "owner-a"})
	project := projectNoteData[tracking.ProjectNoteProject](t, created)
	mediaPath := projects + "/" + project.ID + "/media"
	uploaded := projectNoteMediaUploadSize(t, router, mediaPath, 1600, 800)
	media := projectNoteData[tracking.ProjectNoteMedia](t, uploaded)
	if uploaded.Code != http.StatusOK || media.Asset.ID == "" {
		t.Fatal(uploaded.Code, uploaded.Body.String())
	}
	for n := 0; n < cap(projectNoteImageSlots); n++ {
		projectNoteImageSlots <- struct{}{}
		defer func() { <-projectNoteImageSlots }()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	path := mediaPath + "/" + media.Asset.ID
	req := httptest.NewRequest(http.MethodGet, path+"?variant=thumb", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("congested variant returned %d Retry-After=%q", rec.Code, rec.Header().Get("Retry-After"))
	}
	original := projectNoteRequest(t, router, http.MethodGet, path, nil)
	if original.Code != http.StatusOK || original.Body.Len() == 0 {
		t.Fatalf("original during rendition congestion returned %d", original.Code)
	}
}

func TestRangedProjectCardStillReceivesBoundedThumbnail(t *testing.T) {
	router, _, _, _ := newProjectNoteHandlerFixture(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", dir)
	const projects = "/api/v1/miniprogram/project-notes/projects"
	p := projectNoteData[tracking.ProjectNoteProject](t, projectNoteRequest(t, router, http.MethodPost, projects, map[string]any{"name": "缩略图", "owner_id": "owner-a"}))
	path := projects + "/" + p.ID + "/media"
	asset := projectNoteData[tracking.ProjectNoteMedia](t, projectNoteMediaUploadSize(t, router, path, 1600, 800)).Asset
	req := httptest.NewRequest(http.MethodGet, path+"/"+asset.ID+"?variant=thumb", nil)
	req.Header.Set("Range", "bytes=0-1000")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(resp.Body.Bytes()))
	if resp.Code != 200 || err != nil || cfg.Width != 384 || cfg.Height != 192 {
		t.Fatalf("range thumb status=%d dims=%+v err=%v", resp.Code, cfg, err)
	}
}
