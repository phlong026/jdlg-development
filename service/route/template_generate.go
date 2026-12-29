package route

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"service/component"
	"service/function"
	"service/model"

	"github.com/gin-gonic/gin"
)

var errGeneratePayload = errors.New("template has no usable image or prompt")

type templateGeneration struct {
	model.TemplateDrawIntent
	userID int64
	taskNo string
}

func parseTemplateGeneration(c *gin.Context, userID, templateID int64) (templateGeneration, error) {
	raw, err := c.GetRawData()
	if err != nil {
		return templateGeneration{}, model.ErrAIDrawInvalid
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	return generationIntent(c, raw, userID, templateID, true)
}

// Use the authenticated body before enriching mutable tool and template
// defaults. Only replay_only is transport metadata, not a billable input.
func generationIntent(c *gin.Context, raw []byte, userID, templateID int64, dedicated bool) (templateGeneration, error) {
	req := templateGeneration{userID: userID, TemplateDrawIntent: model.TemplateDrawIntent{ID: templateID, Dedicated: dedicated}}
	if strings.Contains(strings.ToLower(c.GetHeader("Content-Type")), "multipart/form-data") {
		return req, model.ErrAIDrawInvalid
	}
	fields, err := model.DecodeIntentObject(raw)
	if err != nil {
		return req, model.ErrAIDrawInvalid
	}
	var key string
	for name, value := range fields {
		switch name {
		case "idempotency_key":
			key, _ = value.(string)
			if key == "" || strings.TrimSpace(key) != key || len(key) > 128 {
				return req, errors.New("invalid idempotency_key")
			}
			req.Keyed = true
		case "expected_price":
			n, ok := value.(json.Number)
			price, err := n.Int64()
			if !ok || err != nil || price < 0 {
				return req, errors.New("invalid expected_price")
			}
			req.ExpectedPrice = &price
		case "scene", "payload":
			if dedicated {
				return req, model.ErrAIDrawInvalid
			}
		case "replay_only":
			replay, ok := value.(bool)
			if dedicated || !ok {
				return req, model.ErrAIDrawInvalid
			}
			req.ReplayOnly = replay
		default:
			return req, model.ErrAIDrawInvalid
		}
	}
	if req.ReplayOnly && !req.Keyed {
		return req, model.ErrAIDrawInvalid
	}
	if !dedicated {
		payload, ok := fields["payload"].(map[string]any)
		if !ok {
			return req, model.ErrAIDrawInvalid
		}
		// Validate the ID before float64 rounding or truncation can select a
		// different template. Older callers may send a decimal string.
		switch v := payload["template_id"].(type) {
		case json.Number:
			n, err := v.Int64()
			if err != nil || n != templateID || n <= 0 {
				return req, model.ErrAIDrawInvalid
			}
		case string:
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil || n != templateID || n <= 0 {
				return req, model.ErrAIDrawInvalid
			}
		default:
			return req, model.ErrAIDrawInvalid
		}
	}
	delete(fields, "replay_only")
	canonical, err := json.Marshal(fields)
	if err != nil {
		return req, model.ErrAIDrawInvalid
	}
	req.Digest = fmt.Sprintf("%x", sha256.Sum256(canonical))
	if !req.Keyed {
		req.taskNo = function.GenerateTaskNo()
		return req, nil
	}
	// Scope by endpoint and user. Reusing a key with another template,
	// confirmed price or payload must conflict with the original receipt.
	sum := sha256.Sum256([]byte(fmt.Sprintf("template-generation:%t:%d:%s", dedicated, userID, key)))
	req.taskNo = fmt.Sprintf("%x", sum[:16])
	return req, nil
}

func templateDrawError(c *gin.Context, err error) bool {
	var reason string
	message := err.Error()
	switch err {
	case model.ErrTemplateDrawNotPublic:
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": err.Error()})
		return true
	case model.ErrTemplateDrawLocked, model.ErrTemplateWalletUnavailable:
		c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": err.Error()})
		return true
	case model.ErrTemplateDrawConfirmation:
		reason = "confirmation_required"
		message = "请升级小程序，刷新并重新确认出图总价"
	case model.ErrAIDrawConflict:
		reason = "request_conflict"
	case model.ErrAIDrawPriceChanged:
		reason = "price_changed"
		message = "价格已变更，请刷新并重新确认"
	case model.ErrTemplateDrawNoReceipt:
		reason = "receipt_not_found"
	default:
		return false
	}
	c.JSON(http.StatusConflict, gin.H{"code": 409, "msg": message, "data": gin.H{"reason": reason}})
	return true
}

func templateGenerateHandler(templates *model.TemplateModel) gin.HandlerFunc {
	return func(c *gin.Context) {
		session := GetTokenCodeSession(c)
		if session == nil || session.UserID <= 0 {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "token validation failed"})
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "invalid template id"})
			return
		}
		req, err := parseTemplateGeneration(c, session.UserID, id)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": err.Error()})
			return
		}
		if templates == nil || templates.DB == nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "template service unavailable"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		task, err := createTemplateGenerateTask(ctx, templates.DB, req)
		if err != nil && templateDrawError(c, err) {
			return
		}
		var balance *templateGenerateBalanceError
		switch {
		case err == nil:
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "task submitted", "data": gin.H{"task_id": task.ID, "task_no": task.TaskNo, "task_type": "ai_draw", "stones_used": task.StonesUsed}})
		case errors.As(err, &balance):
			c.JSON(http.StatusPaymentRequired, gin.H{"code": 402, "msg": "insufficient balance", "data": gin.H{"required": balance.Required, "current": balance.Current}})
		case errors.Is(err, errGeneratePayload):
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": errGeneratePayload.Error()})
		default:
			log.Printf("[template] operation=generate error_type=%T", err)
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "generation result unknown; check task history before submitting again"})
		}
	}
}

