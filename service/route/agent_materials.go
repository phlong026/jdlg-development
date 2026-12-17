package route

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
)

type agentMaterialAPI interface {
	Check(context.Context, int64, string, []byte) (agent.MaterialCheckResult, error)
}

func registerAgentMaterialRoute(group *gin.RouterGroup, service agentMaterialAPI, limit *agentStreamLimiter) {
	group.POST("/conversations/:conversation_id/check-materials", func(c *gin.Context) {
		owner := agentAuthenticatedUser(c)
		if owner == 0 {
			return
		}
		if c.ContentType() != "application/json" || c.Request.URL.RawQuery != "" {
			agentHTTPError(c, http.StatusBadRequest, "请检查所选资料")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
		if err != nil {
			agentHTTPError(c, http.StatusRequestEntityTooLarge, "清单过大，请分批核对")
			return
		}
		if !limit.acquire(owner) {
			agentHTTPError(c, http.StatusTooManyRequests, "正在核对资料，请稍后重试")
			return
		}
		defer limit.release(owner)
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		result, err := service.Check(ctx, owner, c.Param("conversation_id"), body)
		if err != nil {
			agentQueryFailure(c, err)
			return
		}
		agentHTTPOK(c, result)
	})
}
