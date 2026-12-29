package route

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"service/model"
)

// Only the default entrance opts in. A failed read keeps the tabs usable and
// tells the client to wait for a manual retry instead of issuing a second scan.
func attachFirstSquareCards(c *gin.Context, templates *model.TemplateModel, main string, data gin.H) {
	const size = 12
	if templates == nil {
		data["first_cards_error"] = http.StatusInternalServerError
		return
	}
	// A rank scan may be shared with the ordinary list handler. Use its
	// request cancellation policy so the first caller does not cut it short.
	result, err := templates.SquareCardPage(c.Request.Context(), model.SquareSelection{Main: main}, size, 0)
	if errors.Is(err, model.ErrSquareRankCapacity) {
		data["first_cards_error"] = http.StatusServiceUnavailable
		return
	}
	if err != nil {
		log.Printf("[template] operation=first_cards error_type=%T", err)
		data["first_cards_error"] = http.StatusInternalServerError
		return
	}
	data["first_cards"] = gin.H{
		"main_tab": main, "view": "cards", "page": 1, "page_size": size,
		"list": compactSquareCards(c, templates, result.Items), "total": result.Total,
		"snapshot_id": strconv.FormatInt(result.Snapshot, 10), "has_more": result.HasMore,
	}
}

func serveTemplateCards(c *gin.Context, templates *model.TemplateModel, keyword string, page, pageSize int) {
	main := strings.TrimSpace(c.Query("main_tab"))
	if main == "" || page-1 > int(^uint(0)>>1)/pageSize {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "请检查模板分类和页码"})
		return
	}
	items, total, err := templates.ListSquareCards(c.Request.Context(), main, strings.TrimSpace(c.Query("sub_tab")), strings.TrimSpace(c.Query("third_tab")), keyword, pageSize, (page-1)*pageSize)
	if err != nil {
		log.Printf("[templates] cards query failed error_type=%T", err)
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "获取模板列表失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{
		"list": compactSquareCards(c, templates, items), "total": total, "page": page, "page_size": pageSize, "view": "cards",
	}})
}

// Recheck the status in Go, just as squareCards does on case-insensitive schemas.
func compactSquareCards(c *gin.Context, templates *model.TemplateModel, items []*model.Template) []gin.H {
	ids := make([]int64, 0, len(items))
	visible := items[:0]
	for _, item := range items {
		if !isPublicSquareTemplate(item) {
			continue
		}
		visible = append(visible, item)
		if item.PublishScope == "square" {
			ids = append(ids, item.ID)
		}
	}
	budgets := templateBudgetReferences(c, templates, ids)
	cards := make([]gin.H, 0, len(visible))
	for _, item := range visible {
		thumb, preview := designerWorkImages(item)
		if thumb == "" {
			// Preserve a public, signed or external preview verbatim.
			thumb = preview
		}
		card := gin.H{
			"id": item.ID, "name": item.Name, "category": item.Category,
			"main_tab": item.MainTab, "sub_tab": item.SubTab, "third_tab": item.ThirdTab,
			"thumbnail": thumb, "image_width": item.ImageWidth, "image_height": item.ImageHeight,
		}
		if ref, ok := budgets[item.ID]; ok {
			card["budget_reference"] = ref
		}
		cards = append(cards, card)
	}
	return cards
}
