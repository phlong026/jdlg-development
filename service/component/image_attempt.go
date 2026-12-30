package component

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"strings"
	"time"

	"service/model"
)

// A receipt belongs to a single synchronous HTTP request and the subsequent save.
type imageReceiptKey struct{}
type imageReceipt struct {
	row                           model.ImageAttempt
	store                         *model.AITaskModel
	parent                        context.Context
	sent, nativeBatch             bool
	retryable, rejected           bool
	reserveUnknown, finishUnknown bool
	externalID                    string
	extraImages                   int // unquoted provider outputs on this POST, never delivered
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
	r := newImageReceipt(task, slot, attempt)
	return context.WithValue(task.ctx, imageReceiptKey{}, r), r.finish, nil
}

func newImageReceipt(task *AITaskContext, slot, attempt int) *imageReceipt {
	name := resolveConfiguredModel(task.APIConfig)
	quality := imageTaskQuality(task.Payload)
	refs := countReferenceImages(task)
	if task.agentTask != nil {
		refs = len(task.agentImages)
	}
	row := model.ImageAttempt{TaskNo: task.TaskNo, Slot: slot, Attempt: attempt, Model: name, Quality: quality, Agent: task.agentTask != nil, EstimatedUSD: model.ImageEstimateUSD(name, quality, refs)}
	return &imageReceipt{row: row, store: task.imageStore, parent: task.ctx}
}

func recordImageSize(ctx context.Context, body any) {
	r := currentImageReceipt(ctx)
	if r == nil {
		return
	}
	r.recordSize(body)
}

func (r *imageReceipt) recordSize(body any) {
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
	return r.reserve(ctx)
}

func (r *imageReceipt) reserve(ctx context.Context) error {
	if r.sent {
		return model.ErrAIDrawDispatchAlreadyStarted
	}
	if !hasImageAttemptBudget(r.parent) {
		return context.DeadlineExceeded
	}
	if r.store != nil {
		dbctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var err error
		if r.row.Attempt > 2 {
			err = r.store.ReserveLaterImageFallback(dbctx, r.row)
		} else {
			err = r.store.ReserveImageAttempt(dbctx, r.row)
		}
		if err != nil {
			r.reserveUnknown = true
			log.Printf("[AI任务] 无法登记生图请求，已停止派发 task=%s slot=%d attempt=%d", r.row.TaskNo, r.row.Slot, r.row.Attempt)
			return model.ErrAIDrawUnavailable
		}
	}
	r.sent = true
	return nil
}

func reserveImagePost(ctx context.Context, receipts []*imageReceipt, native bool) error {
	if !native {
		for _, r := range receipts {
			if err := r.reserve(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	store := receipts[0].store
	rows := make([]model.ImageAttempt, len(receipts))
	for i, r := range receipts {
		if r.sent || r.store != store {
			return model.ErrAIDrawInvalid
		}
		if !hasImageAttemptBudget(r.parent) {
			return context.DeadlineExceeded
		}
		rows[i] = r.row
	}
	if store != nil {
		dbctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := store.ReserveImageBatch(dbctx, rows); err != nil {
			for _, r := range receipts {
				r.reserveUnknown = true
			}
			log.Printf("[AI任务] 批量回执预留失败，停止派发 task=%s attempt=%d", rows[0].TaskNo, rows[0].Attempt)
			return model.ErrAIDrawUnavailable
		}
	}
	for _, r := range receipts {
		r.sent, r.nativeBatch = true, true
	}
	return nil
}

func recordImageResponse(ctx context.Context, resp *http.Response) {
	r := currentImageReceipt(ctx)
	if r == nil || resp == nil {
		return
	}
	r.recordResponse(resp)
}

func (r *imageReceipt) recordResponse(resp *http.Response) {
	r.row.HTTPStatus = resp.StatusCode
	for _, header := range []string{"X-Oneapi-Request-Id", "X-Request-Id", "X-Laozhang-Request-Id", "Request-Id"} {
		id := strings.TrimSpace(resp.Header.Get(header))
		if id != "" && len(id) <= 128 && strings.Trim(id, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-_.:") == "" {
			r.row.RequestID = id
			break
		}
	}
}

func (r *imageReceipt) setOutcome(delivered bool, err error) {
	a := &r.row
	a.Delivered = delivered
	a.State = "pending"
	if r.extraImages > 0 {
		// Keep the delivered bit for valid outputs, but do not resolve the
		// provider charge until the surplus has been investigated.
		return
	}
	switch {
	case delivered:
		a.State = "delivered"
	case r.rejected:
		a.State = "unbilled"
		a.EstimatedUSD = 0
	case a.HTTPStatus == 200 && err != nil:
		a.State = "undelivered"
	}
}

func (r *imageReceipt) finish(delivered bool, err error) {
	if !r.sent {
		return
	}
	r.setOutcome(delivered, err)
	a := &r.row
	if r.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := r.store.FinishImageAttempt(ctx, *a); e != nil {
			r.finishUnknown = true
			log.Printf("[AI任务] 生图回执写入失败，保留待核记录 task=%s slot=%d attempt=%d status=%d", a.TaskNo, a.Slot, a.Attempt, a.HTTPStatus)
		}
	}
}

// Failure of any member leaves the complete provider request pending.
// In particular, do not replay one slot using a partially saved rejection.
func finishImagePost(receipts []*imageReceipt, err error) {
	if len(receipts) == 0 || !receipts[0].nativeBatch {
		for _, r := range receipts {
			r.finish(r.row.Delivered, err)
		}
		return
	}
	rows := make([]model.ImageAttempt, len(receipts))
	for i, r := range receipts {
		r.setOutcome(r.row.Delivered, err)
		rows[i] = r.row
	}
	if store := receipts[0].store; store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := store.FinishImageBatch(ctx, rows); e != nil {
			for _, r := range receipts {
				r.finishUnknown = true
			}
			log.Printf("[AI任务] 批量生图回执写入失败，整批待核 task=%s attempt=%d", rows[0].TaskNo, rows[0].Attempt)
		}
	}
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

// Use the frozen assistant request, not a live configuration, for the
// dashboard estimate. User charges are governed by the accepted quote.
func drawSettlementCostFen(task *model.AIDrawTask, name string, generated int64) int64 {
	if task.AgentRunID != nil && (name == agentWebImageModel || name == nanoBanana3) {
		var payload map[string]interface{}
		if json.Unmarshal([]byte(task.RequestPayload), &payload) == nil {
			unit := model.ImageEstimateUSD(name, imageTaskQuality(payload), agentReferenceCount(payload))
			// Same conversion as the existing 20-fen estimate per USD 0.03.
			return int64(math.Round(unit * float64(generated) * 20 / .03))
		}
	}
	return model.AIModelUnitCostFen(name, generated)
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
	var fen int64
	for _, name := range result.ImageModels {
		if price := model.ImageEstimateUSD(name, quality, refs); price > 0 {
			usd += price
		} else {
			fen += model.AIModelUnitCostFen(name, 1)
		}
	}
	return fen + int64(math.Round(usd*20/.03))
}

type imageCapacityError struct{ error }

func (e imageCapacityError) Unwrap() error { return e.error }

func imageProviderFailure(status int, body []byte, cause error) error {
	if _, retryable := classifyImageRejection(status, body); retryable {
		return imageCapacityError{cause}
	}
	return cause
}
