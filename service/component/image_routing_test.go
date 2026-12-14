package component

import (
	"service/config"
	"strings"
	"testing"
)

func TestImageRouteByTier(t *testing.T) {
	// Production had both a legacy VIP model and 10% rollout overrides.
	t.Setenv("LAOZHANG_IMAGE_MODEL", "gpt-image-2.5-sunburst-vip")
	for _, prefix := range []string{"LAOZHANG_IMAGE_", "LAOZHANG_AGENT_IMAGE_"} {
		for _, tier := range []string{"2K_", "4K_"} {
			t.Setenv(prefix+tier+"PERCENT", "10")
			t.Setenv(prefix+tier+"MODEL", "gpt-image-2.6-web")
			t.Setenv(prefix+tier+"SECONDARY", "gemini-nano-banana-2.1")
		}
	}
	p := &AITaskProcessor{cfg: &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "fixture", LaoZhangImageModel: "gpt-image-2.5-sunburst-vip"}}}
	for _, agent := range []bool{false, true} {
		for _, refs := range []bool{true, false} {
			for _, tc := range []struct{ quality, model, provider string }{
				{"standard", "gpt-image-2.5-web", "gpt-image-2-web"},
				{"", "gpt-image-2.5-web", "gpt-image-2-web"},
				{"hd", "gpt-image-2.5-web", "gpt-image-2-web"},
				{"2K", "gpt-image-2.5-web", "gpt-image-2-web"},
				{"uhd", "gemini-nano-banana-3", "laozhang"},
				{"4K", "gemini-nano-banana-3", "laozhang"},
			} {
				for _, provider := range []string{"gpt-image-2-vip", "gpt-image-2-web", "laozhang"} {
					primary := &AIAPIConfigData{TaskType: "ai_draw", ProviderCode: provider, EnablePromptOptimization: true}
					payload := map[string]interface{}{"quality": tc.quality, "model": "gpt-image-2.6-sunburst-vip"}
					route, alts := p.resolveImagePlan(primary, refs, agent, payload)
					if got := resolveConfiguredModel(route); got != tc.model || route.ProviderCode != tc.provider || len(alts) != 0 || !route.EnablePromptOptimization || route.APIKey != "fixture" || route.APIKeyLocation != "header_bearer" {
						t.Fatalf("quality=%s agent=%t got=%s provider=%s alternatives=%d", tc.quality, agent, got, route.ProviderCode, len(alts))
					}
					if tc.provider == "laozhang" && (!strings.HasSuffix(route.APIEndpoint, "/gemini-nano-banana-3:generateContent") || strings.Contains(route.BodyTemplate, "inline_data") != refs) {
						t.Fatal("Nano Banana 3 must preserve the reference template and native endpoint")
					}
				}
			}
		}
	}
}

func TestImageRouteSizeAndRollout(t *testing.T) {
	for input, want := range map[string]string{"4k": "4K", "uhd": "4K", "3840x2160": "4K", "2048x2048": "2K", "8K": "2K"} {
		if got := imageTaskQuality(map[string]interface{}{"image_size": input}); got != want {
			t.Errorf("%s => %s", input, got)
		}
	}
	p := &AITaskProcessor{}
	t.Setenv("LAOZHANG_IMAGE_2K_PERCENT", "0")
	t.Setenv("LAOZHANG_IMAGE_MODEL", "gpt-image-2.6-sunburst")
	primary, backups := p.resolveImagePlan(p.getHardcodedAIConfig("ai_draw", false), false, false, nil)
	if resolveConfiguredModel(primary) != "gpt-image-2.5-web" || len(backups) != 0 {
		t.Fatal("stale env must never restore legacy routes")
	}
	for _, cfg := range []*AIAPIConfigData{{ProviderCode: "runninghub"}, {ProviderCode: "toapis"}, {ProviderCode: "other"}} {
		if got, _ := p.resolveImagePlan(cfg, false, false, nil); got != cfg {
			t.Fatal("other provider was overwritten")
		}
	}
}

func TestImageRouteRejectsNonProviderReferenceDestination(t *testing.T) {
	p := &AITaskProcessor{cfg: &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "fixture", LaoZhangImageBaseURL: "https://images.example.org"}}}
	for _, agent := range []bool{false, true} {
		primary, backups := p.resolveImagePlan(p.getHardcodedAIConfig("ai_draw", true), true, agent, nil)
		if primary != nil || len(backups) != 0 {
			t.Fatal("an untrusted gateway must not receive reference images, even without credentials")
		}
	}
}
