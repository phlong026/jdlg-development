package route

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
)

// Explicit public projection. Preserve the wire order of the original JSON
// object, without allocating and sorting a map per card.
type squareCard struct {
	Budget        *model.TemplateBudgetReference `json:"budget_reference,omitempty"`
	Category      string                         `json:"category"`
	CreatedAt     time.Time                      `json:"created_at"`
	Creator       string                         `json:"creator"`
	CreatorInfo   *pageCreator                   `json:"creator_info"`
	CreatorUserID int64                          `json:"creator_user_id"`
	Description   string                         `json:"description"`
	DownloadCount int64                          `json:"download_count"`
	ID            int64                          `json:"id"`
	ImageHeight   int                            `json:"image_height"`
	ImageWidth    int                            `json:"image_width"`
	Images        string                         `json:"images"`
	IsFree        bool                           `json:"is_free"`
	LikeCount     int64                          `json:"like_count"`
	MainTab       string                         `json:"main_tab"`
	Name          string                         `json:"name"`
	PreviewURL    string                         `json:"preview_url"`
	Price         int64                          `json:"price"`
	PublishScope  string                         `json:"publish_scope"`
	SourceType    string                         `json:"source_type"`
	Status        string                         `json:"status"`
	SubTab        string                         `json:"sub_tab"`
	ThirdTab      string                         `json:"third_tab"`
	Thumbnail     string                         `json:"thumbnail"`
	UpdatedAt     time.Time                      `json:"updated_at"`
}

func squareCards(c *gin.Context, m *model.TemplateModel, profiles *model.UserProfileModel, users *model.UserModel, items []*model.Template) ([]squareCard, error) {
	visible := items[:0]
	ids := make([]int64, 0, len(items))
	for _, t := range items {
		if isPublicSquareTemplate(t) {
			visible = append(visible, t)
			if t.PublishScope == "square" {
				ids = append(ids, t.ID)
			}
		}
	}
	creators, err := templatePageCreators(c.Request.Context(), visible, profiles, users)
	if err != nil && !model.IsLegacyCreatorSchema(err) {
		return nil, err
	}
	budgets := templateBudgetReferences(c, m, ids)
	cards := make([]squareCard, len(visible))
	var policy templatePreviewPolicy
	for i, t := range visible {
		thumb, preview, images := policy.fields(t, t.RequiresPaidGrant(0))
		cards[i] = squareCard{ID: t.ID, Name: t.Name, Description: t.Description, Thumbnail: thumb, PreviewURL: preview, Images: images,
			ImageWidth: t.ImageWidth, ImageHeight: t.ImageHeight, Category: t.Category, MainTab: t.MainTab, SubTab: t.SubTab, ThirdTab: t.ThirdTab,
			Price: t.Price, IsFree: t.IsFree, DownloadCount: t.DownloadCount, LikeCount: t.LikeCount, Status: t.Status, PublishScope: t.PublishScope,
			SourceType: t.SourceType, Creator: publicTemplateCreator(t.Creator), CreatorUserID: t.CreatorUserID,
			CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, CreatorInfo: creators[t.CreatorUserID]}
		if b, ok := budgets[t.ID]; ok {
			cards[i].Budget = &b
		}
	}
	return cards, nil
}

func templateSquareHandler(m *model.TemplateModel, profiles *model.UserProfileModel, users *model.UserModel, search bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		keyword := ""
		if search {
			keyword = strings.TrimSpace(c.Query("keyword"))
			if keyword == "" {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "搜索关键词不能为空"})
				return
			}
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		if page < 1 {
			page = 1
		}
		size, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
		if size < 1 || size > maxPublicTemplatePageSize {
			size = 20
		}
		if page-1 > int(^uint(0)>>1)/size {
			c.JSON(400, gin.H{"code": 400, "msg": "页码无效"})
			return
		}
		offset := (page - 1) * size
		main, sub, third := c.Query("main_tab"), c.Query("sub_tab"), c.Query("third_tab")
		data := gin.H{"page": page, "page_size": size}
		var items []*model.Template
		var total int64
		var err error
		switch {
		case search:
			items, total, err = m.SearchPublishedTemplatesContext(c.Request.Context(), keyword, size, offset)
		case main != "":
			items, total, err = m.PublishedTabPage(c.Request.Context(), main, sub, third, size, offset)
		default:
			items, total, err = m.PublishedCategoryPage(c.Request.Context(), c.Query("category"), size, offset)
		}
		if err == nil {
			data["list"], err = squareCards(c, m, profiles, users, items)
		}
		if err != nil {
			log.Printf("[template] operation=square_page error_type=%T", err)
			message := "获取模板列表失败"
			if search {
				message = "搜索模板失败"
			}
			c.JSON(500, gin.H{"code": 500, "msg": message})
			return
		}
		data["total"] = total
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": data})
	}
}

// An absent or unavailable optional quote must never replace the template’s own price.
func templateBudgetReferences(c *gin.Context, m *model.TemplateModel, ids []int64) map[int64]model.TemplateBudgetReference {
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), time.Second)
	defer cancel()
	budgets, err := m.PublishedTemplateBudgets(ctx, ids)
	if err != nil {
		log.Printf("[template] operation=published_budgets error_type=%T", err)
		return nil
	}
	return budgets
}
