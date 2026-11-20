package route

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"service/config"
	"service/model"
)

const testTemplateDerivativeSHA1 = "0123456789abcdef0123456789abcdef01234567"

type fakeOriginalTaskLookup struct {
	task *model.AITask
	err  error
}

func (f fakeOriginalTaskLookup) GetByID(id int64) (*model.AITask, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.task, nil
}

func TestTemplateToResponseOnlyReportsUsableOriginalTask(t *testing.T) {
	template := &model.Template{ID: 1, OriginalTaskID: 99}

	missingTask := templateToResponse(template, false, nil, fakeOriginalTaskLookup{err: sql.ErrNoRows})
	if got := missingTask["has_original_task"]; got != false {
		t.Fatalf("expected missing original task to report false, got %#v", got)
	}

	existingTask := templateToResponse(template, false, nil, fakeOriginalTaskLookup{task: &model.AITask{ID: 99}})
	if got := existingTask["has_original_task"]; got != true {
		t.Fatalf("expected existing original task to report true, got %#v", got)
	}
}

func TestTemplateToResponseHidesPaidOriginalImagesUntilUnlocked(t *testing.T) {
	template := &model.Template{
		ID:         7,
		Thumbnail:  "https://static.jiadilingguang.com/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		PreviewURL: "https://static.jiadilingguang.com/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_detail_preview.jpg",
		Images:     `["https://cdn.example.com/original-4k.jpg"]`,
		Price:      99,
		IsFree:     false,
	}

	locked := templateToResponse(template, true, nil, nil)
	if got := locked["images"]; got != "[]" {
		t.Fatalf("locked paid template leaked original images: %#v", got)
	}
	if got := locked["preview_url"]; got != template.PreviewURL {
		t.Fatalf("locked paid template lost its public preview: %#v", got)
	}
	unsafe := *template
	unsafe.Thumbnail = "https://cdn.example.com/original-thumb.jpg"
	unsafe.PreviewURL = "https://cdn.example.com/original-preview.jpg"
	unsafeLocked := templateToResponse(&unsafe, true, nil, nil)
	if unsafeLocked["thumbnail"] != "" || unsafeLocked["preview_url"] != "" {
		t.Fatalf("locked paid template exposed unverified preview assets: %#v", unsafeLocked)
	}
	spoofed := *template
	spoofed.Thumbnail = "https://evil.example.com/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg"
	spoofed.PreviewURL = "https://evil.example.com/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_detail_preview.jpg"
	spoofedLocked := templateToResponse(&spoofed, true, nil, nil)
	if spoofedLocked["thumbnail"] != "" || spoofedLocked["preview_url"] != "" {
		t.Fatalf("locked paid template accepted a spoofed derivative host: %#v", spoofedLocked)
	}

	unlocked := templateToResponse(template, false, nil, nil)
	if got := unlocked["images"]; got != template.Images {
		t.Fatalf("unlocked paid template lost original images: %#v", got)
	}
}

func TestPublicTemplateMediaFieldsProtectPaidOriginalsInLists(t *testing.T) {
	paid := &model.Template{
		Thumbnail:  "https://static.jiadilingguang.com/derived_images/templates/user_submit/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		PreviewURL: "https://static.jiadilingguang.com/derived_images/templates/user_submit/" + testTemplateDerivativeSHA1 + "_detail_preview.jpg",
		Images:     `["https://cdn.example.com/original-4k.jpg"]`,
		Price:      99,
	}
	thumbnail, preview, images := publicTemplateMediaFields(paid)
	if thumbnail != paid.Thumbnail || preview != paid.PreviewURL || images != "[]" {
		t.Fatalf("paid public media projection = thumbnail=%q preview=%q images=%q", thumbnail, preview, images)
	}

	free := *paid
	free.IsFree = true
	free.Price = 0
	thumbnail, preview, images = publicTemplateMediaFields(&free)
	if thumbnail != free.Thumbnail || preview != free.PreviewURL || images != free.Images {
		t.Fatalf("free public media projection = thumbnail=%q preview=%q images=%q", thumbnail, preview, images)
	}
}

