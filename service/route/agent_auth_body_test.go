package route

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"service/function"
	"service/model"
)

type agentAuthFixture struct {
	router *gin.Engine
	v1     *gin.RouterGroup
	agent  *gin.RouterGroup
	auth   gin.HandlerFunc
	token  string
	device string
}

func newAgentAuthFixture(t *testing.T, gate string) *agentAuthFixture {
	t.Helper()
	t.Setenv("MINIPROGRAM_PROFILE_GATE", gate)
	gin.SetMode(gin.TestMode)
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(profileGateAuthConnector{profile: miniprogramProfile{Nickname: "用户", Avatar: "https://cdn.example.com/avatar.png"}})
	t.Cleanup(func() { db.Close() })
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })
	session := model.CodeSession{SessionID: "agent-body-session", DeviceID: "agent-body-device", UserID: 41}
	raw, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	if err := rdb.HSet(context.Background(), "code_session:session:"+session.SessionID, "data", raw).Err(); err != nil {
		t.Fatal(err)
	}
	token, err := function.GenerateToken(session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	auth := TokenAuthRequired(model.NewCodeSessionRedisModel(db, rdb))
	router := gin.New()
	v1 := router.Group("/api/v1")
	for _, middleware := range miniprogramProfileGateMiddlewares(auth, miniprogramProfileLoaderFromModel(model.NewUserProfileModel(db))) {
		v1.Use(middleware)
	}
	group := v1.Group("/miniprogram/agent", auth, MiniprogramBannedBlock(model.NewUserModel(db)))
	return &agentAuthFixture{router: router, v1: v1, agent: group, auth: auth, token: token, device: session.DeviceID}
}

func (f *agentAuthFixture) sign(t *testing.T, request *http.Request, signedBody []byte) {
	t.Helper()
	signed := signedProfileGateJSONRequest(t, request.URL.RequestURI(), f.token, f.device, signedBody)
	for _, key := range []string{"token", "token-signature", "sin", "md5-signature", "pass", "tm"} {
		request.Header.Set(key, signed.Header.Get(key))
	}
}

type agentAuthReadProbe struct {
	reader io.Reader
	reads  int
	bytes  int
	onRead func()
}

func (p *agentAuthReadProbe) Read(b []byte) (int, error) {
	if p.onRead != nil {
		p.onRead()
	}
	p.reads++
	n, err := p.reader.Read(b)
	p.bytes += n
	return n, err
}

func TestAgentAuthWrongPassNeverDisclosesExpectedCredential(t *testing.T) {
	// The fixture keeps development error details enabled, so this also checks
	// the response path that previously exposed the expected signature.
	previousConfig, previousMode := globalConfig, gin.Mode()
	globalConfig = nil
	t.Cleanup(func() { globalConfig = previousConfig; gin.SetMode(previousMode) })
	for _, gate := range []string{"off", "on"} {
		t.Run(gate, func(t *testing.T) {
			f := newAgentAuthFixture(t, gate)
			service := &fakeAgentAttachmentAPI{}
			registerAgentAttachmentRoutes(f.agent, service)
			request := agentValidUploadTestRequest(t)
			probe := &agentAuthReadProbe{reader: request.Body}
			request.Body = io.NopCloser(probe)
			f.sign(t, request, []byte("{}"))
			expected := request.Header.Get("pass")
			provided := strings.Repeat("x", 128)
			if len(expected) != 128 || expected == provided {
				t.Fatal("invalid credential fixture")
			}
			request.Header.Set("pass", provided)
			w := httptest.NewRecorder()
			f.router.ServeHTTP(w, request)
			if (w.Code != 400 && w.Code != 401) || probe.reads != 0 || len(service.recorded()) != 0 {
				t.Fatalf("wrong credential reached upload: status=%d reads=%d", w.Code, probe.reads)
			}
			for _, credential := range []string{expected, provided, f.token, request.Header.Get("token-signature"), request.Header.Get("md5-signature")} {
				if credential != "" && strings.Contains(w.Body.String(), credential) {
					t.Fatal("authentication failure disclosed a request credential")
				}
			}
		})
	}
}

