package route

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
)

const agentAttachmentTestBase = "/api/v1/miniprogram/agent/attachments"

type agentAttachmentCall struct {
	operation, conversation, fileName, id string
	userID                                int64
	data                                  []byte
	deadline                              bool
}

type fakeAgentAttachmentAPI struct {
	mu       sync.Mutex
	calls    []agentAttachmentCall
	result   agent.AttachmentView
	err      error
	uploadFn func(context.Context) error
}

func (f *fakeAgentAttachmentAPI) record(ctx context.Context, call agentAttachmentCall) {
	_, call.deadline = ctx.Deadline()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeAgentAttachmentAPI) Upload(ctx context.Context, userID int64, conversation, fileName string, data []byte) (agent.AttachmentView, error) {
	f.record(ctx, agentAttachmentCall{operation: "upload", userID: userID, conversation: conversation, fileName: fileName, data: append([]byte(nil), data...)})
	if f.uploadFn != nil {
		if err := f.uploadFn(ctx); err != nil {
			return agent.AttachmentView{}, err
		}
	}
	return f.result, f.err
}

func (f *fakeAgentAttachmentAPI) Get(ctx context.Context, userID int64, id string) (agent.AttachmentView, error) {
	f.record(ctx, agentAttachmentCall{operation: "get", userID: userID, id: id})
	return f.result, f.err
}

func (f *fakeAgentAttachmentAPI) Delete(ctx context.Context, userID int64, id string) error {
	f.record(ctx, agentAttachmentCall{operation: "delete", userID: userID, id: id})
	return f.err
}

func (f *fakeAgentAttachmentAPI) recorded() []agentAttachmentCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agentAttachmentCall(nil), f.calls...)
}

func agentAttachmentTestRouter(service agentAttachmentAPI, userID any) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/api/v1/miniprogram/agent", func(c *gin.Context) {
		if userID != nil {
			c.Set("user_id", userID)
		}
		c.Next()
	})
	registerAgentAttachmentRoutes(group, service)
	return router
}

type agentUploadTestPart struct{ name, fileName, content string }

func agentUploadTestRequest(t *testing.T, parts ...agentUploadTestPart) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, part := range parts {
		if part.fileName == "" {
			if err := writer.WriteField(part.name, part.content); err != nil {
				t.Fatal(err)
			}
			continue
		}
		file, err := writer.CreateFormFile(part.name, part.fileName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, part.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, agentAttachmentTestBase, &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	return request
}

func agentValidUploadTestRequest(t *testing.T) *http.Request {
	t.Helper()
	return agentUploadTestRequest(t, agentUploadTestPart{"file", "设计需求.pdf", "%PDF-1.7\nexample content"})
}

func assertAgentHTTPResponse(t *testing.T, response *httptest.ResponseRecorder, status int) map[string]json.RawMessage {
	t.Helper()
	if response.Code != status {
		t.Fatalf("status=%d, want=%d, body=%s", response.Code, status, response.Body.String())
	}
	cache := strings.ReplaceAll(response.Header().Get("Cache-Control"), " ", "")
	if cache != "private,no-store" {
		t.Fatalf("private attachment response cache policy = %q", response.Header().Get("Cache-Control"))
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid response envelope: %v", err)
	}
	var code int
	if err := json.Unmarshal(body["code"], &code); err != nil {
		t.Fatalf("invalid response code: %v", err)
	}
	wantCode := status
	if status == http.StatusOK {
		wantCode = 0
	}
	if code != wantCode {
		t.Fatalf("response code=%d, want=%d", code, wantCode)
	}
	return body
}

func TestAgentAttachmentsRejectMissingAndInvalidAuthenticationBeforeService(t *testing.T) {
	for _, userID := range []any{nil, int64(0), int64(-1), "41"} {
		for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
			t.Run(fmt.Sprintf("%T-%v/%s", userID, userID, method), func(t *testing.T) {
				service := &fakeAgentAttachmentAPI{}
				path := agentAttachmentTestBase + "/att-private?user_id=41"
				if method == http.MethodPost {
					path = agentAttachmentTestBase + "?user_id=41"
				}
				body := &agentUploadReadSpy{reader: strings.NewReader("do not read before authentication")}
				request := httptest.NewRequest(method, path, body)
				request.Header.Set("X-User-ID", "41")
				response := httptest.NewRecorder()
				agentAttachmentTestRouter(service, userID).ServeHTTP(response, request)
				assertAgentHTTPResponse(t, response, http.StatusUnauthorized)
				if len(service.recorded()) != 0 || body.reads != 0 {
					t.Fatalf("unauthenticated request reached service/body: calls=%v reads=%d", service.recorded(), body.reads)
				}
			})
		}
	}
}

