package component

import (
	"context"
	"strconv"
	"strings"
	"time"

	"service/config"
)

const (
	agentWebImageModel = "gpt-image-2.5-web"
	nanoBanana21       = "gemini-nano-banana-2.1"
	nanoBanana3        = "gemini-nano-banana-3"
	sunburst26         = "gpt-image-2.6-sunburst"
)

func imageTaskQuality(payload map[string]interface{}) string {
	size := strings.ToUpper(GetImageSizeFromPayload(payload))
	switch size {
	case "4K", "UHD":
		return "4K"
	case "1K", "STANDARD":
		return "1K"
	}
	if w, h, ok := strings.Cut(size, "X"); ok {
		width, e1 := strconv.Atoi(w)
		height, e2 := strconv.Atoi(h)
		if e1 == nil && e2 == nil && width > 0 && height > 0 && max(width, height) >= 3840 {
			return "4K"
		}
	}
	return "2K"
}

func imageAttemptTimeout(quality string, refs int) time.Duration {
	if quality == "4K" || refs > 1 {
		return 540 * time.Second
	}
	return 300 * time.Second
}

// Do not start a generation without a full five-minute window plus storage time.
func hasImageAttemptBudget(ctx context.Context) bool {
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	deadline, ok := ctx.Deadline()
	return !ok || time.Until(deadline) >= 330*time.Second
}

func isLaoZhangImageRoute(cfg *AIAPIConfigData) bool {
	if cfg == nil || (cfg.TaskType != "" && cfg.TaskType != "ai_draw") || isToAPIsAsyncConfig(cfg) || isRunningHubAsyncConfig(cfg) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ProviderCode)) {
	case "gpt-image-2-web", "gpt-image-2-vip", "laozhang":
		return true
	case "", "default":
		return config.LaoZhangEnvKey(cfg.APIEndpoint, "configured") != ""
	}
	return false
}

func (p *AITaskProcessor) imageConfigFor(name string, refs bool) *AIAPIConfigData {
	cfg := &AIAPIConfigData{TaskType: "ai_draw", ProviderName: name, ProviderCode: "laozhang", ProtocolType: "openai_image_sync", Method: "POST",
		APIEndpoint: p.laoZhangImageGenerationEndpoint(), APIKey: p.getLaoZhangAPIKey(), APIKeyLocation: "header_bearer", APIKeyName: "Authorization", Headers: `{"Content-Type":"application/json"}`}
	cfg.APIKey = config.LaoZhangEnvKey(cfg.APIEndpoint, cfg.APIKey)
	switch name {
	case nanoBanana21, nanoBanana3:
		cfg.ProtocolType = "gemini_sync"
		cfg.APIEndpoint = p.laoZhangImageBaseURL() + "/v1beta/models/" + name + ":generateContent"
		cfg.BodyTemplate = getGeminiDrawBodyTemplate(refs)
	case agentWebImageModel:
		cfg.ProviderCode = "gpt-image-2-web"
		cfg.BodyTemplate = getLaoZhangGPTImage2VipDrawBodyTemplate(name, "", refs)
	default:
		return nil
	}
	return cfg
}

func (p *AITaskProcessor) resolveAgentImagePlan(primary *AIAPIConfigData, refs bool, payload map[string]interface{}) *AIAPIConfigData {
	if !isLaoZhangImageRoute(primary) {
		return primary
	}
	// A stripped key alone would still leave private reference images exposed.
	if config.LaoZhangEnvKey(p.laoZhangImageGenerationEndpoint(), "configured") == "" {
		return nil
	}
	name := agentWebImageModel
	if imageTaskQuality(payload) == "4K" {
		name = nanoBanana3
	}
	first := p.imageConfigFor(name, refs)
	first.EnablePromptOptimization = primary.EnablePromptOptimization
	return first
}