func TestAgentAuthMultipartIsUnreadUntilBoundedHandler(t *testing.T) {
	for _, gate := range []string{"off", "on"} {
		t.Run(gate, func(t *testing.T) {
			f := newAgentAuthFixture(t, gate)
			service := &fakeAgentAttachmentAPI{}
			var probe *agentAuthReadProbe
			authenticated := 0
			f.agent.Use(func(c *gin.Context) {
				authenticated++
				if GetTokenUserID(c) != 41 || probe.reads != 0 {
					t.Error("authentication read the upload before admission/limits")
				}
				c.Next()
			})
			registerAgentAttachmentRoutes(f.agent, service)
			request := agentValidUploadTestRequest(t)
			response := &agentUploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			probe = &agentAuthReadProbe{reader: request.Body, onRead: func() {
				if len(response.deadlines) == 0 || response.deadlines[len(response.deadlines)-1].IsZero() {
					t.Error("first upload read has no handler deadline")
				}
			}}
			request.Body = io.NopCloser(probe)
			f.sign(t, request, []byte("{}"))
			f.router.ServeHTTP(response, request)
			assertAgentHTTPResponse(t, response.ResponseRecorder, 200)
			if authenticated != 1 || probe.reads == 0 || len(service.recorded()) != 1 || len(response.deadlines) != 2 || !response.deadlines[1].IsZero() {
				t.Fatalf("upload chain calls=%d reads=%d service=%d deadlines=%v", authenticated, probe.reads, len(service.recorded()), response.deadlines)
			}
			if duration := time.Until(response.deadlines[0]); duration <= 0 || duration > 45*time.Second {
				t.Fatalf("wrong upload deadline: %s", duration)
			}

			for _, header := range []string{"token-signature", "sin", "md5-signature", "tm", "pass"} {
				request = agentValidUploadTestRequest(t)
				probe = &agentAuthReadProbe{reader: request.Body}
				request.Body = io.NopCloser(probe)
				f.sign(t, request, []byte("{}"))
				request.Header.Set(header, "invalid")
				w := httptest.NewRecorder()
				f.router.ServeHTTP(w, request)
				if (w.Code != 400 && w.Code != 401) || probe.reads != 0 || len(service.recorded()) != 1 {
					t.Fatalf("invalid %s bypassed auth or read body: status=%d reads=%d", header, w.Code, probe.reads)
				}
			}
		})
	}
}

func TestAgentAuthUploadSizeAndTimeLimitsAcrossProfileGate(t *testing.T) {
	for _, gate := range []string{"off", "on"} {
		t.Run(gate, func(t *testing.T) {
			for _, mode := range []string{"known_size", "chunked_size", "timeout"} {
				t.Run(mode, func(t *testing.T) {
					f := newAgentAuthFixture(t, gate)
					service := &fakeAgentAttachmentAPI{}
					registerAgentAttachmentRoutes(f.agent, service)
					var source io.Reader = strings.NewReader("must remain unread")
					if mode == "chunked_size" {
						source = io.MultiReader(strings.NewReader("--boundary\r\nContent-Disposition: form-data; name=\"file\"; filename=\"large.pdf\"\r\n\r\n"), io.LimitReader(agentUploadRepeatedReader{}, (20<<20)+1), strings.NewReader("\r\n--boundary--\r\n"))
					} else if mode == "timeout" {
						source = agentUploadTimeoutReader{}
					}
					response := &agentUploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
					probe := &agentAuthReadProbe{reader: source, onRead: func() {
						if len(response.deadlines) == 0 || response.deadlines[len(response.deadlines)-1].IsZero() {
							t.Error("upload body read without handler deadline")
						}
					}}
					request := httptest.NewRequest(http.MethodPost, agentAttachmentTestBase, probe)
					request.ContentLength = -1
					if mode == "known_size" {
						request.ContentLength = agentUploadBodyLimit + 1
					}
					request.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
					f.sign(t, request, []byte("{}"))
					f.router.ServeHTTP(response, request)
					want := 413
					if mode == "timeout" {
						want = 408
					}
					assertAgentHTTPResponse(t, response.ResponseRecorder, want)
					if len(service.recorded()) != 0 || probe.bytes > int(agentUploadBodyLimit+1) || (mode == "known_size" && probe.reads != 0) {
						t.Fatalf("unbounded upload: reads=%d bytes=%d service=%d", probe.reads, probe.bytes, len(service.recorded()))
					}
					if len(response.deadlines) != 2 || !response.deadlines[1].IsZero() || strings.Contains(response.Body.String(), "private transport") {
						t.Fatalf("deadline/error handling failed: %v %s", response.deadlines, response.Body.String())
					}
				})
			}
		})
	}
}