func TestAgentAttachmentUploadForwardsAuthenticatedOwnerAndMultipartPayload(t *testing.T) {
	view := agent.AttachmentView{AttachmentID: "att-owned", FileName: "设计需求.pdf", MIMEType: "application/pdf", FileSize: 23, Status: "ready", FileKind: "pdf"}
	service := &fakeAgentAttachmentAPI{result: view}
	request := agentUploadTestRequest(t,
		agentUploadTestPart{"conversation_id", "", "  conv-owned  "},
		agentUploadTestPart{"file", "设计需求.pdf", "%PDF-1.7\n原始文件内容"},
		agentUploadTestPart{"purpose", "", "user_input"},
	)
	request.URL.RawQuery = "user_id=999&conversation_id=conv-foreign"
	response := httptest.NewRecorder()
	agentAttachmentTestRouter(service, int64(41)).ServeHTTP(response, request)
	body := assertAgentHTTPResponse(t, response, http.StatusOK)
	calls := service.recorded()
	if len(calls) != 1 || calls[0].operation != "upload" || calls[0].userID != 41 || calls[0].conversation != "conv-owned" || calls[0].fileName != "设计需求.pdf" || string(calls[0].data) != "%PDF-1.7\n原始文件内容" || !calls[0].deadline {
		t.Fatalf("wrong upload scope or payload: %+v", calls)
	}
	var got agent.AttachmentView
	if err := json.Unmarshal(body["data"], &got); err != nil || !reflect.DeepEqual(got, view) {
		t.Fatalf("upload response=%+v err=%v", got, err)
	}
}

func TestAgentAttachmentGetAndDeleteUseAuthenticatedOwner(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			service := &fakeAgentAttachmentAPI{result: agent.AttachmentView{AttachmentID: "att-owned", FileName: "参考图.png", PreviewURL: "https://example.invalid/short-lived-preview"}}
			request := httptest.NewRequest(method, agentAttachmentTestBase+"/att-owned?user_id=999&owner_id=999", nil)
			response := httptest.NewRecorder()
			agentAttachmentTestRouter(service, int64(41)).ServeHTTP(response, request)
			body := assertAgentHTTPResponse(t, response, http.StatusOK)
			calls := service.recorded()
			if len(calls) != 1 || calls[0].userID != 41 || calls[0].id != "att-owned" || !calls[0].deadline {
				t.Fatalf("wrong attachment ownership scope: %+v", calls)
			}
			if method == http.MethodDelete {
				var result struct {
					Deleted bool `json:"deleted"`
				}
				if err := json.Unmarshal(body["data"], &result); err != nil || !result.Deleted {
					t.Fatalf("delete response=%s err=%v", body["data"], err)
				}
			} else {
				var result agent.AttachmentView
				if err := json.Unmarshal(body["data"], &result); err != nil || !reflect.DeepEqual(result, service.result) {
					t.Fatalf("get response=%s err=%v", body["data"], err)
				}
			}
		})
	}
}

