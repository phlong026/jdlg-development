package route

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"service/model"

	"github.com/gin-gonic/gin"
)

// 继承模板管理组现有的登录、权限和操作审计中间件。
func registerTemplateBudgetRoutes(templates *gin.RouterGroup, m *model.TemplateModel) {
	templates.GET("/budget-config", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		state, err := m.GetTemplateBudget(ctx)
		respondTemplateBudget(c, state, err)
	})
	templates.PUT("/budget-config", func(c *gin.Context) {
		var change model.TemplateBudgetChange
		decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&change); err != nil || decoder.Decode(new(any)) != io.EOF {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "预算请求格式有误或超过 2 MB"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		state, err := m.UpdateTemplateBudget(ctx, GetUserID(c), change)
		respondTemplateBudget(c, state, err)
	})
}

func respondTemplateBudget(c *gin.Context, state *model.TemplateBudgetState, err error) {
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": state})
	case errors.Is(err, model.ErrInvalidTemplateBudget):
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": err.Error()})
	case errors.Is(err, model.ErrTemplateBudgetConflict):
		c.JSON(http.StatusConflict, gin.H{"code": 409, "msg": err.Error()})
	default:
		log.Printf("[template] operation=budget_config method=%s error_type=%T", c.Request.Method, err)
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "预算配置暂不可用，请刷新后重试"})
	}
}

type templateBudgetLookup interface {
	PublishedTemplateBudgets(context.Context, []int64) (map[int64]model.TemplateBudgetReference, error)
}

// 预算缺失、未发布或服务不可用时仍保留原有模板展示及灵石价格。
func appendTemplateBudgets(c *gin.Context, m templateBudgetLookup, items ...gin.H) {
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		if id, ok := item["id"].(int64); ok && item["status"] == "published" && item["publish_scope"] == "square" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), time.Second)
	defer cancel()
	budgets, err := m.PublishedTemplateBudgets(ctx, ids)
	if err != nil {
		log.Printf("[template] operation=published_budgets error_type=%T", err)
		return
	}
	for _, item := range items {
		id, _ := item["id"].(int64)
		if ref, ok := budgets[id]; ok {
			item["budget_reference"] = ref
		}
	}
}
