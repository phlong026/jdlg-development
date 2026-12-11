package component

import (
	"service/config"
	"strings"
	"testing"
)

func TestImageRouteByTier(t *testing.T) {
	p := &AITaskProcessor{cfg: &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "fixture", LaoZhangImageModel: "gpt-image-2.6-sunburst"}}}
	for _, tc := range []struct {
		quality, model, secondary string
		agent                     bool
	}{
		{"standard", "gpt-image-2.6-web", "gemini-nano-banana-3", false},
		{"hd", "gpt-image-2.6-web", "gemini-nano-banana-3", false},
		{"uhd", "gemini-nano-banana-3", "gemini-nano-banana-2.1", false},
		{"4K", "gemini-nano-banana-3", "gemini-nano-banana-2.1", false},
		{"", "gpt-image-2.6-web", "", true},
		{"uhd", "gemini-nano-banana-2.1", "", true},
	} {
		for _, refs := range []bool{true, false} {
			primary := p.getConfiguredAIConfig("ai_draw", refs)
			route, alternates := p.resolveImagePlan(primary, refs, tc.agent, map[string]interface{}{"quality": tc.quality}, "fixture")
			if got := resolveConfiguredModel(route); got != tc.model || route.APIKey != "fixture" || route.APIKeyLocation != "header_bearer" {
				t.Fatalf("quality=%s agent=%t got=%s", tc.quality, tc.agent, got)
			}
			if tc.agent {
				if len(alternates) != 0 {
					t.Fatal("agent may not replay")
				}
				continue
			}
			if len(alternates) != 1 || resolveConfiguredModel(alternates[0]) != tc.secondary || !strings.Contains(alternates[0].APIEndpoint, ":generateContent") || alternates[0].APIKey != "fixture" {
				t.Fatalf("quality=%s expected only %s as fallback", tc.quality, tc.secondary)
			}
			if refs && !strings.Contains(alternates[0].BodyTemplate, "inline_data") {
				t.Fatal("fallback lost references")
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
	t.Setenv("LAOZHANG_IMAGE_4K_MODEL", "gpt-image-2.6-web")
	if got := imageRouteFor("4K", false).Primary; got != "gemini-nano-banana-3" {
		t.Fatal("must not route 4K to Web")
	}
	t.Setenv("LAOZHANG_IMAGE_2K_PERCENT", "0")
	t.Setenv("LAOZHANG_IMAGE_MODEL", "gpt-image-2.6-sunburst")
	p := &AITaskProcessor{}
	primary, backups := p.resolveImagePlan(p.getHardcodedAIConfig("ai_draw", false), false, false, nil, "t")
	if resolveConfiguredModel(primary) != "gpt-image-2.6-sunburst" || len(backups) != 0 {
		t.Fatal("rollback must not restore blind retries")
	}
	t.Setenv("LAOZHANG_AGENT_IMAGE_2K_MODEL", "gemini-nano-banana-3")
	if imageRouteFor("2K", true).Primary != "gemini-nano-banana-3" {
		t.Fatal("agent override not applied")
	}
	t.Setenv("LAOZHANG_IMAGE_2K_SECONDARY", "off")
	if imageRouteFor("2K", false).Secondary != "" {
		t.Fatal("fallback still enabled")
	}
	for _, cfg := range []*AIAPIConfigData{{ProviderCode: "runninghub"}, {ProviderCode: "toapis"}, {ProviderCode: "other"}} {
		if got, _ := p.resolveImagePlan(cfg, false, false, nil, "t"); got != cfg {
			t.Fatal("other provider was overwritten")
		}
	}
}

func TestImageRouteRejectsNonProviderReferenceDestination(t *testing.T) {
	p := &AITaskProcessor{cfg: &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "fixture", LaoZhangImageBaseURL: "https://images.example.org"}}}
	for _, agent := range []bool{false, true} {
		primary, backups := p.resolveImagePlan(p.getHardcodedAIConfig("ai_draw", true), true, agent, nil, "fixture")
		if primary != nil || len(backups) != 0 {
			t.Fatal("an untrusted gateway must not receive reference images, even without credentials")
		}
	}
}