func TestAgentAttachmentUploadRejectsAmbiguousOrInvalidMultipart(t *testing.T) {
	file := agentUploadTestPart{"file", "需求.pdf", "%PDF-1.7\ncontent"}
	tests := []struct {
		name  string
		parts []agentUploadTestPart
	}{
		{"no file", nil},
		{"file supplied as text", []agentUploadTestPart{{"file", "", "content"}}},
		{"empty file", []agentUploadTestPart{{"file", "empty.pdf", ""}}},
		{"duplicate files", []agentUploadTestPart{file, file}},
		{"wrong file field", []agentUploadTestPart{{"image", "需求.pdf", "content"}}},
		{"unknown metadata", []agentUploadTestPart{file, {"user_id", "", "999"}}},
		{"duplicate conversation", []agentUploadTestPart{file, {"conversation_id", "", "conv-a"}, {"conversation_id", "", "conv-b"}}},
		{"duplicate purpose", []agentUploadTestPart{file, {"purpose", "", "user_input"}, {"purpose", "", "user_input"}}},
		{"unsupported purpose", []agentUploadTestPart{file, {"purpose", "", "admin_upload"}}},
		{"conversation length", []agentUploadTestPart{file, {"conversation_id", "", strings.Repeat("a", 41)}}},
		{"field length", []agentUploadTestPart{file, {"purpose", "", strings.Repeat("a", 129)}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service := &fakeAgentAttachmentAPI{}
			response := httptest.NewRecorder()
			agentAttachmentTestRouter(service, int64(41)).ServeHTTP(response, agentUploadTestRequest(t, test.parts...))
			assertAgentHTTPResponse(t, response, http.StatusBadRequest)
			if len(service.recorded()) != 0 {
				t.Fatalf("invalid multipart reached service: %+v", service.recorded())
			}
		})
	}
	for _, test := range []struct{ name, contentType, content string }{
		{"json", "application/json", `{"file":"private-provider-payload"}`},
		{"missing boundary", "multipart/form-data", "payload"},
		{"truncated file", "multipart/form-data; boundary=boundary", "--boundary\r\nContent-Disposition: form-data; name=\"file\"; filename=\"需求.pdf\"\r\n\r\nprivate-provider-payload"},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := &fakeAgentAttachmentAPI{}
			request := httptest.NewRequest(http.MethodPost, agentAttachmentTestBase, strings.NewReader(test.content))
			request.Header.Set("Content-Type", test.contentType)
			response := httptest.NewRecorder()
			agentAttachmentTestRouter(service, int64(41)).ServeHTTP(response, request)
			assertAgentHTTPResponse(t, response, http.StatusBadRequest)
			if len(service.recorded()) != 0 || strings.Contains(response.Body.String(), "private-provider-payload") {
				t.Fatalf("invalid multipart invoked service or leaked input: %s", response.Body.String())
			}
		})
	}
}

type agentUploadReadSpy struct {
	reader io.Reader
	reads  int
	onRead func()
}

func (r *agentUploadReadSpy) Read(p []byte) (int, error) {
	r.reads++
	if r.onRead != nil {
		r.onRead()
	}
	return r.reader.Read(p)
}

func TestAgentAttachmentUploadRejectsAdvertisedOversizeBeforeReading(t *testing.T) {
	service := &fakeAgentAttachmentAPI{}
	body := &agentUploadReadSpy{reader: strings.NewReader("must not be buffered")}
	request := httptest.NewRequest(http.MethodPost, agentAttachmentTestBase, body)
	request.ContentLength = 22 << 20
	request.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
	response := httptest.NewRecorder()
	agentAttachmentTestRouter(service, int64(41)).ServeHTTP(response, request)
	assertAgentHTTPResponse(t, response, http.StatusRequestEntityTooLarge)
	if body.reads != 0 || len(service.recorded()) != 0 {
		t.Fatalf("oversize upload read=%d calls=%v", body.reads, service.recorded())
	}
}

type agentUploadRepeatedReader struct{}

