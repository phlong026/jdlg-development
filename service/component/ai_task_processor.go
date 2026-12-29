package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net/url"
	"service/safeerror"
	"strings"
	"sync"
	"time"

	"service/config"
	"service/model"
)

const defaultLaoZhangImageBaseURL = "https://api2.laozhang.ai"
const defaultLaoZhangImageModel = "gpt-image-2-vip"
const defaultLaoZhangImageQuality = "high"

// laoZhangImageQualityLevels 老张生图质量档位；GPT-Image-2 VIP 使用 low/medium/high。
var laoZhangImageQualityLevels = map[string]bool{
	"low":    true,
	"medium": true,
	"high":   true,
	"xhigh":  true,
	"max":    true,
}

const geminiDrawGenerateContentEndpoint = defaultLaoZhangImageBaseURL + "/v1beta/models/gemini-3-pro-image-preview:generateContent"
const toapisImageGenerationEndpoint = "https://toapis.com/v1/images/generations"
const laoZhangImageGenerationEndpoint = defaultLaoZhangImageBaseURL + "/v1/images/generations"
const runningHubQueryEndpoint = "https://www.runninghub.cn/openapi/v2/query"

// AITaskProcessor AI任务处理器
type AITaskProcessor struct {
	taskModel          *model.AITaskModel
	apiConfigModel     *model.AIAPIConfigModel
	userModel          *model.UserRedisModel
	stoneRecordModel   *model.StoneRecordModel
	supportTicketModel *model.SupportTicketModel
	opsSettingsModel   *model.AIOpsSettingsModel
	contentAuditModel  *model.AIContentAuditModel
	requestPool        *RequestPool
	cfg                *config.Config
	running            bool
	stopChan           chan struct{}
	wg                 sync.WaitGroup
	pollInterval       time.Duration
	drawService        *AIDrawService
	privateMu          sync.RWMutex
	privateReferences  PrivateReferenceResolver
}

// NewAITaskProcessor 创建AI任务处理器。
// supportTicketModel / opsSettingsModel / contentAuditModel 可为 nil
// （未注入则跳过告警、可配阈值与内容抽检，不影响任务执行）。
func NewAITaskProcessor(
	taskModel *model.AITaskModel,
	apiConfigModel *model.AIAPIConfigModel,
	userModel *model.UserRedisModel,
	stoneRecordModel *model.StoneRecordModel,
	supportTicketModel *model.SupportTicketModel,
	opsSettingsModel *model.AIOpsSettingsModel,
	contentAuditModel *model.AIContentAuditModel,
	requestPool *RequestPool,
	cfg *config.Config,
) *AITaskProcessor {
	p := &AITaskProcessor{
		taskModel:          taskModel,
		apiConfigModel:     apiConfigModel,
		userModel:          userModel,
		stoneRecordModel:   stoneRecordModel,
		supportTicketModel: supportTicketModel,
		opsSettingsModel:   opsSettingsModel,
		contentAuditModel:  contentAuditModel,
		requestPool:        requestPool,
		cfg:                cfg,
		stopChan:           make(chan struct{}),
		pollInterval:       2 * time.Second, // 每2秒轮询一次
	}
	if taskModel != nil && taskModel.DB != nil {
		p.drawService = NewAIDrawService(model.NewAIDrawStore(taskModel.DB))
	}
	return p
}

// Configure the resolver before enabling Agent tools. A lock also makes route
// startup safe when the shared legacy processor has already started polling.
func (p *AITaskProcessor) SetPrivateReferenceResolver(resolver PrivateReferenceResolver) {
	if p == nil {
		return
	}
	p.privateMu.Lock()
	p.privateReferences = resolver
	p.privateMu.Unlock()
}

// Start 启动任务处理器
func (p *AITaskProcessor) Start() {
	if p.running {
		log.Println("[AITaskProcessor] 处理器已在运行中")
		return
	}

	p.running = true
	p.wg.Add(1)
	go p.pollLoop()
	if p.supportTicketModel != nil {
		p.wg.Add(1)
		go p.supplierHealthLoop()
	}
	log.Println("[AITaskProcessor] 任务处理器已启动")
}

// Stop 停止任务处理器
func (p *AITaskProcessor) Stop() {
	if !p.running {
		return
	}

	p.running = false
	close(p.stopChan)
	p.wg.Wait()
	log.Println("[AITaskProcessor] 任务处理器已停止")
}

// pollLoop 轮询任务队列
func (p *AITaskProcessor) pollLoop() {
	defer p.wg.Done()
	// Recover only once before this processor starts claiming new work. Repeating
	// this while its in-memory queue is active would enqueue the same child again.
	recovered := p.recoverUnsent()

	ticker := time.NewTicker(p.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-p.stopChan:
			return
		case <-ticker.C:
			if !recovered {
				recovered = p.recoverUnsent()
				if !recovered {
					continue
				}
			}
			p.processPendingTasks()
		}
	}
}

// Finish startup recovery before claiming new work. A bounded failed batch is
// retried next tick; recovered rows are already pending and are not duplicated.
func (p *AITaskProcessor) recoverUnsent() bool {
	if p.drawService == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		select {
		case <-p.stopChan:
			return false
		default:
		}
		n, err := p.drawService.store.RequeueUnsent(ctx, 100)
		if err != nil {
			log.Printf("[AITaskProcessor] queued recovery unavailable")
			return false
		}
		if n < 100 {
			return true
		}
	}
	return false
}

// 供应商失败率告警：阈值与间隔来自 ai_ops_settings（后台可调，下个周期生效），
// 读取失败回退默认值。同一模型存在未关闭告警工单时不重复创建。
const supplierAlertBaseTick = time.Minute

// supplierHealthLoop 按配置间隔检查各模型近1小时失败率，超阈值自动创建告警工单。
// 基础 tick 1 分钟读一次设置，到配置间隔才真正执行检查（改小间隔后最多 1 分钟内生效）。
func (p *AITaskProcessor) supplierHealthLoop() {
	defer p.wg.Done()

	ticker := time.NewTicker(supplierAlertBaseTick)
	defer ticker.Stop()

	lastRun := time.Time{}
	for {
		select {
		case <-p.stopChan:
			return
		case <-ticker.C:
			settings := p.loadAlertSettings()
			if time.Since(lastRun) < time.Duration(settings.AlertIntervalMinutes)*time.Minute {
				continue
			}
			lastRun = time.Now()
			p.checkSupplierHealth(settings)
		}
	}
}

// loadAlertSettings 读取告警设置；模型不可用或读取失败一律回退默认值，绝不让告警链路停摆
func (p *AITaskProcessor) loadAlertSettings() *model.AIOpsSettings {
	if p.opsSettingsModel == nil {
		return model.DefaultAIOpsSettings()
	}
	settings, err := p.opsSettingsModel.Get()
	if err != nil || settings == nil {
		return model.DefaultAIOpsSettings()
	}
	return settings
}

