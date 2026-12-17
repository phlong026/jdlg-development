package route

import (
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

type templateCommentWriter interface {
	Create(*model.TemplateComment) error
	CountByTemplateID(int64) (int64, error)
}

type templateCommentHandler struct {
	getTemplate func(int64) (*model.Template, error)
	comments    templateCommentWriter
	profiles    *model.UserProfileModel
	users       *model.UserModel
	moderate    wechatUGCModerator
}

func (h templateCommentHandler) add(c *gin.Context) {
	codeSession := GetTokenCodeSession(c)
	if codeSession == nil || codeSession.UserID <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
		return
	}
	if h.comments == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "评论功能未就绪"})
		return
	}
	var req struct {
		Content string `json:"content" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": FormatValidationError("参数错误: " + err.Error())})
		return
	}
	content := strings.TrimSpace(req.Content)
	if content == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "评论内容不能为空"})
		return
	}
	if len([]rune(content)) > 300 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "评论内容不能超过300字"})
		return
	}
	template, err := h.getTemplate(id)
	if err != nil || !isPublicSquareTemplate(template) {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
		return
	}
	if !checkWechatUGC(c, h.moderate, codeSession.UserID, tracking.WechatTextSceneComment, content) {
		return
	}
	authorName := "用户"
	authorAvatar := ""
	if h.profiles != nil {
		if profile, err := h.profiles.GetOrCreate(codeSession.UserID, ""); err == nil && profile != nil {
			if strings.TrimSpace(profile.Nickname) != "" {
				authorName = strings.TrimSpace(profile.Nickname)
			}
			authorAvatar = sanitizePublicImageURL(profile.Avatar)
		}
	}
	if authorName == "用户" && h.users != nil {
		if user, err := h.users.GetByID(codeSession.UserID); err == nil && user != nil && strings.TrimSpace(user.Username) != "" {
			authorName = strings.TrimSpace(user.Username)
		}
	}
	comment := &model.TemplateComment{
		TemplateID:   id,
		UserID:       codeSession.UserID,
		AuthorName:   authorName,
		AuthorAvatar: authorAvatar,
		Content:      content,
	}
	if err := h.comments.Create(comment); err != nil {
		log.Printf("[template-comments] error operation=create template_id=%d error_type=%T", id, err)
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "发布评论失败，请稍后重试"})
		return
	}
	total, _ := h.comments.CountByTemplateID(id)
	c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "评论成功", "data": gin.H{
		"id":            comment.ID,
		"template_id":   comment.TemplateID,
		"user_id":       comment.UserID,
		"author_name":   comment.AuthorName,
		"author_avatar": sanitizePublicImageURL(comment.AuthorAvatar),
		"content":       comment.Content,
		"created_at":    comment.CreatedAt,
		"comment_count": total,
	}})
}
