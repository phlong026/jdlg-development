package route

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
)

func registerAgentPersonalRoutes(group *gin.RouterGroup, service *agent.ProjectContextService) {
	if group == nil || service == nil {
		return
	}
	group.GET("/preferences", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		items, err := service.PersonalPreferences(ctx, userID)
		if err != nil {
			agentProjectFailure(c, err)
			return
		}
		agentHTTPOK(c, gin.H{"items": items})
	})
	group.PUT("/preferences", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		var input agent.ProjectPreferenceInput
		if !agentProjectBind(c, &input) {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		item, err := service.SavePersonalPreference(ctx, userID, input)
		if err != nil {
			agentProjectFailure(c, err)
			return
		}
		agentHTTPOK(c, item)
	})
	group.DELETE("/preferences/:key", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		if err := service.DeletePersonalPreference(ctx, userID, c.Param("key")); err != nil {
			agentProjectFailure(c, err)
			return
		}
		agentHTTPOK(c, gin.H{"deleted": true})
	})
}