func (p *AITaskProcessor) checkSupplierHealth(settings *model.AIOpsSettings) {
	stats, err := p.taskModel.ModelWindowStats(time.Now().Add(-time.Hour))
	if err != nil {
		log.Printf("[AITaskProcessor] 供应商健康检查查询失败: %v", err)
		return
	}
	for _, stat := range stats {
		if stat.Total < settings.AlertMinWindowCalls || stat.FailedRate <= settings.AlertFailedRate {
			continue
		}
		sourceID := "model-" + stat.Model
		exists, existsErr := p.supportTicketModel.ExistsOpenBySource(model.SupportTicketSourceTypeAIProviderAlert, sourceID)
		if existsErr != nil {
			log.Printf("[AITaskProcessor] 查询已有告警工单失败: model=%s, err=%v", stat.Model, existsErr)
			continue
		}
		if exists {
			continue
		}
		failedRatePercent := stat.FailedRate * 100
		_, createErr := p.supportTicketModel.Create(&model.SupportTicketCreateInput{
			Type:       "system",
			SourceType: model.SupportTicketSourceTypeAIProviderAlert,
			SourceID:   sourceID,
			Title:      fmt.Sprintf("AI供应商失败率告警：%s（近1小时 %.1f%%）", stat.Model, failedRatePercent),
			Content: fmt.Sprintf("模型 %s 近1小时调用 %d 次、失败 %d 次（失败率 %.1f%%，阈值 %.0f%%）。"+
				"请到 AI 运营 → 定价与供应商 核对失败回执与费用，检查该渠道健康度。",
				stat.Model, stat.Total, stat.Failed, failedRatePercent, settings.AlertFailedRate*100),
			Priority:  "high",
			CreatedBy: "系统",
			SourcePayload: map[string]interface{}{
				"model":         stat.Model,
				"window_total":  stat.Total,
				"window_failed": stat.Failed,
				"failed_rate":   stat.FailedRate,
			},
		})
		if createErr != nil {
			log.Printf("[AITaskProcessor] 创建供应商告警工单失败: model=%s, err=%v", stat.Model, createErr)
			continue
		}
		log.Printf("[AITaskProcessor] ⚠ 供应商失败率告警已生成工单: model=%s, window_total=%d, failed_rate=%.1f%%",
			stat.Model, stat.Total, failedRatePercent)
	}
}

// processPendingTasks 处理待执行的任务
func (p *AITaskProcessor) processPendingTasks() {
	// 原子领取待处理任务（每次最多处理10个）
	tasks, err := p.taskModel.ClaimPendingTasks(10)
	if err != nil {
		log.Printf("[AITaskProcessor] 获取待处理任务失败: %v", err)
		return
	}

	if len(tasks) == 0 {
		return
	}

	log.Printf("========================================")
	log.Printf("[AITaskProcessor] 轮询发现 %d 个待处理任务", len(tasks))
	log.Printf("========================================")

	for _, task := range tasks {
		// 造价文档由 /ai/cost/doc 独立异步流水线处理，勿走绘画队列
		if task.Scene == "ai_cost_doc" {
			log.Printf("[AITaskProcessor] 跳过造价任务（由专用流水线处理）: TaskNo=%s", task.TaskNo)
			continue
		}
		log.Printf("[AITaskProcessor] 准备处理任务: TaskNo=%s, Scene=%s, UserID=%d", task.TaskNo, task.Scene, task.UserID)
		log.Printf("[AITaskProcessor] 任务已原子领取为 processing")

		// 提交任务到请求池
		if err := p.submitTask(task); err != nil {
			log.Printf("[AITaskProcessor] task preparation unavailable: task=%s", task.TaskNo)
			if errors.Is(err, ErrRequestPoolNotAccepted) && p.drawService != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = p.drawService.store.ReleaseUnsent(ctx, task.TaskNo)
				cancel()
			}
		}
	}
}

