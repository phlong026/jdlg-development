package route

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"service/contentimport"
	"service/model"
	"service/tracking"
)

func workbenchEnabled() bool { return os.Getenv("CONTENT_WORKBENCH_ENABLED") == "true" }

// Readiness must not create a directory during a GET or publish its server path.
func workbenchMediaConfigured() bool {
	dir := os.Getenv("TRACKING_MEDIA_DIR")
	if !filepath.IsAbs(dir) {
		return false
	}
	info, err := os.Stat(dir)
	return err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0
}

// 选择器归属只能收窄服务端授权，不能由查询参数扩张可读范围。
func workbenchQueryOwner(scope tracking.Scope, owner string) (tracking.Scope, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return scope, nil
	}
	if !scope.Allows(owner) {
		return tracking.Scope{}, &tracking.Error{Status: http.StatusForbidden, Message: "内容归属未授权"}
	}
	scope.Owners = []string{owner}
	return scope, nil
}

func registerContentWorkbenchRoutes(v1 *gin.RouterGroup, svc *tracking.Service, users *model.UserModel, codes *model.CodeSessionRedisModel) {
	g := v1.Group("/miniprogram/workbench", func(c *gin.Context) {
		// Authentication reads the body for signature verification. Bound it first,
		// including multipart uploads, so an unauthenticated request cannot grow it.
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 51<<20)
		c.Next()
	}, TokenAuthRequired(codes), MiniprogramBannedBlock(users), func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		scope, err := loadMiniTrackingMaterialScope(c.Request.Context(), users.DB, svc.Config.Tenant, GetTokenUserID(c))
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		c.Set("workbench.scope", scope)
		c.Next()
	})
	registerContentWorkbenchHandlers(g, svc, makeProjectNoteProfileResolver(users.DB), func(userID int64) (int64, int64) {
		return generationQuotaSnapshot(context.Background(), users, userID)
	})
	registerWritingPromptsRoute(g, users.DB)
	registerGenerationImportRoute(g, svc, users)
	g.POST("/contents/from-template", newTemplateContentImportHandler(svc, model.NewTemplateModel(users.DB).GetByID,
		model.NewTemplateUnlockModel(users.DB).HasUnlocked, contentimport.NewHTTPFetcher().FetchMedia, func(c *gin.Context) tracking.Scope {
			return c.MustGet("workbench.scope").(tracking.Scope)
		}))
	registerSharePosterRoute(g, svc)
	registerPublishReminderRoutes(g, users.DB)
}

type workbenchOwnerChoice struct {
	OwnerID     string `json:"owner_id"`
	DisplayName string `json:"display_name"`
}

func workbenchOwnerChoices(ctx context.Context, scope tracking.Scope, resolve projectNoteProfileResolver) ([]workbenchOwnerChoice, error) {
	personalOwner := "designer-" + strconv.FormatInt(scope.Actor, 10)
	profile := model.UserProfilePresentation{}
	hasPersonalOwner := false
	for _, owner := range scope.Owners {
		if owner == personalOwner {
			hasPersonalOwner = true
			break
		}
	}
	if resolve != nil && scope.Actor > 0 && hasPersonalOwner {
		profiles, err := resolve(ctx, []int64{scope.Actor})
		if err != nil {
			return nil, err
		}
		profile = profiles[scope.Actor]
	}
	choices := make([]workbenchOwnerChoice, 0, len(scope.Owners))
	teamIndex := 0
	for _, owner := range scope.Owners {
		label := "个人创作空间"
		if owner == personalOwner {
			if nickname := strings.TrimSpace(profile.Nickname); nickname != "" {
				// B19 角色位（展示层）：自选身份做前缀，销售/设计师的产出可区分；
				// identity_type 是展示标签，绝不能当授权事实使用。
				if identity := strings.TrimSpace(profile.IdentityType); identity != "" && len([]rune(identity)) <= 12 {
					label = identity + "·" + nickname
				} else {
					label = nickname
				}
			}
		} else {
			teamIndex++
			label = "团队内容空间"
			if teamIndex > 1 {
				label += " " + strconv.Itoa(teamIndex)
			}
		}
		choices = append(choices, workbenchOwnerChoice{OwnerID: owner, DisplayName: label})
	}
	return choices, nil
}

