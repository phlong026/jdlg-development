package component

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"strings"
	"time"

	"service/model"
)

// Only a complete, explicit capacity rejection authorizes switching. Timeouts,
// refusals, transport failures and storage errors deliberately have no such type.
type imageCapacityError struct{ error }

func (e imageCapacityError) Unwrap() error { return e.error }

func imageProviderFailure(status int, body []byte, cause error) error {
	if status != http.StatusTooManyRequests && status != http.StatusServiceUnavailable {
		return cause
	}
	if len(body) > 64<<10 {
		return cause
	}
	text := strings.ToLower(string(body))
	for _, block := range []string{"insufficient", "quota", "balance", "billing", "credit", "moderation", "safety", "content_policy", "invalid", "unauthorized", "timeout", "timed out", "超时", "余额", "额度", "审核"} {
		if strings.Contains(text, block) {
			return cause
		}
	}
	var response struct {
		Error struct {
			Code string
			Type string
		}
	}
	if json.Unmarshal(body, &response) != nil {
		return cause
	}
	code := response.Error.Code
	if code == "" {
		code = response.Error.Type
	}
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "rate_limit_exceeded", "rate_limit_error", "rate_limit", "too_many_requests", "model_not_available", "no_available_channel", "model_overloaded", "capacity_exceeded":
		return imageCapacityError{cause}
	}
	return cause
}

// A receipt belongs to a single synchronous HTTP request and the subsequent save.
type imageReceiptKey struct{}
type imageReceipt struct {
	row    model.ImageAttempt
	store  *model.AITaskModel
	parent context.Context
	sent   bool
}

func currentImageReceipt(ctx context.Context) *imageReceipt {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(imageReceiptKey{}).(*imageReceipt)
	return r
}

func beginImageAttempt(task *AITaskContext, slot, attempt int) (context.Context, func(bool, error), error) {
	if task == nil || task.ctx == nil || !hasImageAttemptBudget(task.ctx) {
		return nil, nil, context.DeadlineExceeded
	}
	name := resolveConfiguredModel(task.APIConfig)
	quality := imageTaskQuality(task.Payload)
	row := model.ImageAttempt{TaskNo: task.TaskNo, Slot: slot, Attempt: attempt, Model: name, Quality: quality, Agent: task.agentTask != nil, EstimatedUSD: model.ImageEstimateUSD(name, quality, countReferenceImages(task))}
	r := &imageReceipt{row: row, store: task.imageStore, parent: task.ctx}
	return context.WithValue(task.ctx, imageReceiptKey{}, r), r.finish, nil
}

func recordImageSize(ctx context.Context, body any) {
	r := currentImageReceipt(ctx)
	if r == nil {
		return
	}
	size, _ := body.(string)
	if m, ok := body.(map[string]interface{}); ok {
		size, _ = m["size"].(string)
		if gen, ok := m["generationConfig"].(map[string]interface{}); ok {
			cfg, _ := gen["imageConfig"].(map[string]interface{})
			size, _ = cfg["imageSize"].(string)
			if aspect, _ := cfg["aspectRatio"].(string); aspect != "" {
				size += " " + aspect
			}
		}
	}
	if len(size) <= 32 && strings.Trim(size, "0123456789xX:Kk ") == "" {
		r.row.RequestedSize = size
	}
}

// Reserve as close to POST as possible. Preparation and downloading references
// do not create a billable attempt. Never let a failed reserve reach the network.
func markImageDispatched(ctx context.Context) error {
	r := currentImageReceipt(ctx)
	if r == nil {
		return nil
	}
	if r.sent {
		return model.ErrAIDrawDispatchAlreadyStarted
	}
	if !hasImageAttemptBudget(r.parent) {
		return context.DeadlineExceeded
	}
	if r.store != nil {
		dbctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := r.store.ReserveImageAttempt(dbctx, r.row); err != nil {
			log.Printf("[AI任务] 无法登记生图请求，已停止派发 task=%s slot=%d attempt=%d", r.row.TaskNo, r.row.Slot, r.row.Attempt)
			return model.ErrAIDrawUnavailable
		}
	}
	r.sent = true
	return nil
}

func recordImageResponse(ctx context.Context, resp *http.Response) {
	r := currentImageReceipt(ctx)
	if r == nil || resp == nil {
		return
	}
	r.row.HTTPStatus = resp.StatusCode
	for _, header := range []string{"X-Oneapi-Request-Id", "X-Request-Id", "X-Laozhang-Request-Id", "Request-Id"} {
		id := strings.TrimSpace(resp.Header.Get(header))
		if id != "" && len(id) <= 128 && strings.Trim(id, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-_.:") == "" {
			r.row.RequestID = id
			break
		}
	}
}

func (r *imageReceipt) finish(delivered bool, err error) {
	if !r.sent {
		return
	}
	a := &r.row
	a.Delivered = delivered
	a.State = "pending"
	switch {
	case delivered:
		a.State = "delivered"
	case a.HTTPStatus == 400 || a.HTTPStatus == 401 || a.HTTPStatus == 403 || a.HTTPStatus == 404 || a.HTTPStatus == 422 || a.HTTPStatus == 451 || canSwitchImageProvider(err) || (a.Agent && a.HTTPStatus == 429):
		a.State = "unbilled"
		a.EstimatedUSD = 0
	case a.HTTPStatus == 200 && err != nil:
		a.State = "undelivered"
	}
	if r.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := r.store.FinishImageAttempt(ctx, *a); e != nil {
			log.Printf("[AI任务] 生图回执写入失败，保留待核记录 task=%s slot=%d attempt=%d status=%d", a.TaskNo, a.Slot, a.Attempt, a.HTTPStatus)
		}
	}
}

func canSwitchImageProvider(err error) bool {
	var capacity imageCapacityError
	return errors.As(err, &capacity) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled)
}

func imageFailureMessage(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("生图等待超时，已停止自动补发，请稍后查看任务记录")
	}
	return fmt.Errorf("生图未交付，已停止自动补发，请查看任务记录")
}

// Preserve the dashboard's historical RMB estimate of 20 fen per $0.03.
// Charges in the provider ledger stay in USD and are never derived from this.
func imageTaskEstimateFen(result *AITaskResult, generated int64, quality string, refs int) int64 {
	if len(result.ImageModels) == 0 {
		if price := model.ImageEstimateUSD(result.UsedModel, quality, refs); price > 0 {
			return int64(math.Round(price * float64(generated) * 20 / .03))
		}
		return model.AIModelUnitCostFen(result.UsedModel, generated)
	}
	var usd float64
	for _, name := range result.ImageModels {
		usd += model.ImageEstimateUSD(name, quality, refs)
	}
	return int64(math.Round(usd * 20 / .03))
}

// Only the provider POST gets the shorter deadline. Saving uses the original task context.
func imageNetworkTimeout(ctx context.Context, requested time.Duration) time.Duration {
	if r := currentImageReceipt(ctx); r != nil {
		if deadline, ok := r.parent.Deadline(); ok {
			return min(requested, time.Until(deadline)-30*time.Second)
		}
	}
	return requested
}
