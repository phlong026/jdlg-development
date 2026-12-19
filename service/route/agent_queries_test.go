package route

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
	"service/model"
)

const queryTestBase = "/api/v1/miniprogram/agent"
const queryTestRun = "run_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const queryTestConversation = "conv_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

type queryAPICall struct {
	op         string
	owner      int64
	id, cursor string
	after      uint64
	limit      int
}
type queryAPIFake struct {
	snapshot agent.RunSnapshotView
	mu       sync.Mutex
	calls    []queryAPICall
	err      error
	events   func(context.Context, uint64) (agent.RunEventPageView, error)
}

func (f *queryAPIFake) mark(call queryAPICall) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
}
func (f *queryAPIFake) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }
func (f *queryAPIFake) RunSnapshot(_ context.Context, uid int64, id string) (agent.RunSnapshotView, error) {
	f.mark(queryAPICall{op: "run", owner: uid, id: id})
	return f.snapshot, f.err
}
func (f *queryAPIFake) Conversations(_ context.Context, uid int64, cursor string, limit int) (agent.ConversationPageView, error) {
	f.mark(queryAPICall{op: "list", owner: uid, cursor: cursor, limit: limit})
	return agent.ConversationPageView{}, f.err
}
func (f *queryAPIFake) Conversation(_ context.Context, uid int64, id, cursor string, limit int) (agent.ConversationDetailView, error) {
	f.mark(queryAPICall{op: "conversation", owner: uid, id: id, cursor: cursor, limit: limit})
	return agent.ConversationDetailView{}, f.err
}
func (f *queryAPIFake) RunEvents(ctx context.Context, uid int64, id string, after uint64, limit int) (agent.RunEventPageView, error) {
	f.mark(queryAPICall{op: "events", owner: uid, id: id, after: after, limit: limit})
	if f.events != nil {
		return f.events(ctx, after)
	}
	return agent.RunEventPageView{}, f.err
}

func queryTestOptions() agentQueryRouteOptions {
	return agentQueryRouteOptions{StreamDuration: 200 * time.Millisecond, PollInterval: 10 * time.Millisecond, HeartbeatInterval: 5 * time.Millisecond, WriteTimeout: 40 * time.Millisecond, QueryTimeout: 50 * time.Millisecond, Limiter: newAgentStreamLimiter(2, 1)}
}
func queryTestRouter(service agentQueryAPI, owner any, options agentQueryRouteOptions) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group(queryTestBase, func(c *gin.Context) {
		if owner != nil {
			c.Set("user_id", owner)
		}
		c.Next()
	})
	registerAgentQueryRoutesWithOptions(group, service, options)
	return router
}

// Recorder with explicit deadline/flush support models ResponseController's
// network contract. Tests that need actual socket timeout use httptest.Server.
type queryStreamRecorder struct {
	*httptest.ResponseRecorder
	deadlines          []time.Time
	writeErr, flushErr error
	short              bool
}

func (r *queryStreamRecorder) SetWriteDeadline(deadline time.Time) error {
	r.deadlines = append(r.deadlines, deadline)
	return nil
}
func (r *queryStreamRecorder) Write(b []byte) (int, error) {
	if r.writeErr != nil {
		return 0, r.writeErr
	}
	if r.short {
		return len(b) - 1, nil
	}
	return r.ResponseRecorder.Write(b)
}
func (r *queryStreamRecorder) FlushError() error {
	if r.flushErr != nil {
		return r.flushErr
	}
	r.ResponseRecorder.Flush()
	return nil
}
func queryRecorder() *queryStreamRecorder {
	return &queryStreamRecorder{ResponseRecorder: httptest.NewRecorder()}
}
func queryEvent(seq uint64, kind, payload string) agent.RunEventView {
	return agent.RunEventView{Seq: seq, Type: kind, Payload: json.RawMessage(payload)}
}

func TestAgentQueryRoutesRequireAuthenticatedOwner(t *testing.T) {
	paths := []string{"/runs/" + queryTestRun, "/runs/" + queryTestRun + "/events", "/conversations", "/conversations/" + queryTestConversation}
	for _, owner := range []any{nil, int64(0), int64(-2), "7"} {
		for _, path := range paths {
			t.Run(fmt.Sprintf("%T_%v%s", owner, owner, path), func(t *testing.T) {
				fake := &queryAPIFake{}
				rec := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodGet, queryTestBase+path+"?user_id=7", nil)
				request.Header.Set("X-User-ID", "7")
				queryTestRouter(fake, owner, queryTestOptions()).ServeHTTP(rec, request)
				if rec.Code != 401 || fake.count() != 0 || rec.Header().Get("Cache-Control") != "private, no-store" {
					t.Fatalf("unauthenticated query: %d", rec.Code)
				}
			})
		}
	}
}

