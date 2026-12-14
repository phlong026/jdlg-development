package component

import (
	"context"
	"hash/crc32"
	"os"
	"strconv"
	"strings"
	"time"

	"service/config"
)

const (
	nanoBanana21 = "gemini-nano-banana-2.1"
	nanoBanana3  = "gemini-nano-banana-3"
	sunburst26   = "gpt-image-2.6-sunburst"
	seedream55   = "seedream-5-5-261028"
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
	case "gpt-image-2-vip", "laozhang":
		return true
	case "", "default":
		return config.LaoZhangEnvKey(cfg.APIEndpoint, "configured") != ""
	}
	return false
}

func imageRouteFor(quality string, agent bool) ImageRouteInfo {
	route := ImageRouteInfo{Quality: "2K", Agent: agent, Primary: config.LaoZhangWebImageModel, Secondary: nanoBanana3, Manual: seedream55, LegacyModel: sunburst26, RolloutPercent: 100}
	if quality == "4K" {
		route.Quality = "4K"
		route.Primary = nanoBanana3
		route.Secondary = nanoBanana21
		route.Manual = sunburst26
	}
	prefix := "LAOZHANG_IMAGE_"
	if agent {
		prefix = "LAOZHANG_AGENT_IMAGE_"
		if quality == "4K" {
			route.Primary = nanoBanana21
		}
		route.Secondary = ""
		route.Manual = ""
	}
	prefix += route.Quality + "_"
	// A request payload cannot nominate a provider. Web is never a 4K target.
	selected := strings.TrimSpace(os.Getenv(prefix + "MODEL"))
	switch selected {
	case nanoBanana21, nanoBanana3, sunburst26:
		route.Primary = selected
	case config.LaoZhangWebImageModel:
		if route.Quality != "4K" {
			route.Primary = selected
		}
	case seedream55:
		if !agent && route.Quality == "2K" {
			route.Primary = selected
		}
	}
	if !agent {
		switch secondary := strings.TrimSpace(os.Getenv(prefix + "SECONDARY")); secondary {
		case "off":
			route.Secondary = ""
		case nanoBanana21, nanoBanana3:
			route.Secondary = secondary
		}
		if route.Primary == route.Secondary {
			route.Secondary = ""
		}
		if route.Primary == route.Manual {
			route.Manual = ""
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(prefix + "PERCENT"))); err == nil && n >= 0 && n <= 100 {
		route.RolloutPercent = n
	}
	if old := strings.TrimSpace(os.Getenv("LAOZHANG_IMAGE_MODEL")); old == config.LaoZhangVIPFallbackImageModel || old == "gpt-image-2.6-sunburst-vip" {
		route.LegacyModel = old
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
	case seedream55:
		cfg.BodyTemplate = strings.ReplaceAll(getLaoZhangSeedreamDrawBodyTemplate(refs), "seedream-4-5-251128", seedream55)
	default:
		cfg.ProviderCode = "gpt-image-2-vip"
		cfg.BodyTemplate = getLaoZhangGPTImage2VipDrawBodyTemplate(name, p.laoZhangImageQuality(), refs)
	}
	return cfg
}

func (p *AITaskProcessor) resolveImagePlan(primary *AIAPIConfigData, refs, agent bool, payload map[string]interface{}, no string) (*AIAPIConfigData, []*AIAPIConfigData) {
	if !isLaoZhangImageRoute(primary) {
		return primary, nil
	}
	// Do not send private inputs to an untrusted destination even if the
	// deployment key would be stripped from the request.
	if config.LaoZhangEnvKey(p.laoZhangImageGenerationEndpoint(), "configured") == "" {
		return nil, nil
	}
	route := imageRouteFor(imageTaskQuality(payload), agent)
	// Keep every slot of a task on the same rollout cohort.
	if int(crc32.ChecksumIEEE([]byte(no))%100) >= route.RolloutPercent {
		return p.imageConfigFor(route.LegacyModel, refs), nil
	}
	first := p.imageConfigFor(route.Primary, refs)
	first.EnablePromptOptimization = primary.EnablePromptOptimization
	if route.Secondary == "" {
		return first, nil
	}
	return first, []*AIAPIConfigData{p.imageConfigFor(route.Secondary, refs)}
}
