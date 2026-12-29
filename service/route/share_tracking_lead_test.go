package route

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

func TestTrackingLeadGateIdentityMatrix(t *testing.T) {
	cases := []struct {
		name, state, identityType, wantType, wantMessage string
		wantBlocked                                      bool
	}{
		{name: "anonymous visitor blocked", state: "anonymous", identityType: "", wantBlocked: true, wantMessage: "匿名"},
		{name: "deleted visitor blocked", state: "deleted", identityType: "乡墅业主", wantBlocked: true, wantMessage: "匿名"},
		{name: "unselected identity", state: "identified", wantType: model.CustomerLeadTypeIdentityPending},
		{name: "designer partner", state: "identified", identityType: "设计师", wantType: model.CustomerLeadTypePartner},
		{name: "builder partner", state: "identified", identityType: "施工队", wantType: model.CustomerLeadTypePartner},
		{name: "supplier partner", state: "identified", identityType: "建材商", wantType: model.CustomerLeadTypePartner},
		{name: "institution partner", state: "identified", identityType: "机构用户", wantType: model.CustomerLeadTypePartner},
		{name: "enterprise owner fails closed", state: "identified", identityType: "企业主", wantBlocked: true, wantMessage: "无法识别的访客身份"},
		{name: "padded bside still partner", state: "identified", identityType: " 设计师 ", wantType: model.CustomerLeadTypePartner},
		{name: "unknown identity fails closed", state: "identified", identityType: "魔法师", wantBlocked: true, wantMessage: "无法识别的访客身份"},
		{name: "homeowner sales", state: "identified", identityType: "乡墅业主", wantType: model.CustomerLeadTypeSales},
		{name: "padded homeowner sales", state: "identified", identityType: " 乡墅业主 ", wantType: model.CustomerLeadTypeSales},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			leadType, err := trackingLeadGate(tc.state, tc.identityType)
			if tc.wantBlocked || tc.wantMessage != "" {
				if err == nil {
					t.Fatalf("expected block for state=%q identity=%q", tc.state, tc.identityType)
				}
				if err.Status != 422 || !strings.Contains(err.Message, tc.wantMessage) {
					t.Fatalf("block mismatch: status=%d message=%q want contains %q", err.Status, err.Message, tc.wantMessage)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected pass for state=%q identity=%q, got %v", tc.state, tc.identityType, err)
			}
			if leadType != tc.wantType {
				t.Fatalf("lead type = %q, want %q", leadType, tc.wantType)
			}
		})
	}
}

func TestTrackingVisitorAccountKeyParsing(t *testing.T) {
	for _, tc := range []struct {
		key  string
		want int64
		ok   bool
	}{
		{key: "u:42", want: 42, ok: true},
		{key: "a:anonymous", ok: false},
		{key: "u:0", ok: false},
		{key: "u:-1", ok: false},
		{key: "u:abc", ok: false},
		{key: "u:01", ok: false},
		{key: "", ok: false},
	} {
		id, ok := trackingVisitorAccount(tc.key)
		if ok != tc.ok || id != tc.want {
			t.Fatalf("trackingVisitorAccount(%q) = (%d, %v), want (%d, %v)", tc.key, id, ok, tc.want, tc.ok)
		}
	}
}

func TestBuildTrackingLeadSummary(t *testing.T) {
	visitor := tracking.Visitor{
		Key: "u:7", State: "identified", IdentityType: "乡墅业主",
		Sessions: 5, Views: 23, Visible: 43 * 60 * 1000,
	}
	visitor.Intent.Level = "high"
	visitor.Intent.Reasons = []string{"30天内5次会话", "已收藏素材"}
	got := buildTrackingLeadSummary(visitor, []tracking.VisitorContent{
		{Title: "三层宅基地方案"}, {Title: "造价测算说明"}, {Title: "施工流程"},
	}, trackingLeadSource)
	for _, want := range []string{"到访 5 次", "浏览 23 个页面", "约 43 分钟", "《三层宅基地方案》", "等 3 份素材", "意向：high", "30天内5次会话"} {
		if !strings.Contains(got, want) {
			t.Fatalf("summary %q missing %q", got, want)
		}
	}
	// Sub-minute visibility still reports one readable minute, not zero.
	visitor.Visible = 1200
	short := buildTrackingLeadSummary(visitor, nil, trackingLeadSource)
	if !strings.Contains(short, "约 1 分钟") || !strings.Contains(short, "暂无素材浏览记录") {
		t.Fatal(short)
	}
	// A reason is optional punctuation, never a fabricated motive.
	visitor.Intent.Reasons = nil
	if plain := buildTrackingLeadSummary(visitor, nil, trackingLeadSource); strings.Contains(plain, "（）") {
		t.Fatal(plain)
	}
}