func TestAgentQueryHTTPPaginationAndFixedErrors(t *testing.T) {
	fake := &queryAPIFake{}
	router := queryTestRouter(fake, int64(7), queryTestOptions())
	for _, path := range []string{"/runs/" + queryTestRun, "/conversations?cursor=opaque&limit=20", "/conversations/" + queryTestConversation + "?cursor=opaque&limit=3"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+path, nil))
		if rec.Code != 200 {
			t.Fatal(rec.Code)
		}
	}
	if len(fake.calls) != 3 || fake.calls[1].owner != 7 || fake.calls[1].cursor != "opaque" || fake.calls[1].limit != 20 || fake.calls[2].id != queryTestConversation {
		t.Fatal("pagination/identity not forwarded")
	}
	for _, limit := range []string{"0", "-1", "1.5", "01", "51", "99999999999999999999"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/conversations?limit="+limit, nil))
		if rec.Code != 400 {
			t.Fatalf("invalid limit %s accepted", limit)
		}
	}
	if fake.count() != 3 {
		t.Fatal("invalid pagination reached service")
	}
	for _, tc := range []struct {
		err    error
		status int
	}{{model.ErrAgentRunNotFound, 404}, {model.ErrAgentRunInvalid, 400}, {model.ErrAgentQueryResetRequired, 409}, {errors.New("PRIVATE_DATABASE_DETAIL"), 503}} {
		fake.err = tc.err
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun, nil))
		if rec.Code != tc.status || strings.Contains(rec.Body.String(), "PRIVATE_") {
			t.Fatalf("unsafe error: %d %s", rec.Code, rec.Body.String())
		}
	}
}

func TestAgentQuerySSEReplaysEveryTerminalPage(t *testing.T) {
	fake := &queryAPIFake{events: func(_ context.Context, after uint64) (agent.RunEventPageView, error) {
		switch after {
		case 1:
			return agent.RunEventPageView{Status: model.AgentRunStatusCompleted, LastEventID: 4, NextAfterSeq: 3, HasMore: true, Events: []agent.RunEventView{queryEvent(2, "message.delta", `{"delta":"中式别墅🌿\nid: 999"}`), queryEvent(3, "step.updated", `{"step":"finalize_result","status":"completed"}`)}}, nil
		case 3:
			return agent.RunEventPageView{Status: model.AgentRunStatusCompleted, LastEventID: 4, NextAfterSeq: 4, Events: []agent.RunEventView{queryEvent(4, "run.completed", `{"status":"completed"}`)}}, nil
		default:
			return agent.RunEventPageView{}, errors.New("unexpected cursor")
		}
	}}
	rec := queryRecorder()
	request := httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil)
	request.Header.Set("Last-Event-ID", "1")
	queryTestRouter(fake, int64(7), queryTestOptions()).ServeHTTP(rec, request)
	body := rec.Body.String()
	for _, part := range []string{"id:2\n", "id:3\n", "id:4\n", "event:run.completed\n", "中式别墅🌿"} {
		if !strings.Contains(body, part) {
			t.Fatalf("missing frame %q in %q", part, body)
		}
	}
	if strings.Contains(body, "\nid:999") || strings.Contains(body, "\nid: 999") || fake.count() != 2 {
		t.Fatal("SSE injection/terminal page dropped")
	}
	if rec.Code != 200 || rec.Header().Get("X-Accel-Buffering") != "no" || rec.deadlines[len(rec.deadlines)-1].IsZero() {
		t.Fatal("SSE headers/deadline cleanup")
	}
}

