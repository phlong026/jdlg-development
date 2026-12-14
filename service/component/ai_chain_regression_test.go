package component

import (
	"strings"
	"testing"

	"service/config"
)

// The Web model used to insert 2.5 VIP ahead of two more paid retries.
func TestLaoZhangWebOnlyAllowsOneNanoBananaFallback(t *testing.T) {
	p := &AITaskProcessor{cfg: &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "chain-key", LaoZhangImageModel: config.LaoZhangWebImageModel}}}
	for _, refs := range []bool{false, true} {
		primary, backups := p.resolveImagePlan(p.getHardcodedAIConfig("ai_draw", refs), refs, false, nil, "task")
		if len(backups) != 1 || resolveConfiguredModel(backups[0]) != nanoBanana3 || backups[0].ProtocolType != "gemini_sync" || backups[0].APIKey != "chain-key" || backups[0].APIKeyLocation != "header_bearer" || strings.Contains(backups[0].BodyTemplate, "inline_data") != refs {
			t.Fatal("unexpected fallback or reference template")
		}
		if resolveConfiguredModel(primary) != config.LaoZhangWebImageModel || strings.Contains(primary.BodyTemplate, `"quality"`) {
			t.Fatal("Web should omit unsupported quality field")
		}
		if strings.Contains(primary.BodyTemplate, "{{image_url}}") != refs {
			t.Fatal("Web reference presence changed")
		}
	}
}

// 非绘画任务不降级：聊天任务返回空链
func TestChatTaskHasNoFallbackRegression(t *testing.T) {
	primary := &AIAPIConfigData{TaskType: "ai_chat", ProviderCode: "default", ProtocolType: "chat_sync", APIEndpoint: "https://api.laozhang.ai/v1/chat/completions"}
	if got, fallbacks := (&AITaskProcessor{}).resolveImagePlan(primary, false, false, nil, "chat"); got != primary || fallbacks != nil {
		t.Fatalf("聊天任务不应有降级链，got %d 条", len(fallbacks))
	}
}

// 内置兜底配置：无 DB 配置时的主力行为
func TestHardcodedDrawConfigRegression(t *testing.T) {
	processor := NewAITaskProcessor(nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "regression-key"}})
	for _, hasImage := range []bool{true, false} {
		cfg := processor.getHardcodedAIConfig("ai_draw", hasImage)
		if cfg == nil {
			t.Fatalf("hasImage=%v 内置配置不应为空", hasImage)
		}
		if cfg.ProviderCode != "gpt-image-2-vip" {
			t.Errorf("hasImage=%v ProviderCode = %q, want gpt-image-2-vip", hasImage, cfg.ProviderCode)
		}
		if got := resolveConfiguredModel(cfg); got != "gpt-image-2-vip" {
			t.Errorf("hasImage=%v model = %q, want gpt-image-2-vip", hasImage, got)
		}
		if cfg.APIKey != "regression-key" {
			t.Errorf("内置配置未读取 LAOZHANG_API_KEY")
		}
		if hasImage && !strings.Contains(cfg.BodyTemplate, "image") {
			t.Errorf("图生图内置模板缺图片字段")
		}
	}
	chat := processor.getHardcodedAIConfig("ai_chat", false)
	if chat == nil {
		t.Fatal("聊天内置配置不应为空")
	}
	if chat.ProtocolType != "chat_sync" || !strings.Contains(chat.BodyTemplate, "messages") {
		t.Errorf("聊天内置配置应为 chat_sync + messages 模板, got %s / %s", chat.ProtocolType, chat.BodyTemplate)
	}
}

// ToAPIs 主链去重约定：备用模型不得与主力模型重复（详见 toapis_request_test.go 的既有用例，
// 此处补充"主力为非主流模型时两条备用都在"的场景，防止去重逻辑误杀）
func TestToAPIsFallbackDedupKeepsDistinctModelsRegression(t *testing.T) {
	primary := &AIAPIConfigData{
		TaskType:       "ai_draw",
		ProviderCode:   "toapis",
		ProviderName:   "ToAPIs",
		ProtocolType:   "toapis_async",
		APIEndpoint:    toapisImageGenerationEndpoint,
		Method:         "POST",
		APIKey:         "test-key",
		APIKeyLocation: "header_bearer",
		APIKeyName:     "Authorization",
		BodyTemplate:   `{"model":"seedream-4-5-251128","prompt":"{{prompt}}","size":"{{aspect_ratio}}","n":1}`,
	}
	fallbacks := (&AITaskProcessor{}).getToAPIsFallbackAIConfigs(primary)
	if len(fallbacks) != 2 {
		t.Fatalf("fallback count = %d, want 2（主力 seedream 时 gpt-image-2 与 flash 两条都应保留）", len(fallbacks))
	}
	first := resolveConfiguredModel(fallbacks[0])
	second := resolveConfiguredModel(fallbacks[1])
	if first == second {
		t.Fatalf("两条备用模型不应相同: %s", first)
	}
	if first != "gpt-image-2" {
		t.Errorf("备用1 = %q, want gpt-image-2（顺序约定）", first)
	}
	if second != "gemini-3.1-flash-image-preview" {
		t.Errorf("备用2 = %q, want gemini-3.1-flash-image-preview（顺序约定）", second)
	}
}
