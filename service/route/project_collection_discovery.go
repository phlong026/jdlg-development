package route

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

func newProjectCollectionDiscoveryHandler(svc *tracking.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		scope := c.MustGet("workbench.scope").(tracking.Scope)
		limit, _ := strconv.Atoi(c.Query("limit"))
		out, err := svc.DiscoverProjectCollections(c.Request.Context(), scope, c.Query("cursor"), limit)
		trackingResponse(c, out, err)
	}
}