func TestAgentQuerySSESlowSocketTimesOutAndReleasesSlot(t *testing.T) {
	options := queryTestOptions()
	options.StreamDuration = 500 * time.Millisecond
	options.WriteTimeout = 25 * time.Millisecond
	data, _ := json.Marshal(map[string]string{"delta": strings.Repeat("中式别墅", 1024)})
	fake := &queryAPIFake{events: func(_ context.Context, after uint64) (agent.RunEventPageView, error) {
		events := make([]agent.RunEventView, 100)
		for i := range events {
			events[i] = agent.RunEventView{Seq: after + uint64(i) + 1, Type: "message.delta", Payload: data}
		}
		return agent.RunEventPageView{Status: model.AgentRunStatusUnderstanding, Events: events, LastEventID: after + 1000, NextAfterSeq: after + 100, HasMore: true}, nil
	}}
	router := queryTestRouter(fake, int64(7), options)
	done := make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(done); router.ServeHTTP(w, r) }))
	server.Config.ConnState = func(conn net.Conn, state http.ConnState) {
		if state == http.StateNew {
			if tcp, ok := conn.(*net.TCPConn); ok {
				_ = tcp.SetWriteBuffer(1024)
			}
		}
	}
	server.Start()
	defer server.Close()
	address, _ := url.Parse(server.URL)
	conn, err := net.DialTimeout("tcp", address.Host, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetReadBuffer(1024)
	}
	_, err = fmt.Fprintf(conn, "GET %s/runs/%s/events HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", queryTestBase, queryTestRun, address.Host)
	if err != nil {
		t.Fatal(err)
	}
	// Never read from the client socket. Small TCP buffers force real backpressure.
	select {
	case <-done:
	case <-time.After(time.Second):
		_ = conn.Close()
		t.Fatal("slow socket held the handler past its write deadline")
	}
	if options.Limiter.total != 0 || len(options.Limiter.users) != 0 {
		t.Fatal("slow socket leaked stream slot")
	}
}

func TestAgentQuerySSEHTTP2IdleSurvivesPerWriteTimeout(t *testing.T) {
	options := queryTestOptions()
	options.StreamDuration = 500 * time.Millisecond
	options.WriteTimeout = 10 * time.Millisecond
	options.HeartbeatInterval = 40 * time.Millisecond
	fake := &queryAPIFake{events: func(context.Context, uint64) (agent.RunEventPageView, error) {
		return agent.RunEventPageView{Status: model.AgentRunStatusUnderstanding}, nil
	}}
	router := queryTestRouter(fake, int64(7), options)
	done := make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(done); router.ServeHTTP(w, r) }))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	client := server.Client()
	client.Timeout = time.Second
	response, err := client.Get(server.URL + queryTestBase + "/runs/" + queryTestRun + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.ProtoMajor != 2 {
		t.Fatal("fixture did not negotiate HTTP/2")
	}
	reader := bufio.NewReader(response.Body)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("idle HTTP/2 stream reset before heartbeat: %v", err)
		}
		if strings.Contains(line, ": heartbeat") {
			break
		}
	}
	_ = response.Body.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("HTTP/2 close did not release subscription")
	}
	if options.Limiter.total != 0 {
		t.Fatal("HTTP/2 leaked slot")
	}
}

func TestAgentQuerySSECursorAndGapBeforeHeaders(t *testing.T) {
	if seq, err := agentEventCursor("12", "10"); err != nil || seq != 12 {
		t.Fatal("reconnect header did not supersede initial URL cursor")
	}
	if _, err := agentEventCursor("invalid", "10"); err == nil {
		t.Fatal("invalid reconnect header was silently ignored")
	}
	for _, raw := range []string{"-1", "01", "1.5", "18446744073709551616", "private"} {
		fake := &queryAPIFake{}
		request := httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil)
		request.Header.Set("Last-Event-ID", raw)
		rec := queryRecorder()
		queryTestRouter(fake, int64(7), queryTestOptions()).ServeHTTP(rec, request)
		if rec.Code != 400 || fake.count() != 0 {
			t.Fatalf("bad cursor %q reached service", raw)
		}
	}
	for name, page := range map[string]agent.RunEventPageView{
		"gap":           {Status: model.AgentRunStatusCompleted, LastEventID: 2, NextAfterSeq: 2, Events: []agent.RunEventView{queryEvent(2, "run.completed", `{}`)}},
		"invalid JSON":  {Status: model.AgentRunStatusCompleted, LastEventID: 1, NextAfterSeq: 1, Events: []agent.RunEventView{queryEvent(1, "run.completed", `bad`)}},
		"future head":   {Status: model.AgentRunStatusCompleted, LastEventID: 0, NextAfterSeq: 1},
		"empty backlog": {Status: model.AgentRunStatusCompleted, LastEventID: 1, NextAfterSeq: 0, HasMore: true},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &queryAPIFake{events: func(context.Context, uint64) (agent.RunEventPageView, error) { return page, nil }}
			rec := queryRecorder()
			queryTestRouter(fake, int64(7), queryTestOptions()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil))
			if rec.Code != 503 || strings.Contains(rec.Header().Get("Content-Type"), "event-stream") {
				t.Fatal("corrupt stream started")
			}
		})
	}
	for _, err := range []error{model.ErrAgentRunNotFound, model.ErrAgentQueryResetRequired} {
		fake := &queryAPIFake{err: err}
		rec := queryRecorder()
		queryTestRouter(fake, int64(7), queryTestOptions()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil))
		want := 404
		if errors.Is(err, model.ErrAgentQueryResetRequired) {
			want = 409
		}
		if rec.Code != want {
			t.Fatal(rec.Code)
		}
	}
}