// submitTask 提交任务到请求池
func (p *AITaskProcessor) submitTask(task *model.AITask) error {
	if task != nil && task.Scene == "ai_cost_doc" {
		return fmt.Errorf("ai_cost_doc 不由通用任务处理器执行")
	}
	if task == nil || p.drawService == nil {
		return model.ErrAIDrawUnavailable
	}
	lookupCtx, lookupStop := context.WithTimeout(context.Background(), 5*time.Second)
	bound, err := p.drawService.store.GetByTaskNo(lookupCtx, task.TaskNo)
	lookupStop()
	if err != nil || bound == nil {
		return model.ErrAIDrawUnavailable
	}
	trustedAgent := bound.AgentRunID != nil && bound.ExecutionID != "" && bound.TaskNo == model.AgentDrawTaskNo(bound.ExecutionID) && bound.UserID == task.UserID
	if (strings.HasPrefix(task.TaskNo, "agt_") || bound.AgentRunID != nil || bound.ExecutionID != "") && !trustedAgent {
		return model.ErrAIDrawInvalid
	}
	if trustedAgent && bound.DispatchState != "queued" {
		return nil
	}
	if bound.Status == "success" || bound.Status == "failed" || bound.Status == "cancelled" {
		return nil
	}
	task = &bound.AITask

	// 确定任务类型
	taskType := "ai_draw"
	if task.Scene == "ai_chat_single" || task.Scene == "ai_chat_multi" || task.Scene == "building_code_chat" {
		taskType = "ai_chat"
	}
	if !trustedAgent && taskType == "ai_draw" && bound.Status == "running" {
		// Includes ordinary jobs held for inspection after an ambiguous POST.
		return nil
	}
	// 乡村别墅设计、全能设计、建筑换新和亲子设计也是绘画任务
	if task.Scene == "rural_villa_design" || task.Scene == "allround_design" || task.Scene == "building_replacement" || task.Scene == "parent_child_design" {
		taskType = "ai_draw"
	}
	if !trustedAgent {
		log.Printf("[AITaskProcessor] 任务场景: %s -> 任务类型: %s", task.Scene, taskType)
	}

	// 解析请求载荷
	var payload map[string]interface{}
	if task.RequestPayload != "" {
		if err := json.Unmarshal([]byte(task.RequestPayload), &payload); err != nil {
			p.handleTaskResult(task, &AITaskResult{TaskNo: task.TaskNo, AgentOutcome: "failed", AgentErrorCode: "input_invalid", Error: "任务资料无效", PreDispatchFailure: true})
			return nil
		}
	} else {
		payload = make(map[string]interface{})
	}

	// 提取提示词和图片URL（支持单图和多图）
	prompt := ""
	imageURL := ""
	var imageURLs []string
	if v, ok := payload["prompt"].(string); ok {
		prompt = v
	}
	// 优先检查多图数组（支持多个字段名）
	extractImageArray := func(key string) []string {
		if arr, ok := payload[key].([]interface{}); ok && len(arr) > 0 {
			result := make([]string, 0, len(arr))
			for _, item := range arr {
				if str, ok := item.(string); ok && str != "" {
					result = append(result, str)
				}
			}
			return result
		}
		return nil
	}

	// 按优先级检查：images > image_urls > reference_images
	if urls := extractImageArray("images"); len(urls) > 0 {
		imageURLs = urls
	} else if urls := extractImageArray("image_urls"); len(urls) > 0 {
		imageURLs = urls
	} else if urls := extractImageArray("reference_images"); len(urls) > 0 {
		imageURLs = urls
	}
	// 如果没有多图，检查单图
	if len(imageURLs) == 0 {
		if v, ok := payload["image"].(string); ok && v != "" {
			imageURL = v
		}
		if v, ok := payload["image_url"].(string); ok && v != "" {
			imageURL = v
		}
	}

	if taskType == "ai_draw" && isDrawCanvasFollowSource(payload) {
		// The dimensions describe the uploaded main image, even when a tool or
		// template appends style images through the generic reference fields.
		source, _ := payload["original_image_url"].(string)
		if source = strings.TrimSpace(source); source != "" {
			if len(imageURLs) == 0 {
				imageURL = source
			} else {
				ordered := []string{source}
				for _, url := range imageURLs {
					if strings.TrimSpace(url) != source {
						ordered = append(ordered, url)
					}
				}
				imageURLs = ordered
			}
		}
	}

	// AI 绘画任务：若无前缀/后缀则后端兜底拼接「请帮我生成图片，」及画面风格/清晰度/画布大小
	// 乡村别墅设计、全能设计、建筑换新和亲子设计已经有完整的提示词，不需要再次处理
	if !trustedAgent && taskType == "ai_draw" && task.Scene != "rural_villa_design" && task.Scene != "allround_design" && task.Scene != "building_replacement" && task.Scene != "parent_child_design" && task.Scene != "new_minnan_tool_text_to_image" && task.Scene != "new_minnan_tool_image_to_image" {
		prompt = BuildAIDrawPrompt(payload)
	}

	if !trustedAgent && len(imageURLs) > 0 {
		log.Printf("[AITaskProcessor] 多图URL数量: %d", len(imageURLs))
	}

	// 使用已启用的供应商。新闽派两条独立工作流使用各自的部署配置。
	hasImage := imageURL != "" || len(imageURLs) > 0
	if trustedAgent {
		imageURL, imageURLs = "", nil
		hasImage = agentReferenceCount(payload) > 0
	}
	var apiConfigData *AIAPIConfigData
	var providerCurrent func() bool
	switch task.Scene {
	case "new_minnan_tool_text_to_image":
		apiConfigData = p.getRunningHubTextToImageConfig()
	case "new_minnan_tool_image_to_image":
		apiConfigData = p.getRunningHubImageToImageConfig()
	default:
		apiConfigData = p.getConfiguredAIConfig(taskType, hasImage)
		if apiConfigData != nil && p.apiConfigModel != nil {
			// A queued request must not outlive its provider selection. Avoid
			// silently switching accounts or credentials after user approval.
			selected := *apiConfigData
			providerCurrent = func() bool {
				current := p.getConfiguredAIConfig(taskType, hasImage)
				return current != nil && *current == selected
			}
		}
	}
	var fallbackConfigs []*AIAPIConfigData
	if taskType == "ai_draw" {
		apiConfigData, fallbackConfigs = p.resolveImagePlan(apiConfigData, hasImage, trustedAgent, payload)
	}
	if apiConfigData == nil {
		errMsg := "任务类型或供应商地址无效: " + taskType
		log.Printf("[AITaskProcessor] %s", errMsg)
		p.handleTaskResult(task, &AITaskResult{TaskNo: task.TaskNo, AgentOutcome: "failed", AgentErrorCode: "provider_config_invalid", Error: "绘图配置暂不可用", PreDispatchFailure: true})
		return nil
	}
	requestedGenerateCount := getRequestedGenerateCountFromTask(task)
	primaryModel := resolveConfiguredModel(apiConfigData)
	log.Printf("[AITaskProcessor] 任务执行计划: requested_generate_count=%d, has_reference_images=%t, primary_model=%s, fallback_count=%d", requestedGenerateCount, hasImage, primaryModel, len(fallbackConfigs))

	taskCtx := CreateAITaskContext(
		task.TaskNo,
		task.UserID,
		taskType,
		apiConfigData,
		fallbackConfigs,
		payload,
		prompt,
		imageURL,
		imageURLs,
	)
	taskCtx.imageStore = p.taskModel
	taskCtx.providerCurrent = providerCurrent
	taskCtx.agentDispatch = func(ctx context.Context) error {
		_, err := p.drawService.store.BeginDispatch(ctx, task.TaskNo)
		return err
	}
	if trustedAgent {
		taskCtx.agentTask = bound
		taskCtx.agentReceipt = func(parent context.Context, ids []string, externalStatus string) error {
			if len(ids) == 0 || int64(len(ids)) > bound.RequestedCount {
				return model.ErrAIDrawInvalid
			}
			externalTaskID := ids[len(ids)-1]
			payload := map[string]interface{}{"external_task_id": externalTaskID}
			if len(ids) > 1 {
				payload["external_task_ids"] = ids
			}
			if len(externalStatus) <= 32 && model.ValidAgentDrawExternalID(externalStatus) {
				payload["external_status"] = externalStatus
			}
			encoded, err := json.Marshal(payload)
			if err != nil {
				return model.ErrAIDrawInvalid
			}
			if parent == nil {
				parent = context.Background()
			}
			ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 15*time.Second)
			defer cancel()
			input := model.AIDrawSettlement{
				TaskNo: task.TaskNo, ReceiptOnly: true, ResultPayload: encoded,
				ProviderCode: apiConfigData.ProviderCode,
			}
			for attempt := 0; attempt < 3; attempt++ {
				if _, err = p.drawService.Settle(ctx, input); err == nil {
					return nil
				}
				if ctx.Err() != nil {
					break
				}
			}
			return err
		}
		p.privateMu.RLock()
		taskCtx.privateResolver = p.privateReferences
		p.privateMu.RUnlock()
	}

	// 提交到请求池
	return p.requestPool.SubmitAITask(taskCtx, func(result *AITaskResult) {
		defer taskCtx.Cancel()
		if result == nil {
			return
		}
		result.ImageQuality = imageTaskQuality(payload)
		result.ImageReferenceCount = countReferenceImages(taskCtx)
		p.handleTaskResult(task, result)
	})
}

