package component

import (
	"testing"

	"service/config"
)

func TestImageRoutePolicyRejectsStaleVIPDefaults(t *testing.T) {
	t.Cleanup(func() { config.Init() })
	t.Setenv("LAOZHANG_API_KEY", "fixture")
	t.Setenv("LAOZHANG_IMAGE_BASE_URL", "")
	t.Setenv("LAOZHANG_IMAGE_MODEL", "gpt-image-2.6-web")
	t.Setenv("LAOZHANG_IMAGE_QUALITY", "high")
	for _, policy := range []string{"", "fixed", "unknown", "CONFIGURED", " configured ", "true"} {
		t.Setenv("LAOZHANG_IMAGE_ROUTE_POLICY", policy)
		p := &AITaskProcessor{cfg: config.Init()}
		for _, refs := range []bool{false, true} {
			primary := p.getHardcodedAIConfig("ai_draw", refs)
			legacy := p.applyRuntimeAIDrawProviderDefaults(&AIAPIConfigData{TaskType: "ai_draw", ProviderCode: "gpt-image-2-vip", APIKey: "stale", APIEndpoint: laoZhangImageGenerationEndpoint}, "ai_draw", refs)
			for _, first := range []*AIAPIConfigData{primary, legacy} {
				if model := resolveConfiguredModel(first); model != "gpt-image-2.5-web" || first.ProviderCode != "gpt-image-2-web" || first.APIKey != "fixture" {
					t.Errorf("policy=%q refs=%t unexpected model %q and provider %q", policy, refs, model, first.ProviderCode)
				}
				if len(p.getFallbackAIConfigs("ai_draw", refs, first)) > 0 {
					t.Errorf("policy=%q refs=%t stale fallback enabled", policy, refs)
				}
			}
		}
	}
}

func TestImageExplicitRoutePolicyNeverChangesAgent(t *testing.T) {
	t.Cleanup(func() { config.Init() })
	t.Setenv("LAOZHANG_IMAGE_ROUTE_POLICY", "configured")
	t.Setenv("LAOZHANG_IMAGE_MODEL", "gpt-image-2.6-web")
	t.Setenv("LAOZHANG_IMAGE_BASE_URL", "")
	t.Setenv("LAOZHANG_API_KEY", "fixture")
	p := &AITaskProcessor{cfg: config.Init()}
	for _, refs := range []bool{false, true} {
		for quality, want := range map[string]string{"hd": "gpt-image-2.5-web", "uhd": "gemini-nano-banana-3"} {
			primary := p.getHardcodedAIConfig("ai_draw", refs)
			payload := map[string]any{"quality": quality, "model": "gpt-image-2-vip", "image_route_policy": "configured"}
			agent, backups := p.resolveImagePlan(primary, refs, true, payload)
			if resolveConfiguredModel(agent) != want || len(backups) != 0 {
				t.Errorf("assistant must use a single %s call", want)
			}
			normal, backups := p.resolveImagePlan(primary, refs, false, payload)
			if resolveConfiguredModel(normal) != "gpt-image-2.6-web" || len(backups) != 3 || resolveConfiguredModel(backups[0]) != "gpt-image-2.5-sunburst-vip" {
				t.Error("explicit route lost its configured ordering")
			}
		}
	}
}