func TestAgentQuerySSEHeartbeatTimeoutAndNoFakeFailure(t *testing.T) {
	options := queryTestOptions()
	options.StreamDuration = 32 * time.Millisecond
	fake := &queryAPIFake{events: func(context.Context, uint64) (agent.RunEventPageView, error) {
		return agent.RunEventPageView{Status: model.AgentRunStatusUnderstanding}, nil
	}}
	rec := queryRecorder()
	queryTestRouter(fake, int64(7), options).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil))
	if !strings.Contains(rec.Body.String(), ": heartbeat") || strings.Contains(rec.Body.String(), "run.failed") || fake.count() > 6 {
		t.Fatalf("heartbeat/busy-loop/fake failure: calls=%d", fake.count())
	}
	if options.Limiter.total != 0 || len(options.Limiter.users) != 0 {
		t.Fatal("timeout leaked stream slot")
	}
}

func TestAgentQuerySSEWriteFailureAndLimitRelease(t *testing.T) {
	for _, kind := range []string{"short", "write", "flush", "unsupported"} {
		t.Run(kind, func(t *testing.T) {
			options := queryTestOptions()
			fake := &queryAPIFake{events: func(context.Context, uint64) (agent.RunEventPageView, error) {
				return agent.RunEventPageView{Status: model.AgentRunStatusCompleted}, nil
			}}
			var rec http.ResponseWriter = queryRecorder()
			if kind == "unsupported" {
				rec = httptest.NewRecorder()
			} else {
				r := rec.(*queryStreamRecorder)
				if kind == "short" {
					r.short = true
				}
				if kind == "write" {
					r.writeErr = io.ErrClosedPipe
				}
				if kind == "flush" {
					r.flushErr = io.ErrClosedPipe
				}
			}
			queryTestRouter(fake, int64(7), options).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil))
			if options.Limiter.total != 0 || len(options.Limiter.users) != 0 {
				t.Fatal("failed writer leaked slot")
			}
		})
	}
}

func TestAgentQuerySSEConcurrentLimitAndClientDisconnect(t *testing.T) {
	options := queryTestOptions()
	options.StreamDuration = time.Second
	started := make(chan struct{})
	var once sync.Once
	fake := &queryAPIFake{events: func(context.Context, uint64) (agent.RunEventPageView, error) {
		once.Do(func() { close(started) })
		return agent.RunEventPageView{Status: model.AgentRunStatusUnderstanding}, nil
	}}
	router := queryTestRouter(fake, int64(7), options)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		router.ServeHTTP(queryRecorder(), httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil).WithContext(ctx))
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first stream did not start")
	}
	rec := queryRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events", nil))
	if rec.Code != 429 {
		t.Fatalf("connection cap: %d", rec.Code)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disconnect did not stop subscription")
	}
	if options.Limiter.total != 0 || len(options.Limiter.users) != 0 {
		t.Fatal("disconnect leaked connection")
	}
}

func TestAgentQueryExactProfilePaths(t *testing.T) {
	for _, path := range []string{"/conversations", "/conversations/" + queryTestConversation, "/runs/" + queryTestRun, "/runs/" + queryTestRun + "/events"} {
		full := queryTestBase + path
		if !isMiniprogramProfileAuthOnly(http.MethodGet, full) || isMiniprogramProfileAuthOnly(http.MethodPost, full) || isMiniprogramProfileGateExempt(http.MethodGet, full) {
			t.Fatalf("wrong query auth policy: %s", path)
		}
	}
	for _, path := range []string{"/conversations/", "/conversations/x/private", "/runs/x/", "/runs/x/private", "/runs/x/events/private", "/runs//events", "/runs/x/cancel", "/runs/x/eventsevents"} {
		if isMiniprogramProfileAuthOnly(http.MethodGet, queryTestBase+path) {
			t.Fatalf("overbroad query auth rule: %s", path)
		}
	}
}

func TestAgentQueryRealTokenAndSignedQuery(t *testing.T) {
	f := newAgentAuthFixture(t, "on")
	fake := &queryAPIFake{}
	registerAgentQueryRoutesWithOptions(f.agent, fake, queryTestOptions())
	path := queryTestBase + "/conversations?cursor=opaque&limit=3"
	request := httptest.NewRequest(http.MethodGet, path, nil)
	f.sign(t, request, []byte(`{}`))
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, request)
	if rec.Code != 200 || fake.count() != 1 || fake.calls[0].owner != 41 {
		t.Fatalf("signed owner query failed: %d %s", rec.Code, rec.Body.String())
	}
	request = httptest.NewRequest(http.MethodGet, path, nil)
	rec = httptest.NewRecorder()
	f.router.ServeHTTP(rec, request)
	if rec.Code != 401 || fake.count() != 1 {
		t.Fatal("missing token reached query service")
	}
}

