package route

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

// 500 fixed references, including maximum-length IDs, fit below 128 KiB.
// Keep strict JSON parsing while leaving unrelated mutations at their limits.
func projectCollectionBind(c *gin.Context, input *tracking.ProjectCollectionDraft) bool {
	return trackingBindLimit(c, input, 128<<10)
}

func projectCollectionResponse(c *gin.Context, value any, err error) {
	var unavailable *tracking.ProjectCollectionSourcesError
	if errors.As(err, &unavailable) {
		c.AbortWithStatusJSON(404, gin.H{
			"code": 404,
			"msg":  unavailable.Error(),
			"data": gin.H{
				"reason":            "project_collection_sources_unavailable",
				"unavailable_items": unavailable.UnavailableItems,
			},
		})
		return
	}
	trackingResponse(c, value, err)
}

func registerProjectCollectionHandlers(group *gin.RouterGroup, svc *tracking.Service, profiles projectNoteProfileResolver) {
	collections := group.Group("/project-collections", func(c *gin.Context) {
		if !workbenchEnabled() {
			trackingResponse(c, nil, &tracking.Error{Status: 403, Message: "手机内容制作暂未开通"})
			return
		}
		c.Next()
	})
	scope := func(c *gin.Context) tracking.Scope {
		return c.MustGet("workbench.scope").(tracking.Scope)
	}

	collections.GET("/candidates", func(c *gin.Context) {
		limit, _ := strconv.Atoi(c.Query("limit"))
		currentScope, err := workbenchQueryOwner(scope(c), c.Query("owner"))
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		out, err := svc.ProjectCollectionCandidates(c.Request.Context(), currentScope, c.Query("cursor"), limit, c.Query("q"))
		trackingResponse(c, out, err)
	})
	collections.GET("/discover", newProjectCollectionDiscoveryHandler(svc, profiles))
	collections.GET("/discover/members", newProjectCollectionDiscoveryMembersHandler(svc))
	collections.POST("/:id/versions/:version/copy", func(c *gin.Context) {
		var input tracking.ProjectCollectionCopyInput
		if !trackingBindLimit(c, &input, 8<<10) {
			return
		}
		version, _ := strconv.Atoi(c.Param("version"))
		out, err := svc.CopyPublishedProjectCollection(c.Request.Context(), scope(c), c.Param("id"), version, input)
		trackingResponse(c, out, err)
	})
	collections.GET("", func(c *gin.Context) {
		limit, _ := strconv.Atoi(c.Query("limit"))
		out, err := svc.ProjectCollections(c.Request.Context(), scope(c), c.Query("cursor"), limit)
		trackingResponse(c, out, err)
	})
	collections.POST("/organize", func(c *gin.Context) {
		var input tracking.ProjectCollectionOrganizeRequest
		if !trackingBindLimit(c, &input, 128<<10) {
			return
		}
		out, err := svc.OrganizeProjectCollections(c.Request.Context(), scope(c), input)
		projectCollectionResponse(c, out, err)
	})
	collections.POST("", func(c *gin.Context) {
		var input tracking.ProjectCollectionDraft
		if !projectCollectionBind(c, &input) {
			return
		}
		out, err := svc.SaveProjectCollection(c.Request.Context(), scope(c), "", input)
		projectCollectionResponse(c, out, err)
	})
	collections.GET("/:id", func(c *gin.Context) {
		out, err := svc.ProjectCollection(c.Request.Context(), scope(c), c.Param("id"))
		trackingResponse(c, out, err)
	})
	collections.PATCH("/:id", func(c *gin.Context) {
		var input tracking.ProjectCollectionDraft
		if !projectCollectionBind(c, &input) {
			return
		}
		out, err := svc.SaveProjectCollection(c.Request.Context(), scope(c), c.Param("id"), input)
		projectCollectionResponse(c, out, err)
	})
	collections.DELETE("/:id", func(c *gin.Context) {
		var input struct {
			Revision int `json:"expected_revision"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.DeleteProjectCollectionDraft(c.Request.Context(), scope(c), c.Param("id"), input.Revision)
		trackingResponse(c, out, err)
	})
	collections.POST("/:id/delete", func(c *gin.Context) {
		var input struct {
			Revision int `json:"expected_revision"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.DeleteProjectCollection(c.Request.Context(), scope(c), c.Param("id"), input.Revision)
		trackingResponse(c, out, err)
	})
	collections.POST("/:id/dissolve", func(c *gin.Context) {
		var input struct {
			Revision int `json:"expected_revision"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.DissolveProjectCollection(c.Request.Context(), scope(c), c.Param("id"), input.Revision)
		trackingResponse(c, out, err)
	})
	collections.POST("/:id/reorder", func(c *gin.Context) {
		var input tracking.ProjectCollectionReorder
		if !trackingBind(c, &input) {
			return
		}
		input.CollectionID = c.Param("id")
		out, err := svc.ReorderProjectCollection(c.Request.Context(), scope(c), input)
		trackingResponse(c, out, err)
	})
	collections.POST("/:id/preview", func(c *gin.Context) {
		var input struct {
			Revision int `json:"expected_revision"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.PreviewProjectCollection(c.Request.Context(), scope(c), c.Param("id"), input.Revision)
		projectCollectionResponse(c, out, err)
	})
	collections.POST("/:id/publish", func(c *gin.Context) {
		var input struct {
			Revision     int    `json:"expected_revision"`
			PreviewToken string `json:"preview_token"`
			Key          string `json:"idempotency_key"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.PublishProjectCollection(c.Request.Context(), scope(c), c.Param("id"), input.Revision, input.PreviewToken, input.Key)
		projectCollectionResponse(c, out, err)
	})
	collections.POST("/:id/chapters/preview", func(c *gin.Context) {
		var input struct {
			Revision int      `json:"expected_revision"`
			Chapters []string `json:"chapter_ids"`
		}
		if !trackingBindLimit(c, &input, 128<<10) {
			return
		}
		out, err := svc.PreviewProjectCollectionChapters(c.Request.Context(), scope(c), c.Param("id"), input.Revision, input.Chapters)
		projectCollectionResponse(c, out, err)
	})
	collections.POST("/:id/chapters/publish", func(c *gin.Context) {
		var input struct {
			Revision     int    `json:"expected_revision"`
			PreviewToken string `json:"preview_token"`
			Key          string `json:"idempotency_key"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.PublishProjectCollectionChapters(c.Request.Context(), scope(c), c.Param("id"), input.Revision, input.PreviewToken, input.Key)
		projectCollectionResponse(c, out, err)
	})
	collections.POST("/:id/revoke", func(c *gin.Context) {
		var input struct {
			Revision int    `json:"expected_revision"`
			Reason   string `json:"reason"`
			Key      string `json:"idempotency_key"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.RevokeProjectCollection(c.Request.Context(), scope(c), c.Param("id"), input.Revision, input.Reason, input.Key)
		trackingResponse(c, out, err)
	})
	collections.POST("/:id/restore", func(c *gin.Context) {
		var input struct {
			Revision int    `json:"expected_revision"`
			Key      string `json:"idempotency_key"`
		}
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.RestoreProjectCollection(c.Request.Context(), scope(c), c.Param("id"), input.Revision, input.Key)
		trackingResponse(c, out, err)
	})
	collections.POST("/:id/move-item", func(c *gin.Context) {
		var input tracking.ProjectCollectionMoveItemInput
		if !trackingBind(c, &input) {
			return
		}
		out, err := svc.MoveProjectCollectionItem(c.Request.Context(), scope(c), c.Param("id"), input)
		projectCollectionResponse(c, out, err)
	})
	// 团队共享是工作台身份下的增量读取入口；路径挂在同一已签名分组，
	// 不新增客户端可伪造的 actor/owner 参数。
	registerProjectCollectionTeamHandlers(collections, svc, profiles)
}

// Published collection directories expose only card/navigation metadata.
// Identity is checked when a caller reads one item's body or original media;
// cover thumbnails remain available for cards.
func registerPublicProjectCollectionHandlers(group *gin.RouterGroup, svc *tracking.Service, profiles projectNoteProfileResolver, access ...publicContentIdentityPolicy) {
	collections := group.Group("/project-collections", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	collections.GET("/:id/versions/:version", func(c *gin.Context) {
		version, _ := strconv.Atoi(c.Param("version"))
		out, err := svc.ReadPublishedProjectCollection(c.Request.Context(), c.Param("id"), version)
		if errors.Is(err, tracking.ErrProjectCollectionWithdrawn) {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
				"code": http.StatusNotFound,
				"msg":  "合集已撤回",
				"data": gin.H{"reason": "project_collection_withdrawn"},
			})
			return
		}
		if err == nil && out.CuratorID > 0 {
			out.CuratorName = collectionCuratorNames(c.Request.Context(), []int64{out.CuratorID}, profiles)[out.CuratorID]
		}
		if err == nil && c.Query("view") == "reader-v1" {
			collectionReaderResponse(c, out)
			return
		}
		trackingResponse(c, out, err)
	})
	collections.GET("/:id/versions/:version/items/:position", func(c *gin.Context) {
		version, position, ok := projectCollectionPosition(c)
		if !ok {
			return
		}
		out, err := svc.OpenPublishedProjectCollectionItem(c.Request.Context(), c.Param("id"), version, position)
		if errors.Is(err, tracking.ErrProjectCollectionItemUnavailable) {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
				"code": http.StatusNotFound,
				"msg":  tracking.ErrProjectCollectionItemUnavailable.Error(),
				"data": gin.H{"reason": "project_collection_item_unavailable"},
			})
			return
		}
		trackingResponse(c, out, err)
	})
	collections.GET("/:id/versions/:version/items/:position/content", func(c *gin.Context) {
		version, position, ok := projectCollectionPosition(c)
		if !ok {
			return
		}
		out, err := svc.ReadPublishedProjectCollectionItemContent(c.Request.Context(), c.Param("id"), version, position)
		if err == nil && !requirePublicContentIdentity(c, out, access...) {
			return
		}
		if err == nil {
			out, err = presentContentAuthor(c.Request.Context(), out, profiles)
		}
		collectionContentResponse(c, svc, out, err)
	})
	collections.POST("/:id/versions/:version/items/:position/media/:media/playback", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		version, position, ok := projectCollectionPosition(c)
		if !ok {
			return
		}
		id := c.Param("id")
		content, err := svc.ReadPublishedProjectCollectionItemContent(c.Request.Context(), id, version, position)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		actor, allowed := checkPublicContentIdentity(c, content, access...)
		if !allowed {
			return
		}
		if actor <= 0 {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "合集视频需要账号验证"})
			return
		}
		entry := collectionPlaybackEntry{id: id, version: version, position: position, contentID: content.ID, contentVersion: content.Version}
		asset, err := svc.ReadBoundProjectCollectionItemMedia(c.Request.Context(), id, version, position, content.ID, content.Version, c.Param("media"))
		issueCollectionPlayback(c, svc, sharedVideoCollection, actor, entry, asset, err)
	})
	serveItemMedia := func(c *gin.Context) {
		version, position, ok := projectCollectionPosition(c)
		if !ok {
			return
		}
		content, err := svc.ReadPublishedProjectCollectionItemContent(c.Request.Context(), c.Param("id"), version, position)
		if err == nil && !requirePublicContentIdentity(c, content, access...) {
			return
		}
		var asset tracking.Asset
		if err == nil {
			asset, err = svc.ReadPublishedProjectCollectionItemMedia(c.Request.Context(), c.Param("id"), version, position, c.Param("media"))
		}
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if c.Query("variant") == "preview" {
			serveProjectNoteMedia(c, svc, asset)
			return
		}
		serveContentMediaBytes(c, svc, asset)
	}
	collections.GET("/:id/versions/:version/items/:position/media/:media", serveItemMedia)
	collections.HEAD("/:id/versions/:version/items/:position/media/:media", serveItemMedia)
	collections.GET("/:id/versions/:version/items/:position/media/:media/cover", func(c *gin.Context) {
		servePublishedProjectCollectionItemCover(c, svc)
	})
}

func projectCollectionPosition(c *gin.Context) (int, int, bool) {
	version, versionErr := strconv.Atoi(c.Param("version"))
	position, positionErr := strconv.Atoi(c.Param("position"))
	if versionErr != nil || positionErr != nil || version < 1 || position < 0 {
		trackingResponse(c, nil, &tracking.Error{Status: 404, Message: "合集作品不可访问"})
		return 0, 0, false
	}
	return version, position, true
}
