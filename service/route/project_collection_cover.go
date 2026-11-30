package route

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

// servePublishedProjectCollectionItemCover returns only the bounded list
// rendition after rechecking both the published collection and its fixed source.
// The sibling media endpoint remains the only path that serves original bytes.
func servePublishedProjectCollectionItemCover(c *gin.Context, svc *tracking.Service) {
	version, position, ok := projectCollectionPosition(c)
	if !ok {
		return
	}
	mediaID := c.Param("media")
	asset, err := svc.ReadPublishedProjectCollectionItemMedia(c.Request.Context(), c.Param("id"), version, position, mediaID)
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	if asset.ID != mediaID {
		c.Status(http.StatusNotFound)
		return
	}
	serveAuthorizedListCover(c, svc, asset)
}