func (p *AITaskProcessor) getRunningHubTextToImageConfig() *AIAPIConfigData {
	if p == nil || p.cfg == nil {
		return nil
	}
	apiKey := strings.TrimSpace(p.cfg.AI.RunningHubAPIKey)
	appID := strings.TrimSpace(p.cfg.AI.RunningHubTextToImageAppID)
	if apiKey == "" || appID == "" {
		return nil
	}
	instanceType := strings.TrimSpace(p.cfg.AI.RunningHubInstanceType)
	if instanceType == "" {
		instanceType = "default"
	}
	usePersonalQueue := strings.TrimSpace(p.cfg.AI.RunningHubUsePersonalQueue)
	if usePersonalQueue == "" {
		usePersonalQueue = "false"
	}
	bodyTemplate := fmt.Sprintf(`{"nodeInfoList":[{"nodeId":"19","fieldName":"text","fieldValue":"{{prompt}}","description":"text"},{"nodeId":"12","fieldName":"height","fieldValue":"{{height}}","description":"height"},{"nodeId":"12","fieldName":"width","fieldValue":"{{width}}","description":"width"},{"nodeId":"12","fieldName":"batch_size","fieldValue":"{{batch_size}}","description":"num"}],"instanceType":%q,"usePersonalQueue":%q}`, instanceType, usePersonalQueue)
	return &AIAPIConfigData{
		TaskType:       "ai_draw",
		ProviderCode:   "runninghub",
		ProviderName:   "RunningHub",
		ProtocolType:   "runninghub_async",
		APIEndpoint:    "https://www.runninghub.cn/openapi/v2/run/ai-app/" + appID,
		Method:         "POST",
		APIKey:         apiKey,
		APIKeyLocation: "header_bearer",
		Headers:        `{"Content-Type":"application/json"}`,
		BodyTemplate:   bodyTemplate,
	}
}

func (p *AITaskProcessor) getRunningHubImageToImageConfig() *AIAPIConfigData {
	if p == nil || p.cfg == nil {
		return nil
	}
	apiKey := strings.TrimSpace(p.cfg.AI.RunningHubAPIKey)
	appID := strings.TrimSpace(p.cfg.AI.RunningHubImageToImageAppID)
	if apiKey == "" || appID == "" {
		return nil
	}
	instanceType := strings.TrimSpace(p.cfg.AI.RunningHubInstanceType)
	if instanceType == "" {
		instanceType = "default"
	}
	usePersonalQueue := strings.TrimSpace(p.cfg.AI.RunningHubUsePersonalQueue)
	if usePersonalQueue == "" {
		usePersonalQueue = "false"
	}
	bodyTemplate := fmt.Sprintf(`{"nodeInfoList":[{"nodeId":"76","fieldName":"image","fieldValue":"{{original_image}}","description":"原图"},{"nodeId":"118","fieldName":"image","fieldValue":"{{reference_image}}","description":"参考图"},{"nodeId":"111","fieldName":"batch_size","fieldValue":"{{batch_size}}","description":"生成数量"},{"nodeId":"108","fieldName":"text","fieldValue":"{{prompt}}","description":"提示词"}],"instanceType":%q,"usePersonalQueue":%q}`, instanceType, usePersonalQueue)
	return &AIAPIConfigData{
		TaskType:       "ai_draw",
		ProviderCode:   "runninghub",
		ProviderName:   "RunningHub",
		ProtocolType:   "runninghub_async",
		APIEndpoint:    "https://www.runninghub.cn/openapi/v2/run/ai-app/" + appID,
		Method:         "POST",
		APIKey:         apiKey,
		APIKeyLocation: "header_bearer",
		Headers:        `{"Content-Type":"application/json"}`,
		BodyTemplate:   bodyTemplate,
	}
}

func normalizeRequestedGenerateCount(value interface{}) int64 {
	switch current := value.(type) {
	case float64:
		count := int64(current)
		if count < 1 {
			return 1
		}
		if count > 3 {
			return 3
		}
		return count
	case int:
		count := int64(current)
		if count < 1 {
			return 1
		}
		if count > 3 {
			return 3
		}
		return count
	case int64:
		if current < 1 {
			return 1
		}
		if current > 3 {
			return 3
		}
		return current
	default:
		return 1
	}
}

func getGeminiOpenAICompatibleDrawBodyTemplate(hasImage bool) string {
	if hasImage {
		return `{
  "model": "gemini-3.1-flash-image-preview",
  "stream": false,
  "image_size": "{{image_size}}",
  "aspect_ratio": "{{aspect_ratio}}",
  "size": "{{image_size}}",
  "messages": [{
    "role": "user",
    "content": [
      { "type": "text", "text": "{{prompt}}" },
      { "type": "image_url", "image_url": { "url": "{{image_url}}" } }
    ]
  }]
}`
	}
	return `{
  "model": "gemini-3.1-flash-image-preview",
  "stream": false,
  "image_size": "{{image_size}}",
  "aspect_ratio": "{{aspect_ratio}}",
  "size": "{{image_size}}",
  "messages": [{
    "role": "user",
    "content": [
      { "type": "text", "text": "{{prompt}}" }
    ]
  }]
}`
}

func (p *AITaskProcessor) getConfiguredAIConfig(taskType string, hasImage bool) *AIAPIConfigData {
	if p.apiConfigModel != nil {
		config, err := p.apiConfigModel.GetByTaskType(taskType)
		if err == nil && config != nil {
			apiConfigData := &AIAPIConfigData{
				TaskType:                 config.TaskType,
				ProviderCode:             strings.TrimSpace(config.ProviderCode),
				ProviderName:             strings.TrimSpace(config.ProviderName),
				ProtocolType:             strings.TrimSpace(config.ProtocolType),
				APIEndpoint:              strings.TrimSpace(config.APIEndpoint),
				Method:                   strings.TrimSpace(config.Method),
				APIKey:                   strings.TrimSpace(config.APIKey),
				APIKeyLocation:           strings.TrimSpace(config.APIKeyLocation),
				APIKeyName:               strings.TrimSpace(config.APIKeyName),
				Headers:                  config.Headers,
				BodyTemplate:             config.BodyTemplate,
				EnablePromptOptimization: config.EnablePromptOptimization,
			}
			if apiConfigData.Method == "" {
				apiConfigData.Method = "POST"
			}
			if apiConfigData.ProviderCode == "" {
				apiConfigData.ProviderCode = "laozhang"
			}
			if apiConfigData.ProviderName == "" {
				apiConfigData.ProviderName = apiConfigData.ProviderCode
			}
			if apiConfigData.ProtocolType == "" {
				if apiConfigData.ProviderCode == "toapis" {
					apiConfigData.ProtocolType = "toapis_async"
				} else {
					apiConfigData.ProtocolType = "gemini_sync"
				}
			}
			if apiConfigData.APIKeyLocation == "" {
				if apiConfigData.APIKey != "" {
					apiConfigData.APIKeyLocation = "header_bearer"
				} else {
					apiConfigData.APIKeyLocation = "none"
				}
			}
			if apiConfigData.APIKeyLocation == "header_bearer" && apiConfigData.APIKeyName == "" {
				apiConfigData.APIKeyName = "Authorization"
			}
			if apiConfigData.APIKeyLocation == "header_custom" && apiConfigData.APIKeyName == "" {
				apiConfigData.APIKeyName = "X-API-Key"
			}
			if (apiConfigData.APIKeyLocation == "query" || apiConfigData.APIKeyLocation == "body") && apiConfigData.APIKeyName == "" {
				apiConfigData.APIKeyName = "api_key"
			}
			apiConfigData = p.applyRuntimeAIDrawProviderDefaults(apiConfigData, taskType, hasImage)
			apiConfigData = p.normalizeRuntimeAIConfigData(apiConfigData, taskType, hasImage)
			if apiConfigData.APIEndpoint != "" && apiConfigData.Method != "" && apiConfigData.BodyTemplate != "" {
				log.Printf("[AITaskProcessor] 使用数据库配置: %s", taskType)
				return apiConfigData
			}
			log.Printf("[AITaskProcessor] 数据库中的 %s 配置不完整，停止派发", taskType)
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("[AITaskProcessor] 供应商未启用或配置不可读，停止派发: taskType=%s", taskType)
			return nil
		}
	}
	return p.getHardcodedAIConfig(taskType, hasImage)
}

