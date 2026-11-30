package route

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/contentstorage"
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
	if asset.ID != mediaID || asset.Kind != "image" || !strings.HasPrefix(strings.ToLower(asset.MIME), "image/") {
		c.Status(http.StatusNotFound)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	data, err := loadWorkbenchCover(ctx, svc, asset)
	switch {
	case err == nil:
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "image/jpeg", data)
	case errors.Is(err, contentstorage.ErrNotFound):
		c.Status(http.StatusNotFound)
	default:
		log.Printf("[content-media] error operation=project_collection_cover collection=%s version=%d position=%d asset=%s error_type=%T", c.Param("id"), version, position, mediaID, err)
		c.Status(http.StatusServiceUnavailable)
	}
}
