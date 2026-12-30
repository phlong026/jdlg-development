package route

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
	"service/config"
	"service/model"
)

const agentRunTestBase = "/api/v1/miniprogram/agent/runs"
const agentRunTestTask = "run_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type agentRunAPICall struct {
	operation string
	userID    int64
	task      string
	input     agent.CreateRunInput
	ctx       context.Context
	remaining time.Duration
}

type agentRunAPIFixture struct {
	calls  []agentRunAPICall
	result agent.RunReceipt
	err    error
}

func (f *agentRunAPIFixture) mark(ctx context.Context, call agentRunAPICall) {
	call.ctx = ctx
	if deadline, ok := ctx.Deadline(); ok {
		call.remaining = time.Until(deadline)
	}
	f.calls = append(f.calls, call)
}
func (f *agentRunAPIFixture) Create(ctx context.Context, userID int64, in agent.CreateRunInput) (agent.RunReceipt, error) {
	f.mark(ctx, agentRunAPICall{operation: "create", userID: userID, input: in})
	return f.result, f.err
}
func (f *agentRunAPIFixture) ConfirmImages(ctx context.Context, userID int64, task string, q model.AgentImageQuote) (agent.RunReceipt, error) {
	f.mark(ctx, agentRunAPICall{operation: "confirm", userID: userID, task: task})
	return f.result, f.err
}

func (f *agentRunAPIFixture) Cancel(ctx context.Context, userID int64, task string) (agent.RunReceipt, error) {
	f.mark(ctx, agentRunAPICall{operation: "cancel", userID: userID, task: task})
	return f.result, f.err
}

func agentRunTestRouter(service agentRunAPI, userID any) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/api/v1/miniprogram/agent", func(c *gin.Context) {
		if userID != nil {
			c.Set("user_id", userID)
		}
		c.Next()
	})
	registerAgentRunRoutes(group, service)
	return router
}

func agentRunValidJSON() string {
	return `{"client_request_id":"request_fixture_0001","conversation_id":"conv_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","prompt":"根据这份PDF生成建筑方案","attachment_ids":["att_cccccccccccccccccccccccccccccccc"],"model_code":"design_pro","source_artifact_id":"art_dddddddddddddddddddddddddddddddd"}`
}

func TestAgentRunRoutesAuthenticateBeforeReadingOrCallingService(t *testing.T) {
	for _, owner := range []any{nil, int64(0), int64(-1), "41"} {
		for _, path := range []string{agentRunTestBase, agentRunTestBase + "/" + agentRunTestTask + "/confirm-images", agentRunTestBase + "/" + agentRunTestTask + "/cancel"} {
			t.Run(fmt.Sprintf("%T_%v/%s", owner, owner, path), func(t *testing.T) {
				service := &agentRunAPIFixture{}
				probe := &agentAuthReadProbe{reader: strings.NewReader("private request body")}
				request := httptest.NewRequest(http.MethodPost, path+"?user_id=41", probe)
				request.Header.Set("X-User-ID", "41")
				response := httptest.NewRecorder()
				agentRunTestRouter(service, owner).ServeHTTP(response, request)
				assertAgentHTTPResponse(t, response, http.StatusUnauthorized)
				if probe.reads != 0 || len(service.calls) != 0 {
					t.Fatal("unauthenticated body/service was accessed")
				}
			})
		}
	}
}