func (p *AITaskProcessor) normalizeRuntimeAIConfigData(apiConfigData *AIAPIConfigData, taskType string, hasImage bool) *AIAPIConfigData {
	if apiConfigData == nil {
		return nil
	}
	if taskType == "ai_chat" && p.cfg != nil {
		if key := config.LaoZhangEnvKey(apiConfigData.APIEndpoint, p.cfg.AI.LaoZhangAPIKey); key != "" {
			cloned := *apiConfigData
			cloned.APIKey = key
			cloned.APIKeyLocation = "header_bearer"
			cloned.APIKeyName = "Authorization"
			return &cloned
		}
	}
	if taskType != "ai_draw" {
		return apiConfigData
	}
	providerCode := strings.ToLower(strings.TrimSpace(apiConfigData.ProviderCode))
	if providerCode != "" && providerCode != "default" && providerCode != "laozhang" && providerCode != "gpt-image-2-vip" && providerCode != "gpt-image-2-web" {
		return apiConfigData
	}
	endpoint := strings.ToLower(strings.TrimSpace(apiConfigData.APIEndpoint))
	cloned := *apiConfigData
	mutated := false
	if strings.Contains(endpoint, "/v1/chat/completions") {
		cloned.APIEndpoint = p.laoZhangGeminiDrawEndpoint()
		cloned.Method = "POST"
		cloned.BodyTemplate = getGeminiDrawBodyTemplate(hasImage)
		mutated = true
		log.Printf("[AITaskProcessor] 检测到数据库 ai_draw 主配置误用了 chat/completions，已在运行时切换为 generateContent 主接口")
	}
	endpoint = strings.ToLower(strings.TrimSpace(cloned.APIEndpoint))
	bodyTemplate := strings.ToLower(cloned.BodyTemplate)
	if !strings.Contains(endpoint, "gemini-3-pro-image-preview:generatecontent") {
		if mutated {
			return &cloned
		}
		return apiConfigData
	}
	if hasImage && !strings.Contains(bodyTemplate, "inline_data") && !strings.Contains(bodyTemplate, "{{image}}") && !strings.Contains(bodyTemplate, "{{image_url}}") {
		cloned.BodyTemplate = getGeminiDrawBodyTemplate(true)
		mutated = true
		log.Printf("[AITaskProcessor] 检测到数据库 ai_draw 配置仍为纯文字模板，已在运行时切换为带参考图模板")
	}
	if !hasImage && strings.Contains(bodyTemplate, "\"messages\"") {
		cloned.BodyTemplate = getGeminiDrawBodyTemplate(false)
		mutated = true
		log.Printf("[AITaskProcessor] 检测到数据库 ai_draw 请求体仍为聊天模板，已在运行时切换为 Gemini 生图模板")
	}
	if mutated {
		return &cloned
	}
	return apiConfigData
}

func (p *AITaskProcessor) applyRuntimeAIDrawProviderDefaults(apiConfigData *AIAPIConfigData, taskType string, hasImage bool) *AIAPIConfigData {
	if apiConfigData == nil || taskType != "ai_draw" {
		return apiConfigData
	}
	providerCode := strings.ToLower(strings.TrimSpace(apiConfigData.ProviderCode))
	protocolType := strings.ToLower(strings.TrimSpace(apiConfigData.ProtocolType))
	endpoint := strings.ToLower(strings.TrimSpace(apiConfigData.APIEndpoint))
	if providerCode == "" {
		if protocolType == "toapis_async" || strings.Contains(endpoint, "toapis.com") {
			providerCode = "toapis"
		} else {
			providerCode = "gpt-image-2-vip"
		}
	}

	cloned := *apiConfigData
	switch providerCode {
	case "gpt-image-2-vip", "gpt-image-2-web":
		if !p.configuredImageChain() {
			web := p.imageConfigFor(config.LaoZhangWebImageModel, hasImage)
			web.EnablePromptOptimization = apiConfigData.EnablePromptOptimization
			return web
		}
		cloned.ProviderCode = "gpt-image-2-vip"
		cloned.ProviderName = "GPT-Image-2 VIP"
		cloned.ProtocolType = "openai_image_sync"
		cloned.APIEndpoint = p.laoZhangImageGenerationEndpoint()
		cloned.Method = "POST"
		cloned.APIKey = p.getLaoZhangAPIKey()
		cloned.APIKeyLocation = "header_bearer"
		cloned.APIKeyName = "Authorization"
		cloned.Headers = `{"Content-Type": "application/json"}`
		cloned.BodyTemplate = getLaoZhangGPTImage2VipDrawBodyTemplate(p.laoZhangImageModel(), p.laoZhangImageQuality(), hasImage)
	case "toapis":
		cloned.ProviderCode = "toapis"
		cloned.ProviderName = "ToAPIs"
		cloned.ProtocolType = "toapis_async"
		cloned.APIEndpoint = toapisImageGenerationEndpoint
		cloned.Method = "POST"
		cloned.APIKey = p.getToAPIsAPIKey()
		cloned.APIKeyLocation = "header_bearer"
		cloned.APIKeyName = "Authorization"
		cloned.Headers = `{"Content-Type": "application/json"}`
		cloned.BodyTemplate = getToAPIsGeminiProDrawBodyTemplate()
	case "laozhang":
		cloned.ProviderCode = "laozhang"
		cloned.ProviderName = "老张 API"
		cloned.ProtocolType = "gemini_sync"
		cloned.APIEndpoint = p.laoZhangGeminiDrawEndpoint()
		cloned.Method = "POST"
		cloned.APIKey = p.getLaoZhangAPIKey()
		cloned.APIKeyLocation = "header_bearer"
		cloned.APIKeyName = "Authorization"
		cloned.Headers = `{"Content-Type": "application/json"}`
		cloned.BodyTemplate = getGeminiDrawBodyTemplate(hasImage)
	default:
		return apiConfigData
	}
	return &cloned
}