func TestPaidTemplatePreviewsUseConfiguredCOSPrefix(t *testing.T) {
	tests := []struct {
		name   string
		prefix string
		root   string
	}{
		{"production prefix", "ai_assets/", "https://static.jiadilingguang.com/ai_assets/derived_images/templates/user_submit/"},
		{"nested prefix", "tenant-root/media/", "https://static.jiadilingguang.com/tenant-root/media/derived_images/templates/user_submit/"},
		{"no prefix", "", "https://static.jiadilingguang.com/derived_images/templates/user_submit/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.Get()
			previous := cfg.COS
			t.Cleanup(func() { cfg.COS = previous })
			cfg.COS.Prefix = tt.prefix
			cfg.COS.Domain = "https://static.jiadilingguang.com"
			paid := &model.Template{
				ID:         764,
				Thumbnail:  tt.root + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
				PreviewURL: tt.root + testTemplateDerivativeSHA1 + "_detail_preview.jpg",
				Images:     `["https://static.jiadilingguang.com/ai_assets/reference/original.jpg"]`,
				Price:      10,
			}

			thumbnail, preview, images := publicTemplateMediaFields(paid)
			if thumbnail != paid.Thumbnail || preview != paid.PreviewURL || images != "[]" {
				t.Errorf("public paid media lost configured-prefix previews or exposed originals: thumbnail=%q preview=%q images=%q", thumbnail, preview, images)
			}
			locked := templateToResponse(paid, true, nil, nil)
			if locked["thumbnail"] != paid.Thumbnail || locked["preview_url"] != paid.PreviewURL || locked["images"] != "[]" {
				t.Errorf("locked detail lost configured-prefix previews or exposed originals: %#v", locked)
			}
			featured := featuredTemplateResponse(paid, nil)
			if featured["thumbnail"] != paid.Thumbnail || featured["preview_url"] != paid.PreviewURL {
				t.Errorf("featured paid template lost configured-prefix previews: %#v", featured)
			}
		})
	}
}

func TestConfiguredTemplatePreviewPrefixDoesNotPermitOtherObjects(t *testing.T) {
	cfg := config.Get()
	previous := cfg.COS
	t.Cleanup(func() { cfg.COS = previous })
	cfg.COS.Prefix = "ai_assets/"
	cfg.COS.Domain = "https://static.jiadilingguang.com"
	root := "https://static.jiadilingguang.com/ai_assets/derived_images/templates/"
	invalid := []string{
		"https://static.jiadilingguang.com/other/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		"https://static.jiadilingguang.com/ai_assets/reference/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		"https://static.jiadilingguang.com/%61i_assets/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		root + "admin/%2e%2e/private/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		root + "admin%2fprivate/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		root + "admin//" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		root + "admin/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg?download=1",
		root + "admin/" + testTemplateDerivativeSHA1 + "_detail_preview.jpg",
	}
	for _, rawURL := range invalid {
		if got := publicTemplateDerivedImageURL(rawURL, "list_thumb"); got != "" {
			t.Errorf("non-preview object or non-canonical URL %q accepted as %q", rawURL, got)
		}
	}
}

func TestPublicTemplateDerivedImageURLRejectsNonCanonicalURLs(t *testing.T) {
	base := "https://static.jiadilingguang.com/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg"
	valid := []string{
		base,
		"https://static.jiadilingguang.com/derived_images/templates/album_upload/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		"https://static.jiadilingguang.com/derived_images/templates/user_submit/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		"https://static.jiadilingguang.com/derived_images/templates/7/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
	}
	for _, rawURL := range valid {
		if got := publicTemplateDerivedImageURL(rawURL, "list_thumb"); got != rawURL {
			t.Errorf("valid derivative %q rejected: %q", rawURL, got)
		}
	}

	invalid := []string{
		"https://user@static.jiadilingguang.com/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		base + "?download=1",
		base + "#original",
		"https://static.jiadilingguang.com/derived_images/templates/admin/../private/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		"https://static.jiadilingguang.com/derived_images/templates/admin/%2e%2e/private/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		"https://static.jiadilingguang.com/prefix/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		"https://static.jiadilingguang.com/derived_images/templates//" + testTemplateDerivativeSHA1 + "_list_thumb.jpg",
		"https://static.jiadilingguang.com/derived_images/templates/admin/0123456789abcdef_list_thumb.jpg",
		"https://static.jiadilingguang.com/derived_images/templates/admin/0123456789ABCDEF0123456789ABCDEF01234567_list_thumb.jpg",
		"https://static.jiadilingguang.com/derived_images/templates/admin/zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz_list_thumb.jpg",
		"https://static.jiadilingguang.com/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg/extra",
	}
	for _, rawURL := range invalid {
		if got := publicTemplateDerivedImageURL(rawURL, "list_thumb"); got != "" {
			t.Errorf("non-canonical derivative %q accepted as %q", rawURL, got)
		}
	}
}

