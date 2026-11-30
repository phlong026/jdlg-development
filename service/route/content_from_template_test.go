package route

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"service/contentimport"
	"service/model"
	"service/tracking"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestImportTemplateRejectsAbsentOrOtherOwnerAndUnpublished(t *testing.T) {
	for _, template := range []*model.Template{
		nil,
		{ID: 9, CreatorUserID: 8, PublishScope: "square", Status: "published"},
		{ID: 9, CreatorUserID: 7, PublishScope: "square", Status: "draft"},
		{ID: 9, CreatorUserID: 0, PublishScope: "square", Status: "published"},
	} {
		scope := tracking.Scope{Actor: 7, Manage: true, Owners: []string{"designer-7"}}
		router := gin.New()
		router.POST("/", newTemplateContentImportHandler(nil, func(int64) (*model.Template, error) {
			return template, nil
		}, nil, func(*gin.Context) tracking.Scope { return scope }))
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"template_id":9}`))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != 404 {
			t.Fatalf("response status %d: %s", response.Code, response.Body)
		}
	}
}

func TestTemplateImportPreservesImageOrderAndSkipsThumbnailVariants(t *testing.T) {
	first := "https://static.jiadilingguang.com/templates/one.jpg"
	second := "https://static.jiadilingguang.com/templates/two.jpg"
	template := &model.Template{Images: `["` + first + `","` + second + `","` + first + `"]`, PreviewURL: "https://static.jiadilingguang.com/derived_images/preview.jpg"}
	images := templateImportImageURLs(template)
	if len(images) != 2 || images[0] != first || images[1] != second {
		t.Fatalf("unexpected images: %v", images)
	}
}

func TestTemplateImportUsesExplicitDetailPreviewWithoutOriginals(t *testing.T) {
	template := &model.Template{Thumbnail: "https://static.jiadilingguang.com/thumb.jpg"}
	if got := templateImportImageURLs(template); len(got) != 0 {
		t.Fatalf("list thumbnail was mistaken for an original: %v", got)
	}
	template.PreviewURL = "https://static.jiadilingguang.com/detail.jpg"
	if got := templateImportImageURLs(template); len(got) != 1 || got[0] != template.PreviewURL {
		t.Fatalf("explicit detail preview was not used: %v", got)
	}
}

func TestTemplateContentImportRetryReusesDraftAndPrivateMedia(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", dir)
	scope := tracking.Scope{Tenant: "workbench", Actor: 7, Manage: true, Owners: []string{"designer-7"}}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	var source bytes.Buffer
	if err := jpeg.Encode(&source, image.NewGray(image.Rect(0, 0, 10, 12)), nil); err != nil {
		t.Fatal(err)
	}
	seen := make([]string, 0)
	template := &model.Template{
		ID: 9, CreatorUserID: 7, PublishScope: "square", Status: "published", Name: "图文",
		Description: "公开文案" + model.LegacyTemplatePromptPrefix + "private-prompt",
		Images:      `["https://static.jiadilingguang.com/templates/1.jpg","https://static.jiadilingguang.com/templates/2.jpg"]`,
	}
	router.POST("/template-import", newTemplateContentImportHandler(svc, func(int64) (*model.Template, error) { return template, nil },
		func(ctx context.Context, platform contentimport.Platform, url string, max int64) ([]byte, string, error) {
			if platform != "square_template" || max != 10<<20 {
				t.Fatalf("unexpected fetch: %q %d", platform, max)
			}
			seen = append(seen, url)
			return source.Bytes(), "image/jpeg", nil
		}, func(*gin.Context) tracking.Scope { return scope }))
	var first string
	for attempt := 0; attempt < 2; attempt++ {
		result := workbenchRequest(t, router, http.MethodPost, "/template-import", map[string]int{"template_id": 9})
		var body struct {
			Data struct {
				ID string `json:"content_id"`
			}
		}
		if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &body) != nil || body.Data.ID == "" {
			t.Fatalf("draft creation failed: %d %s", result.Code, result.Body)
		}
		if first == "" {
			first = body.Data.ID
		} else if first != body.Data.ID {
			t.Fatalf("repeat created another draft: %s", body.Data.ID)
		}
	}
	if len(seen) != 2 || !strings.HasSuffix(seen[0], "/1.jpg") || !strings.HasSuffix(seen[1], "/2.jpg") {
		t.Fatalf("wrong order or refetched files: %v", seen)
	}
	item := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+first, nil)
	var result struct{ Data tracking.Content }
	if item.Code != 200 || json.Unmarshal(item.Body.Bytes(), &result) != nil {
		t.Fatalf("draft readback failed: %s", item.Body)
	}
	draft := result.Data
	if draft.Status != "draft" || draft.Presentation != "gallery" || draft.Cover == nil || len(draft.Media) != 2 ||
		draft.Cover.ID != draft.Media[0].ID || strings.Contains(draft.Body, "private-prompt") || !strings.Contains(draft.Body, "公开文案") {
		t.Fatalf("wrong draft: %s", item.Body)
	}
}
