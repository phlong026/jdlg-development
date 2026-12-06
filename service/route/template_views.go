package route

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

const recentTemplateViewTTL = time.Minute

func registerTemplateRecentViewsRoute(r *gin.RouterGroup, model *model.TemplateModel, service *tracking.Service) {
	published := func(ctx context.Context, id int64) (bool, error) {
		var enabled bool
		err := model.DB.QueryRowContext(ctx,
			"SELECT EXISTS (SELECT 1 FROM templates WHERE id = ? AND BINARY status = 'published' AND BINARY TRIM(publish_scope) = 'square')",
			id).Scan(&enabled)
		return enabled, err
	}
	r.GET("/templates/:id/views", newTemplateRecentViewsHandler(published, service.RecentTemplateViews, time.Now))
}

func newTemplateRecentViewsHandler(published func(context.Context, int64) (bool, error), load func(context.Context, int64, time.Time) (int64, error), now func() time.Time) gin.HandlerFunc {
	type entry struct {
		count     int64
		expiresAt time.Time
	}
	const maxCacheEntries = 256
	cache := make(map[int64]entry)
	var mu sync.Mutex
	slots := make(chan struct{}, 2)
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "模板编号无效"})
			return
		}
		unavailable := &tracking.Error{Status: http.StatusServiceUnavailable, Message: "浏览统计暂不可用"}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			trackingResponse(c, nil, unavailable)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 600*time.Millisecond)
		defer cancel()
		hasTemplate, err := published(ctx, id)
		if err != nil {
			log.Printf("[template] operation=validate_recent_views template_id=%d error_type=%T", id, err)
			trackingResponse(c, nil, unavailable)
			return
		}
		if !hasTemplate {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "模板不存在"})
			return
		}
		at := now()
		mu.Lock()
		cached, exists := cache[id]
		if exists && !at.Before(cached.expiresAt) {
			delete(cache, id)
			exists = false
		}
		mu.Unlock()
		if exists {
			trackingResponse(c, gin.H{"view_count_30d": cached.count}, nil)
			return
		}
		count, err := load(ctx, id, at)
		if err != nil {
			log.Printf("[template] operation=count_recent_views template_id=%d error_type=%T", id, err)
			trackingResponse(c, nil, unavailable)
			return
		}
		mu.Lock()
		if len(cache) >= maxCacheEntries {
			for key, value := range cache {
				if !at.Before(value.expiresAt) {
					delete(cache, key)
				}
			}
		}
		if len(cache) < maxCacheEntries {
			cache[id] = entry{count, at.Add(recentTemplateViewTTL)}
		}
		mu.Unlock()
		trackingResponse(c, gin.H{"view_count_30d": count}, nil)
	}
}
