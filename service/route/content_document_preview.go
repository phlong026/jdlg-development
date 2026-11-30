package route

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"service/documentpreview"
	"service/function"
	"service/tracking"
)

func registerContentDocumentPreviewHandlers(g *gin.RouterGroup, svc *tracking.Service, scope func(*gin.Context) tracking.Scope) {
	loadDocument := func(c *gin.Context) (tracking.Content, tracking.Asset, bool) {
		if !workbenchEnabled() {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "手机内容制作暂未开通"})
			return tracking.Content{}, tracking.Asset{}, false
		}
		currentScope := scope(c)
		// Content is pushed into the scoped catalog query, so a page request reads
		// one catalog identity instead of enumerating the owner's whole workbench.
		out, err := svc.WorkbenchContents(c.Request.Context(), currentScope, tracking.Filter{Content: c.Param("id")})
		if err != nil {
			trackingResponse(c, nil, err)
			return tracking.Content{}, tracking.Asset{}, false
		}
		items, ok := out.Items.([]tracking.Content)
		if !ok || len(items) != 1 {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "文档不可访问"})
			return tracking.Content{}, tracking.Asset{}, false
		}
		content := items[0]
		if content.Status == "deleted" {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "文档不可访问"})
			return tracking.Content{}, tracking.Asset{}, false
		}
		assetID := content.DocumentOriginalID()
		if assetID == "" {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "该内容不是可预览文档"})
			return tracking.Content{}, tracking.Asset{}, false
		}
		asset, err := svc.Media(c.Request.Context(), &currentScope, assetID)
		if err != nil || asset.ID != assetID || tracking.DocumentFileType(asset) == "" || asset.URL != "/api/v1/miniprogram/tracking/media/"+assetID {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "文档原文件不可访问"})
			return tracking.Content{}, tracking.Asset{}, false
		}
		if svc.DocumentPreview == nil {
			trackingResponse(c, nil, documentPreviewError(documentpreview.ErrUnavailable))
			return tracking.Content{}, tracking.Asset{}, false
		}
		return content, asset, true
	}
	reportError := func(c *gin.Context, asset tracking.Asset, page int, err error) {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, documentpreview.ErrPageOutOfRange) {
			log.Printf("[document-preview] error operation=load_page asset=%s page=%d error_type=%T", asset.ID, page, err)
		}
		trackingResponse(c, nil, documentPreviewError(err))
	}

	g.GET("/contents/:id/document-preview", func(c *gin.Context) {
		content, asset, ok := loadDocument(c)
		if !ok {
			return
		}
		pages, err := svc.DocumentPreview.Count(c.Request.Context(), asset)
		if err != nil {
			reportError(c, asset, 1, err)
			return
		}
		trackingResponse(c, gin.H{"title": content.Title, "total_pages": pages}, nil)
	})
	g.GET("/contents/:id/document-preview/pages/:page", func(c *gin.Context) {
		page, err := strconv.Atoi(c.Param("page"))
		if err != nil || page < 1 || page > documentpreview.MaxPages {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "文档预览页码无效"})
			return
		}
		_, asset, ok := loadDocument(c)
		if !ok {
			return
		}
		ctx := c.Request.Context()
		var image []byte
		if c.Query("variant") == "thumb" {
			key := "document-page-" + workbenchCoverCacheVersion + "\x00" + svc.Config.Tenant + "\x00" + asset.ID + "\x00" + strconv.Itoa(page)
			image, err = loadCachedContentCover(ctx, svc, key, func() ([]byte, error) {
				source, _, readErr := svc.DocumentPreview.Page(ctx, asset, page)
				if readErr != nil {
					return nil, readErr
				}
				return function.BuildWorkbenchCover(source)
			})
		} else {
			image, _, err = svc.DocumentPreview.Page(ctx, asset, page)
		}
		if err != nil {
			reportError(c, asset, page, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.Data(http.StatusOK, "image/jpeg", image)
	})
}

func documentPreviewError(err error) error {
	switch {
	case errors.Is(err, documentpreview.ErrPageOutOfRange):
		return &tracking.Error{Status: http.StatusBadRequest, Message: "文档预览页码无效"}
	case errors.Is(err, documentpreview.ErrRender):
		return &tracking.Error{Status: http.StatusUnprocessableEntity, Message: "文档暂时无法生成预览，请打开原文件"}
	default:
		return &tracking.Error{Status: http.StatusServiceUnavailable, Message: "文档预览服务暂不可用"}
	}
}