func getGeminiDrawBodyTemplate(hasImage bool) string {
	if hasImage {
		return `{
  "contents": [{
    "parts": [
      { "text": "{{prompt}}" },
      { "inline_data": { "mime_type": "{{image_mime_type}}", "data": "{{image}}" } }
    ]
  }],
  "generationConfig": {
    "responseModalities": ["IMAGE"],
    "imageConfig": {
      "aspectRatio": "{{aspect_ratio}}",
      "imageSize": "{{image_size}}"
    }
  }
}`
	}
	return `{
  "contents": [{
    "parts": [
      { "text": "{{prompt}}" }
    ]
  }],
  "generationConfig": {
    "responseModalities": ["IMAGE"],
    "imageConfig": {
      "aspectRatio": "{{aspect_ratio}}",
      "imageSize": "{{image_size}}"
    }
  }
}`
}

func getGeminiFlashDrawBodyTemplate(hasImage bool) string {
	return getGeminiDrawBodyTemplate(hasImage)
}

func getToAPIsGeminiProDrawBodyTemplate() string {
	return `{"model":"gemini-3-pro-image-preview","prompt":"{{prompt}}","size":"{{aspect_ratio}}","n":1,"metadata":{"resolution":"{{image_size}}"}}`
}

func getToAPIsGeminiFlashDrawBodyTemplate() string {
	return `{"model":"gemini-3.1-flash-image-preview","prompt":"{{prompt}}","size":"{{aspect_ratio}}","n":1,"metadata":{"resolution":"{{image_size}}"}}`
}

func getLaoZhangGPTImageDrawBodyTemplate(name, quality string, refs bool) string {
	if strings.TrimSpace(name) == "" {
		name = config.LaoZhangWebImageModel
	}
	if strings.TrimSpace(name) == config.LaoZhangWebImageModel {
		quality = ""
	}
	return getLaoZhangGPTImage2VipDrawBodyTemplate(name, quality, refs)
}

func getLaoZhangGPTImage2VipDrawBodyTemplate(model, quality string, hasImage bool) string {
	model = strings.TrimSpace(model)
	if model == "" {
		model = defaultLaoZhangImageModel
	}
	// quality 为空串时不注入该字段（模型按 auto 自选），非空则显式指定渲染档位
	qualityField := ""
	if q := strings.TrimSpace(quality); q != "" {
		qualityField = fmt.Sprintf(`,"quality":%q`, q)
	}
	if hasImage {
		return fmt.Sprintf(`{"model":%q,"prompt":"{{prompt}}","image":"{{image_url}}","size":"{{image_size}}"%s,"n":1}`, model, qualityField)
	}
	return fmt.Sprintf(`{"model":%q,"prompt":"{{prompt}}","size":"{{image_size}}"%s,"n":1}`, model, qualityField)
}

func getToAPIsGPTImage2DrawBodyTemplate() string {
	return `{"model":"gpt-image-2","prompt":"{{prompt}}","size":"{{image_size}}","response_format":"url","n":1}`
}

func getToAPIsSeedreamDrawBodyTemplate() string {
	return `{"model":"seedream-4-5-251128","prompt":"{{prompt}}","sequential_image_generation":"disabled","response_format":"url","size":"{{image_size}}","stream":false,"watermark":false}`
}

func getLaoZhangSeedreamDrawBodyTemplate(hasImage bool) string {
	if hasImage {
		return `{"model":"seedream-4-5-251128","prompt":"{{prompt}}","image":"{{image_url}}","sequential_image_generation":"disabled","response_format":"b64_json","size":"{{image_size}}","stream":false,"watermark":false}`
	}
	return `{"model":"seedream-4-5-251128","prompt":"{{prompt}}","sequential_image_generation":"disabled","response_format":"b64_json","size":"{{image_size}}","stream":false,"watermark":false}`
}

// getHardcodedAIConfig 获取硬编码的AI配置（当数据库中没有配置时使用）
func (p *AITaskProcessor) getHardcodedAIConfig(taskType string, hasImage bool) *AIAPIConfigData {
	// 从配置中获取老张平台 API Key
	apiKey := p.getLaoZhangAPIKey()
	if apiKey != "" {
		log.Printf("[AITaskProcessor] 使用环境配置中的 API Key")
	} else {
		log.Printf("[AITaskProcessor] 当前未配置 LAOZHANG_API_KEY，将按无 Key 方式请求")
	}

	if taskType == "ai_draw" {
		return p.applyRuntimeAIDrawProviderDefaults(&AIAPIConfigData{TaskType: taskType, ProviderCode: "gpt-image-2-web"}, taskType, hasImage)
	} else if taskType == "ai_chat" {
		// AI聊天配置（仍使用 chat/completions）
		log.Printf("[AITaskProcessor] 使用硬编码配置: AI聊天")
		return &AIAPIConfigData{
			TaskType:       "ai_chat",
			ProviderCode:   "default",
			ProviderName:   "默认聊天接口",
			ProtocolType:   "chat_sync",
			APIEndpoint:    "https://api.laozhang.ai/v1/chat/completions",
			Method:         "POST",
			APIKey:         apiKey,
			APIKeyLocation: "header_bearer",
			APIKeyName:     "Authorization",
			Headers:        `{"Content-Type": "application/json"}`,
			BodyTemplate:   `{"model":"gemini-3-pro-image-preview","stream":false,"messages":[{"role":"user","content":"{{prompt}}"}]}`,
		}
	}

	return nil
}

func (p *AITaskProcessor) getFallbackAIConfigs(taskType string, hasImage bool, primaryConfig *AIAPIConfigData) []*AIAPIConfigData {
	if taskType != "ai_draw" {
		return nil
	}

	if isToAPIsAsyncConfig(primaryConfig) {
		return p.getToAPIsFallbackAIConfigs(primaryConfig)
	}

	if !p.configuredImageChain() {
		return nil
	}
	apiKey := p.getLaoZhangAPIKey()
	fallbacks := make([]*AIAPIConfigData, 0, 3)
	if isGPTImage2VipConfig(primaryConfig) && resolveConfiguredModel(primaryConfig) == config.LaoZhangConfiguredWebImageModel {
		previous := cloneAIAPIConfigData(primaryConfig)
		previous.ProviderName = "GPT Image 2.5 Sunburst VIP"
		previous.APIKey = apiKey
		previous.BodyTemplate = getLaoZhangGPTImage2VipDrawBodyTemplate(config.LaoZhangVIPFallbackImageModel, p.laoZhangImageQuality(), hasImage)
		fallbacks = append(fallbacks, previous)
	}
	fallbacks = append(fallbacks, &AIAPIConfigData{
		TaskType:       "ai_draw",
		ProviderCode:   "laozhang",
		ProviderName:   "Gemini 3 Pro Image fallback",
		ProtocolType:   "gemini_sync",
		APIEndpoint:    p.laoZhangGeminiDrawEndpoint(),
		Method:         "POST",
		APIKey:         apiKey,
		APIKeyLocation: "header_bearer",
		APIKeyName:     "Authorization",
		Headers:        `{"Content-Type": "application/json"}`,
		BodyTemplate:   getGeminiDrawBodyTemplate(hasImage),
	})
	fallbacks = append(fallbacks, &AIAPIConfigData{
		TaskType:       "ai_draw",
		ProviderCode:   "laozhang",
		ProviderName:   "Seedream 4.5 second fallback",
		ProtocolType:   "openai_image_sync",
		APIEndpoint:    p.laoZhangImageGenerationEndpoint(),
		Method:         "POST",
		APIKey:         apiKey,
		APIKeyLocation: "header_bearer",
		APIKeyName:     "Authorization",
		Headers:        `{"Content-Type": "application/json"}`,
		BodyTemplate:   getLaoZhangSeedreamDrawBodyTemplate(hasImage),
	})

	return fallbacks
}