func originalGeneration(task *model.AIDrawTask, err error) (*model.AITask, error) {
	if err != nil {
		return nil, err
	}
	task.StonesUsed = task.ChargedStones
	return &task.AITask, nil
}

func createTemplateGenerateTask(ctx context.Context, db *sql.DB, req templateGeneration) (*model.AITask, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	template, balance, err := req.Lock(ctx, tx, req.userID)
	if err != nil {
		return nil, err
	}
	id := template.ID
	if task, err := req.Receipt(ctx, tx, req.userID, req.taskNo); !errors.Is(err, model.ErrAIDrawNotFound) {
		return originalGeneration(task, err)
	}
	task, title, err := req.prepare(ctx, tx, template)
	if err != nil {
		return nil, err
	}
	if balance < task.StonesUsed {
		return nil, &templateGenerateBalanceError{Required: task.StonesUsed, Current: balance}
	}

	if err := model.NewUserRedisModel(db, nil).DeductStonesWithTx(tx, req.userID, task.StonesUsed); err != nil {
		return nil, err
	}
	if err := model.NewStoneRecordModel(db).CreateWithTx(tx, req.userID, "consume", task.StonesUsed, title, task.TaskNo); err != nil {
		return nil, err
	}
	order := &model.UserOrder{
		UserID: req.userID, TemplateID: &id, OrderNo: req.OrderNo(req.taskNo),
		Type: "consume", OrderCategory: "consume", Amount: -task.StonesUsed,
		Status: "success", ReviewStatus: "not_applicable", Title: title, Description: task.TaskNo,
	}
	if err := model.NewUserOrderModel(db).CreateDetailedWithTx(tx, order); err != nil {
		return nil, err
	}
	if err := model.NewAITaskModel(db).CreateWithTx(tx, task); err != nil {
		return nil, err
	}
	if task.ToolID.Valid {
		if err := incrementGenerationCount(ctx, tx, "UPDATE ai_tools SET usage_count=usage_count+1 WHERE id=?", task.ToolID.Int64); err != nil {
			return nil, err
		}
	}
	if err := incrementGenerationCount(ctx, tx, "UPDATE templates SET download_count=download_count+1 WHERE id=?", id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return originalGeneration(req.Recover(ctx, db, req.userID, req.taskNo, err))
	}
	return task, nil
}

func incrementGenerationCount(ctx context.Context, tx *sql.Tx, statement string, id int64) error {
	r, err := tx.ExecContext(ctx, statement, id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("template generation counter unavailable")
	}
	return nil
}

// The source task is optional. A missing old task may use the template's own
// prompt. A failed database read may not silently change which prompt we use.
type generationSource struct{ task *model.AITask }

func (s generationSource) GetByID(id int64) (*model.AITask, error) {
	if s.task == nil || s.task.ID != id {
		return nil, sql.ErrNoRows
	}
	return s.task, nil
}

func (req templateGeneration) prepare(ctx context.Context, tx *sql.Tx, template *model.Template) (*model.AITask, string, error) {
	var source generationSource
	if template.OriginalTaskID > 0 {
		original := model.AITask{ID: template.OriginalTaskID}
		err := tx.QueryRowContext(ctx, "SELECT user_id,scene,request_payload FROM ai_tasks WHERE id=? FOR SHARE", template.OriginalTaskID).Scan(&original.UserID, &original.Scene, &original.RequestPayload)
		if err == nil {
			source.task = &original
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, "", err
		}
	}
	scene, payload, err := buildTemplateGeneratePayload(template, source)
	if errors.Is(err, model.ErrTemplateDrawNotPublic) {
		return nil, "", err
	}
	if err != nil {
		return nil, "", errGeneratePayload
	}
	var pricing model.AIPricing
	if err := tx.QueryRowContext(ctx, "SELECT stones,extra_config FROM ai_pricing WHERE scene=? FOR SHARE", scene).Scan(&pricing.Stones, &pricing.ExtraConfig); err != nil {
		return nil, "", err
	}
	count, charge, err := templateGenerationCharge(&pricing, payload)
	if err != nil {
		return nil, "", err
	}
	if err := req.Confirm(charge); err != nil {
		return nil, "", err
	}
	payload["template_request_digest"] = req.Digest
	payload["generate_count"] = count
	if strings.HasPrefix(scene, "ai_draw") {
		payload["prompt"] = component.BuildAIDrawPrompt(payload)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, "", err
	}
	task := &model.AITask{TaskNo: req.taskNo, UserID: req.userID, Scene: scene, RequestPayload: string(raw), Status: "pending", StonesUsed: charge}
	if toolID := getInt64FromPayload(payload, "tool_id"); toolID > 0 {
		task.ToolID = sql.NullInt64{Int64: toolID, Valid: true}
	}
	return task, fmt.Sprintf("template-generate-%s-%d", scene, count), nil
}

func templateGenerationCharge(pricing *model.AIPricing, payload map[string]any) (int64, int64, error) {
	count := int64(1)
	if cfg := parsePricingExtraConfig(pricing); cfg != nil {
		if n, ok := getPricingIntOption(cfg, "generate_count", "default_generate_count"); ok && n > 0 {
			count = n
		}
	}
	if n := getInt64FromPayload(payload, "generate_count"); n > 0 {
		count = n
	}
	count = min(count, 3)
	if pricing.Stones < 0 || pricing.Stones > math.MaxInt64/count {
		return 0, 0, errors.New("invalid generation charge")
	}
	return count, pricing.Stones * count, nil
}
