package component

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"unicode/utf8"

	"service/model"
)

// Parse only an error envelope. Reject duplicate keys and unfamiliar output
// fields, even when a proxy has attached a valid capacity error to a result.
// JSON's default last-key-wins decoding would lose the earlier receipt.
func imageRefusalFields(status int, body []byte) (map[string]string, bool) {
	if len(body) == 0 {
		return nil, status != http.StatusTooManyRequests && status != http.StatusServiceUnavailable
	}
	if len(body) > 64<<10 || !utf8.Valid(body) || !json.Valid(body) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	start, _ := d.Token()
	if start != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]string)
	nested := false
	for {
		if !d.More() {
			if !nested {
				// A late timeout can be wrapped inside an otherwise valid rejection.
				reason := strings.ToLower(strings.TrimSpace(fields["code"] + " " + fields["type"] + " " + fields["message"] + " " + fields["error"]))
				if reason == "" {
					return nil, false
				}
				for _, unknown := range []string{"timeout", "timed out", "accepted", "processing", "queued", "pending", "超时", "受理", "处理中", "排队"} {
					if strings.Contains(reason, unknown) {
						return nil, false
					}
				}
				return fields, true
			}
			_, _ = d.Token() // close error object
			nested = false
			continue
		}
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return nil, false
		}
		name = strings.ToLower(name)
		if _, repeated := fields[name]; repeated {
			return nil, false
		}
		value, err := d.Token()
		if err != nil {
			return nil, false
		}
		if name == "error" && value == json.Delim('{') && !nested {
			nested = true
			fields[name] = ""
			continue
		}
		text, ok := value.(string)
		if !ok && !(name == "param" && value == nil) {
			return nil, false
		}
		switch name {
		case "code", "type", "message", "param", "error", "request_id":
			fields[name] = text
		case "id", "job", "task", "url", "data", "result", "results", "output", "image", "images", "b64_json", "status", "success", "choices":
			return nil, false
		default:
			// Some gateways expose a bare rate-limit reason under a
			// provider-specific key. This can never authorize a replay.
			if status != http.StatusTooManyRequests || nested || len(fields) != 0 || d.More() ||
				strings.HasSuffix(name, "id") || strings.Contains(name, "url") ||
				!isImageCapacityCode(strings.ReplaceAll(strings.ToLower(text), "-", "_")) {
				return nil, false
			}
			// Keep this legacy Agent signal separate from a normal message.
			// It does not authorize a paid retry on any route.
			return map[string]string{"legacy_capacity": text}, true
		}
	}
}

// A complete rejection can end a slot without authorizing another POST.
// Never treat a timeout, malformed body, accepted request or policy failure as
// capacity exhaustion. The caller checks the transport and body read first.
func classifyImageRejection(status int, body []byte) (rejected, retryable bool) {
	if status < 400 {
		return false, false
	}
	fields, ok := imageRefusalFields(status, body)
	if !ok {
		return false, false
	}
	return classifyImageRefusalFields(status, fields)
}

func classifyImageRefusalFields(status int, fields map[string]string) (rejected, retryable bool) {
	switch status {
	case 400, 401, 403, 404, 405, 413, 415, 422, 451:
		return true, false
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		// Even a 429 can be an empty proxy response. Only a complete
		// capacity refusal from the upstream permits a paid retry.
	default:
		return false, false
	}
	text := strings.ToLower(fields["code"] + " " + fields["type"] + " " + fields["message"] + " " + fields["error"])
	for _, block := range []string{"quota", "balance", "billing", "credit", "insufficient", "safety", "policy", "moderation", "invalid", "unauthorized", "余额", "额度", "审核"} {
		if strings.Contains(text, block) {
			return false, false
		}
	}
	code := fields["code"]
	if code == "" {
		code = fields["type"]
	}
	if isImageCapacityCode(strings.ToLower(strings.TrimSpace(code))) {
		return true, true
	}
	return false, false
}

func isImageCapacityCode(code string) bool {
	switch code {
	case "rate_limit_exceeded", "rate_limit_error", "rate_limit", "too_many_requests", "model_not_available", "no_available_channel", "model_overloaded", "capacity_exceeded":
		return true
	}
	return false
}

func imageReceiptsAt(req *HTTPRequest, index int) []*imageReceipt {
	if index >= len(req.imageReceipts) {
		return nil
	}
	return req.imageReceipts[index : index+1]
}

// An extra output is not a new slot. Hold the real POST's receipt (the
// first member of a native batch) and keep its valid, quoted deliveries.
func (task *AITaskContext) recordExtraImages(n int) {
	if n > 0 && len(task.imageReceipts) > 0 {
		task.imageReceipts[0].extraImages += n
	}
}

// The caller has already validated the full envelope. Never let an extra
// image or an unfiltered nested response reach storage or result metadata.
func (task *AITaskContext) constrainSingleImageReply(reply map[string]any) {
	count := 0
	candidates, _ := reply["candidates"].([]any)
	for _, raw := range candidates {
		candidate, _ := raw.(map[string]any)
		content, _ := candidate["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		for _, element := range parts {
			part, _ := element.(map[string]any)
			if part["thought"] == true {
				continue
			}
			for _, key := range []string{"inlineData", "inline_data"} {
				inline, _ := part[key].(map[string]any)
				if data, _ := inline["data"].(string); data != "" {
					count++
					if count > 1 {
						delete(part, key)
					}
				}
			}
		}
	}
	if items, ok := reply["data"].([]any); ok && len(items) > 0 {
		if count > 0 {
			delete(reply, "data")
		} else if len(items) > 1 {
			reply["data"] = items[:1]
		}
		count += len(items)
	}
	if count > 1 {
		delete(reply, "raw_response")
		task.recordExtraImages(count - 1)
	}
}

