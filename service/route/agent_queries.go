package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-contrib/sse"
	"github.com/gin-gonic/gin"
	"service/agent"
	"service/model"
)

type agentQueryAPI interface {
	RunSnapshot(context.Context, int64, string) (agent.RunSnapshotView, error)
	Conversations(context.Context, int64, string, int) (agent.ConversationPageView, error)
	Conversation(context.Context, int64, string, string, int) (agent.ConversationDetailView, error)
	RunEvents(context.Context, int64, string, uint64, int) (agent.RunEventPageView, error)
}

type agentStreamLimiter struct {
	mu                      sync.Mutex
	total, maximum, perUser int
	users                   map[int64]int
}

func newAgentStreamLimiter(maximum, perUser int) *agentStreamLimiter {
	return &agentStreamLimiter{maximum: maximum, perUser: perUser, users: map[int64]int{}}
}

func (l *agentStreamLimiter) acquire(userID int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.maximum || l.users[userID] >= l.perUser {
		return false
	}
	l.total++
	l.users[userID]++
	return true
}

func (l *agentStreamLimiter) release(userID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.users[userID] > 0 {
		l.total--
		l.users[userID]--
		if l.users[userID] == 0 {
			delete(l.users, userID)
		}
	}
}

type agentQueryRouteOptions struct {
	ReconcileInterval                                                           time.Duration
	StreamDuration, PollInterval, HeartbeatInterval, WriteTimeout, QueryTimeout time.Duration
	Limiter                                                                     *agentStreamLimiter
}

func defaultAgentQueryRouteOptions() agentQueryRouteOptions {
	return agentQueryRouteOptions{StreamDuration: 45 * time.Second, PollInterval: time.Second, ReconcileInterval: 30 * time.Second,
		HeartbeatInterval: 10 * time.Second, WriteTimeout: 5 * time.Second, QueryTimeout: 5 * time.Second,
		Limiter: newAgentStreamLimiter(128, 4)}
}

func registerAgentQueryRoutes(group *gin.RouterGroup, service agentQueryAPI) {
	registerAgentQueryRoutesWithOptions(group, service, defaultAgentQueryRouteOptions())
}

