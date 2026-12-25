package route

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"service/model"

	"github.com/gin-gonic/gin"
)

type budgetConsultationStore struct {
	consultationStoreFixture
	template model.Template
	ref      *model.TemplateBudgetReference
}

func (s *budgetConsultationStore) TemplateConsultationSource(_ context.Context, id, version int64) (*model.Template, *model.TemplateBudgetReference, error) {
	if id != s.template.ID {
		return nil, nil, sql.ErrNoRows
	}
	if version == 0 {
		return &s.template, nil, nil
	}
	if s.ref == nil || s.ref.Version != version {
		return nil, nil, sql.ErrNoRows
	}
	return &s.template, s.ref, nil
}

func (s *budgetConsultationStore) SubmitTemplateConsultation(ctx context.Context, cmd model.TemplateConsultationCommand, verify model.TemplateConsultationVerifier) (model.TemplateConsultationReceipt, error) {
	snap, summary, err := verify(ctx, s, cmd.Request)
	if err != nil {
		return model.TemplateConsultationReceipt{}, err
	}
	id, err := s.CreateLead(&model.CustomerLeadCreateInput{Source: "template_budget", DemandSummary: summary, UserID: cmd.UserID})
	if err != nil {
		return model.TemplateConsultationReceipt{}, err
	}
	_, err = s.CreateEvent(&model.CustomerServiceEventCreateInput{LeadID: id, EventType: "lead_submit", Payload: map[string]any{"template_budget": snap, "contact_method": cmd.ContactMethod}})
	return model.TemplateConsultationReceipt{ID: id, ContactMethod: cmd.ContactMethod}, err
}

const budgetConsultationPath = "/api/customer-service/consultation-requests/with-contact-method"

func budgetConsultationRequest(t *testing.T, router *gin.Engine, path string, body map[string]any, want int) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	result := httptest.NewRecorder()
	router.ServeHTTP(result, req)
	if result.Code != want {
		t.Fatalf("POST %s got %d want %d: %s", path, result.Code, want, result.Body.String())
	}
}

func newBudgetConsultationRouter() *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 41}); c.Next() })
	return r
}