func TestBuildTrackingLeadEvidenceTruncatesAndCarriesMetrics(t *testing.T) {
	visitor := tracking.Visitor{Key: "u:9", Sessions: 2, Views: 8, Visible: 90000}
	visitor.Intent.Level = "medium"
	visitor.Intent.Reasons = []string{"近期反复到访"}
	for i := 0; i < trackingLeadEvidenceCap+7; i++ {
		visitor.Intent.Evidence = append(visitor.Intent.Evidence, tracking.IntentEvidence{Kind: "session", ID: string(rune('a'+i%26)) + string(rune('0'+i%10)) + string(rune('x'+i%5)), Session: "s"})
	}
	now := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	evidence := buildTrackingLeadEvidence(visitor, []tracking.VisitorContent{{Title: "方案A", Type: "image", PageViews: 4, VisibleMS: 50000}}, 77, now)
	items, ok := evidence["intent_evidence"].([]map[string]interface{})
	if !ok || len(items) != trackingLeadEvidenceCap {
		t.Fatalf("evidence cap not applied: %d", len(items))
	}
	metrics, _ := evidence["metrics"].(map[string]interface{})
	if metrics["sessions"] != 2 || metrics["page_views"] != 8 || metrics["visible_ms"] != int64(90000) {
		t.Fatal(metrics)
	}
	if evidence["visitor_key"] != "u:9" || evidence["converted_by"] != int64(77) || evidence["converted_at"] != now.Format(time.RFC3339) {
		t.Fatal(evidence)
	}
	top, _ := evidence["top_contents"].([]map[string]interface{})
	if len(top) != 1 || top[0]["title"] != "方案A" || top[0]["page_views"] != 4 {
		t.Fatal(top)
	}
}

