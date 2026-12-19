package route

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
	"service/model"
)

type agentRunAPI interface {
	Create(context.Context, int64, agent.CreateRunInput) (agent.RunReceipt, error)
	ConfirmImages(context.Context, int64, string, model.AgentImageQuote) (agent.RunReceipt, error)
	Cancel(context.Context, int64, string) (agent.RunReceipt, error)
}

// WeChat sets the Referer itself. It is a compatibility hint only on a
// signed, authenticated create, never a substitute for auth or a quote.
// A project or signed query is not part of the 8.0.125 create protocol.
func agentDirectImageRelease(c *gin.Context, appID string, input agent.CreateRunInput) string {
	const release = model.AgentDirectImageRelease125
	const referer = "https://servicewechat.com/" + release + "/page-frame.html"
	r := c.Request
	if c.GetString("session_id") == "" || input.ProjectID != "" || input.HasSources() || r.URL.RawQuery != "" || r.URL.ForceQuery ||
		len(r.Header.Values("Referer")) != 1 || r.Referer() != referer ||
		len(r.Header.Values("User-Agent")) != 1 || !strings.Contains(r.UserAgent(), "MicroMessenger/") ||
		!strings.HasPrefix(release, appID+"/") {
		return ""
	}
	return release
}

func registerAgentRunRoutes(group *gin.RouterGroup, service agentRunAPI) {
	registerAgentRunRoutesForApp(group, service, miniprogramCredentials().AppID)
}

func registerAgentRunRoutesForApp(group *gin.RouterGroup, service agentRunAPI, appID string) {
	group.POST("/runs", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		var input agent.CreateRunInput
		if !workbenchBind(c, &input) {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		input.DirectImageRelease = agentDirectImageRelease(c, appID, input)
		result, err := service.Create(ctx, userID, input)
		// Legacy home treats HTTP 402 as an unknown submission and locks
		// the composer. The dedicated confirmation endpoint still uses 402.
		if errors.Is(err, model.ErrInsufficientStones) && agent.IsLegacyImageConfirmation(input.Prompt) {
			agentHTTPError(c, http.StatusConflict, "灵石余额不足，尚未开始绘图")
			return
		}
		if err != nil {
			agentRunFailure(c, err)
			return
		}
		agentHTTPOK(c, result)
	})
	group.POST("/runs/:task_no/confirm-images", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		var quote model.AgentImageQuote
		if !workbenchBind(c, &quote) {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		result, err := service.ConfirmImages(ctx, userID, c.Param("task_no"), quote)
		if err != nil {
			agentRunFailure(c, err)
			return
		}
		agentHTTPOK(c, result)
	})
	group.POST("/runs/:task_no/cancel", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		result, err := service.Cancel(ctx, userID, c.Param("task_no"))
		if err != nil {
			agentRunFailure(c, err)
			return
		}
		agentHTTPOK(c, result)
	})
}

func agentRunFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrAgentImageConfirmation):
		agentHTTPError(c, http.StatusConflict, "本次绘图已确认、已过期或内容发生变化，请刷新任务")
	case errors.Is(err, model.ErrInsufficientStones):
		agentHTTPError(c, http.StatusPaymentRequired, "灵石余额不足，尚未开始绘图")
	case errors.Is(err, model.ErrAgentRunNotFound), errors.Is(err, model.ErrAgentProjectContextNotFound), errors.Is(err, agent.ErrNotFound):
		agentHTTPError(c, http.StatusNotFound, "任务或相关资料不存在")
	case errors.Is(err, model.ErrAgentRunInvalid):
		agentHTTPError(c, http.StatusBadRequest, "请检查任务描述、模型和所选资料")
	case errors.Is(err, agent.ErrModelCapability):
		agentHTTPError(c, http.StatusBadRequest, "所选模型不支持当前资料，请更换模型")
	case errors.Is(err, model.ErrAgentRunConflict), errors.Is(err, agent.ErrConflict):
		agentHTTPError(c, http.StatusConflict, "当前会话已有任务执行中，或重复请求的内容已变化")
	case errors.Is(err, model.ErrAgentRunQuota):
		agentHTTPError(c, http.StatusTooManyRequests, "进行中的任务或今日任务数量已达到上限")
	default:
		agentHTTPError(c, http.StatusServiceUnavailable, "助手任务服务暂不可用，请稍后重试")
	}
}

func startAgentRunProcessor(parent context.Context, db *sql.DB, worker *agent.RunProcessor, cipher *agent.RunContextCipher) func() {
	if db == nil || worker == nil || !cipher.Ready() {
		log.Printf("[agent] worker=disabled reason=execution_context_not_configured")
		return func() {}
	}
	check, cancelCheck := context.WithTimeout(parent, 5*time.Second)
	defer cancelCheck()
	// Validate existing tables only. A manual migration remains mandatory.
	for _, table := range []string{"agent_runs", "agent_conversations", "agent_messages", "agent_run_steps", "agent_run_events", "agent_attachments", "agent_artifacts", "agent_model_catalog", "agent_model_usage"} {
		rows, err := db.QueryContext(check, "SELECT id FROM "+table+" LIMIT 0")
		if err != nil {
			log.Printf("[agent] worker=disabled reason=schema_not_ready")
			return func() {}
		}
		rows.Close()
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() { defer close(done); worker.Run(ctx) }()
	return func() { cancel(); <-done }
}
