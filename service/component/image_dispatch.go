package component

import (
	"errors"
	"fmt"
	"log"
	"sync"
)

// Each requested image gets one submission, even if the task contains an old fallback list.
func (p *RequestPool) executeImageTask(task *AITaskContext, result *AITaskResult, count int) error {
	if task.APIConfig == nil || count < 1 || count > 3 {
		return fmt.Errorf("生图任务配置无效")
	}
	if !isLaoZhangImageRoute(task.APIConfig) {
		// Async providers own their own batch. A lost poll result cannot authorize
		// submitting a replacement batch to another provider.
		data, previews, raw, name, endpoint, err := p.executeImageTaskAttempt(task, count)
		setImageResultProvider(result, task.APIConfig, name, endpoint)
		result.AttemptedModels = appendUniqueNonEmpty(nil, name)
		result.AttemptedEndpoints = appendUniqueNonEmpty(nil, endpoint)
		if err != nil {
			return err
		}
		appendImageResult(result, data, previews, raw)
		result.ResultData = data
		result.ExternalTaskID, _ = data["external_task_id"].(string)
		result.ExternalStatus, _ = data["external_status"].(string)
		return nil
	}
	slots := make([]AITaskResult, count)
	failures := make([]error, count)
	var wg sync.WaitGroup
	for i := range slots {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if recover() != nil {
					log.Printf("[AI任务] 生图执行异常，禁止自动重发 task=%s slot=%d", task.TaskNo, i+1)
					failures[i] = errors.New("生图处理异常")
				}
			}()
			failures[i] = p.executeImageSlot(task, &slots[i], i+1)
		}()
	}
	wg.Wait()
	var lastErr error
	for i := range slots {
		slot := &slots[i]
		for _, name := range slot.AttemptedModels {
			result.AttemptedModels = appendUniqueNonEmpty(result.AttemptedModels, name)
		}
		for _, endpoint := range slot.AttemptedEndpoints {
			result.AttemptedEndpoints = appendUniqueNonEmpty(result.AttemptedEndpoints, endpoint)
		}
		if result.UsedModel == "" || (len(result.ResultURLs) == 0 && failures[i] == nil) {
			result.UsedModel, result.APIEndpoint = slot.UsedModel, slot.APIEndpoint
			result.ProviderCode, result.ProviderName, result.ProtocolType = slot.ProviderCode, slot.ProviderName, slot.ProtocolType
		}
		if failures[i] != nil {
			result.ImagePending = result.ImagePending || slot.ImagePending
			lastErr = failures[i]
			continue
		}
		result.ImageModels = append(result.ImageModels, slot.UsedModel)
		appendImageResult(result, slot.ResultData, slot.ResultURLs, slot.ResultURLsRaw)
	}
	if len(result.ResultURLs) == 0 {
		return imageFailureMessage(lastErr)
	}
	result.ResultData = map[string]interface{}{"generated_count": len(result.ResultURLs), "expected_count": count, "image_models": result.ImageModels}
	return nil
}

func (p *RequestPool) executeImageSlot(task *AITaskContext, out *AITaskResult, slot int) error {
	cfg := task.APIConfig
	current := *task
	current.APIConfig = cloneAIAPIConfigData(cfg)
	current.AttemptIndex = 0
	ctx, finish, err := beginImageAttempt(&current, slot, 1)
	if err != nil {
		return err
	}
	current.ctx = ctx
	data, previews, raw, name, endpoint, err := p.executeImageTaskAttempt(&current, 1)
	if err == nil && (len(previews) != 1 || previews[0] == "") {
		err = errors.New("生图结果为空")
	}
	finish(err == nil, err)
	if r := currentImageReceipt(ctx); r != nil && r.sent && (r.row.State == "pending" || r.row.State == "undelivered") {
		out.ImagePending = true
	}
	setImageResultProvider(out, cfg, name, endpoint)
	out.AttemptedModels = appendUniqueNonEmpty(out.AttemptedModels, name)
	out.AttemptedEndpoints = appendUniqueNonEmpty(out.AttemptedEndpoints, endpoint)
	if err == nil {
		out.ResultData, out.ResultURLs, out.ResultURLsRaw = data, previews, raw
		return nil
	}
	return err
}

func setImageResultProvider(out *AITaskResult, cfg *AIAPIConfigData, name, endpoint string) {
	out.UsedModel, out.APIEndpoint = name, endpoint
	out.ProviderCode, out.ProviderName, out.ProtocolType = cfg.ProviderCode, cfg.ProviderName, cfg.ProtocolType
}

func appendImageResult(out *AITaskResult, data map[string]interface{}, previews, raw []string) {
	out.ResultURLs = append(out.ResultURLs, previews...)
	out.ResultURLsRaw = append(out.ResultURLsRaw, raw...)
	out.ThumbnailURLs = append(out.ThumbnailURLs, extractThumbnailURLsFromResponse(data)...)
	if len(out.ResultURLs) > 0 {
		out.ResultURL = out.ResultURLs[0]
	}
	if len(out.ResultURLsRaw) > 0 {
		out.ResultURLRaw = out.ResultURLsRaw[0]
	}
	if len(out.ThumbnailURLs) > 0 {
		out.ThumbnailURL = out.ThumbnailURLs[0]
	}
}
