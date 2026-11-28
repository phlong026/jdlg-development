package route

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"service/model"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
)

const designerReviewPageSize = 20

type designerReviewPageLoader func(context.Context, int64, int) ([]gin.H, bool, error)

func readDesignerReviewOffset(c *gin.Context) (int, bool) {
	values, _ := c.GetQueryArray("review_offset")
	if len(values) == 1 {
		offset, err := strconv.Atoi(values[0])
		if err == nil && offset >= 0 {
			return offset, true
		}
	}
	c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的评价分页位置"})
	return 0, false
}

func designerHomepageVisibleForReviews(ctx context.Context, userID int64, users *model.UserModel, profiles *model.UserProfileModel, templates *model.TemplateModel) (bool, error) {
	if users == nil {
		return false, errors.New("user model unavailable")
	}
	user, err := model.GetUserByID(ctx, users.DB, userID)
	if err != nil {
		return false, err
	}
	var profile *model.UserProfile
	if profiles != nil {
		profile, err = model.GetUserProfileByUserID(ctx, profiles.DB, userID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("load designer profile for reviews: %w", err)
		}
	}
	if isDesignerPublicVisible(user, profile, 0) {
		return true, nil
	}
	if templates == nil {
		return false, nil
	}
	published, err := templates.CountPublishedByCreatorUserIDContext(ctx, userID, "")
	if err != nil {
		return false, fmt.Errorf("count designer works for reviews: %w", err)
	}
	return isDesignerPublicVisible(user, profile, published), nil
}

func servePublicDesignerReviewPage(c *gin.Context, visible func(context.Context, int64) (bool, error), load designerReviewPageLoader) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || userID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的设计师ID"})
		return
	}
	offset, valid := readDesignerReviewOffset(c)
	if !valid {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	public, err := visible(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !public) {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "该设计师主页暂未公开"})
		return
	}
	if err != nil {
		writeDesignerReviewPageError(c, userID, offset, "check_visibility", err)
		return
	}
	reviews, hasMore, err := load(ctx, userID, offset)
	if err != nil {
		writeDesignerReviewPageError(c, userID, offset, "list", err)
		return
	}
	writeDesignerReviewPage(c, publicDesignerReviews(reviews), hasMore)
}

func serveOwnDesignerReviewPage(c *gin.Context, requireOwner func(context.Context, int64) error, load designerReviewPageLoader) {
	session := GetTokenCodeSession(c)
	if session == nil || session.UserID <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
		return
	}
	offset, valid := readDesignerReviewOffset(c)
	if !valid {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	if err := requireOwner(ctx, session.UserID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "用户不存在或已失效，请重新登录"})
			return
		}
		writeDesignerReviewPageError(c, session.UserID, offset, "check_owner", err)
		return
	}
	reviews, hasMore, err := load(ctx, session.UserID, offset)
	if err != nil {
		writeDesignerReviewPageError(c, session.UserID, offset, "list", err)
		return
	}
	writeDesignerReviewPage(c, reviews, hasMore)
}

func writeDesignerReviewPageError(c *gin.Context, userID int64, offset int, operation string, err error) {
	log.Printf("[designer-reviews] error operation=%s designer_id=%d offset=%d err=%v", operation, userID, offset, err)
	c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "加载评价失败，请稍后重试"})
}

func writeDesignerReviewPage(c *gin.Context, reviews []gin.H, hasMore bool) {
	c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"reviews": reviews, "has_more": hasMore}})
}

func loadDesignerReviewPage(reviewModel *model.DesignerReviewModel, orderModel *model.UserOrderModel) designerReviewPageLoader {
	return func(ctx context.Context, userID int64, offset int) ([]gin.H, bool, error) {
		if reviewModel == nil {
			return nil, false, errors.New("designer review model unavailable")
		}
		list, total, err := reviewModel.ListByDesignerUserIDContext(ctx, userID, designerReviewPageSize, offset)
		if err != nil {
			return nil, false, fmt.Errorf("list designer reviews: %w", err)
		}
		var orders map[int64]*model.UserOrder
		if orderModel != nil && len(list) > 0 {
			orders, err = orderModel.GetDesignerReviewOrders(ctx, userID, list)
			if err != nil {
				return nil, false, fmt.Errorf("list associated designer review orders: %w", err)
			}
		}
		reviews := designerReviews(list, func(orderID int64) *model.UserOrder { return orders[orderID] })
		return reviews, len(list) > 0 && total-int64(offset) > int64(len(list)), nil
	}
}

func designerReviews(reviews []*model.DesignerReview, getOrder func(int64) *model.UserOrder) []gin.H {
	result := make([]gin.H, 0, len(reviews))
	for _, review := range reviews {
		if review == nil {
			continue
		}
		relatedLabel, relatedTitle, relatedTemplateID := buildDesignerReviewRelatedInfo(getOrder(review.OrderID))
		result = append(result, gin.H{
			"id":                  review.ID,
			"name":                review.ReviewerName,
			"avatar":              sanitizePublicImageURL(review.ReviewerAvatar),
			"score":               review.Rating,
			"content":             review.Content,
			"sentiment":           review.Sentiment,
			"created_at":          review.CreatedAt,
			"related_label":       relatedLabel,
			"related_title":       relatedTitle,
			"related_template_id": relatedTemplateID,
		})
	}
	return result
}

func publicDesignerReviews(reviews []gin.H) []gin.H {
	result := make([]gin.H, 0, len(reviews))
	for _, review := range reviews {
		result = append(result, gin.H{
			"id":         review["id"],
			"name":       "匿名用户",
			"avatar":     "",
			"score":      review["score"],
			"content":    review["content"],
			"sentiment":  review["sentiment"],
			"created_at": review["created_at"],
		})
	}
	return result
}