func registerContentWorkbenchHandlers(g *gin.RouterGroup, svc *tracking.Service, profiles projectNoteProfileResolver, quota func(userID int64) (stones, monthGenerations int64)) {
	registerNativeReferenceHandlers(g, svc)
	registerProjectCollectionHandlers(g, svc, profiles)
	registerContentTagHandlers(g, svc)
	scope := func(c *gin.Context) tracking.Scope { return c.MustGet("workbench.scope").(tracking.Scope) }
	registerContentWordExportHandler(g, svc, scope)
	registerContentDocumentPreviewHandlers(g, svc, scope)
	g.GET("/contents/:id/preview-cover", func(c *gin.Context) { serveWorkbenchDraftCover(c, svc, scope(c)) })
	// The optional first window and the regular list share the scope, filters,
	// snapshot rules and card projection. No visitor grants are inferred here.
	listContents := func(c *gin.Context) (tracking.List, error) {
		filter, err := trackingFilter(c)
		if err != nil {
			return tracking.List{}, err
		}
		// 分类Tab/项目关联的服务端过滤（仿真稿⑦）：type 由前端映射（article/note/video/document）。
		filter.TypeFilter = c.Query("type")
		filter.WorkbenchCards = c.Query("cards") == "1"
		filter.WorkbenchPages, _ = strconv.Atoi(c.Query("window_pages"))
		filter.ProjectID = c.Query("project_id")
		filter.UnassignedOnly = c.Query("unassigned_only") == "true"
		filter.TagID = c.Query("tag_id")
		if (filter.Sort == "collection" || filter.UnassignedOnly || filter.TagID != "") && !workbenchEnabled() {
			return tracking.List{}, &tracking.Error{Status: 403, Message: "手机内容制作暂未开通"}
		}
		out, err := svc.WorkbenchContents(c.Request.Context(), scope(c), filter)
		if err == nil && filter.WorkbenchCards {
			out, err = workbenchListCards(out)
		} else if err == nil {
			out, err = presentContentList(c.Request.Context(), out, profiles)
		}
		return out, err
	}
	g.GET("/context", func(c *gin.Context) {
		media := contentMediaConfigured(svc)
		currentScope := scope(c)
		ownerChoices, err := workbenchOwnerChoices(c.Request.Context(), currentScope, profiles)
		if err != nil {
			log.Printf("[content-workbench] error operation=owner_profiles actor=%d error_type=%T", currentScope.Actor, err)
			ownerChoices, _ = workbenchOwnerChoices(c.Request.Context(), currentScope, nil)
		}
		// B1 配额条：失败返回 -1，前端隐藏而不是显示误导值。
		var stones, monthGenerations int64 = -1, -1
		if quota != nil {
			stones, monthGenerations = quota(GetTokenUserID(c))
		}
		metadata := gin.H{
			"presentation_formats": []string{"article", "gallery", "video"},
			"enabled":              workbenchEnabled(), "can_manage": true, "owners": currentScope.Owners, "owner_choices": ownerChoices,
			"publish_enabled":             svc.Config.ContentEnabled,
			"native_tracking_enabled":     svc.Config.Enabled,
			"media_upload_configured":     media,
			"image_heif_conversion":       media && workbenchHEIFEnabled(),
			"video_editor_fields":         true,
			"video_resumable_upload":      media && videoUploadConfigured(),
			"video_cover_frames":          workbenchEnabled() && currentScope.Manage && workbenchVideoFrameStore(svc) != nil,
			"video_upload_chunk_size":     videoUploadChunkSize,
			"url_link_configured":         media && trackingURLLinkEnabled() && miniprogramCredentials().AppID != "" && miniprogramCredentials().Secret != "",
			"official_account_configured": os.Getenv("OFFICIAL_ACCOUNT_APP_ID") != "" && os.Getenv("OFFICIAL_ACCOUNT_APP_SECRET") != "",
			"import_capabilities_path":    "/api/v1/miniprogram/workbench/imports/capabilities",
			"content_reuse_enabled":       workbenchEnabled(),
			"stones_balance":              stones,
			"month_generations":           monthGenerations,
		}
		// Editing and import callers need only context. A stale owner selection
		// must be cleared by the client before it asks for the renewed catalog.
		owner := c.Query("owner")
		if c.Query("cards") == "1" && c.Query("limit") == "20" && c.Query("cursor") == "" &&
			workbenchEnabled() && currentScope.Manage && (owner == "" || currentScope.Allows(owner)) {
			cards, err := listContents(c)
			if err == nil {
				metadata["first_cards"] = cards
			} else {
				// A valid context is still useful when only the list failed. Auth
				// failures must keep the normal fail-closed HTTP status instead.
				var detail *tracking.Error
				if !errors.As(err, &detail) {
					detail = &tracking.Error{Status: http.StatusServiceUnavailable, Message: "内容列表暂不可用"}
				}
				if detail.Status == http.StatusUnauthorized || detail.Status == http.StatusForbidden {
					trackingResponse(c, nil, err)
					return
				}
				metadata["first_cards_error"] = gin.H{"code": detail.Status, "msg": detail.Message}
			}
		}
		trackingResponse(c, metadata, nil)
	})
	// Keep draft listing separate from visit analytics: a content-management grant
	// never becomes permission to query all visitors belonging to the same owner.
	g.GET("/contents", func(c *gin.Context) {
		out, err := listContents(c)
		miniprogramArticleLayoutResponse(c, out, err)
	})
	g.GET("/contents/:id", func(c *gin.Context) {
		filter, err := trackingFilter(c)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		out, err := svc.Contents(c.Request.Context(), scope(c), filter, c.Param("id"))
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		out, err = presentContentList(c.Request.Context(), out, profiles)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		items := out.Items.([]tracking.Content)
		if len(items) == 0 {
			trackingResponse(c, nil, &tracking.Error{Status: 404, Message: "素材不可访问"})
			return
		}
		miniprogramArticleLayoutResponse(c, items[0], nil)
	})
	g.GET("/contents/:id/versions/:version", func(c *gin.Context) {
		version, err := strconv.Atoi(c.Param("version"))
		if err != nil || version < 1 {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "素材版本无效"})
			return
		}
		out, err := svc.ReadManagedContent(c.Request.Context(), scope(c), c.Param("id"), version)
		if err == nil {
			out, err = presentContentAuthor(c.Request.Context(), out, profiles)
		}
		miniprogramArticleLayoutResponse(c, out, err)
	})
	writes := g.Group("", func(c *gin.Context) {
		if !workbenchEnabled() {
			trackingResponse(c, nil, &tracking.Error{Status: 403, Message: "手机内容制作暂未开通"})
			return
		}
		c.Next()
	})
	registerContentReuseHandler(writes, svc, scope)
	save := func(c *gin.Context) {
		var in tracking.Draft
		// The existing 100k-character body can exceed the usual 64 KiB JSON limit.
		if !trackingBindLimit(c, &in, 1<<20) {
			return
		}
		id := c.Param("id")
		in.LegacyArticleLayout = id != "" && !supportsArticleBackgrounds(c)
		in.ContentOrigin = tracking.ContentOriginWorkbench
		currentScope := scope(c)
		out, err := svc.SaveContent(c.Request.Context(), currentScope, id, in)
		if err == nil {
			prewarmWorkbenchPreviewCover(svc, currentScope, out)
		}
		miniprogramArticleLayoutResponse(c, out, err)
	}
	writes.POST("/contents", save)
	writes.PATCH("/contents/:id", save)
	writes.DELETE("/contents/:id", func(c *gin.Context) {
		var in struct {
			Revision int `json:"expected_revision"`
		}
		if !trackingBind(c, &in) {
			return
		}
		out, err := svc.DeleteContentDraft(c.Request.Context(), scope(c), c.Param("id"), in.Revision)
		trackingResponse(c, out, err)
	})
	writes.POST("/contents/:id/delete", func(c *gin.Context) {
		var in struct {
			Revision int `json:"expected_revision"`
		}
		if !trackingBind(c, &in) {
			return
		}
		out, err := svc.DeleteCreatedContent(c.Request.Context(), scope(c), c.Param("id"), in.Revision)
		trackingResponse(c, out, err)
	})
	writes.POST("/contents/:id/preview", func(c *gin.Context) {
		var in struct {
			Revision int `json:"expected_revision"`
		}
		if !trackingBind(c, &in) {
			return
		}
		out, err := previewContentForPublish(c, svc, scope(c), c.Param("id"), in.Revision)
		miniprogramArticleLayoutResponse(c, out, err)
	})
	writes.POST("/contents/:id/publish", func(c *gin.Context) {
		var in struct {
			Revision int    `json:"expected_revision"`
			Preview  string `json:"preview_token"`
			Key      string `json:"idempotency_key"`
		}
		if !trackingBind(c, &in) {
			return
		}
		out, err := svc.Publish(c.Request.Context(), scope(c), c.Param("id"), in.Revision, in.Preview, in.Key)
		miniprogramArticleLayoutResponse(c, out, err)
		if err == nil {
			prewarmContentShareCovers(svc, out)
		}
	})
	writes.POST("/contents/:id/revoke", func(c *gin.Context) {
		var in struct {
			Revision int    `json:"expected_revision"`
			Reason   string `json:"reason"`
			Key      string `json:"idempotency_key"`
		}
		if !trackingBind(c, &in) {
			return
		}
		out, err := svc.Revoke(c.Request.Context(), scope(c), c.Param("id"), in.Revision, in.Reason, in.Key)
		miniprogramArticleLayoutResponse(c, out, err)
	})
	writes.POST("/share-entries", func(c *gin.Context) {
		var in struct {
			Token string `json:"share_token"`
		}
		if !trackingBind(c, &in) {
			return
		}
		out, err := shareEntryDestination(c.Request.Context(), svc, scope(c), in.Token)
		trackingResponse(c, out, err)
	})
	g.GET("/media", func(c *gin.Context) {
		limit, _ := strconv.Atoi(c.Query("limit"))
		var kinds []string
		if raw := strings.TrimSpace(c.Query("kind")); raw != "" {
			kinds = strings.Split(raw, ",")
		}
		currentScope, err := workbenchQueryOwner(scope(c), c.Query("owner"))
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		out, err := svc.ListMediaPage(c.Request.Context(), currentScope, c.Query("cursor"), limit, c.Query("q"), kinds)
		trackingResponse(c, out, err)
	})
	g.GET("/media/:id/cover", func(c *gin.Context) {
		current := scope(c)
		serveWorkbenchCover(c, svc, &current)
	})
	g.Match([]string{http.MethodGet, http.MethodHead}, "/media/:id", func(c *gin.Context) {
		current := scope(c)
		serveTrackingMedia(c, svc, &current)
	})
	writes.POST("/media/:id/playback", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		current := scope(c)
		id := c.Param("id")
		if !current.Manage || !validStoredMediaID(id) {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "视频不可访问"})
			return
		}
		asset, err := svc.Media(c.Request.Context(), &current, id)
		if err == nil {
			err = requireSharedVideo(asset)
		}
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		sharedVideoPlaybackResponse(c, sharedVideoPlaybackGrant{Kind: sharedVideoWorkbench, Actor: current.Actor, AssetID: id})
	})
	writes.POST("/media", func(c *gin.Context) {
		if !contentMediaConfigured(svc) {
			trackingResponse(c, nil, &tracking.Error{Status: 503, Message: "素材存储尚未配置，请联系管理员"})
			return
		}
		uploadTrackingMedia(c, svc, scope(c))
	})
	registerWorkbenchVideoCoverFrames(writes, svc, scope)
	registerVideoUploadHandlers(writes, svc, scope)
}
