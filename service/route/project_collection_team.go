package route

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

// 团队目录只向同事暴露阅读所需的最小结构：合集标题、可读笔记数和扁平目录。
// 归属、修订号和管理状态留在管理接口，避免团队阅读页拿到编辑入口。
type teamCollectionFolderResponse struct {
	CollectionID string                           `json:"collection_id"`
	ParentID     string                           `json:"parent_id"`
	Title        string                           `json:"title"`
	Items        []tracking.ProjectCollectionItem `json:"items"`
}

type teamCollectionTreeResponseData struct {
	CollectionID string                         `json:"collection_id"`
	Title        string                         `json:"title"`
	ItemCount    int                            `json:"item_count"`
	Folders      []teamCollectionFolderResponse `json:"folders"`
}

func newTeamCollectionTreeResponse(value tracking.ProjectCollection) teamCollectionTreeResponseData {
	folders := make([]teamCollectionFolderResponse, 0, len(value.Folders))
	for _, folder := range value.Folders {
		items := folder.Items
		if items == nil {
			items = []tracking.ProjectCollectionItem{}
		}
		folders = append(folders, teamCollectionFolderResponse{
			CollectionID: folder.ID,
			ParentID:     folder.ParentID,
			Title:        folder.Title,
			Items:        items,
		})
	}
	return teamCollectionTreeResponseData{
		CollectionID: value.ID,
		Title:        value.Title,
		ItemCount:    value.ItemCount,
		Folders:      folders,
	}
}

// 成员筛选与发现接口共用同一套严格解析：重复、零值或非数字都拒绝，
// 而不是静默回退到“全部成员”。
func projectCollectionTeamMemberID(c *gin.Context) (int64, bool) {
	values := c.QueryArray("member_id")
	if len(values) == 0 {
		return 0, true
	}
	id, err := strconv.ParseUint(values[0], 10, 63)
	if len(values) != 1 || err != nil || id == 0 {
		trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "成员标识无效"})
		return 0, false
	}
	return int64(id), true
}

// 版本 0 表示作者工作台里尚未发布的私有笔记。团队读取允许它，但负数与
// 非数字一律按不可访问处理，避免把解析失败当成版本 0 放行。
func projectCollectionTeamVersion(c *gin.Context) (int, bool) {
	version, err := strconv.Atoi(c.Param("version"))
	if err != nil || version < 0 {
		trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "团队笔记不可访问"})
		return 0, false
	}
	return version, true
}

func registerProjectCollectionTeamHandlers(collections *gin.RouterGroup, svc *tracking.Service, profiles projectNoteProfileResolver) {
	scope := func(c *gin.Context) tracking.Scope {
		return c.MustGet("workbench.scope").(tracking.Scope)
	}

	collections.GET("/team", func(c *gin.Context) {
		memberID, ok := projectCollectionTeamMemberID(c)
		if !ok {
			return
		}
		limit, _ := strconv.Atoi(c.Query("limit"))
		// 只有显式传 1 才合并历史固定版；缺省或任何其他值都保持 8.0.80
		// 的“仅实时团队目录”旧契约。
		var out tracking.ProjectCollectionDiscoveryPage
		var err error
		if c.Query("include_published") == "1" {
			out, err = svc.TeamProjectCollectionsIncludingPublished(c.Request.Context(), scope(c), c.Query("cursor"), limit, memberID)
		} else {
			out, err = svc.TeamProjectCollections(c.Request.Context(), scope(c), c.Query("cursor"), limit, memberID)
		}
		trackingResponse(c, out, err)
	})
	collections.POST("/:id/team-sharing", func(c *gin.Context) {
		var input struct {
			Revision int   `json:"expected_revision"`
			Enabled  *bool `json:"enabled"`
		}
		if !trackingBind(c, &input) {
			return
		}
		// 缺省 false 会把“字段遗漏”误当成关闭共享，因此必须显式传布尔值。
		if input.Enabled == nil {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "团队共享状态无效"})
			return
		}
		out, err := svc.SetProjectCollectionTeamSharing(c.Request.Context(), scope(c), c.Param("id"), input.Revision, *input.Enabled)
		trackingResponse(c, out, err)
	})
	collections.GET("/:id/team", func(c *gin.Context) {
		out, err := svc.TeamProjectCollection(c.Request.Context(), scope(c), c.Param("id"))
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		trackingResponse(c, newTeamCollectionTreeResponse(out), nil)
	})
	collections.GET("/:id/team/folders/:folder/items/:content/versions/:version/content", func(c *gin.Context) {
		version, ok := projectCollectionTeamVersion(c)
		if !ok {
			return
		}
		out, err := svc.TeamProjectCollectionItemContent(c.Request.Context(), scope(c), c.Param("id"), c.Param("folder"), c.Param("content"), version)
		if err == nil {
			out, err = presentContentAuthor(c.Request.Context(), out, profiles)
		}
		collectionContentResponse(c, svc, out, err)
	})
	collections.POST("/:id/team/folders/:folder/items/:content/versions/:version/media/:media/playback", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		version, ok := projectCollectionTeamVersion(c)
		if !ok {
			return
		}
		reader := scope(c)
		entry := collectionPlaybackEntry{id: c.Param("id"), folder: c.Param("folder"), contentID: c.Param("content"), contentVersion: version}
		asset, err := svc.TeamProjectCollectionItemMedia(c.Request.Context(), reader, entry.id, entry.folder, entry.contentID, version, c.Param("media"))
		issueCollectionPlayback(c, svc, sharedVideoTeamCollection, reader.Actor, entry, asset, err)
	})
	collections.GET("/:id/team/folders/:folder/items/:content/versions/:version/cover", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		version, ok := projectCollectionTeamVersion(c)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
		defer cancel()
		reader := scope(c)
		note, err := svc.TeamProjectCollectionItemCoverSource(ctx, reader, c.Param("id"), c.Param("folder"), c.Param("content"), version)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		data, err := loadWorkbenchContentPreviewCover(ctx, svc, note, workbenchPreviewCoverSeed(reader, note, version))
		if err != nil {
			serveWorkbenchPreviewCoverError(c, note.Revision, err)
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "image/jpeg", data)
	})
	serveTeamMedia := func(c *gin.Context) {
		version, ok := projectCollectionTeamVersion(c)
		if !ok {
			return
		}
		// 正文和媒体即使读取失败也不能被共享缓存；成功路径的
		// serveContentMediaBytes/serveProjectNoteMedia 会再次确认该头。
		c.Header("Cache-Control", "private, no-store")
		asset, err := svc.TeamProjectCollectionItemMedia(c.Request.Context(), scope(c), c.Param("id"), c.Param("folder"), c.Param("content"), version, c.Param("media"))
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if variant := c.Query("variant"); variant == "preview" || variant == "thumb" {
			serveProjectNoteMedia(c, svc, asset)
			return
		}
		serveContentMediaBytes(c, svc, asset)
	}
	collections.GET("/:id/team/folders/:folder/items/:content/versions/:version/media/:media", serveTeamMedia)
	collections.HEAD("/:id/team/folders/:folder/items/:content/versions/:version/media/:media", serveTeamMedia)
	registerTeamNoteInteractionHandlers(collections, svc, profiles, scope)
	collections.POST("/:id/team/copy", func(c *gin.Context) {
		var input tracking.ProjectCollectionCopyInput
		if !trackingBindLimit(c, &input, 8<<10) {
			return
		}
		out, err := svc.CopyTeamProjectCollection(c.Request.Context(), scope(c), c.Param("id"), input)
		projectCollectionResponse(c, out, err)
	})
}
