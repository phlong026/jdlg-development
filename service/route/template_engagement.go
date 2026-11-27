package route

import (
	"context"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

type templateEngagementStore interface {
	SetTemplateExplicitLike(context.Context, int64, int64, bool) error
	TemplateEngagement(context.Context, int64, int64) (model.TemplateEngagement, error)
}

func fillTemplateEngagement(c *gin.Context, data gin.H, store templateEngagementStore, actor, template int64) {
	result, err := store.TemplateEngagement(c.Request.Context(), actor, template)
	if err != nil {
		log.Printf("[template] operation=read_engagement template_id=%d error_type=%T", template, err)
		return
	}
	data["explicit_like_count"] = result.Likes
	data["favorite_count"] = result.Favorites
	if actor > 0 {
		data["explicit_liked"] = result.Liked
	}
}

func newTemplateExplicitLikeHandler(store templateEngagementStore, lookup func(int64) (*model.Template, error), actorFor func(*gin.Context) int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor := actorFor(c)
		if actor <= 0 {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusUnauthorized, Message: "请先登录"})
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "模板编号无效"})
			return
		}
		var payload struct {
			Liked *bool `json:"liked"`
		}
		if !trackingBind(c, &payload) {
			return
		}
		if payload.Liked == nil {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "需要明确的点赞状态"})
			return
		}
		template, err := lookup(id)
		if err != nil || !isPublicSquareTemplate(template) {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "模板不存在"})
			return
		}
		err = store.SetTemplateExplicitLike(c.Request.Context(), actor, id, *payload.Liked)
		if err != nil {
			log.Printf("[template] operation=write_explicit_like template_id=%d error_type=%T", id, err)
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "点赞暂不可用，请稍后重试"})
			return
		}
		// The user intent is committed even when the follow-up count query fails.
		data := gin.H{"explicit_liked": *payload.Liked}
		fillTemplateEngagement(c, data, store, actor, id)
		trackingResponse(c, data, nil)
	}
}