func TestAgentAuthUploadAdmissionPrecedesAnyBodyRead(t *testing.T) {
	for _, gate := range []string{"off", "on"} {
		t.Run(gate, func(t *testing.T) {
			f := newAgentAuthFixture(t, gate)
			entered, release := make(chan struct{}, 2), make(chan struct{})
			defer close(release)
			service := &fakeAgentAttachmentAPI{uploadFn: func(context.Context) error { entered <- struct{}{}; <-release; return nil }}
			registerAgentAttachmentRoutes(f.agent, service)
			finished := make(chan int, 2)
			for i := 0; i < 2; i++ {
				request := agentValidUploadTestRequest(t)
				f.sign(t, request, []byte("{}"))
				go func() {
					w := httptest.NewRecorder()
					f.router.ServeHTTP(w, request)
					finished <- w.Code
				}()
			}
			for i := 0; i < 2; i++ {
				select {
				case <-entered:
				case <-time.After(3 * time.Second):
					t.Fatal("uploads did not occupy both slots")
				}
			}
			request := agentValidUploadTestRequest(t)
			probe := &agentAuthReadProbe{reader: request.Body}
			request.Body = io.NopCloser(probe)
			f.sign(t, request, []byte("{}"))
			w := httptest.NewRecorder()
			f.router.ServeHTTP(w, request)
			assertAgentHTTPResponse(t, w, 429)
			if probe.reads != 0 || len(service.recorded()) != 2 {
				t.Fatalf("busy upload body read before admission: reads=%d", probe.reads)
			}
			// Release and join both requests before closing the Redis test fixture.
			release <- struct{}{}
			release <- struct{}{}
			for i := 0; i < 2; i++ {
				select {
				case status := <-finished:
					if status != 200 {
						t.Errorf("admitted upload status=%d", status)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("admitted upload did not finish")
				}
			}
		})
	}
}

func TestAgentAuthOtherBodiesAreBoundedRegardlessOfMethodOrContentType(t *testing.T) {
	for _, gate := range []string{"off", "on"} {
		t.Run(gate, func(t *testing.T) {
			for _, tc := range []struct{ method, path, contentType string }{
				{http.MethodGet, "/models", "application/json"},
				{http.MethodPost, "/runs", "multipart/form-data; boundary=x"},
				{http.MethodPost, "", "application/json"},
				{http.MethodPost, "/attachments/extra", "multipart/form-data; boundary=x"},
				{http.MethodGet, "/attachments", "multipart/form-data; boundary=x"},
				{http.MethodPost, "/attachments", "multipart/form-data; boundary=\""},
				{http.MethodPost, "/attachments", "text/plain; note=multipart/form-data"},
			} {
				for _, chunked := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s%s/%s/chunked=%t", tc.method, tc.path, tc.contentType, chunked), func(t *testing.T) {
						f := newAgentAuthFixture(t, gate)
						handlerCalls := 0
						f.agent.Handle(tc.method, tc.path, func(c *gin.Context) { handlerCalls++; c.Status(200) })
						response := &agentUploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
						probe := &agentAuthReadProbe{reader: io.LimitReader(agentUploadRepeatedReader{}, agentAuthBodyLimit+2), onRead: func() {
							if len(response.deadlines) == 0 || response.deadlines[len(response.deadlines)-1].IsZero() {
								t.Error("Agent authentication body read without deadline")
							}
						}}
						request := httptest.NewRequest(tc.method, "/api/v1/miniprogram/agent"+tc.path, probe)
						request.ContentLength = agentAuthBodyLimit + 2
						if chunked {
							request.ContentLength = -1
						}
						request.Header.Set("Content-Type", tc.contentType)
						f.sign(t, request, []byte("{}"))
						f.router.ServeHTTP(response, request)
						assertAgentHTTPResponse(t, response.ResponseRecorder, 413)
						if handlerCalls != 0 || probe.bytes > int(agentAuthBodyLimit+1) || (!chunked && probe.reads != 0) || (chunked && probe.bytes != int(agentAuthBodyLimit+1)) {
							t.Fatalf("body bypassed limit: calls=%d reads=%d bytes=%d", handlerCalls, probe.reads, probe.bytes)
						}
						if chunked && (len(response.deadlines) != 2 || !response.deadlines[1].IsZero() || time.Until(response.deadlines[0]) > 10*time.Second) {
							t.Fatalf("incorrect authentication deadline: %v", response.deadlines)
						}
					})
				}
			}
		})
	}
}

