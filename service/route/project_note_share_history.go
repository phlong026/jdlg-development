package route

import (
	"github.com/gin-gonic/gin"
	"service/tracking"
)

func registerProjectNoteShareHistoryHandlers(manage *gin.RouterGroup, svc *tracking.Service) {
	manage.GET("/projects/:id/versions/:version/shares", func(c *gin.Context) {
		limit, ok := projectNoteHistoryLimit(c)
		if !ok {
			return
		}
		page, err := svc.ProjectNoteListVersionShares(c.Request.Context(), projectNoteScope(c), c.Param("id"), c.Param("version"), limit, c.Query("cursor"))
		trackingResponse(c, page, err)
	})
}
