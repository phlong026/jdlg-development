package route

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"service/model"
)

// Legacy clients sign {} or an empty body. A supplied price must be one
// unambiguous non-negative integer covered by the normal request signature.
func templateUnlockPrice(req *http.Request) (*int64, bool) {
	// Multipart bodies are signed as {} by the shared middleware.
	if strings.Contains(strings.ToLower(req.Header.Get("Content-Type")), "multipart/form-data") {
		return nil, false
	}
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, false
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, true
	}
	if !json.Valid(raw) || raw[0] != '{' {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil, false
	}
	if !dec.More() {
		return nil, true
	}
	key, err := dec.Token()
	if err != nil || key != "expected_price" {
		return nil, false
	}
	var price *int64
	if err := dec.Decode(&price); err != nil || price == nil || *price < 0 || dec.More() {
		return nil, false
	}
	return price, true
}

func templateUnlockHandler(unlocks *model.TemplateUnlockModel) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID := GetTokenUserID(c)
		if userID <= 0 {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
			return
		}
		price, ok := templateUnlockPrice(c.Request)
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板解锁参数"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		result, err := unlocks.Purchase(ctx, userID, id, price)
		switch {
		case err == nil:
			msg := "解锁成功"
			if result.Free {
				msg = "无需付费解锁"
			} else if result.Replayed {
				msg = "已解锁"
			}
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": msg, "data": gin.H{"unlocked": true}})
		case errors.Is(err, model.ErrTemplateWalletUnavailable):
			c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": model.ErrTemplateWalletUnavailable.Error()})
		case errors.Is(err, model.ErrTemplateUnlockNotFound):
			c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
		case errors.Is(err, model.ErrTemplateUnlockConfirmation):
			c.JSON(http.StatusConflict, gin.H{"code": 409, "msg": model.ErrTemplateUnlockConfirmation.Error(), "data": gin.H{"reason": "confirmation_required"}})
		case errors.Is(err, model.ErrTemplateUnlockPriceChanged):
			c.JSON(http.StatusConflict, gin.H{"code": 409, "msg": model.ErrTemplateUnlockPriceChanged.Error(), "data": gin.H{"reason": "price_changed"}})
		case errors.Is(err, model.ErrTemplateUnlockOrderConflict):
			c.JSON(http.StatusConflict, gin.H{"code": 409, "msg": model.ErrTemplateUnlockOrderConflict.Error(), "data": gin.H{"reason": "order_conflict"}})
		case errors.Is(err, model.ErrInsufficientStones):
			c.JSON(http.StatusPaymentRequired, gin.H{"code": 402, "msg": "余额不足", "data": gin.H{"required": result.Price, "current": result.Balance}})
		default:
			log.Printf("[template] operation=unlock error_type=%T", err)
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "模板解锁暂时不可用，请稍后重试"})
		}
	}
}