func (p *AITaskProcessor) getToAPIsFallbackAIConfigs(primaryConfig *AIAPIConfigData) []*AIAPIConfigData {
	if primaryConfig == nil {
		return nil
	}
	primaryModel := strings.ToLower(strings.TrimSpace(resolveConfiguredModel(primaryConfig)))
	fallbacks := make([]*AIAPIConfigData, 0, 2)
	candidates := []struct {
		providerName string
		bodyTemplate string
	}{
		{"ToAPIs GPT-Image-2 fallback", getToAPIsGPTImage2DrawBodyTemplate()},
		{"ToAPIs Gemini 3.1 Flash second fallback", getToAPIsGeminiFlashDrawBodyTemplate()},
	}
	for _, candidate := range candidates {
		fallback := cloneToAPIsFallbackConfig(primaryConfig, candidate.providerName, candidate.bodyTemplate)
		if fallback == nil {
			continue
		}
		if primaryModel != "" && strings.ToLower(strings.TrimSpace(resolveConfiguredModel(fallback))) == primaryModel {
			continue
		}
		fallbacks = append(fallbacks, fallback)
	}
	return fallbacks
}

func cloneToAPIsFallbackConfig(primaryConfig *AIAPIConfigData, providerName string, bodyTemplate string) *AIAPIConfigData {
	fallback := cloneAIAPIConfigData(primaryConfig)
	if fallback == nil {
		return nil
	}
	fallback.ProviderCode = "toapis"
	fallback.ProviderName = providerName
	fallback.ProtocolType = "toapis_async"
	if strings.TrimSpace(fallback.APIEndpoint) == "" {
		fallback.APIEndpoint = toapisImageGenerationEndpoint
	}
	fallback.BodyTemplate = bodyTemplate
	return fallback
}

func (p *AITaskProcessor) getLaoZhangAPIKey() string {
	if p.cfg == nil {
		return ""
	}
	apiKey := strings.TrimSpace(p.cfg.AI.LaoZhangAPIKey)
	if apiKey == "" {
		log.Printf("[AITaskProcessor] ⚠ 未配置 LAOZHANG_API_KEY")
	}
	return apiKey
}

func (p *AITaskProcessor) laoZhangImageBaseURL() string {
	if p.cfg == nil {
		return defaultLaoZhangImageBaseURL
	}
	baseURL := strings.TrimRight(strings.TrimSpace(p.cfg.AI.LaoZhangImageBaseURL), "/")
	if baseURL == "" {
		return defaultLaoZhangImageBaseURL
	}
	return baseURL
}

func (p *AITaskProcessor) laoZhangImageModel() string {
	if p.cfg == nil || strings.TrimSpace(p.cfg.AI.LaoZhangImageModel) == "" {
		return defaultLaoZhangImageModel
	}
	return strings.TrimSpace(p.cfg.AI.LaoZhangImageModel)
}

// laoZhangImageQuality 返回生图渲染质量档位；未配置或非法值回退 high。
// 不传 quality 时模型按 auto 自选，质量不可控，故显式注入。
func (p *AITaskProcessor) laoZhangImageQuality() string {
	quality := ""
	if p.cfg != nil {
		quality = strings.TrimSpace(p.cfg.AI.LaoZhangImageQuality)
	}
	if p.laoZhangImageModel() == "gpt-image-2-vip" && (quality == "xhigh" || quality == "max") {
		return defaultLaoZhangImageQuality
	}
	if laoZhangImageQualityLevels[quality] {
		return quality
	}
	return defaultLaoZhangImageQuality
}

func (p *AITaskProcessor) laoZhangImageGenerationEndpoint() string {
	return p.laoZhangImageBaseURL() + "/v1/images/generations"
}

func (p *AITaskProcessor) laoZhangGeminiDrawEndpoint() string {
	return p.laoZhangImageBaseURL() + "/v1beta/models/gemini-3-pro-image-preview:generateContent"
}

func (p *AITaskProcessor) getToAPIsAPIKey() string {
	if p.cfg == nil {
		return ""
	}
	apiKey := strings.TrimSpace(p.cfg.AI.ToAPIsAPIKey)
	if apiKey == "" {
		log.Printf("[AITaskProcessor] ⚠ 未配置 TOAPIS_API_KEY")
	}
	return apiKey
}

func getRequestedGenerateCountFromTask(task *model.AITask) int64 {
	if task == nil || strings.TrimSpace(task.RequestPayload) == "" {
		return 1
	}
	var requestBody map[string]interface{}
	if err := json.Unmarshal([]byte(task.RequestPayload), &requestBody); err != nil {
		return 1
	}
	if payload, ok := requestBody["payload"].(map[string]interface{}); ok {
		if value, exists := payload["generate_count"]; exists {
			return normalizeRequestedGenerateCount(value)
		}
	}
	value, ok := requestBody["generate_count"]
	if !ok {
		return 1
	}
	return normalizeRequestedGenerateCount(value)
}

func getGeneratedImageCountFromResult(result *AITaskResult) int64 {
	if result == nil {
		return 0
	}
	count := int64(len(result.ResultURLs))
	if count > 0 {
		return count
	}
	if strings.TrimSpace(result.ResultURL) != "" {
		return 1
	}
	return 0
}