func TestTemplateBudgetConsultation(t *testing.T) {
	store := &budgetConsultationStore{template: model.Template{
		ID: 987, Name: "新宋式", Status: "published", PublishScope: "square", IsFree: true,
		PreviewURL: "https://" + cosRawHost + "/1.jpg", Thumbnail: "https://" + cosRawHost + "/thumb.jpg",
		Images: `["https://static.jiadilingguang.com/1.jpg",{"image":"https://static.jiadilingguang.com/2.jpg","url":"https://static.jiadilingguang.com/unused.jpg"},"https://static.jiadilingguang.com/2.jpg"]`,
	}}
	r := newBudgetConsultationRouter()
	registerCustomerLeadRoutes(r.Group("/api"), store, nil, nil)
	packet := map[string]any{"template_id": 987, "image_index": 1, "image_url": "https://static.jiadilingguang.com/2.jpg", "question": "  这个图能加车库吗？  ", "estimate_amount": 1, "title": "错名"}
	body := map[string]any{"session_no": "image-1", "source": "template_budget", "demand_summary": "未核实的金额", "contact_method": "online", "payload": map[string]any{"template_budget": packet, "spoof": true}}
	for _, path := range []string{"leads", "consultation-requests", "events"} {
		body["event_type"] = "welcome_shown"
		budgetConsultationRequest(t, r, "/api/customer-service/"+path, body, 400)
	}
	body["source"] = "customer_service"
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
	body["source"] = "template_budget"
	for k, bad := range map[string]any{"question": []any{" ", strings.Repeat("字", 301)}, "image_index": []any{nil, -1, 0, 2, .5}, "image_url": []any{"https://static.jiadilingguang.com/unused.jpg", ""}, "template_id": []any{0, 12}, "version": []any{1, -1}, "input": []any{map[string]any{}}} {
		original, present := packet[k]
		for _, v := range bad.([]any) {
			packet[k] = v
			budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
		}
		if present {
			packet[k] = original
		} else {
			delete(packet, k)
		}
	}
	delete(packet, "image_index")
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
	packet["image_index"] = 1
	store.template.PublishScope = "homepage_only"
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
	store.template.PublishScope = "square"
	store.template.Status = "archived"
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
	store.template.Status = "published"
	store.template.IsFree = false
	store.template.Price = 10
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
	if store.leadCalls != 0 || store.eventCalls != 0 {
		t.Fatal("invalid request wrote a lead or event")
	}
	store.template.IsFree = true
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 200)
	if store.leadCalls != 1 || store.lastLead.Source != "template_budget" || !strings.Contains(store.lastLead.DemandSummary, "第2张") || store.lastLead.Phone != "" {
		t.Fatalf("unexpected lead: %+v", store.lastLead)
	}
	payload := store.submitAttempts[0].Payload
	snap := payload["template_budget"].(map[string]any)
	if len(payload) != 2 || len(snap) != 5 || payload["contact_method"] != "online" || snap["title"] != "新宋式" || snap["question"] != "这个图能加车库吗？" || snap["image_url"] != packet["image_url"] {
		t.Fatalf("unsafe or incomplete payload: %v", payload)
	}

	derivative := "https://static.jiadilingguang.com/derived_images/templates/preview/" + strings.Repeat("b", 40) + "_detail_preview.jpg"
	store.template.IsFree = false
	store.template.PreviewURL = derivative
	body["session_no"] = "image-2"
	packet["image_index"] = 0
	packet["image_url"] = derivative
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 200)
	if store.submitAttempts[1].Payload["template_budget"].(map[string]any)["image_url"] != derivative {
		t.Fatal("paid preview lost")
	}
}

func TestTemplateBudgetConsultationNormalizesPublicImages(t *testing.T) {
	tmpl := &model.Template{
		IsFree: true, PreviewURL: " javascript:alert(1) ", Thumbnail: " /abc.jpg ",
		Images: `["abc.jpg","//static.jiadilingguang.com/cover.jpg",{"image":"data:text/foo","url":"photos/1.jpg","preview_url":"must-not-appear.jpg"},{"image":"  ","url":"///wrong.jpg","preview_url":"/photos/2.jpg"},{"image":"photos/1.jpg","url":"skip-duplicate.jpg"},"https://jiadilingguangcos-1393500756.cos.ap-chongqing.myqcloud.com/cover.jpg","http://static.jiadilingguang.com/3.jpg",null,42,"","ftp://example.org/no.jpg","?q=1","#abc","https://","//","http:///bad","https://name@example.org/x.jpg","images/wrong path.jpg","abc\\fake.jpg"]`,
	}
	got := templateConsultationImages(tmpl)
	expected := []string{"https://api.jiadilingguang.com/abc.jpg", "https://static.jiadilingguang.com/cover.jpg", "https://api.jiadilingguang.com/photos/1.jpg", "https://api.jiadilingguang.com/photos/2.jpg", "http://static.jiadilingguang.com/3.jpg"}
	if !slices.Equal(got, expected) {
		t.Fatalf("consultation images = %q; want %q", got, expected)
	}
	tmpl.PreviewURL = " //static.jiadilingguang.com/main.jpg "
	tmpl.Images = "[]"
	if got := templateConsultationImages(tmpl); !slices.Equal(got, []string{"https://static.jiadilingguang.com/main.jpg"}) {
		t.Fatalf("thumbnail used alongside main image: %q", got)
	}
	tmpl.IsFree = false
	tmpl.Price = 10
	if got := templateConsultationImages(tmpl); len(got) != 0 {
		t.Fatalf("non-derivative paid image was exposed: %q", got)
	}
}