func registerAgentQueryRoutesWithOptions(group *gin.RouterGroup, service agentQueryAPI, options agentQueryRouteOptions) {
	group.GET("/runs/:task_no", func(c *gin.Context) {
		owner := agentAuthenticatedUser(c)
		if owner == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		view, err := service.RunSnapshot(ctx, owner, c.Param("task_no"))
		if err != nil {
			agentQueryFailure(c, err)
			return
		}
		// Legacy pages reject the entire snapshot above three previews and have
		// no confirmation button. Only the presentation varies, never consent.
		if c.Query("view_version") != "2" {
			if len(view.Artifacts) > 3 {
				view.Artifacts = view.Artifacts[:3]
				view.ArtifactsTruncated = true
				if view.ErrorMessage == "" {
					view.ErrorMessage = "当前仅显示前 3 张，请更新小程序后查看其余成果。"
				}
			}
			if view.Status == model.AgentRunStatusRetryWaiting && view.ErrorCode == model.AgentImageConfirmationRequired && !view.CancelRequested {
				text := agent.LegacyImageConfirmationText(owner, view.TaskNo, view.Intent)
				view.AssistantMessage.ContentText = text
				view.ErrorMessage = "同意费用请复制确认单，返回首页粘贴到甲第AI助手并发送。"
				if text == "" {
					view.ErrorMessage = "报价暂不可用，请刷新原任务或取消。未确认不收绘图费。"
				}
			}
		}
		agentHTTPOK(c, view)
	})
	group.GET("/conversations", func(c *gin.Context) {
		owner := agentAuthenticatedUser(c)
		if owner == 0 {
			return
		}
		limit, err := agentQueryLimit(c.Query("limit"), 50)
		if err != nil {
			agentQueryFailure(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		view, err := service.Conversations(ctx, owner, c.Query("cursor"), limit)
		if err != nil {
			agentQueryFailure(c, err)
			return
		}
		agentHTTPOK(c, view)
	})
	group.GET("/conversations/:conversation_id", func(c *gin.Context) {
		owner := agentAuthenticatedUser(c)
		if owner == 0 {
			return
		}
		limit, err := agentQueryLimit(c.Query("limit"), 5)
		if err != nil {
			agentQueryFailure(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		view, err := service.Conversation(ctx, owner, c.Param("conversation_id"), c.Query("cursor"), limit)
		if err != nil {
			agentQueryFailure(c, err)
			return
		}
		agentHTTPOK(c, view)
	})
	group.GET("/runs/:task_no/events", func(c *gin.Context) { serveAgentRunEvents(c, service, options) })
}

func agentQueryLimit(raw string, maximum int) (int, error) {
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || n == 0 || n > uint64(maximum) || strconv.FormatUint(n, 10) != raw {
		return 0, model.ErrAgentRunInvalid
	}
	return int(n), nil
}

func agentEventCursor(header, query string) (uint64, error) {
	// A reconnect may retain its original URL while the browser advances the
	// Last-Event-ID header. The header is authoritative; query is first-use fallback.
	raw := header
	if raw == "" {
		raw = query
	}
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || strconv.FormatUint(value, 10) != raw {
		return 0, model.ErrAgentRunInvalid
	}
	return value, nil
}

func agentQueryFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrAgentRunNotFound):
		agentHTTPError(c, http.StatusNotFound, "任务或会话不存在")
	case errors.Is(err, model.ErrAgentRunInvalid):
		agentHTTPError(c, http.StatusBadRequest, "查询参数无效")
	case errors.Is(err, model.ErrAgentQueryResetRequired):
		agentHTTPError(c, http.StatusConflict, "任务记录已变化，请刷新详情后继续订阅")
	default:
		agentHTTPError(c, http.StatusServiceUnavailable, "助手记录暂不可读取，请稍后重试")
	}
}

func agentEventPageValid(page agent.RunEventPageView, after uint64) bool {
	if len(page.Events) > 100 || page.LastEventID < after {
		return false
	}
	next := after
	for _, event := range page.Events {
		if next == math.MaxUint64 || event.Seq != next+1 || event.Seq > page.LastEventID || len(event.Payload) == 0 || len(event.Payload) > 32<<10 || !json.Valid(event.Payload) {
			return false
		}
		switch event.Type {
		case "run.status", "step.updated", "message.delta", "attachment.processed", "artifact.created", "document.created", "tool.started", "tool.completed", "run.completed", "run.failed", "run.cancelled":
		default:
			return false
		}
		next = event.Seq
	}
	return page.NextAfterSeq == next && page.HasMore == (next < page.LastEventID) && (!page.HasMore || len(page.Events) > 0)
}

// Encode into a bounded buffer first: gin-contrib/sse ignores some individual
// writer errors, while one checked network Write preserves backpressure errors.
func agentEventFrame(event agent.RunEventView) ([]byte, error) {
	var b bytes.Buffer
	if err := sse.Encode(&b, sse.Event{Id: strconv.FormatUint(event.Seq, 10), Event: event.Type, Data: event.Payload}); err != nil {
		return nil, err
	}
	if b.Len() > 256<<10 {
		return nil, model.ErrAgentRunInvalid
	}
	return b.Bytes(), nil
}

func agentStreamController(writer http.ResponseWriter) *http.ResponseController {
	// Gin implements Flush() without an error result. Reach its underlying
	// writer so ResponseController can observe FlushError and socket deadlines.
	for depth := 0; depth < 8; depth++ {
		unwrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		next := unwrapper.Unwrap()
		if next == nil || next == writer {
			break
		}
		writer = next
	}
	return http.NewResponseController(writer)
}

func serveAgentRunEvents(c *gin.Context, service agentQueryAPI, options agentQueryRouteOptions) {
	owner := agentAuthenticatedUser(c)
	if owner == 0 {
		return
	}
	after, err := agentEventCursor(c.GetHeader("Last-Event-ID"), c.Query("after_seq"))
	if err != nil {
		agentQueryFailure(c, err)
		return
	}
	if !options.Limiter.acquire(owner) {
		c.Header("Retry-After", "3")
		agentHTTPError(c, http.StatusTooManyRequests, "订阅连接较多，请稍后重试")
		return
	}
	defer options.Limiter.release(owner)
	ctx, cancel := context.WithTimeout(c.Request.Context(), options.StreamDuration)
	defer cancel()
	// Register before the first read. An event committed during a repeatable
	// read stays pending until the next query. Cross-process writes still
	// arrive via reconciliation even if there is no local notification.
	taskNo := c.Param("task_no")
	var changed <-chan struct{}
	interval := options.PollInterval
	if source, ok := service.(model.AgentRunEventSource); ok {
		wake, release := source.WatchRunEvents(owner, taskNo)
		if release != nil {
			defer release()
		}
		if wake != nil && options.ReconcileInterval > 0 {
			changed, interval = wake, options.ReconcileInterval
		}
	}
	read := func() (agent.RunEventPageView, error) {
		readCtx, stop := context.WithTimeout(ctx, options.QueryTimeout)
		defer stop()
		return service.RunEvents(readCtx, owner, taskNo, after, 100)
	}
	page, err := read()
	if err != nil {
		agentQueryFailure(c, err)
		return
	}
	if !agentEventPageValid(page, after) {
		agentQueryFailure(c, agent.ErrQueryUnavailable)
		return
	}
	controller := agentStreamController(c.Writer)
	if controller.SetWriteDeadline(time.Now().Add(options.WriteTimeout)) != nil {
		agentQueryFailure(c, agent.ErrQueryUnavailable)
		return
	}
	// Do not clear the deadline before net/http's final response flush. After
	// a blocked/failed Write, doing so could make that flush block indefinitely.
	// The HTTP server resets its connection deadline after finishRequest.
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("X-Accel-Buffering", "no")
	c.Header("X-Content-Type-Options", "nosniff")
	// The last flush, HTTP/1 chunk terminator or HTTP/2 END_STREAM must
	// precede the socket deadline. Expired deadlines cannot be extended.
	end, _ := ctx.Deadline()
	closeBy := end.Add(time.Second)
	write := func(frame []byte) error {
		if err := c.Request.Context().Err(); err != nil {
			return err
		}
		deadline := time.Now().Add(options.WriteTimeout)
		if closeBy.Before(deadline) {
			deadline = closeBy
		}
		if err := controller.SetWriteDeadline(deadline); err != nil {
			return err
		}
		n, err := c.Writer.Write(frame)
		if err != nil {
			return err
		}
		if n != len(frame) {
			return io.ErrShortWrite
		}
		if err := controller.Flush(); err != nil {
			return err
		}
		// HTTP/2 write deadlines actively reset an idle stream. After a
		// successful flush retain the bounded stream deadline, not the short
		// per-write deadline; the next write installs its own short timeout.
		return controller.SetWriteDeadline(closeBy)
	}
	if write([]byte(": connected\n\n")) != nil {
		return
	}
	heartbeat := time.NewTicker(options.HeartbeatInterval)
	defer heartbeat.Stop()
	poll := time.NewTicker(interval)
	defer poll.Stop()
stream:
	for ctx.Err() == nil {
		for _, event := range page.Events {
			if ctx.Err() != nil {
				break stream
			}
			frame, err := agentEventFrame(event)
			if err != nil || write(frame) != nil {
				return
			}
			after = event.Seq
		}
		// A status event carries no price. End once after delivering it so
		// older clients refresh the snapshot. An idle reconnect stays open.
		refreshQuote := page.ImageConfirmationPending && len(page.Events) > 0 && !page.HasMore
		if (model.AgentRunTerminal(page.Status) || refreshQuote) && after == page.LastEventID {
			return
		}
		if !page.HasMore {
		waiting:
			for {
				select {
				case <-ctx.Done():
					break stream
				case <-heartbeat.C:
					if write([]byte(": heartbeat\n\n")) != nil {
						return
					}
				case _, ok := <-changed:
					if !ok {
						// Losing the optional signal source must not cause a hot loop.
						changed = nil
						poll.Reset(options.PollInterval)
						continue
					}
					break waiting
				case <-poll.C:
					break waiting
				}
			}
		}
		page, err = read()
		// An unavailable database or disconnected stream is not a failed Run.
		// The client obtains another snapshot before resuming its subscription.
		if ctx.Err() != nil {
			break
		}
		if err != nil || !agentEventPageValid(page, after) {
			return
		}
	}
	// A comment does not consume a durable event sequence. Clients that
	// understand it resume quietly from the last event they actually applied.
	if ctx.Err() == context.DeadlineExceeded && c.Request.Context().Err() == nil {
		if err := write([]byte(": rotate\n\n")); err != nil {
			return
		}
	}
}

func exactAgentQueryAuthPath(path string) bool {
	for _, shape := range [][2]string{{"/agent/runs/", ""}, {"/agent/runs/", "/events"}, {"/agent/conversations/", ""}} {
		prefix := miniprogramAPIPrefix + shape[0]
		segment := pathSingleSegmentBetween(path, prefix, shape[1])
		if segment != "" && path == prefix+segment+shape[1] && !strings.ContainsAny(segment, "/\\") {
			return true
		}
	}
	return false
}