func (agentUploadRepeatedReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

func TestAgentAttachmentUploadBoundsChunkedFileWithoutContentLength(t *testing.T) {
	service := &fakeAgentAttachmentAPI{}
	body := io.MultiReader(
		strings.NewReader("--boundary\r\nContent-Disposition: form-data; name=\"file\"; filename=\"large.pdf\"\r\n\r\n"),
		io.LimitReader(agentUploadRepeatedReader{}, (20<<20)+1),
		strings.NewReader("\r\n--boundary--\r\n"),
	)
	request := httptest.NewRequest(http.MethodPost, agentAttachmentTestBase, body)
	request.ContentLength = -1
	request.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
	response := httptest.NewRecorder()
	agentAttachmentTestRouter(service, int64(41)).ServeHTTP(response, request)
	assertAgentHTTPResponse(t, response, http.StatusRequestEntityTooLarge)
	if len(service.recorded()) != 0 {
		t.Fatalf("oversize streamed file reached service: %+v", service.recorded())
	}
}

func TestAgentAttachmentErrorsAreSafeAndPreserveConflictSemantics(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
	}{
		{"not found or foreign owner", agent.ErrNotFound, http.StatusNotFound},
		{"referenced attachment", agent.ErrConflict, http.StatusConflict},
		{"invalid file", agent.ErrInvalidFile, http.StatusBadRequest},
		{"quota", agent.ErrQuota, http.StatusTooManyRequests},
		{"unavailable", agent.ErrUnavailable, http.StatusServiceUnavailable},
		{"unknown database or provider error", errors.New("database failure"), http.StatusServiceUnavailable},
	}
	for _, test := range tests {
		for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
			t.Run(test.name+"/"+method, func(t *testing.T) {
				service := &fakeAgentAttachmentAPI{err: fmt.Errorf("%w: private-provider-key mysql-password private/object.pdf", test.err)}
				request := httptest.NewRequest(method, agentAttachmentTestBase+"/att-foreign?user_id=999", nil)
				if method == http.MethodPost {
					request = agentValidUploadTestRequest(t)
				}
				response := httptest.NewRecorder()
				agentAttachmentTestRouter(service, int64(41)).ServeHTTP(response, request)
				assertAgentHTTPResponse(t, response, test.status)
				for _, secret := range []string{"private-provider-key", "mysql-password", "private/object.pdf", "database failure"} {
					if strings.Contains(response.Body.String(), secret) {
						t.Fatalf("internal error exposed: %s", response.Body.String())
					}
				}
				calls := service.recorded()
				if len(calls) != 1 || calls[0].userID != 41 {
					t.Fatalf("service error changed ownership scope: %+v", calls)
				}
			})
		}
	}
}

type agentUploadDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
	err       error
}

func (w *agentUploadDeadlineRecorder) SetReadDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return w.err
}

func TestAgentAttachmentUploadBoundsReadTimeAndRestoresDeadline(t *testing.T) {
	service := &fakeAgentAttachmentAPI{}
	response := &agentUploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	request := agentValidUploadTestRequest(t)
	body := &agentUploadReadSpy{reader: request.Body, onRead: func() {
		if len(response.deadlines) == 0 || response.deadlines[len(response.deadlines)-1].IsZero() {
			t.Error("multipart reading began without an active read deadline")
		}
	}}
	request.Body = io.NopCloser(body)
	agentAttachmentTestRouter(service, int64(41)).ServeHTTP(response, request)
	assertAgentHTTPResponse(t, response.ResponseRecorder, http.StatusOK)
	if body.reads == 0 || len(response.deadlines) < 2 || response.deadlines[0].IsZero() || !response.deadlines[len(response.deadlines)-1].IsZero() {
		t.Fatalf("read deadline was not installed and restored: reads=%d deadlines=%v", body.reads, response.deadlines)
	}
	if remaining := time.Until(response.deadlines[0]); remaining <= 0 || remaining > 90*time.Second {
		t.Fatalf("upload read budget is not bounded: %s", remaining)
	}
}

