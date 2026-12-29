package component

import (
	"service/config"
	"service/model"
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

func TestOrdinaryDrawingRetainsConfiguredQualityAndSourceCanvas(t *testing.T) {
	cfg := &AIAPIConfigData{ProviderCode: "gpt-image-2-vip", APIEndpoint: laoZhangImageGenerationEndpoint, BodyTemplate: getLaoZhangGPTImage2VipDrawBodyTemplate("gpt-image-2.5-web", "high", true)}
	input := &AITaskContext{TaskType: "ai_draw", APIConfig: cfg, Prompt: "ordinary", ImageURLs: []string{"https://example.com/ordinary.png"}, Payload: map[string]interface{}{"quality": "hd", "canvas": "source", "source_width": 1200, "source_height": 900}}
	body, err := (&RequestPool{}).buildRequestBody(input)
	if err != nil {
		t.Fatal(err)
	}
	if body["quality"] != "high" || body["size"] != gptImage2VipPixelSizeMap["2K"][closestDrawAspect(drawCanvasSize{4, 3}, drawSourceLegacyGPTAspects)] {
		t.Fatalf("ordinary quality=%v size=%v", body["quality"], body["size"])
	}
}

func TestAgentDrawCostFollowsFrozenRequest(t *testing.T) {
	id := int64(42)
	for _, tc := range []struct {
		name        string
		count, want int64
	}{{"gpt-image-2.5-web", 3, 60}, {"gemini-nano-banana-3", 1, 47}, {"gemini-nano-banana-3", 3, 140}, {"gemini-nano-banana-3", 0, 0}} {
		task := &model.AIDrawTask{AgentRunID: &id, AITask: model.AITask{RequestPayload: `{"quality":"uhd"}`}}
		if got := drawSettlementCostFen(task, tc.name, tc.count); got != tc.want {
			t.Errorf("%s × %d cost %d, want %d", tc.name, tc.count, got, tc.want)
		}
		task.AgentRunID = nil
		if got := drawSettlementCostFen(task, tc.name, tc.count); got != model.AIModelUnitCostFen(tc.name, tc.count) {
			t.Errorf("ordinary draw cost changed: %d", got)
		}
	}
}