func TestAgentQuerySnapshotKeepsLegacyClientsReadable(t *testing.T) {
	fake := &queryAPIFake{}
	router := queryTestRouter(fake, int64(7), queryTestOptions())
	read := func(query string) agent.RunSnapshotView {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+query, nil))
		var reply struct {
			Data agent.RunSnapshotView `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("read snapshot: %d %v", rec.Code, err)
		}
		return reply.Data
	}
	fake.snapshot.Artifacts = make([]agent.QueryArtifactView, 4)
	if got := read(""); len(got.Artifacts) != 3 || !got.ArtifactsTruncated {
		t.Errorf("old detail page refuses %d artifacts, truncated=%v", len(got.Artifacts), got.ArtifactsTruncated)
	}
	if got := read("?view_version=2"); len(got.Artifacts) != 4 || got.ArtifactsTruncated {
		t.Errorf("current detail page lost results: %d, truncated=%v", len(got.Artifacts), got.ArtifactsTruncated)
	}
	fake.snapshot = agent.RunSnapshotView{QueryRunView: agent.QueryRunView{
		Status: model.AgentRunStatusRetryWaiting, ErrorCode: model.AgentImageConfirmationRequired, ErrorMessage: "请确认绘图", TaskNo: queryTestRun,
	}}
	if got := read(""); strings.Contains(got.ErrorMessage, "更新小程序") || got.AssistantMessage.ContentText != "" {
		t.Fatal("missing quote must fail closed without requiring an unavailable update")
	}
	count := int64(2)
	intent := &model.AgentIntentRecord{Version: 1, Decision: "execute", Plan: model.AgentIntentPlan{Workflow: "image", ExpectedCount: &count}}
	intent.ImageQuote = model.NewAgentImageQuote(7, queryTestRun, intent.Plan, 7)
	fake.snapshot.Intent = intent
	got := read("")
	for _, part := range []string{"绘图确认单", "2 张", "7 灵石", "14 灵石", "15 分钟", "复制", "首页", queryTestRun, intent.ImageQuote.ID} {
		if !strings.Contains(got.AssistantMessage.ContentText, part) {
			t.Errorf("legacy detail cannot display/copy %q", part)
		}
	}
	if got.TaskNo != queryTestRun || got.Retryable || got.Status != model.AgentRunStatusRetryWaiting {
		t.Error("legacy task must keep the pending quote")
	}
	if got := read("?view_version=2"); got.ErrorMessage != "请确认绘图" || got.AssistantMessage.ContentText != "" {
		t.Error("current page should use its original confirmation button")
	}
	fake.snapshot.CancelRequested = true
	if got := read(""); got.AssistantMessage.ContentText != "" {
		t.Error("cancelled quote remains visible")
	}
	fake.snapshot.CancelRequested = false
	intent.ImageQuote.UnitStones++
	if got := read(""); got.AssistantMessage.ContentText != "" {
		t.Error("unbound quote remains visible")
	}
}

func TestAgentQuerySSERefreshesPendingQuoteOnlyAfterNewEvents(t *testing.T) {
	for _, start := range []string{"0", "1"} {
		fake := &queryAPIFake{events: func(_ context.Context, after uint64) (agent.RunEventPageView, error) {
			page := agent.RunEventPageView{Status: model.AgentRunStatusRetryWaiting, ImageConfirmationPending: true, LastEventID: 1, NextAfterSeq: 1}
			if after == 0 {
				page.Events = []agent.RunEventView{queryEvent(1, "run.status", `{"status":"retry_waiting"}`)}
			}
			return page, nil
		}}
		req := httptest.NewRequest(http.MethodGet, queryTestBase+"/runs/"+queryTestRun+"/events?after_seq="+start, nil)
		rec := queryRecorder()
		queryTestRouter(fake, int64(7), queryTestOptions()).ServeHTTP(rec, req)
		if rec.Code != 200 || (start == "0" && (fake.count() != 1 || !strings.Contains(rec.Body.String(), "retry_waiting"))) || (start == "1" && fake.count() < 2) {
			t.Fatalf("cursor %s: %d reads, %s", start, fake.count(), rec.Body.String())
		}
	}
}
