package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

func TestImportTemplateRejectsMissingAndNonPublicSources(t *testing.T) {
	for _, template := range []*model.Template{
		nil,
		{ID: 9, CreatorUserID: 8, PublishScope: "personal", Status: "published"},
		{ID: 9, CreatorUserID: 7, PublishScope: "square", Status: "draft"},
		{ID: 10, CreatorUserID: 0, PublishScope: "square", Status: "published"},
	} {
		scope := tracking.Scope{Actor: 7, Manage: true, Owners: []string{"designer-7"}}
		router := gin.New()
		router.POST("/", newTemplateContentImportHandler(nil, func(int64) (*model.Template, error) {
			return template, nil
		}, nil, nil, func(*gin.Context) tracking.Scope { return scope }))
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
	images := templateImportImageURLs(template, false)
	if len(images) != 2 || images[0] != first || images[1] != second {
		t.Fatalf("unexpected images: %v", images)
	}
}

func TestTemplateImportUsesDetailPreviewThenListCoverWithoutOriginals(t *testing.T) {
	template := &model.Template{Thumbnail: "https://static.jiadilingguang.com/thumb.jpg"}
	if got := templateImportImageURLs(template, false); len(got) != 1 || got[0] != template.Thumbnail {
		t.Fatalf("legacy template with only a public cover lost its available image: %v", got)
	}
	template.PreviewURL = "https://static.jiadilingguang.com/detail.jpg"
	if got := templateImportImageURLs(template, false); len(got) != 1 || got[0] != template.PreviewURL {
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
	const route = "pages/templatesquaredetails/templatesquaredetails"
	ctx := context.Background()
	svc.Config.DefaultOwner = scope.Owners[0]
	svc.Config.Routes[route] = tracking.Route{Public: true}
	svc.ResolveLegacy = func(string, int64) (tracking.LegacyMetadata, error) {
		return tracking.LegacyMetadata{Title: template.Name, Type: "template", VersionSeed: "template-v1"}, nil
	}
	visit := tracking.EntryInput{Route: route, Content: tracking.LegacyID(route, template.ID), Client: "template-visitor", Consent: "v1"}
	if _, err := svc.Enter(ctx, visit, scope.Actor); err != nil {
		t.Fatal(err)
	}
	list := func() []tracking.Content {
		t.Helper()
		res := workbenchRequest(t, router, http.MethodGet, "/workbench/contents", nil)
		var page struct {
			Data struct{ Items []tracking.Content }
		}
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &page) != nil {
			t.Fatalf("workbench listing failed: %d %s", res.Code, res.Body)
		}
		return page.Data.Items
	}
	if items := list(); len(items) != 0 {
		t.Errorf("expected an empty workbench after browsing a template, got %d items", len(items))
	}
	router.POST("/template-import", newTemplateContentImportHandler(svc, func(int64) (*model.Template, error) { return template, nil }, nil,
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
	if items := list(); len(items) != 1 || items[0].ID != first || items[0].ReadOnly || items[0].Status != "draft" {
		t.Fatalf("expected only the editable draft after two saves, got %+v", items)
	}
	item := workbenchRequest(t, router, http.MethodGet, "/workbench/contents/"+first, nil)
	var result struct{ Data tracking.Content }
	if item.Code != 200 || json.Unmarshal(item.Body.Bytes(), &result) != nil {
		t.Fatalf("draft readback failed: %s", item.Body)
	}
	if !strings.Contains(item.Body.String(), `"requires_login":true`) || template.PublishScope != "square" || template.Status != "published" {
		t.Fatal("the imported note must require login while its source template stays public")
	}
	draft := result.Data
	if draft.Status != "draft" || draft.Rights != "own" || draft.Presentation != "gallery" || draft.Cover == nil || len(draft.Media) != 2 ||
		draft.Cover.ID != draft.Media[0].ID || strings.Contains(draft.Body, "private-prompt") || !strings.Contains(draft.Body, "公开文案") {
		t.Fatalf("wrong draft: %s", item.Body)
	}
	preview, err := svc.Preview(ctx, scope, first, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(ctx, scope, first, draft.Revision, preview["preview_token"].(string), "publish-template-note"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Enter(ctx, visit, scope.Actor); err != nil {
		t.Fatal(err)
	}
	if items := list(); len(items) != 1 || items[0].ID != first || items[0].ReadOnly || items[0].Status != "published" {
		t.Fatalf("revisiting the template should leave only the published note, got %+v", items)
	}
}

func TestPublicTemplateImportCreatesIndependentDraftsForOtherUsers(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", dir)

	scope := tracking.Scope{Tenant: "workbench", Actor: 7, Manage: true, Owners: []string{"designer-7"}}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	var imageData bytes.Buffer
	if err := jpeg.Encode(&imageData, image.NewGray(image.Rect(0, 0, 10, 12)), nil); err != nil {
		t.Fatal(err)
	}
	template := &model.Template{
		ID: 9, CreatorUserID: 8, PublishScope: "square", Status: "published",
		Name: "模板素材", Description: "公开描述",
		Images: `["https://static.jiadilingguang.com/templates/first.jpg","https://static.jiadilingguang.com/templates/second.jpg"]`,
	}
	var fetched []string
	router.POST("/template-import", newTemplateContentImportHandler(svc, func(int64) (*model.Template, error) {
		return template, nil
	}, nil, func(_ context.Context, _ contentimport.Platform, imageURL string, _ int64) ([]byte, string, error) {
		fetched = append(fetched, imageURL)
		return imageData.Bytes(), "image/jpeg", nil
	}, func(*gin.Context) tracking.Scope { return scope }))

	requestDraft := func() tracking.Content {
		t.Helper()
		response := workbenchRequest(t, router, http.MethodPost, "/template-import", map[string]int{"template_id": 9})
		var output struct {
			Data struct {
				ID string `json:"content_id"`
			}
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &output) != nil || output.Data.ID == "" {
			t.Fatalf("template could not be saved: %d %s", response.Code, response.Body)
		}
		listed, err := svc.Contents(context.Background(), scope, tracking.Filter{}, output.Data.ID)
		if err != nil {
			t.Fatal(err)
		}
		items, ok := listed.Items.([]tracking.Content)
		if !ok || len(items) != 1 {
			t.Fatalf("draft read had wrong items: %+v", listed.Items)
		}
		return items[0]
	}

	first := requestDraft()
	if first.Owner != "designer-7" || first.CreatorID != 7 || first.Status != "draft" || first.Rights != "authorized" ||
		first.Title != template.Name || !strings.Contains(first.Body, template.Description) || !strings.Contains(first.SourceNote, "#9") ||
		len(first.Media) != 2 || first.Cover == nil || first.Media[0].ID != first.Cover.ID {
		t.Fatalf("unexpected imported draft: %+v", first)
	}
	if again := requestDraft(); again.ID != first.ID || len(fetched) != 2 {
		t.Fatalf("retry duplicated draft or media: %s / %s, fetches: %v", first.ID, again.ID, fetched)
	}

	template.CreatorUserID = 0 // Includes platform-managed templates without a personal author.
	scope.Actor, scope.Owners = 10, []string{"designer-10"}
	second := requestDraft()
	if second.ID == first.ID || second.Owner != "designer-10" || second.Rights != "authorized" || second.Media[0].ID == first.Media[0].ID {
		t.Fatalf("accounts shared a draft or copied asset: %+v / %+v", first, second)
	}
	if _, err := svc.Media(context.Background(), &scope, first.Media[0].ID); err == nil {
		t.Fatal("another account could read the copied private image")
	}
	if _, err := svc.Media(context.Background(), nil, second.Media[0].ID); err == nil {
		t.Fatal("copying an image published it before the owner shared the note")
	}
	if len(fetched) != 4 || !strings.HasSuffix(fetched[0], "/first.jpg") || !strings.HasSuffix(fetched[1], "/second.jpg") {
		t.Fatalf("unexpected image order or fetch count: %v", fetched)
	}
}

func TestPaidTemplateImportUsesOnlyMediaVisibleToTheAccount(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", dir)

	const origin = "https://static.jiadilingguang.com"
	const original = origin + "/templates/original.jpg"
	preview := origin + "/derived_images/templates/test/" + strings.Repeat("a", 40) + "_detail_preview.jpg"
	thumbnail := origin + "/derived_images/templates/test/" + strings.Repeat("a", 40) + "_list_thumb.jpg"
	var imageData bytes.Buffer
	if err := jpeg.Encode(&imageData, image.NewGray(image.Rect(0, 0, 10, 12)), nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		preview   string
		thumbnail string
		unlocked  bool
		unlockErr error
		status    int
		fetched   string
	}{
		{name: "locked detail rendition", preview: preview, thumbnail: thumbnail, status: 200, fetched: preview},
		{name: "locked public cover fallback", preview: origin + "/templates/unapproved-preview.jpg", thumbnail: thumbnail, status: 200, fetched: thumbnail},
		{name: "locked unapproved renditions", preview: original, thumbnail: original, status: 422},
		{name: "unlocked original", preview: preview, unlocked: true, status: 200, fetched: original},
		{name: "unlock lookup unavailable", preview: preview, unlockErr: errors.New("database unavailable"), status: 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := tracking.Scope{Tenant: "workbench", Actor: 7, Manage: true, Owners: []string{"designer-7"}}
			router, svc := newWorkbenchHandlerFixture(t, &scope)
			template := &model.Template{
				ID: 9, CreatorUserID: 8, PublishScope: "square", Status: "published", Price: 10,
				Name: "付费模板", Images: `["` + original + `"]`, PreviewURL: tc.preview, Thumbnail: tc.thumbnail,
			}
			var fetched []string
			router.POST("/template-import", newTemplateContentImportHandler(svc, func(int64) (*model.Template, error) {
				return template, nil
			}, func(accountID, templateID int64) (bool, error) {
				if accountID != scope.Actor || templateID != template.ID {
					t.Fatalf("checked wrong unlock: account=%d template=%d", accountID, templateID)
				}
				return tc.unlocked, tc.unlockErr
			}, func(_ context.Context, _ contentimport.Platform, imageURL string, _ int64) ([]byte, string, error) {
				fetched = append(fetched, imageURL)
				return imageData.Bytes(), "image/jpeg", nil
			}, func(*gin.Context) tracking.Scope { return scope }))
			result := workbenchRequest(t, router, http.MethodPost, "/template-import", map[string]int{"template_id": 9})
			if result.Code != tc.status {
				t.Fatalf("wrong import status: %d %s", result.Code, result.Body)
			}
			if tc.fetched == "" && len(fetched) != 0 || tc.fetched != "" && (len(fetched) != 1 || fetched[0] != tc.fetched) {
				t.Fatalf("fetched unexpected source: %v", fetched)
			}
		})
	}
}

func TestPublicTemplateImportRequiresPersonalWorkbenchPermission(t *testing.T) {
	for _, scope := range []tracking.Scope{
		{Actor: 7, Manage: false, Owners: []string{"designer-7"}},
		{Actor: 7, Manage: true, Owners: []string{"designer-8"}},
	} {
		router := gin.New()
		router.POST("/template-import", newTemplateContentImportHandler(nil, func(int64) (*model.Template, error) {
			t.Fatal("workbench access must be checked before loading template")
			return nil, nil
		}, nil, nil, func(*gin.Context) tracking.Scope { return scope }))
		result := workbenchRequest(t, router, http.MethodPost, "/template-import", map[string]int{"template_id": 9})
		if result.Code != http.StatusForbidden {
			t.Fatalf("wrong import status: %d %s", result.Code, result.Body)
		}
	}
}
