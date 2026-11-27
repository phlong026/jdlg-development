package route

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"service/model"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type editHandlerStore struct {
	current       model.Template
	reads, writes int
	readErrAt     int
	writeErr      error
	onWrite       func()
	before, after *model.Template
	patch         model.TemplateUpdate
}

func (s *editHandlerStore) GetByID(int64) (*model.Template, error) {
	s.reads++
	if s.reads == s.readErrAt {
		return nil, errors.New("read unavailable")
	}
	copy := s.current
	return &copy, nil
}
func (s *editHandlerStore) UpdatePartial(before, after *model.Template, patch model.TemplateUpdate) error {
	s.writes++
	s.before = before
	s.after = after
	s.patch = patch
	if s.writeErr != nil {
		return s.writeErr
	}
	if s.onWrite != nil {
		s.onWrite()
	}
	// Fake persistence boundary; selective SQL/CAS is tested against the real
	// TemplateModel with a database/sql driver in model/template_update_test.go.
	if err := patch.Apply(&s.current); err != nil {
		return err
	}
	if patch.ImagesChanged(before) {
		s.current.Thumbnail = after.Thumbnail
		s.current.PreviewURL = after.PreviewURL
		s.current.Images = after.Images
		s.current.ImageWidth = after.ImageWidth
		s.current.ImageHeight = after.ImageHeight
	}
	return nil
}

type editHandlerFixture struct {
	store                        *editHandlerStore
	tabs, image, derived         int
	tabErr, imageErr, derivedErr error
	access                       *managementAccess
}

func handlerFixture() *editHandlerFixture {
	return &editHandlerFixture{store: &editHandlerStore{current: model.Template{ID: 7, Name: "Existing", Category: "villa", Description: "Description", MainTab: "main", SubTab: "sub", ThirdTab: "third", Thumbnail: "/thumb.jpg", PreviewURL: "/preview.jpg", Images: `["/original.jpg"]`, Price: 10, IsFree: true, Status: "rejected", PublishScope: "homepage_only", RejectReason: "Needs revision", SourceType: "album_upload", InternalPrompt: "hidden"}}}
}
func (f *editHandlerFixture) request(body string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	if f.access != nil {
		r.Use(func(c *gin.Context) { c.Set("management.access", *f.access) })
	}
	r.PUT("/templates/:id", newTemplateUpdateHandler(f.store,
		func(*model.Template) error { f.tabs++; return f.tabErr },
		func(template *model.Template) error {
			f.image++
			template.ImageWidth = 800
			template.ImageHeight = 1000
			return f.imageErr
		},
		func(template *model.Template) error {
			f.derived++
			template.Thumbnail = "/derived.jpg"
			template.PreviewURL = "/derived-preview.jpg"
			return f.derivedErr
		},
	))
	response := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/templates/7", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(response, req)
	return response
}
func assertHTTP(t *testing.T, response *httptest.ResponseRecorder, code int) {
	t.Helper()
	if response.Code != code {
		t.Fatalf("expected HTTP %d, got %d: %s", code, response.Code, response.Body.String())
	}
}

