package route

import (
	"net/http"
	"service/model"
	"strconv"

	"github.com/gin-gonic/gin"
)

type templateCommentManagementStore interface {
	ListByTemplateID(int64, int, int) ([]*model.TemplateComment, error)
	CountByTemplateID(int64) (int64, error)
	DeleteByTemplateAndID(int64, int64) (bool, error)
}

const maxTemplateCommentManagementPage = 10000

func registerTemplateCommentManagementRoutes(templates *gin.RouterGroup, comments templateCommentManagementStore) {
	templates.GET("/:id/comments", func(c *gin.Context) {
		templateID, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || templateID <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
		if page < 1 {
			page = 1
		} else if page > maxTemplateCommentManagementPage {
			page = maxTemplateCommentManagementPage
		}
		pageSize = clampManagementPageSize(pageSize)
		list, err := comments.ListByTemplateID(templateID, pageSize, (page-1)*pageSize)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "读取评论失败"})
			return
		}
		total, err := comments.CountByTemplateID(templateID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "读取评论数失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"list": list, "total": total, "page": page, "page_size": pageSize}})
	})

	templates.DELETE("/:id/comments/:comment_id", func(c *gin.Context) {
		templateID, templateErr := strconv.ParseInt(c.Param("id"), 10, 64)
		commentID, commentErr := strconv.ParseInt(c.Param("comment_id"), 10, 64)
		if templateErr != nil || commentErr != nil || templateID <= 0 || commentID <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板或评论ID"})
			return
		}
		deleted, err := comments.DeleteByTemplateAndID(templateID, commentID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "删除评论失败"})
			return
		}
		if !deleted {
			c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "评论不存在或不属于该模板"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "删除成功"})
	})
}