func TestTrackingLeadDisplayName(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"林间访客", "林间访客"},
		{"已识别账号", ""},
		{"  ", ""},
		{"匿名访客 a1b2c3", ""},
		{" 乡墅业主老王 ", "乡墅业主老王"},
	} {
		if got := trackingLeadDisplayName(tc.in); got != tc.want {
			t.Fatalf("trackingLeadDisplayName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTrackingLeadConversionRequiresBusinessContactConsent(t *testing.T) {
	visitor := tracking.Visitor{Key: "u:42", State: "identified", IdentityType: "乡墅业主"}
	_, err := convertVisitorSnapshotToLead(contactConsentReaderFixture(false), nil, 11, visitor, nil, trackingLeadSource, false)
	if err == nil {
		t.Fatal("tracking conversion should require explicit business contact consent")
	}
	trackingErr, ok := err.(*tracking.Error)
	if !ok || trackingErr.Status != http.StatusUnprocessableEntity || !strings.Contains(trackingErr.Message, "业务联系") {
		t.Fatalf("error=%T %v", err, err)
	}
}

func TestTrackingLeadConversionRequiresBoundContactPhone(t *testing.T) {
	visitor := tracking.Visitor{Key: "u:42", State: "identified", IdentityType: "乡墅业主"}
	_, err := convertVisitorSnapshotToLead(contactPhoneUnavailableReaderFixture{}, nil, 11, visitor, nil, trackingLeadSource, false)
	if err == nil {
		t.Fatal("tracking conversion should require a bound contact phone")
	}
	trackingErr, ok := err.(*tracking.Error)
	if !ok || trackingErr.Status != http.StatusUnprocessableEntity || !strings.Contains(trackingErr.Message, "手机号") {
		t.Fatalf("error=%T %v", err, err)
	}
}

type contactConsentReaderFixture bool

func (f contactConsentReaderFixture) ConvertTrackingLead(*model.CustomerLeadCreateInput, *model.CustomerServiceEventCreateInput, bool) (model.TrackingLeadConversionResult, error) {
	if !bool(f) {
		return model.TrackingLeadConversionResult{}, model.ErrBusinessContactConsentRequired
	}
	return model.TrackingLeadConversionResult{LeadID: 73}, nil
}

type contactPhoneUnavailableReaderFixture struct{}

func (contactPhoneUnavailableReaderFixture) ConvertTrackingLead(*model.CustomerLeadCreateInput, *model.CustomerServiceEventCreateInput, bool) (model.TrackingLeadConversionResult, error) {
	return model.TrackingLeadConversionResult{}, model.ErrBusinessContactPhoneUnavailable
}

type persistedLeadTypeFixture struct{ leadType string }

func (f persistedLeadTypeFixture) ConvertTrackingLead(*model.CustomerLeadCreateInput, *model.CustomerServiceEventCreateInput, bool) (model.TrackingLeadConversionResult, error) {
	return model.TrackingLeadConversionResult{LeadID: 91, LeadType: f.leadType}, nil
}

func TestTrackingLeadResponseUsesPersistedLeadType(t *testing.T) {
	visitor := tracking.Visitor{Key: "u:42", State: "identified", IdentityType: "乡墅业主"}
	outcome, err := convertVisitorSnapshotToLead(persistedLeadTypeFixture{leadType: model.CustomerLeadTypePartner}, nil, 11, visitor, nil, trackingLeadSource, false)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.LeadType != model.CustomerLeadTypePartner {
		t.Fatalf("response lead type=%q, want transaction result %q", outcome.LeadType, model.CustomerLeadTypePartner)
	}
}

// Contract test: the conversion endpoint exists behind the tracking
// management group and keeps the CRM handover rule, dedupe and evidence
// snapshot wired. Follows the repository's source-contract test style.
func TestTrackingLeadConversionContract(t *testing.T) {
	source, err := os.ReadFile("share_tracking_lead.go")
	if err != nil {
		t.Fatalf("read share_tracking_lead.go: %v", err)
	}
	content := string(source)
	for _, want := range []string{
		`"/visitors/:id/lead"`,
		"!scope.CRM",
		`"crm":`, // 响应告知前端：线索已交给 CRM 承接，由客户主管分配
		"ConvertTrackingLead",
		trackingLeadSource,
		trackingLeadEventType,
		"buildTrackingLeadEvidence",
		"buildTrackingLeadSummary",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("lead conversion contract missing %q", want)
		}
	}
	// CRM 开启后不再拦截：线索作为投递记录写入，由 outbox 送进 CRM，跟进统一在 CRM 里做。
	if strings.Contains(content, "客户已统一纳管") || strings.Contains(content, "409") {
		t.Fatal("conversion must not be blocked with 409 when the CRM bridge is on")
	}
	// The wiring must actually register the route with the lead model.
	wiring, err := os.ReadFile("share_tracking.go")
	if err != nil {
		t.Fatalf("read share_tracking.go: %v", err)
	}
	if !strings.Contains(string(wiring), "registerTrackingLeadRoutes(mg, svc, customerServiceModel, users)") {
		t.Fatal("registerTrackingLeadRoutes not wired into the management group")
	}
}

// The endpoint sits inside the no-store + auth-protected management group:
// an unauthenticated POST must be rejected with 401 (not 404), proving the
// route is registered and inherits the same cache isolation as the rest.
func TestTrackingLeadEndpointRegisteredBehindAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(sessions.Sessions("test", cookie.NewStore([]byte("test-only-cookie-signing-key-32-bytes"))))
	RegisterTrackingRoutes(router.Group("/api/v1"), &model.UserModel{}, nil, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/management/tracking/visitors/u:1/lead", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("cache header %q", got)
	}
}

func TestMyTrackingLeadEndpointRegisteredBehindMiniAuth(t *testing.T) {
	t.Setenv("TRACKING_MY_CUSTOMER_VIEW_ENABLED", "true")
	gin.SetMode(gin.TestMode)
	router := gin.New()
	registerTrackingMyLeadRoute(router.Group("/api/v1/miniprogram/tracking"), tracking.New(nil, tracking.Config{Tenant: "tenant"}), nil, &model.UserModel{}, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/miniprogram/tracking/my-visitors/lead", strings.NewReader(`{"visitor":"u:1"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401: %s", w.Code, w.Body.String())
	}
}