func TestAgentAttachmentUploadFailsClosedWhenReadDeadlineCannotBeInstalled(t *testing.T) {
	service := &fakeAgentAttachmentAPI{}
	response := &agentUploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder(), err: errors.New("private deadline transport failure")}
	request := agentValidUploadTestRequest(t)
	body := &agentUploadReadSpy{reader: request.Body}
	request.Body = io.NopCloser(body)
	agentAttachmentTestRouter(service, int64(41)).ServeHTTP(response, request)
	assertAgentHTTPResponse(t, response.ResponseRecorder, http.StatusServiceUnavailable)
	if body.reads != 0 || len(service.recorded()) != 0 || strings.Contains(response.Body.String(), "private deadline") {
		t.Fatalf("unbounded body read or error disclosure: reads=%d calls=%v body=%s", body.reads, service.recorded(), response.Body.String())
	}
}

type agentUploadTimeoutReader struct{}

func (agentUploadTimeoutReader) Read([]byte) (int, error) {
	return 0, agentUploadTimeoutError{}
}

type agentUploadTimeoutError struct{}

func (agentUploadTimeoutError) Error() string   { return "private transport timeout details" }
func (agentUploadTimeoutError) Timeout() bool   { return true }
func (agentUploadTimeoutError) Temporary() bool { return true }

func TestAgentAttachmentUploadReportsReadTimeoutWithoutExposingTransport(t *testing.T) {
	service := &fakeAgentAttachmentAPI{}
	request := httptest.NewRequest(http.MethodPost, agentAttachmentTestBase, agentUploadTimeoutReader{})
	request.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
	response := httptest.NewRecorder()
	agentAttachmentTestRouter(service, int64(41)).ServeHTTP(response, request)
	assertAgentHTTPResponse(t, response, http.StatusRequestTimeout)
	if len(service.recorded()) != 0 || strings.Contains(response.Body.String(), "private transport") {
		t.Fatalf("timed-out upload reached service or exposed transport: %s", response.Body.String())
	}
}

func TestAgentAttachmentUploadAdmissionRecoversAfterServiceFailure(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	defer finish()
	service := &fakeAgentAttachmentAPI{err: agent.ErrUnavailable, uploadFn: func(ctx context.Context) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	router := agentAttachmentTestRouter(service, int64(41))
	responses := make(chan *httptest.ResponseRecorder, 3)
	start := func() {
		request := agentValidUploadTestRequest(t)
		go func() {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			responses <- response
		}()
	}
	for i := 0; i < 2; i++ {
		start()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("upload did not enter the service")
		}
	}
	start()
	select {
	case response := <-responses:
		assertAgentHTTPResponse(t, response, http.StatusTooManyRequests)
	case <-time.After(2 * time.Second):
		t.Fatal("excess upload waited for file processing instead of rejecting admission")
	}
	if len(service.recorded()) != 2 {
		t.Fatalf("excess upload reached service: calls=%d", len(service.recorded()))
	}
	finish()
	for i := 0; i < 2; i++ {
		select {
		case response := <-responses:
			assertAgentHTTPResponse(t, response, http.StatusServiceUnavailable)
		case <-time.After(2 * time.Second):
			t.Fatal("upload did not finish after releasing service")
		}
	}
	service.err = nil
	response := httptest.NewRecorder()
	router.ServeHTTP(response, agentValidUploadTestRequest(t))
	assertAgentHTTPResponse(t, response, http.StatusOK)
	if len(service.recorded()) != 3 {
		t.Fatalf("upload admission leaked after service failure: calls=%d", len(service.recorded()))
	}
}