// handleTaskResult 处理任务结果
func (p *AITaskProcessor) handleTaskResult(task *model.AITask, result *AITaskResult) {
	if task == nil || result == nil || p.drawService == nil || result.AgentOutcome == "unchanged" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	bound, err := p.drawService.store.GetByTaskNo(ctx, task.TaskNo)
	if err != nil || bound == nil {
		log.Printf("[AITaskProcessor] settlement lookup unavailable: task=%s", task.TaskNo)
		return
	}
	requested := bound.RequestedCount
	if requested < 1 {
		requested = 1
	}
	generated := getGeneratedImageCountFromResult(result)
	status, code := "failed", "generation_failed"
	payload := map[string]interface{}{"duration": result.Duration.Milliseconds(), "requested_count": requested}
	safeMessage := safeerror.SanitizeAIGenerationError(result.Error)
	if bound.AgentRunID != nil {
		status = result.AgentOutcome
		if status != "success" && status != "failed" && status != "uncertain" {
			status = "uncertain"
		}
		code = result.AgentErrorCode
		safeMessage = "绘图任务暂未完成，请稍后查看"
		generated = 0
		if result.AgentManifest != nil {
			payload["agent_storage"] = result.AgentManifest
			for _, item := range result.AgentManifest.Images {
				if item.Preview != nil {
					generated++
				}
			}
		}
		if model.ValidAgentDrawExternalID(result.ExternalTaskID) {
			payload["external_task_id"] = result.ExternalTaskID
			if len(result.agentReceiptIDs) > 1 {
				payload["external_task_ids"] = result.agentReceiptIDs
			}
		}
		if len(result.ExternalStatus) <= 32 && model.ValidAgentDrawExternalID(result.ExternalStatus) {
			payload["external_status"] = result.ExternalStatus
		}
	} else {
		if result.Success {
			status, code = "success", ""
		}
		if task.Scene == "ai_chat_single" || task.Scene == "ai_chat_multi" || task.Scene == "building_code_chat" {
			generated = 0
			if result.Success {
				generated = 1
			}
		}
		if generated > requested {
			generated = requested
		}
		if len(result.pendingImageSlots) > 0 {
			status, code = "uncertain", "provider_outcome_unknown"
			safeMessage = "部分生图结果待核对，请勿重复提交"
			payload["pending_image_slots"] = result.pendingImageSlots
			payload["image_review_pending"] = true
		}
		if len(result.ImageModels) > 0 {
			payload["image_models"] = result.ImageModels
		}
		payload["url"], payload["url_raw"] = result.ResultURL, result.ResultURLRaw
		if len(result.ResultURLs) > 0 {
			payload["images"] = result.ResultURLs
		}
		if len(result.ResultURLsRaw) > 0 {
			payload["raw_images"] = result.ResultURLsRaw
		}
		if result.ThumbnailURL != "" {
			payload["thumbnail_url"] = result.ThumbnailURL
		}
		if len(result.ThumbnailURLs) > 0 {
			payload["thumbnail_urls"] = result.ThumbnailURLs
		}
		meta := map[string]interface{}{
			"used_model": result.UsedModel, "api_endpoint": safeDrawEndpoint(result.APIEndpoint),
			"provider_code": result.ProviderCode, "provider_name": result.ProviderName, "protocol_type": result.ProtocolType,
			"external_task_id": result.ExternalTaskID, "external_status": result.ExternalStatus,
			"attempted_models": result.AttemptedModels,
		}
		if len(result.imageTaskIDs) > 1 {
			meta["external_task_ids"] = result.imageTaskIDs
		}
		payload["execution_meta"] = meta
	}
	if status == "success" {
		code, safeMessage = "", ""
	}
	payload["generated_count"] = generated
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	input := model.AIDrawSettlement{TaskNo: task.TaskNo, Status: status, GeneratedCount: generated, ResultPayload: encoded,
		ErrorCode: code, ErrorMessage: safeMessage, UsedModel: result.UsedModel, APIEndpoint: safeDrawEndpoint(result.APIEndpoint),
		ProviderCode: result.ProviderCode, APICost: drawSettlementCostFen(bound, result.UsedModel, generated), PreDispatchFailure: result.PreDispatchFailure}
	if bound.AgentRunID == nil && int64(len(result.ImageModels)) == generated {
		input.APICost = imageTaskEstimateFen(result, generated, result.ImageQuality, result.ImageReferenceCount)
	}
	// Retrying this immutable settlement is safe; a provider request is never
	// retried here. The store atomically updates the task, wallet and ledger.
	for attempt := 0; attempt < 3; attempt++ {
		_, err = p.drawService.Settle(ctx, input)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		log.Printf("[AITaskProcessor] settlement unavailable: task=%s", task.TaskNo)
		return
	}
	if status == "success" && bound.AgentRunID == nil {
		p.maybeSampleContentForAudit(task, result, generated)
	}
}

func safeDrawEndpoint(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

// ProcessSingleTask 立即处理单个任务（用于测试或手动触发）
func (p *AITaskProcessor) ProcessSingleTask(taskNo string) error {
	task, err := p.taskModel.GetByTaskNo(taskNo)
	if err != nil {
		return err
	}
	return p.submitTask(task)
}

var (
	globalAITaskProcessor *AITaskProcessor
	processorOnce         sync.Once
)

// maybeSampleContentForAudit 内容抽检（4a）：成功结果按设置比例随机抽入审核队列。
// fail-soft：任何失败只记日志，绝不影响任务结果；抽检不拦截用户侧结果。
func (p *AITaskProcessor) maybeSampleContentForAudit(task *model.AITask, result *AITaskResult, generatedCount int64) {
	if p.contentAuditModel == nil || p.opsSettingsModel == nil || result == nil {
		return
	}
	settings, err := p.opsSettingsModel.Get()
	if err != nil || settings == nil {
		settings = model.DefaultAIOpsSettings()
	}
	if !model.AIContentAuditSampled(settings.AuditEnabled, settings.AuditSampleRate, rand.Float64()) {
		return
	}
	resultURL := strings.TrimSpace(result.ResultURL)
	if resultURL == "" && len(result.ResultURLs) > 0 {
		resultURL = strings.TrimSpace(result.ResultURLs[0])
	}
	if resultURL == "" {
		return
	}
	if err := p.contentAuditModel.Create(&model.AIContentAudit{
		TaskNo:    task.TaskNo,
		TaskType:  "image",
		UserID:    task.UserID,
		Scene:     task.Scene,
		Model:     result.UsedModel,
		ResultURL: resultURL,
	}); err != nil {
		log.Printf("[AITaskProcessor] ⚠ 内容抽检入队失败（不影响任务结果）: TaskNo=%s, err=%v", task.TaskNo, err)
	}
}

// InitAITaskProcessor 初始化全局AI任务处理器
func InitAITaskProcessor(
	taskModel *model.AITaskModel,
	apiConfigModel *model.AIAPIConfigModel,
	userModel *model.UserRedisModel,
	stoneRecordModel *model.StoneRecordModel,
	supportTicketModel *model.SupportTicketModel,
	opsSettingsModel *model.AIOpsSettingsModel,
	contentAuditModel *model.AIContentAuditModel,
	requestPool *RequestPool,
	cfg *config.Config,
	resolvers ...PrivateReferenceResolver,
) *AITaskProcessor {
	processorOnce.Do(func() {
		globalAITaskProcessor = NewAITaskProcessor(taskModel, apiConfigModel, userModel, stoneRecordModel, supportTicketModel, opsSettingsModel, contentAuditModel, requestPool, cfg)
		if len(resolvers) > 0 {
			globalAITaskProcessor.SetPrivateReferenceResolver(resolvers[0])
		}
		globalAITaskProcessor.Start()
	})
	return globalAITaskProcessor
}

// GetAITaskProcessor 获取全局AI任务处理器
func GetAITaskProcessor() *AITaskProcessor {
	return globalAITaskProcessor
}