func TestMyVisitorLeadContentsUseOnlyScopedEntries(t *testing.T) {
	contents := myVisitorLeadContents([]tracking.MyVisitEntry{
		{Content: "c-1", Version: 2, Route: "pages/contentreader/contentreader", Title: "方案甲", Visible: 8000},
		{Content: "c-1", Version: 2, Route: "pages/contentreader/contentreader", Title: "方案甲", Visible: 3000},
		{Content: "c-2", Version: 1, Route: "pages/collectionreader/collectionreader", Title: "合集乙", Visible: 5000},
	})
	if len(contents) != 2 || contents[0].Title != "方案甲" || contents[0].PageViews != 2 || contents[0].VisibleMS != 11000 {
		t.Fatalf("scoped content summary mismatch: %+v", contents)
	}
}

func TestMyVisitorSnapshotLeadRejectsUncontactableVisitorsBeforePersistence(t *testing.T) {
	for _, visitor := range []tracking.Visitor{
		{Key: "a:anon", State: "anonymous"},
		{Key: "u:77", State: "identified", IdentityType: "设计师"},
	} {
		if _, err := convertVisitorSnapshotToLead(nil, nil, 11, visitor, nil, trackingMyLeadSource, true); err == nil {
			t.Fatalf("visitor must be rejected before persistence: %+v", visitor)
		}
	}
}

func TestMyTrackingLeadResponseHidesExistingManagementLeadID(t *testing.T) {
	existing := myTrackingLeadResponse(trackingLeadOutcome{LeadID: 987, Existed: true})
	if existing["lead_id"] != int64(0) || existing["existed"] != true {
		t.Fatalf("existing management lead leaked: %+v", existing)
	}
	created := myTrackingLeadResponse(trackingLeadOutcome{LeadID: 123, Existed: false})
	if created["lead_id"] != int64(123) || created["existed"] != false {
		t.Fatalf("new lead response mismatch: %+v", created)
	}
}

func TestTrackingLeadConversionLockSerializesSameAccount(t *testing.T) {
	unlock := lockTrackingLeadConversion(77)
	acquired := make(chan struct{})
	go func() {
		release := lockTrackingLeadConversion(77)
		close(acquired)
		release()
	}()
	select {
	case <-acquired:
		t.Fatal("same-account conversion was not serialized")
	case <-time.After(20 * time.Millisecond):
	}
	unlock()
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("same-account conversion lock did not release")
	}
}

func TestMyTrackingLeadContractUsesSelfScopedEvidence(t *testing.T) {
	source, err := os.ReadFile("share_tracking_lead.go")
	if err != nil {
		t.Fatal(err)
	}
	content := string(source)
	for _, want := range []string{
		`"/my-visitors"`, `POST("/lead"`, `json:"visitor"`, "MyVisitorEntries", "myVisitorLeadContents", trackingMyLeadSource,
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("self-scoped lead contract missing %q", want)
		}
	}
	if strings.Contains(content, "svc.Visitors(c.Request.Context(), current") || strings.Contains(content, "svc.VisitorContents(c.Request.Context(), current") {
		t.Fatal("mini-program conversion must not query management visitor aggregates")
	}
	wiring, err := os.ReadFile("share_tracking.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wiring), "registerTrackingMyLeadRoute(pub, svc, customerServiceModel, users, codes)") {
		t.Fatal("mini-program lead route is not wired")
	}
}

// Contract: the recompute hook and the opt-in auto loop stay wired, and the
// manual endpoint shares one conversion pipeline with automation.
func TestTrackingLeadAutomationContract(t *testing.T) {
	auto, err := os.ReadFile("share_tracking_lead_auto.go")
	if err != nil {
		t.Fatalf("read share_tracking_lead_auto.go: %v", err)
	}
	for _, want := range []string{
		"feedbackIntentUpgrades",
		`"intent_upgrade"`,
		"ListEventsForLead",          // daily dedupe before appending
		"TRACKING_LEAD_AUTO_ENABLED", // opt-in, default off
		`"share_tracking_auto"`,
		"convertVisitorToLead", // auto reuses the manual pipeline
		"crmEnabled()",         // CRM handover stops automation cold
	} {
		if !strings.Contains(string(auto), want) {
			t.Fatalf("automation contract missing %q", want)
		}
	}
	rules, err := os.ReadFile("share_tracking_rules.go")
	if err != nil {
		t.Fatalf("read share_tracking_rules.go: %v", err)
	}
	if !strings.Contains(string(rules), "go feedbackIntentUpgrades(") {
		t.Fatal("recompute does not trigger the upgrade feedback hook")
	}
}

