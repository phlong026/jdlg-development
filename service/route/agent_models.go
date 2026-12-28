package route

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
)

type agentModelAPI interface {
	HomePolicy(context.Context) (agent.HomePolicyView, error)
	SetHomePolicy(context.Context, agent.HomePolicyInput) (agent.HomePolicyView, error)
	Models(context.Context) (agent.ModelList, error)
	Catalog(context.Context) ([]agent.ModelInput, error)
	SaveModel(context.Context, agent.ModelInput) (agent.ModelInput, error)
	Providers(context.Context) ([]agent.ProviderView, error)
	SaveProvider(context.Context, agent.ProviderInput) (agent.ProviderView, error)
}

func registerAgentModelRoutes(g *gin.RouterGroup, service agentModelAPI) {
	g.GET("/models", func(c *gin.Context) {
		if agentAuthenticatedUser(c) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		items, err := service.Models(ctx)
		if err != nil {
			agentModelFailure(c, err)
			return
		}
		agentHTTPOK(c, items)
	})
}

// The caller mounts this under managementAuth, including the existing session,
// management-access check and metadata-only write audit.
func registerAgentModelManagementRoutes(g *gin.RouterGroup, service agentModelAPI) {
	admin := g.Group("/ai/agent", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		// Require an explicit platform-admin grant for this new configuration API.
		value, ok := c.Get("management.access")
		access, valid := value.(managementAccess)
		if !ok || !valid || !access.Enabled || access.Scope != "platform_admin" {
			agentHTTPError(c, http.StatusForbidden, "需要平台管理员权限")
			return
		}
		c.Next()
	})
	admin.GET("/home-policy", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		view, err := service.HomePolicy(ctx)
		if err != nil {
			agentModelFailure(c, err)
			return
		}
		agentHTTPOK(c, view)
	})
	admin.PUT("/home-policy", func(c *gin.Context) {
		var in agent.HomePolicyInput
		if !workbenchBind(c, &in) {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		view, err := service.SetHomePolicy(ctx, in)
		if err != nil {
			agentModelFailure(c, err)
			return
		}
		c.Set("management.audit.target_type", "agent_home_policy")
		c.Set("management.audit.target_id", in.ModelCode)
		agentHTTPOK(c, view)
	})
	admin.GET("/models", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		items, err := service.Catalog(ctx)
		if err != nil {
			agentModelFailure(c, err)
			return
		}
		agentHTTPOK(c, items)
	})
	admin.POST("/models", func(c *gin.Context) {
		var input agent.ModelInput
		if !workbenchBind(c, &input) {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		item, err := service.SaveModel(ctx, input)
		if err != nil {
			agentModelFailure(c, err)
			return
		}
		c.Set("management.audit.target_type", "agent_model")
		c.Set("management.audit.target_id", strconv.FormatInt(item.ID, 10))
		agentHTTPOK(c, item)
	})
	admin.GET("/providers", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		items, err := service.Providers(ctx)
		if err != nil {
			agentModelFailure(c, err)
			return
		}
		agentHTTPOK(c, items)
	})
	admin.POST("/providers", func(c *gin.Context) {
		var input agent.ProviderInput
		if !workbenchBind(c, &input) {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		item, err := service.SaveProvider(ctx, input)
		if err != nil {
			agentModelFailure(c, err)
			return
		}
		c.Set("management.audit.target_type", "agent_provider")
		c.Set("management.audit.target_id", strconv.FormatInt(item.ID, 10))
		agentHTTPOK(c, item)
	})
}

func agentModelFailure(c *gin.Context, err error) {
	if errors.Is(err, agent.ErrModelInvalid) || errors.Is(err, agent.ErrModelCapability) {
		agentHTTPError(c, http.StatusBadRequest, "模型参数或能力配置无效")
		return
	}
	// Do not expose provider responses, database errors or credential references.
	// The admin can inspect the explicit non-secret configuration read endpoint.
	agentHTTPError(c, http.StatusServiceUnavailable, "模型暂不可用，请检查已启用的模型与服务配置")
}