func TestAgentAuthActualBodySignatureRestorationAndReadFailures(t *testing.T) {
	for _, gate := range []string{"off", "on"} {
		t.Run(gate, func(t *testing.T) {
			f := newAgentAuthFixture(t, gate)
			body := []byte(`{"prompt":"设计一栋别墅"}`)
			calls := 0
			f.agent.POST("/runs", func(c *gin.Context) {
				calls++
				read, err := io.ReadAll(c.Request.Body)
				if err != nil || string(read) != string(body) || GetTokenUserID(c) != 41 {
					t.Error("signed body or authenticated owner was not preserved")
				}
				c.Status(200)
			})
			for _, spoof := range []bool{false, true} {
				request := httptest.NewRequest(http.MethodPost, "/api/v1/miniprogram/agent/runs", strings.NewReader(string(body)))
				request.Header.Set("Content-Type", "multipart/form-data; boundary=spoof")
				signedBody := body
				if spoof {
					signedBody = []byte("{}")
				}
				f.sign(t, request, signedBody)
				response := &agentUploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
				f.router.ServeHTTP(response, request)
				want := 200
				if spoof {
					want = 401
				}
				if response.Code != want || calls != 1 || len(response.deadlines) < 2 || !response.deadlines[len(response.deadlines)-1].IsZero() {
					t.Fatalf("body signature spoof=%t status=%d calls=%d deadlines=%v", spoof, response.Code, calls, response.deadlines)
				}
			}
			for _, installFailure := range []bool{false, true} {
				probe := &agentAuthReadProbe{reader: agentUploadTimeoutReader{}}
				request := httptest.NewRequest(http.MethodPost, "/api/v1/miniprogram/agent/runs", probe)
				f.sign(t, request, body)
				response := &agentUploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
				want := 408
				if installFailure {
					response.err = errors.New("private deadline failure")
					want = 503
				}
				f.router.ServeHTTP(response, request)
				assertAgentHTTPResponse(t, response.ResponseRecorder, want)
				if calls != 1 || strings.Contains(response.Body.String(), "private") || (installFailure && probe.reads != 0) {
					t.Fatal("unbounded authentication read or private error leaked")
				}
			}
		})
	}
}

func TestAgentAuthDoesNotChangeLegacyPrefixNeighbors(t *testing.T) {
	f := newAgentAuthFixture(t, "on")
	for _, path := range []string{"/miniprogram/agentish", "/miniprogram/agents"} {
		called := false
		f.v1.POST(path, f.auth, func(c *gin.Context) { called = true; c.Status(200) })
		probe := &agentAuthReadProbe{reader: strings.NewReader(strings.Repeat("x", int(agentAuthBodyLimit)+1))}
		request := httptest.NewRequest(http.MethodPost, "/api/v1"+path, probe)
		request.Header.Set("Content-Type", "multipart/form-data; boundary=legacy")
		f.sign(t, request, []byte("{}"))
		response := &agentUploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		f.router.ServeHTTP(response, request)
		if response.Code != 200 || !called || probe.bytes != int(agentAuthBodyLimit)+1 || len(response.deadlines) != 0 {
			t.Fatalf("legacy prefix neighbor changed: status=%d called=%t bytes=%d deadlines=%v", response.Code, called, probe.bytes, response.deadlines)
		}
	}
}
