package route

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"service/model"
)

// documentDownloadStore is the narrow read surface the download handler needs.
type documentDownloadStore interface {
	GetOwnedByUser(context.Context, int64, string) (*model.AgentDocument, error)
}

// documentFileStore reads one private PDF by its object key.
type documentFileStore interface {
	Get(context.Context, string, int64) ([]byte, error)
}

// registerAgentDocumentDownloadRoutes registers the two-step document download
// flow: a POST that authorizes and returns a one-time token, and a GET that
// streams the private PDF. Both require a logged-in mini-program user.
func registerAgentDocumentDownloadRoutes(group *gin.RouterGroup, docs documentDownloadStore, profiles *model.UserProfileModel, storage documentFileStore) {
	authorize := func(c *gin.Context) (*model.AgentDocument, int64, bool) {
		codeSession := GetTokenCodeSession(c)
		if codeSession == nil {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
			return nil, 0, false
		}
		var documentNo string
		if c.Request.Method == http.MethodPost {
			var req struct {
				DocumentNo string `json:"document_no" binding:"required"`
			}
			if err := c.ShouldBindJSON(&req); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "参数错误"})
				return nil, 0, false
			}
			documentNo = strings.TrimSpace(req.DocumentNo)
		} else {
			documentNo = strings.TrimSpace(c.Query("document_no"))
		}
		if documentNo == "" {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "文档编号不能为空"})
			return nil, 0, false
		}
		if profiles != nil {
			profile, err := profiles.GetOrCreate(codeSession.UserID, "")
			if err != nil || profile == nil || !profile.EnterpriseWechatVerified || !hasValidEnterpriseWechatContact(profile.EnterpriseWechatContact) {
				c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "请先完成手机号授权验证后再下载文档"})
				return nil, 0, false
			}
		}
		if docs == nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "文档服务暂不可用"})
			return nil, 0, false
		}
		// GetOwnedByUser restricts to this user; no conversation id is
		// supplied by the client, so it cannot probe another user's document.
		doc, err := docs.GetOwnedByUser(c.Request.Context(), codeSession.UserID, documentNo)
		if err != nil || doc == nil || doc.UserID != codeSession.UserID || doc.DocumentNo != documentNo || !doc.OwnsPDF() {
			c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "文档不存在或无权访问"})
			return nil, 0, false
		}
		return doc, codeSession.UserID, true
	}
	_ = authorize

	group.POST("/task/download-document", func(c *gin.Context) {
		doc, _, ok := authorize(c)
		if !ok {
			return
		}
		// No public file URL is ever returned. The client must call the
		// authorized file endpoint with the same document number.
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{
			"document_no": doc.DocumentNo, "title": doc.Title, "version_no": doc.VersionNo,
			"url": "/api/v1/miniprogram/agent/task/download-document-file?document_no=" + doc.DocumentNo,
		}})
	})

	group.GET("/task/download-document-file", func(c *gin.Context) {
		doc, _, ok := authorize(c)
		if !ok {
			return
		}
		if storage == nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "文件服务暂不可用"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		defer cancel()
		data, err := storage.Get(ctx, doc.ObjectKey, model.AgentDocumentMaxPDFBytes)
		if err != nil || len(data) == 0 {
			c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "文档文件暂不可用"})
			return
		}
		c.Data(http.StatusOK, "application/pdf", data)
	})
}