func markImageSaved(task *AITaskContext, index int, preview string) {
	if index < len(task.imageReceipts) && preview != "" {
		task.imageReceipts[index].row.Delivered = true
	}
}

func recordAcceptedImageID(req *HTTPRequest, id string) {
	if len(req.imageReceipts) > 0 && model.ValidAgentDrawExternalID(id) {
		req.imageReceipts[0].externalID = id
	}
}

// Preserve each provider's original native/parallel/async execution. A later
// route receives only the original slot numbers with durable capacity refusals.
func (p *RequestPool) executeImageTaskWithFallbacks(task *AITaskContext, result *AITaskResult, count int) error {
	if task.APIConfig == nil || count < 1 || count > 3 {
		return errors.New("生图任务配置无效")
	}
	slots := make([]int, count)
	for i := range slots {
		slots[i] = i + 1
	}
	configs := []*AIAPIConfigData{task.APIConfig}
	// A queued task can still contain an old list of backups. Never let
	// those override a deployment that has disabled paid fallback.
	if p.cfg != nil && p.cfg.AI.LaoZhangConfiguredChain && task.agentTask == nil {
		configs = append(configs, task.FallbackConfigs...)
	}
	attempt := 0
	for index, cfg := range configs {
		if len(slots) == 0 || task.ctx.Err() != nil {
			break
		}
		if cfg == nil {
			continue
		}
		attempt++
		current := *task
		current.APIConfig = cloneAIAPIConfigData(cfg)
		current.AttemptIndex = index
		current.frozenImageCount = len(slots)
		if len(slots) != count && task.Payload != nil {
			// Some templates merge the task payload into the provider body.
			// Never let the original batch size escape into a smaller retry.
			current.Payload = maps.Clone(task.Payload)
			current.Payload["generate_count"] = len(slots)
			for _, field := range []string{"batch_size", "n"} {
				if _, ok := current.Payload[field]; ok {
					current.Payload[field] = len(slots)
				}
			}
			delete(current.Payload, "sequential_image_generation_options")
			delete(current.Payload, "sequential_image_generation")
		}
		current.imageReceipts = make([]*imageReceipt, len(slots))
		for i, slot := range slots {
			current.imageReceipts[i] = newImageReceipt(&current, slot, attempt)
		}
		if len(slots) == 1 {
			// Carry the same receipt through reference preparation, generation
			// and storage. Only the provider POST is allowed to reserve it.
			current.ctx = context.WithValue(task.ctx, imageReceiptKey{}, current.imageReceipts[0])
		}
		data, previews, raw, name, endpoint, err := p.executeImageTaskAttempt(&current, len(slots))
		result.AttemptedModels = appendUniqueNonEmpty(result.AttemptedModels, name)
		result.AttemptedEndpoints = appendUniqueNonEmpty(result.AttemptedEndpoints, endpoint)
		if len(result.ResultURLs) == 0 {
			result.UsedModel, result.APIEndpoint = name, endpoint
			result.ProviderCode, result.ProviderName, result.ProtocolType = cfg.ProviderCode, cfg.ProviderName, cfg.ProtocolType
		}
		if len(current.imageReceipts) == 1 && len(previews) > 0 {
			markImageSaved(&current, 0, previews[0])
		}
		finishImagePost(current.imageReceipts, err)
		slots = slots[:0]
		for _, r := range current.imageReceipts {
			if r.externalID != "" {
				result.imageTaskIDs = appendUniqueNonEmpty(result.imageTaskIDs, r.externalID)
				result.ExternalTaskID = result.imageTaskIDs[0]
			}
			result.extraImageCount += r.extraImages
			switch {
			case r.extraImages > 0 || r.reserveUnknown || r.finishUnknown || r.sent && !r.row.Delivered && !r.rejected:
				result.ImagePending = true
				result.pendingImageSlots = append(result.pendingImageSlots, r.row.Slot)
			case r.sent && r.retryable && !r.row.Delivered:
				slots = append(slots, r.row.Slot)
			}
		}
		if len(previews) > 0 {
			result.ResultData = data
			result.ResultURLs = append(result.ResultURLs, previews...)
			result.ResultURLsRaw = append(result.ResultURLsRaw, raw...)
			result.ThumbnailURLs = append(result.ThumbnailURLs, extractThumbnailURLsFromResponse(data)...)
			for range previews {
				result.ImageModels = append(result.ImageModels, name)
			}
			if status, _ := data["external_status"].(string); status != "" {
				result.ExternalStatus = status
			}
		}
	}
	if len(result.ResultURLs) == 0 {
		return errors.New("未获取到可交付的图片，请查看任务记录")
	}
	result.ResultURL = result.ResultURLs[0]
	if len(result.ResultURLsRaw) > 0 {
		result.ResultURLRaw = result.ResultURLsRaw[0]
	}
	if len(result.ThumbnailURLs) > 0 {
		result.ThumbnailURL = result.ThumbnailURLs[0]
	}
	if result.ResultData != nil && count > 1 {
		result.ResultData["generated_count"] = len(result.ResultURLs)
		result.ResultData["expected_count"] = count
	}
	return nil
}
