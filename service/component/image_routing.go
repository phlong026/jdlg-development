package component

import (
	"context"
	"strconv"
	"strings"
	"time"

	"service/config"
)

const (
	agentWebImageModel = config.LaoZhangWebImageModel
	nanoBanana21       = "gemini-nano-banana-2.1"
	nanoBanana3        = "gemini-nano-banana-3"
	sunburst26         = "gpt-image-2.6-sunburst"
)

type ImageRouteInfo struct {
	Quality        string `json:"quality"`
	Agent          bool   `json:"agent"`
	Primary        string `json:"primary"`
	Secondary      string `json:"secondary"`
	Manual         string `json:"manual"`
	RolloutPercent int    `json:"rollout_percent"`
	LegacyModel    string `json:"legacy_model"`
}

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

func imageRouteFor(quality string, agent bool) ImageRouteInfo {
	// 老部署的灰度比例和备用模型可能指向 VIP。两种入口只按分辨率选模。
	route := ImageRouteInfo{Quality: "2K", Agent: agent, Primary: config.LaoZhangWebImageModel, RolloutPercent: 100}
	if quality == "4K" {
		route.Quality, route.Primary = "4K", nanoBanana3
	}
	return route
}

func ImageRoutes() []ImageRouteInfo {
	return []ImageRouteInfo{imageRouteFor("2K", false), imageRouteFor("4K", false), imageRouteFor("2K", true), imageRouteFor("4K", true)}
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
	case config.LaoZhangWebImageModel:
		cfg.ProviderCode = "gpt-image-2-web"
		cfg.BodyTemplate = getLaoZhangGPTImageDrawBodyTemplate(name, "", refs)
	default:
		return nil
	}
	return cfg
}

func (p *AITaskProcessor) configuredImageChain() bool {
	return p != nil && p.cfg != nil && p.cfg.AI.LaoZhangConfiguredChain
}

// Only a server-side opt-in may select the configured plan. Legacy model
// overrides in DB records and request payloads cannot enable a paid retry.
func (p *AITaskProcessor) resolveImagePlan(primary *AIAPIConfigData, refs, agent bool, payload map[string]interface{}) (*AIAPIConfigData, []*AIAPIConfigData) {
	if !isLaoZhangImageRoute(primary) {
		if primary != nil && !agent && p.configuredImageChain() && isToAPIsAsyncConfig(primary) {
			return primary, p.getToAPIsFallbackAIConfigs(primary)
		}
		return primary, nil
	}
	// Do not send private inputs to an untrusted destination even if the
	// deployment key would be stripped from the request.
	if config.LaoZhangEnvKey(p.laoZhangImageGenerationEndpoint(), "configured") == "" {
		return nil, nil
	}
	if !agent && p.configuredImageChain() {
		return primary, p.getFallbackAIConfigs("ai_draw", refs, primary)
	}
	route := imageRouteFor(imageTaskQuality(payload), agent)
	first := p.imageConfigFor(route.Primary, refs)
	if first != nil {
		first.EnablePromptOptimization = primary.EnablePromptOptimization
	}
	return first, nil
}
