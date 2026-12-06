package route

import (
	"github.com/gin-gonic/gin"
	"service/tracking"
)

func registerContentTagHandlers(group *gin.RouterGroup, svc *tracking.Service) {
	tags := group.Group("/content-tags", func(c *gin.Context) {
		if !workbenchEnabled() {
			trackingResponse(c, nil, &tracking.Error{Status: 403, Message: "手机内容制作暂未开通"})
			return
		}
		c.Next()
	})
	scope := func(c *gin.Context) tracking.Scope {
		return c.MustGet("workbench.scope").(tracking.Scope)
	}

	tags.GET("", func(c *gin.Context) {
		out, err := svc.ContentTags(c.Request.Context(), scope(c))
		trackingResponse(c, out, err)
	})
	tags.POST("", func(c *gin.Context) {
		var input struct {
			Name           string `json:"name"`
			IdempotencyKey string `json:"idempotency_key"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.SaveContentTag(c.Request.Context(), scope(c), "", input.Name, input.IdempotencyKey, 0)
		trackingResponse(c, out, err)
	})
	tags.PATCH("/:id", func(c *gin.Context) {
		var input struct {
			Name             string `json:"name"`
			ExpectedRevision int    `json:"expected_revision"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.SaveContentTag(c.Request.Context(), scope(c), c.Param("id"), input.Name, "", input.ExpectedRevision)
		trackingResponse(c, out, err)
	})
	tags.DELETE("/:id", func(c *gin.Context) {
		var input struct {
			ExpectedRevision int `json:"expected_revision"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.DeleteContentTag(c.Request.Context(), scope(c), c.Param("id"), input.ExpectedRevision)
		trackingResponse(c, out, err)
	})
	tags.POST("/assignments", func(c *gin.Context) {
		var input struct {
			ContentIDs []string `json:"content_ids"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.ContentTagAssignments(c.Request.Context(), scope(c), input.ContentIDs)
		trackingResponse(c, out, err)
	})
	tags.POST("/batch", func(c *gin.Context) {
		var input struct {
			ContentIDs []string `json:"content_ids"`
			TagIDs     []string `json:"tag_ids"`
			Operation  string   `json:"operation"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.BatchContentTags(c.Request.Context(), scope(c), input.ContentIDs, input.TagIDs, input.Operation)
		trackingResponse(c, out, err)
	})
}