// Contract: mini-program lead creation delegates account-phone access to the
// transaction that also locks the purpose-specific consent revision.
func TestLeadPhoneAutofillContract(t *testing.T) {
	source, err := os.ReadFile("customer_service.go")
	if err != nil {
		t.Fatalf("read customer_service.go: %v", err)
	}
	content := string(source)
	for _, want := range []string{
		"CreateLeadWithBusinessContact",
		`req.Phone = strings.TrimSpace(req.Phone)`,
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("phone autofill contract missing %q", want)
		}
	}
	if strings.Contains(content, "GetUserPhones") || strings.Contains(content, "ContactPhoneConsent") {
		t.Fatal("ordinary lead route must not read the account phone or mutate contact consent outside the atomic model operation")
	}
	modelSource, err := os.ReadFile("../model/customer_service_contact_consent.go")
	if err != nil {
		t.Fatalf("read atomic contact consent model: %v", err)
	}
	for _, want := range []string{"FOR UPDATE", "purpose", "consent_version", "PhoneConsentRevision", "ConvertTrackingLead"} {
		if !strings.Contains(string(modelSource), want) {
			t.Fatalf("atomic contact consent model missing %q", want)
		}
	}
}

func TestMyTrackingLeadFilterKeepsDetailWindowWithoutDelegatingOwnership(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/lead?visitor=u:88&owner=other&limit=500&cursor=next&share_cursor=older&channel=app_message&start=2026-11-01T00:00:00Z&end=2026-11-30T00:00:00Z&as_of=2026-12-01T00:00:00Z&content_id=content001&content_version=2&route_key=pages/contentreader/contentreader", nil)
	f, err := myTrackingLeadFilter(c, " u:77 ")
	if err != nil || f.Visitor != "u:77" || f.Owner != "" || f.Cursor != "" || f.Limit != 100 || f.Channel != "app_message" || f.AsOf.IsZero() || f.Start.IsZero() || f.End.IsZero() || f.Content != "content001" || f.ContentVersion != 2 || f.Route != "pages/contentreader/contentreader" {
		t.Fatalf("wrong lead context %+v %v", f, err)
	}
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/lead?content_version=0", nil)
	if _, err := myTrackingLeadFilter(c, "u:77"); err == nil {
		t.Fatal("invalid version must not fall back to the default window")
	}
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/lead", nil)
	f, err = myTrackingLeadFilter(c, "u:77")
	if err != nil || f.Channel != "" || !f.AsOf.IsZero() || f.Visitor != "u:77" {
		t.Fatalf("legacy caller changed: %+v %v", f, err)
	}
}

type scopedLeadSummaryFixture struct{ summary string }

func (f *scopedLeadSummaryFixture) ConvertTrackingLead(_ *model.CustomerLeadCreateInput, event *model.CustomerServiceEventCreateInput, _ bool) (model.TrackingLeadConversionResult, error) {
	f.summary = event.DemandSummary
	return model.TrackingLeadConversionResult{LeadID: 91}, nil
}

func TestTrackingLeadSummaryUsesDisplayedWindow(t *testing.T) {
	v := tracking.Visitor{Key: "u:42", State: "identified", IdentityType: "乡墅业主", Sessions: 2, Views: 3}
	for _, tc := range []struct{ source, prefix string }{{trackingMyLeadSource, "筛选范围内到访 2 次"}, {trackingLeadSource, "近30天到访 2 次"}} {
		f := &scopedLeadSummaryFixture{}
		if _, err := convertVisitorSnapshotToLead(f, nil, 11, v, nil, tc.source, tc.source == trackingMyLeadSource); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(f.summary, tc.prefix) {
			t.Errorf("source %s: got %q", tc.source, f.summary)
		}
	}
}