func TestFeaturedTemplateResponseUsesPaidMediaProjection(t *testing.T) {
	paid := &model.Template{
		ID:            9,
		Name:          "paid",
		Thumbnail:     "https://cdn.example.com/original-thumb.jpg",
		PreviewURL:    "https://cdn.example.com/original-preview.jpg",
		Images:        `["https://cdn.example.com/original-4k.jpg"]`,
		Price:         99,
		PublishScope:  "square",
		Status:        "published",
		CreatorUserID: 2,
	}

	response := featuredTemplateResponse(paid, nil)
	if response["thumbnail"] != "" || response["preview_url"] != "" {
		t.Fatalf("featured paid template leaked unverified media: %#v", response)
	}

	paid.Thumbnail = "https://static.jiadilingguang.com/derived_images/templates/album_upload/" + testTemplateDerivativeSHA1 + "_list_thumb.jpg"
	paid.PreviewURL = "https://static.jiadilingguang.com/derived_images/templates/album_upload/" + testTemplateDerivativeSHA1 + "_detail_preview.jpg"
	response = featuredTemplateResponse(paid, nil)
	if response["thumbnail"] != paid.Thumbnail || response["preview_url"] != paid.PreviewURL {
		t.Fatalf("featured paid template lost verified derivatives: %#v", response)
	}
}

func TestMakeSameOverrideAppliesToBothGeneratorsAndStaysPrivate(t *testing.T) {
	override := "test prompt override"
	template := &model.Template{
		ID: 7, Status: "published", PublishScope: "square", IsFree: true,
		Images: `["https://cdn.example.com/example.jpg"]`, MakeSamePrompt: &override, InternalPrompt: "legacy internal",
		OriginalTaskID: 9,
	}
	task := fakeOriginalTaskLookup{task: &model.AITask{ID: 9, Scene: "ai_draw_single", RequestPayload: `{"prompt":"legacy original task"}`}}
	_, dedicated, err := buildTemplateGeneratePayload(template, task)
	if err != nil || dedicated["prompt"] != override || dedicated["hide_prompt_in_response"] != true {
		t.Fatalf("dedicated generation did not apply override: %#v, %v", dedicated, err)
	}
	general := map[string]interface{}{"user_prompt": "user input", "template_id": float64(7)}
	err = mergeTemplatePromptPayload(general, 1, fakeTemplatePromptLookup{template}, nil)
	if err != nil || general["prompt"] != "user input；"+override || general["hide_prompt_in_response"] != true {
		t.Fatalf("general generation did not apply override: %#v, %v", general, err)
	}
	for _, generated := range []struct {
		payload  map[string]interface{}
		userText string
	}{{dedicated, ""}, {general, "user input"}} {
		data, err := json.Marshal(generated.payload)
		if err != nil || parseUserPromptFromPayload(string(data)) != generated.userText {
			t.Fatal("task response would expose a managed prompt")
		}
	}
	public := templateToResponse(template, false, nil, task)
	for _, projection := range []interface{}{template, public, featuredTemplateResponse(template, nil)} {
		data, err := json.Marshal(projection)
		if err != nil || strings.Contains(string(data), override) || strings.Contains(string(data), "legacy internal") {
			t.Fatalf("private prompt present in public response: %s, %v", data, err)
		}
	}
	if public["has_make_same_prompt"] != true {
		t.Fatal("public detail omitted safe make-same capability")
	}
	template.OriginalTaskID = 0
	if _, payload, err := buildTemplateGeneratePayload(template, nil); err != nil || payload["prompt"] != override {
		t.Fatalf("display-only template cannot use its configuration: %#v, %v", payload, err)
	}
	template.MakeSamePrompt = nil
	template.OriginalTaskID = 9
	_, dedicated, err = buildTemplateGeneratePayload(template, task)
	if err != nil || dedicated["prompt"] != "legacy original task" {
		t.Fatalf("clearing override lost dedicated fallback: %#v, %v", dedicated, err)
	}
	general = map[string]interface{}{"template_id": float64(7)}
	err = mergeTemplatePromptPayload(general, 1, fakeTemplatePromptLookup{template}, nil)
	if err != nil || general["prompt"] != "legacy internal" {
		t.Fatalf("clearing override lost general fallback: %#v, %v", general, err)
	}
}

type fakeTemplatePromptLookup struct{ template *model.Template }

func (f fakeTemplatePromptLookup) GetByID(int64) (*model.Template, error) { return f.template, nil }
