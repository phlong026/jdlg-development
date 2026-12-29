package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"service/documentpreview"
	"service/function"
	"service/tracking"
)

var (
	publicDocumentPreviewLimiter  = newTrackingPeerLimiter(20000, 240, time.Now)
	publicDocumentPreviewSlots    = make(chan struct{}, 16)
	publicDocumentPreviewTimeout  = 30 * time.Second
	documentPublishPreviewTimeout = 60 * time.Second
)

func previewContentForPublish(c *gin.Context, svc *tracking.Service, scope tracking.Scope, id string, revision int) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), documentPublishPreviewTimeout)
	defer cancel()
	return svc.Preview(ctx, scope, id, revision)
}

// Version and page count belong to the exact asset that was authorized and
// rendered. Public links never receive workbench ownership or draft fields.
func documentPageInfo(content tracking.Content, pages int, workbench bool) gin.H {
	info := gin.H{"content_id": content.ID, "title": content.Title, "total_pages": pages, "version": content.Version}
	if workbench {
		info["revision"] = content.Revision
		info["read_only"] = content.ReadOnly
		if !content.ReadOnly {
			info["owner_id"] = content.Owner
			info["status"] = content.Status
		}
	}
	return info
}

func describeFirstPage(c *gin.Context, content tracking.Content, data []byte, pages int, workbench bool) {
	info := documentPageInfo(content, pages, workbench)
	if size, err := jpeg.DecodeConfig(bytes.NewReader(data)); err == nil {
		info["width"], info["height"] = size.Width, size.Height
	}
	encoded, err := json.Marshal(info)
	if err == nil {
		// Large legacy titles must not overflow proxy header limits. Old clients
		// and clients behind a header-stripping proxy retain the metadata GET.
		if value := url.PathEscape(string(encoded)); len(value) <= 4000 {
			c.Header("X-Document-Preview", value)
		}
	}
}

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
		trackingResponse(c, documentPageInfo(content, pages, true), nil)
	})
	g.GET("/contents/:id/document-preview/pages/:page", func(c *gin.Context) {
		page, err := strconv.Atoi(c.Param("page"))
		if err != nil || page < 1 || page > documentpreview.MaxPages {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "文档预览页码无效"})
			return
		}
		content, asset, ok := loadDocument(c)
		if !ok {
			return
		}
		ctx := c.Request.Context()
		var image []byte
		var pages int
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
			image, pages, err = svc.DocumentPreview.Page(ctx, asset, page)
		}
		if err != nil {
			reportError(c, asset, page, err)
			return
		}
		if page == 1 && pages > 0 {
			describeFirstPage(c, content, image, pages, true)
		}
		c.Header("Cache-Control", "private, no-store")
		c.Data(http.StatusOK, "image/jpeg", image)
	})
}

func registerPublicDocumentPreviewHandlers(g *gin.RouterGroup, svc *tracking.Service, access ...publicContentIdentityPolicy) {
	loadDocument := func(ctx context.Context, c *gin.Context) (tracking.Content, tracking.Asset, bool) {
		version, err := strconv.Atoi(c.Param("version"))
		if err != nil || version < 1 {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "素材版本无效"})
			return tracking.Content{}, tracking.Asset{}, false
		}
		content, asset, err := svc.PublishedDocument(ctx, c.Param("id"), version)
		if err != nil {
			trackingResponse(c, nil, err)
			return tracking.Content{}, tracking.Asset{}, false
		}
		if svc.DocumentPreview == nil {
			trackingResponse(c, nil, documentPreviewError(documentpreview.ErrUnavailable))
			return tracking.Content{}, tracking.Asset{}, false
		}
		if !requirePublicContentIdentity(c, content, access...) {
			return tracking.Content{}, tracking.Asset{}, false
		}
		return content, asset, true
	}
	reportError := func(c *gin.Context, asset tracking.Asset, page int, err error) {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, documentpreview.ErrPageOutOfRange) {
			log.Printf("[public-document-preview] error operation=load_page asset=%s page=%d error_type=%T", asset.ID, page, err)
		}
		trackingResponse(c, nil, documentPreviewError(err))
	}
	base := "/contents/:id/versions/:version/document-preview"
	g.GET(base, func(c *gin.Context) {
		ctx, done, ok := beginPublicDocumentPreview(c)
		if !ok {
			return
		}
		defer done()
		content, asset, ok := loadDocument(ctx, c)
		if !ok {
			return
		}
		pages, err := svc.DocumentPreview.Count(ctx, asset)
		if err != nil {
			reportError(c, asset, 1, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		trackingResponse(c, gin.H{"title": content.Title, "total_pages": pages}, nil)
	})
	g.GET(base+"/pages/:page", func(c *gin.Context) {
		page, err := strconv.Atoi(c.Param("page"))
		if err != nil || page < 1 || page > documentpreview.MaxPages {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "文档预览页码无效"})
			return
		}
		ctx, done, ok := beginPublicDocumentPreview(c)
		if !ok {
			return
		}
		defer done()
		content, asset, ok := loadDocument(ctx, c)
		if !ok {
			return
		}
		image, pages, err := svc.DocumentPreview.Page(ctx, asset, page)
		if err != nil {
			reportError(c, asset, page, err)
			return
		}
		if page == 1 && pages > 0 {
			describeFirstPage(c, content, image, pages, false)
		}
		c.Header("Cache-Control", "no-store")
		c.Data(http.StatusOK, "image/jpeg", image)
	})
}

func beginPublicDocumentPreview(c *gin.Context) (context.Context, func(), bool) {
	trusted := trackingTrustedProxyPrefixes(os.Getenv("TRACKING_TRUSTED_PROXY_CIDRS"))
	peer := trackingRateKey(c.Request.RemoteAddr, c.GetHeader("X-Forwarded-For"), trusted)
	if !publicDocumentPreviewLimiter.allow(peer) {
		c.Header("Retry-After", "1")
		c.Status(http.StatusTooManyRequests)
		return nil, nil, false
	}
	select {
	case publicDocumentPreviewSlots <- struct{}{}:
	case <-c.Request.Context().Done():
		return nil, nil, false
	default:
		c.Header("Retry-After", "1")
		c.Status(http.StatusTooManyRequests)
		return nil, nil, false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), publicDocumentPreviewTimeout)
	return ctx, func() { cancel(); <-publicDocumentPreviewSlots }, true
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
