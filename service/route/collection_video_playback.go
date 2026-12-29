package route

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

// Only the opaque ticket leaves the server. Published items use a fixed position,
// team items use the original root and folder, including private version zero.
type collectionPlaybackEntry struct {
	id, folder, contentID             string
	version, position, contentVersion int
}

type collectionReaderContent struct {
	tracking.Content
	CollectionVideoPlayback bool `json:"collection_video_playback"`
}

// Negotiate capability on the existing content response. No probing a missing
// endpoint or falling back from a revoked playback ticket to a broader media URL.
func collectionContentResponse(c *gin.Context, svc *tracking.Service, content tracking.Content, err error) {
	if err == nil && content.RequiresLogin && svc.Config.VideoEnabled && svc.Config.ContentEnabled {
		for _, media := range content.Media {
			if media.Kind == "video" && media.MIME == "video/mp4" {
				miniprogramArticleLayoutResponse(c, collectionReaderContent{Content: content, CollectionVideoPlayback: true}, nil)
				return
			}
		}
	}
	miniprogramArticleLayoutResponse(c, content, err)
}

func issueCollectionPlayback(c *gin.Context, svc *tracking.Service, kind sharedVideoKind, actor int64, entry collectionPlaybackEntry, asset tracking.Asset, err error) {
	if err == nil {
		err = requireSharedVideo(asset)
	}
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	if actor <= 0 || !svc.Config.VideoEnabled || !svc.Config.ContentEnabled {
		trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "合集视频不可访问"})
		return
	}
	sharedVideoPlaybackResponseWithFastStart(c, svc, sharedVideoPlaybackGrant{Kind: kind, Actor: actor, AssetID: asset.ID, collection: entry})
}