func TestAgentAttachmentProfileGateAllowsOnlyExactAccountOperations(t *testing.T) {
	loaded := 0
	router := profileGateTestRouter(t, func(context.Context, int64) (miniprogramProfile, error) {
		loaded++
		return miniprogramProfile{}, nil
	})
	for _, target := range [][2]string{
		{http.MethodPost, agentAttachmentTestBase},
		{http.MethodGet, agentAttachmentTestBase + "/att-opaque"},
		{http.MethodDelete, agentAttachmentTestBase + "/att-opaque"},
	} {
		if response := profileGateRequest(router, target[0], target[1], ""); response.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s %s bypassed login: %d", target[0], target[1], response.Code)
		}
		if response := profileGateRequest(router, target[0], target[1], "valid"); response.Code != http.StatusOK {
			t.Fatalf("account operation unexpectedly requires profile: %s %s status=%d body=%s", target[0], target[1], response.Code, response.Body.String())
		}
	}
	if loaded != 0 {
		t.Fatalf("attachment operations queried nickname/avatar %d times", loaded)
	}
	for _, target := range [][2]string{
		{http.MethodGet, agentAttachmentTestBase},
		{http.MethodDelete, agentAttachmentTestBase},
		{http.MethodPost, agentAttachmentTestBase + "/att-opaque"},
		{http.MethodPut, agentAttachmentTestBase + "/att-opaque"},
		{http.MethodGet, agentAttachmentTestBase + "/att-opaque/private"},
		{http.MethodDelete, agentAttachmentTestBase + "/att-opaque/private"},
		{http.MethodPost, agentAttachmentTestBase + "/upload"},
	} {
		if response := profileGateRequest(router, target[0], target[1], ""); response.Code != http.StatusUnauthorized {
			t.Fatalf("unknown agent operation bypassed login: %s %s status=%d", target[0], target[1], response.Code)
		}
		if response := profileGateRequest(router, target[0], target[1], "valid"); response.Code != http.StatusPreconditionRequired {
			t.Fatalf("agent exemption leaked to unknown operation: %s %s status=%d body=%s", target[0], target[1], response.Code, response.Body.String())
		}
	}
}

func (f *fakeAgentAttachmentAPI) PDFReference(ctx context.Context, userID int64, id string, page int, requestID string) (agent.AttachmentView, error) {
	f.record(ctx, agentAttachmentCall{operation: "pdf-page", userID: userID, id: id, fileName: fmt.Sprint(page), conversation: requestID})
	if f.uploadFn != nil {
		if err := f.uploadFn(ctx); err != nil {
			return agent.AttachmentView{}, err
		}
	}
	return f.result, f.err
}

func TestAgentPDFReferenceSignsExactSourceAndPage(t *testing.T) {
	f := newAgentAuthFixture(t, "on")
	s := &fakeAgentAttachmentAPI{}
	registerAgentAttachmentRoutes(f.agent, s)
	const id = "att_00000000000000000000000000000001"
	const body = `{"attachment_id":"` + id + `","page":2,"client_request_id":"page_test_01"}`
	endpoint := agentAttachmentTestBase + "/pdf-page"
	path := fmt.Sprintf("%s?selection=%x", endpoint, sha256.Sum256([]byte(id+":2:page_test_01")))
	for _, tc := range []struct {
		path, body, signed string
		status             int
	}{
		{path, body, "{}", 401},
		{endpoint, body, body, 400},
		{path, strings.Replace(body, ":2", ":3", 1), body, 400},
		{path, strings.Replace(body, "page_test_01", "page_test_02", 1), body, 400},
		{path, body, body, 200},
	} {
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		f.sign(t, req, []byte(tc.signed))
		w := &agentUploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		f.router.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("status=%d, want=%d", w.Code, tc.status)
		}
	}
	calls := s.recorded()
	if len(calls) != 1 || calls[0].userID != 41 || calls[0].id != id || calls[0].fileName != "2" || calls[0].conversation != "page_test_01" || !calls[0].deadline {
		t.Fatalf("calls: %+v", calls)
	}
}