func TestAgentRunRoutesForwardOwnedInputsDeadlinesAndReceipts(t *testing.T) {
	for _, operation := range []string{"create", "cancel", "confirm"} {
		t.Run(operation, func(t *testing.T) {
			service := &agentRunAPIFixture{result: agent.RunReceipt{ConversationID: "conv_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", TaskNo: agentRunTestTask, Status: model.AgentRunStatusCancelRequested, Title: "建筑方案", Reused: true}}
			path, body := agentRunTestBase, agentRunValidJSON()
			maxDuration := 15 * time.Second
			if operation == "confirm" {
				path += "/" + agentRunTestTask + "/confirm-images"
				body = `{"quote_id":"` + strings.Repeat("a", 64) + `","count":1,"unit_stones":7}`
			}
			if operation == "cancel" {
				path += "/" + agentRunTestTask + "/cancel"
				body = "{}"
				maxDuration = 10 * time.Second
			}
			request := httptest.NewRequest(http.MethodPost, path+"?user_id=999&task_no=run_foreign", strings.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-User-ID", "999")
			response := httptest.NewRecorder()
			agentRunTestRouter(service, int64(41)).ServeHTTP(response, request)
			envelope := assertAgentHTTPResponse(t, response, http.StatusOK)
			if len(service.calls) != 1 {
				t.Fatal("handler did not call service exactly once")
			}
			call := service.calls[0]
			if call.operation != operation || call.userID != 41 || call.remaining <= 0 || call.remaining > maxDuration || !errors.Is(call.ctx.Err(), context.Canceled) {
				t.Fatalf("wrong request scope/lifecycle: %+v", call)
			}
			if operation == "cancel" {
				if call.task != agentRunTestTask {
					t.Fatal("cancel used query task or owner")
				}
			} else {
				var expected agent.CreateRunInput
				if err := json.Unmarshal([]byte(body), &expected); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(call.input, expected) {
					t.Fatalf("request input changed: %+v", call.input)
				}
			}
			var receipt agent.RunReceipt
			if err := json.Unmarshal(envelope["data"], &receipt); err != nil || receipt != service.result {
				t.Fatalf("receipt mismatch: %+v %v", receipt, err)
			}
		})
	}
	// Handler timeouts must not extend an earlier server/client deadline.
	service := &agentRunAPIFixture{}
	parent, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	request := httptest.NewRequest(http.MethodPost, agentRunTestBase, strings.NewReader(agentRunValidJSON())).WithContext(parent)
	response := httptest.NewRecorder()
	agentRunTestRouter(service, int64(41)).ServeHTTP(response, request)
	if len(service.calls) != 1 || service.calls[0].remaining <= 0 || service.calls[0].remaining > 300*time.Millisecond {
		t.Fatal("handler extended parent deadline")
	}
}

func TestAgentRunRoutesRejectUnknownTrailingMalformedAndOversizedJSON(t *testing.T) {
	for _, test := range []struct{ name, body string }{
		{"unknown_owner", `{"user_id":999,"prompt":"资料"}`},
		{"unknown_key", `{"api_key":"private-key-must-not-echo"}`},
		{"unknown_model_id", `{"model_id":"provider-private-model"}`},
		{"trailing_object", agentRunValidJSON() + ` {"prompt":"another"}`},
		{"trailing_null", agentRunValidJSON() + ` null`},
		{"malformed", `{"prompt":`},
		{"array", `[{"prompt":"not an object"}]`},
		{"oversized", `{"prompt":"` + strings.Repeat("x", 33<<10) + `"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := &agentRunAPIFixture{}
			probe := &agentAuthReadProbe{reader: strings.NewReader(test.body)}
			request := httptest.NewRequest(http.MethodPost, agentRunTestBase, probe)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			agentRunTestRouter(service, int64(41)).ServeHTTP(response, request)
			assertAgentHTTPResponse(t, response, http.StatusBadRequest)
			if len(service.calls) != 0 || probe.bytes > (16<<10)+1 {
				t.Fatalf("invalid body reached service or exceeded read budget: calls=%d bytes=%d", len(service.calls), probe.bytes)
			}
			for _, secret := range []string{"private-key-must-not-echo", "provider-private-model", "unknown field", "invalid character"} {
				if strings.Contains(response.Body.String(), secret) {
					t.Fatalf("request/parser detail leaked: %s", secret)
				}
			}
		})
	}
	service := &agentRunAPIFixture{}
	response := httptest.NewRecorder()
	agentRunTestRouter(service, int64(41)).ServeHTTP(response, httptest.NewRequest(http.MethodPost, agentRunTestBase, strings.NewReader(agentRunValidJSON()+" \n\t")))
	assertAgentHTTPResponse(t, response, http.StatusOK)
	if len(service.calls) != 1 {
		t.Fatal("valid trailing whitespace rejected")
	}
}

func TestAgentRunRoutesPassOptionalProjectIDWithoutChangingLegacyPayload(t *testing.T) {
	service := &agentRunAPIFixture{}
	body := strings.TrimSuffix(agentRunValidJSON(), "}") + `,"project_id":"project_0123456789abcdef"}`
	response := httptest.NewRecorder()
	agentRunTestRouter(service, int64(41)).ServeHTTP(response, httptest.NewRequest(http.MethodPost, agentRunTestBase, strings.NewReader(body)))
	assertAgentHTTPResponse(t, response, http.StatusOK)
	if len(service.calls) != 1 || service.calls[0].input.ProjectID != "project_0123456789abcdef" {
		t.Fatalf("project id was not passed to the run service: %+v", service.calls)
	}
	legacy := &agentRunAPIFixture{}
	response = httptest.NewRecorder()
	agentRunTestRouter(legacy, int64(41)).ServeHTTP(response, httptest.NewRequest(http.MethodPost, agentRunTestBase, strings.NewReader(agentRunValidJSON())))
	assertAgentHTTPResponse(t, response, http.StatusOK)
	if len(legacy.calls) != 1 || legacy.calls[0].input.ProjectID != "" {
		t.Fatalf("legacy request unexpectedly gained project state: %+v", legacy.calls)
	}
}

func TestAgentRunRoutesMapWrappedErrorsWithoutLeakingDependencies(t *testing.T) {
	for _, test := range []struct {
		name   string
		err    error
		status int
	}{
		{"not_found", model.ErrAgentRunNotFound, 404},
		{"file_not_found", agent.ErrNotFound, 404},
		{"invalid", model.ErrAgentRunInvalid, 400},
		{"capability", agent.ErrModelCapability, 400},
		{"conflict", model.ErrAgentRunConflict, 409},
		{"file_conflict", agent.ErrConflict, 409},
		{"quota", model.ErrAgentRunQuota, 429},
		{"unavailable", agent.ErrRunUnavailable, 503},
		{"catalog", agent.ErrModelUnavailable, 503},
		{"cipher", agent.ErrRunContextUnavailable, 503},
		{"context", context.DeadlineExceeded, 503},
		{"database", errors.New("sql-password=private-fixture"), 503},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, path := range []string{agentRunTestBase, agentRunTestBase + "/" + agentRunTestTask + "/cancel"} {
				service := &agentRunAPIFixture{err: fmt.Errorf("private-provider-token: %w", test.err)}
				response := httptest.NewRecorder()
				agentRunTestRouter(service, int64(41)).ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, strings.NewReader(agentRunValidJSON())))
				assertAgentHTTPResponse(t, response, test.status)
				if len(service.calls) != 1 || strings.Contains(response.Body.String(), "private") || strings.Contains(response.Body.String(), "sql-password") || strings.Contains(response.Body.String(), test.err.Error()) {
					t.Fatalf("unsafe error response: %s", response.Body.String())
				}
			}
		})
	}
}

func TestAgentRunRoutesRealSignatureAndProfileGate(t *testing.T) {
	for _, gate := range []string{"off", "on"} {
		t.Run(gate, func(t *testing.T) {
			fixture := newAgentAuthFixture(t, gate)
			service := &agentRunAPIFixture{result: agent.RunReceipt{TaskNo: agentRunTestTask, Status: model.AgentRunStatusQueued}}
			registerAgentRunRoutes(fixture.agent, service)
			for _, operation := range []string{"create", "cancel"} {
				path, body := agentRunTestBase, agentRunValidJSON()
				if operation == "cancel" {
					path += "/" + agentRunTestTask + "/cancel"
					body = "{}"
				}
				request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				fixture.sign(t, request, []byte(body))
				before := len(service.calls)
				response := httptest.NewRecorder()
				fixture.router.ServeHTTP(response, request)
				assertAgentHTTPResponse(t, response, http.StatusOK)
				if len(service.calls) != before+1 || service.calls[before].userID != 41 || service.calls[before].operation != operation {
					t.Fatal("real authentication did not bind the session owner")
				}
			}
			// A multipart-style {} signature cannot authorize a different JSON Run.
			request := httptest.NewRequest(http.MethodPost, agentRunTestBase, strings.NewReader(agentRunValidJSON()))
			request.Header.Set("Content-Type", "application/json")
			fixture.sign(t, request, []byte("{}"))
			before := len(service.calls)
			response := httptest.NewRecorder()
			fixture.router.ServeHTTP(response, request)
			assertAgentHTTPResponse(t, response, http.StatusUnauthorized)
			if len(service.calls) != before {
				t.Fatal("forged body signature reached Run service")
			}
			body := `{"client_request_id":"request_123","unexpected":"private request"}`
			request = httptest.NewRequest(http.MethodPost, agentRunTestBase, strings.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			fixture.sign(t, request, []byte(body))
			response = httptest.NewRecorder()
			fixture.router.ServeHTTP(response, request)
			assertAgentHTTPResponse(t, response, http.StatusBadRequest)
			if len(service.calls) != before {
				t.Fatal("signed unknown JSON bypassed strict binding")
			}
		})
	}
	for _, test := range []struct {
		method, path string
		allowed      bool
	}{
		{http.MethodPost, agentRunTestBase, true},
		{http.MethodPost, agentRunTestBase + "/" + agentRunTestTask + "/confirm-images", true},
		{http.MethodPost, agentRunTestBase + "/" + agentRunTestTask + "/extra/confirm-images", false},
		{http.MethodPost, agentRunTestBase + "/" + agentRunTestTask + "/cancel", true},
		{http.MethodGet, agentRunTestBase, false},
		{http.MethodPost, agentRunTestBase + "/" + agentRunTestTask + "/cancel/extra", false},
		{http.MethodPost, agentRunTestBase + "/" + agentRunTestTask + "/extra/cancel", false},
		{http.MethodPost, agentRunTestBase + "/cancel", false},
	} {
		if got := isMiniprogramProfileAuthOnly(test.method, test.path); got != test.allowed {
			t.Fatalf("profile exception %s %s = %v", test.method, test.path, got)
		}
	}
}

func TestLegacyImageBalanceFailureClearsPendingSubmission(t *testing.T) {
	service := &agentRunAPIFixture{err: model.ErrInsufficientStones}
	router := agentRunTestRouter(service, int64(41))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, agentRunTestBase, strings.NewReader(agentRunValidJSON())))
	assertAgentHTTPResponse(t, rec, http.StatusPaymentRequired)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, agentRunTestBase, strings.NewReader(`{"prompt":"【绘图确认单】最多 1 张\n绘图确认编号：run_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/bbbb"}`)))
	assertAgentHTTPResponse(t, rec, http.StatusConflict)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, agentRunTestBase+"/"+agentRunTestTask+"/confirm-images", strings.NewReader(`{"quote_id":"`+strings.Repeat("a", 64)+`","count":1,"unit_stones":7}`)))
	assertAgentHTTPResponse(t, rec, http.StatusPaymentRequired)
}

// A signed create cannot opt out of price confirmation by changing its client headers.
func TestAgentRunAllClientsRequireImageConfirmation(t *testing.T) {
	fixture := newAgentAuthFixture(t, "on")
	svc := &agentRunAPIFixture{}
	registerAgentRunRoutes(fixture.agent, svc)
	const ref = "https://servicewechat.com/wx94fdc48861913ede/21/page-frame.html"
	const wx = "Mozilla/5.0 MicroMessenger/8.0.64"
	for _, tc := range []struct {
		name, ref, ua, query string
	}{
		{"release125", ref, wx, ""},
		{"trial", strings.Replace(ref, "/21/", "/0/", 1), wx, ""},
		{"older", strings.Replace(ref, "/21/", "/20/", 1), wx, ""},
		{"future", strings.Replace(ref, "/21/", "/22/", 1), wx, ""},
		{"devtools", strings.Replace(ref, "/21/", "/devtools/", 1), wx, ""},
		{"displayVersion", strings.Replace(ref, "/21/", "/8.0.125/", 1), wx, ""},
		{"otherApp", strings.Replace(ref, "wx94", "wx95", 1), wx, ""},
		{"otherOrigin", strings.Replace(ref, ".com/", ".com.example/", 1), wx, ""},
		{"partialMatch", ref + "?x=1", wx, ""},
		{"noRef", "", wx, ""},
		{"browser", ref, "Mozilla/5.0", ""},
		{"signedNewVersion", ref, wx, "?view_version=2"},
		{"duplicate", ref, wx, ""},
		{"project", ref, wx, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := agentRunValidJSON()
			if tc.name == "project" {
				body = strings.Replace(body, `"prompt":`, `"project_id":"project_one","prompt":`, 1)
			}
			req := httptest.NewRequest(http.MethodPost, agentRunTestBase+tc.query, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", tc.ua)
			req.Header.Set("Referer", tc.ref)
			if tc.name == "duplicate" {
				req.Header.Add("Referer", ref)
			}
			if tc.name == "noRef" {
				req.Header.Set("X-App-Version", "8.0.125")
			}
			fixture.sign(t, req, []byte(body))
			rec := httptest.NewRecorder()
			before := len(svc.calls)
			fixture.router.ServeHTTP(rec, req)
			assertAgentHTTPResponse(t, rec, 200)
			if len(svc.calls) != before+1 || svc.calls[before].input.DirectImageRelease != "" {
				t.Error("wrong image confirmation policy")
			}
		})
	}
	for _, signed := range []bool{true, false} {
		body := agentRunValidJSON()
		if signed {
			body = strings.Replace(body, `"prompt":`, `"direct_image_release":"wx94fdc48861913ede/21","prompt":`, 1)
		}
		req := httptest.NewRequest(http.MethodPost, agentRunTestBase, strings.NewReader(body))
		req.Header.Set("Referer", ref)
		req.Header.Set("User-Agent", wx)
		expected := http.StatusUnauthorized
		if signed {
			fixture.sign(t, req, []byte(body))
			expected = http.StatusBadRequest
		}
		rec := httptest.NewRecorder()
		before := len(svc.calls)
		fixture.router.ServeHTTP(rec, req)
		assertAgentHTTPResponse(t, rec, expected)
		if len(svc.calls) != before {
			t.Fatal("untrusted release reached create")
		}
	}
}

// The exact production app and legacy runtime still reach the text confirmation
// path. Headers cannot authorize a new paid draw, even on a signed request.
func TestAgentRunRelease125Selection(t *testing.T) {
	fixture := newAgentAuthFixture(t, "on")
	cfg := config.Get()
	old := cfg.Wechat.AppID
	cfg.Wechat.AppID = "wx94fdc48861913ede"
	t.Cleanup(func() { cfg.Wechat.AppID = old })
	svc := &agentRunAPIFixture{}
	registerAgentRunRoutes(fixture.agent, svc)
	for _, confirm := range []bool{false, true} {
		body := agentRunValidJSON()
		if confirm {
			var fields map[string]any
			if err := json.Unmarshal([]byte(body), &fields); err != nil {
				t.Fatal(err)
			}
			fields["prompt"] = "【绘图确认单】最多 1 张\n绘图确认编号：" + agentRunTestTask + "/bbbb"
			raw, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			body = string(raw)
		}
		req := httptest.NewRequest(http.MethodPost, agentRunTestBase, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Referer", "https://servicewechat.com/wx94fdc48861913ede/21/page-frame.html")
		req.Header.Set("User-Agent", "Mozilla/5.0 MicroMessenger/8.0.64")
		fixture.sign(t, req, []byte(body))
		out := httptest.NewRecorder()
		n := len(svc.calls)
		fixture.router.ServeHTTP(out, req)
		assertAgentHTTPResponse(t, out, http.StatusOK)
		if len(svc.calls) != n+1 || svc.calls[n].input.DirectImageRelease != "" || agent.IsLegacyImageConfirmation(svc.calls[n].input.Prompt) != confirm {
			t.Fatalf("legacy request changed confirmation policy, confirmation=%v", confirm)
		}
	}
}