func TestTemplateEditHandlerNameOnlyPreservesCurrentMetadataAndReturnsReadback(t *testing.T) {
	f := handlerFixture()
	f.store.onWrite = func() {
		f.store.current.PublishScope = "square"
		f.store.current.RejectReason = "New review"
		f.store.current.SourceType = "ai_generated"
		f.store.current.Status = "pending"
	}
	r := f.request(`{"name":"Renamed"}`)
	assertHTTP(t, r, 200)
	if f.store.patch.PublishScope != nil || f.store.patch.RejectReason != nil || f.store.patch.SourceType != nil || f.store.patch.Status != nil || f.store.patch.Images != nil {
		t.Fatal("handler invented fields")
	}
	var result struct {
		Data model.Template `json:"data"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Data.Name != "Renamed" || result.Data.PublishScope != "square" || result.Data.RejectReason != "New review" || result.Data.SourceType != "ai_generated" || result.Data.Status != "pending" {
		t.Fatalf("returned stale data: %+v", result.Data)
	}
	if strings.Contains(r.Body.String(), "hidden") {
		t.Fatal("internal prompt exposed")
	}
	if f.tabs != 1 || f.image != 1 || f.derived != 0 || f.store.reads != 2 {
		t.Fatalf("validation/readback mismatch: %+v", f)
	}
}

func TestTemplateEditHandlerPreservesAllExistingValidationBeforeWriting(t *testing.T) {
	for _, body := range []string{`{"name":"Renamed"}`, `{"status":"published"}`, `{"source_type":"admin_upload"}`, `{"publish_scope":"square"}`, `{"third_tab":"new-third"}`} {
		t.Run(body, func(t *testing.T) {
			for _, stage := range []string{"tabs", "image"} {
				t.Run(stage, func(t *testing.T) {
					f := handlerFixture()
					if stage == "tabs" {
						f.tabErr = errors.New("invalid tab")
					} else {
						f.imageErr = errors.New("invalid image")
					}
					r := f.request(body)
					assertHTTP(t, r, 400)
					if f.store.writes != 0 || f.derived != 0 {
						t.Fatal("validation failure wrote or generated")
					}
				})
			}
		})
	}
}

func TestTemplateEditHandlerImageChangePreparesOnlyChangedImageGroup(t *testing.T) {
	f := handlerFixture()
	r := f.request(`{"images":"[\"/new.jpg\"]","thumbnail":"/new.jpg","preview_url":"/new.jpg"}`)
	assertHTTP(t, r, 200)
	if f.derived != 1 || f.store.after.Thumbnail != "/derived.jpg" || f.store.after.ImageWidth != 800 {
		t.Fatal("derived image fields did not reach persistence")
	}
	if f.store.current.SourceType != "album_upload" || f.store.current.RejectReason != "Needs revision" || f.store.current.PublishScope != "homepage_only" {
		t.Fatal("image edit changed metadata")
	}
	f = handlerFixture()
	f.derivedErr = errors.New("fake generator failed")
	r = f.request(`{"images":"[\"/new.jpg\"]"}`)
	assertHTTP(t, r, 500)
	if f.store.writes != 0 {
		t.Fatal("derivation failure wrote to DB")
	}
}

func TestTemplateEditHandlerNullAndInvalidInputsFailBeforeWrite(t *testing.T) {
	for _, body := range []string{`{"name":null}`, `{"status":null}`, `{"is_free":null}`, `{"price":"zero"}`, `{"name":"  "}`, `{"category":""}`, `null`, `[]`, `{`} {
		t.Run(body, func(t *testing.T) {
			f := handlerFixture()
			assertHTTP(t, f.request(body), 400)
			if f.store.writes != 0 {
				t.Fatal("invalid input wrote")
			}
		})
	}
}

func TestTemplateEditHandlerConflictAndDBErrorsDoNotPretendSuccess(t *testing.T) {
	for _, fixture := range []struct {
		err    error
		status int
	}{{model.ErrTemplateUpdateConflict, 409}, {errors.New("DB unavailable"), 500}} {
		f := handlerFixture()
		f.store.writeErr = fixture.err
		assertHTTP(t, f.request(`{"name":"Renamed"}`), fixture.status)
		if f.store.current.Name != "Existing" || f.store.reads != 1 {
			t.Fatal("failed write changed data or reread")
		}
	}
}

func TestTemplateEditHandlerCommittedWriteWithReadbackFailureStaysSuccessful(t *testing.T) {
	f := handlerFixture()
	f.store.readErrAt = 2
	r := f.request(`{"name":"Renamed"}`)
	assertHTTP(t, r, 200)
	var response struct {
		Code    int             `json:"code"`
		Data    *model.Template `json:"data"`
		Refresh bool            `json:"refresh_required"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Code != 0 || !response.Refresh || response.Data != nil || f.store.current.Name != "Renamed" || f.store.writes != 1 {
		t.Fatalf("committed state misreported: %s", r.Body.String())
	}
}

func TestTemplateEditHandlerExplicitEmptyFalseAndZeroSurviveBinding(t *testing.T) {
	f := handlerFixture()
	r := f.request(`{"description":"","main_tab":"","sub_tab":"","third_tab":"","price":0,"is_free":false}`)
	assertHTTP(t, r, 200)
	if f.store.current.Description != "" || f.store.current.MainTab != "" || f.store.current.Price != 0 || f.store.current.IsFree {
		t.Fatal("explicit empty values were dropped")
	}
}

func TestTemplateEditHandlerNoopStillReturnsCurrentRecord(t *testing.T) {
	f := handlerFixture()
	r := f.request(`{}`)
	assertHTTP(t, r, 200)
	if f.store.current.Name != "Existing" || f.derived != 0 || f.store.reads != 2 {
		t.Fatal("no-op changed record")
	}
}

func TestTemplateMakeSamePromptAllowedRoleAndStaleEdit(t *testing.T) {
	f := handlerFixture()
	body := `{"make_same_prompt":"new test prompt","expected_make_same_prompt":""}`
	assertHTTP(t, f.request(body), 403)
	f.access = &managementAccess{Scope: "crm_only", Enabled: true}
	assertHTTP(t, f.request(body), 403)
	f.access = &managementAccess{Scope: "platform_admin"}
	assertHTTP(t, f.request(body), 403)
	if f.store.reads != 0 || f.store.writes != 0 {
		t.Fatal("unauthorized request touched template data")
	}
	f.access.Enabled = true
	assertHTTP(t, f.request(`{"make_same_prompt":"missing expected value"}`), 400)
	response := f.request(body)
	assertHTTP(t, response, 200)
	if strings.Contains(response.Body.String(), "new test prompt") {
		t.Fatal("generic response exposed private prompt")
	}
	if got := f.store.current.MakeSamePrompt; got == nil || *got != "new test prompt" {
		t.Fatal("prompt not saved")
	}
	assertHTTP(t, f.request(body), 409)
	assertHTTP(t, f.request(`{"make_same_prompt":"  ","expected_make_same_prompt":"new test prompt"}`), 200)
	if f.store.current.MakeSamePrompt != nil || f.store.current.InternalPrompt != "hidden" || f.derived != 0 {
		t.Fatal("clearing affected legacy prompt or images")
	}
}

func TestTemplateManagementDetailExposesOverrideOnlyToEnabledPlatformAdmin(t *testing.T) {
	value := "private test override"
	template := &model.Template{Name: "Work", MakeSamePrompt: &value, InternalPrompt: "legacy hidden"}
	for _, test := range []struct {
		access  managementAccess
		visible bool
	}{
		{managementAccess{}, false},
		{managementAccess{Scope: "crm_only", Enabled: true}, false},
		{managementAccess{Scope: "platform_admin"}, false},
		{managementAccess{Scope: "platform_admin", Enabled: true}, true},
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Set("management.access", test.access)
		c.JSON(200, templateManagementDetail(c, template))
		body := recorder.Body.String()
		if strings.Contains(body, value) != test.visible || strings.Contains(body, "legacy hidden") {
			t.Fatalf("incorrect admin projection for scope %q", test.access.Scope)
		}
		if test.visible && recorder.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("private response is cacheable")
		}
	}
}

func TestTemplateManagementDetailShowsMobileEffectivePrompt(t *testing.T) {
	override := "new override"
	for _, tc := range []struct {
		template model.Template
		source   string
		prompt   string
	}{
		{model.Template{MakeSamePrompt: &override, InternalPrompt: "internal prompt"}, "override", override},
		{model.Template{InternalPrompt: "internal prompt"}, "internal", "internal prompt"},
		{model.Template{}, "none", ""},
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Set("management.access", managementAccess{Scope: "platform_admin", Enabled: true})
		c.JSON(200, templateManagementDetail(c, &tc.template))
		var result map[string]any
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result["mobile_make_same_prompt_source"] != tc.source || result["mobile_make_same_prompt"] != tc.prompt {
			t.Fatalf("wrong effective mobile prompt for %q: %v", tc.source, result)
		}
	}
}
